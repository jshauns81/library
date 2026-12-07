package adapters

import (
	"bufio"
	"encoding/binary"
	"errors"
	"io"
	"math"
)

// An audiobook stored as several MP3 files is joined into one file, because
// the app plays a Book as one continuous stream (ADR 0021). MP3 audio is a
// run of self-contained frames, so joining needs no decoder: each file's tags
// and its own length header are dropped, the frames are written one after
// another, and one new length header with a seek table goes in front.

var (
	// ErrMP3Mixed means the files do not share one MPEG version and sample
	// rate, so they cannot play as one stream.
	ErrMP3Mixed = errors.New("MP3 files differ in sample rate")
	// ErrMP3Invalid means a file holds no MP3 audio.
	ErrMP3Invalid = errors.New("no MP3 audio found")
	// ErrMP3TooLarge means the joined file would pass what its header can state.
	ErrMP3TooLarge = errors.New("joined MP3 is too large")
)

// MPEG versions as the frame header numbers them.
const (
	mpeg25 = 0
	mpeg2  = 2
	mpeg1  = 3
)

var (
	mp3BitratesV1 = [16]int{0, 32, 40, 48, 56, 64, 80, 96, 112, 128, 160, 192, 224, 256, 320, 0}
	mp3BitratesV2 = [16]int{0, 8, 16, 24, 32, 40, 48, 56, 64, 80, 96, 112, 128, 144, 160, 0}
	mp3Rates      = map[byte][3]int{mpeg1: {44100, 48000, 32000}, mpeg2: {22050, 24000, 16000}, mpeg25: {11025, 12000, 8000}}
)

// mp3Frame is what a Layer III frame header says about its frame.
type mp3Frame struct {
	version, rate, mode byte
	crc                 bool
	size                int
}

func mp3FrameSize(version, rate byte, bitrate int) int {
	if version == mpeg1 {
		return 144000 * bitrate / mp3Rates[version][rate]
	}
	return 72000 * bitrate / mp3Rates[version][rate]
}

func parseMP3Frame(b []byte) (mp3Frame, bool) {
	if len(b) < 4 || b[0] != 0xff || b[1]&0xe0 != 0xe0 {
		return mp3Frame{}, false
	}
	version, layer := b[1]>>3&3, b[1]>>1&3
	bitrateIndex, rate := b[2]>>4, b[2]>>2&3
	// Layer III only; version 1 is reserved, as are the last bitrate and
	// sample rate; bitrate 0 leaves the frame length unstated.
	if version == 1 || layer != 1 || bitrateIndex == 0 || bitrateIndex == 15 || rate == 3 {
		return mp3Frame{}, false
	}
	bitrate := mp3BitratesV2[bitrateIndex]
	if version == mpeg1 {
		bitrate = mp3BitratesV1[bitrateIndex]
	}
	return mp3Frame{version: version, rate: rate, mode: b[3] >> 6, crc: b[1]&1 == 0,
		size: mp3FrameSize(version, rate, bitrate) + int(b[2]>>1&1)}, true
}

func (f mp3Frame) sameStream(other mp3Frame) bool {
	return f.version == other.version && f.rate == other.rate
}

// sideInfo is the length of the block between a frame's header and its audio.
func (f mp3Frame) sideInfo() int {
	mono := f.mode == 3
	switch {
	case f.version == mpeg1 && mono:
		return 17
	case f.version == mpeg1:
		return 32
	case mono:
		return 9
	}
	return 17
}

// lengthHeader reports whether a whole frame is a Xing, Info or VBRI header:
// a silent frame that states the length of the file it came from.
func (f mp3Frame) lengthHeader(frame []byte) bool {
	at := 4 + f.sideInfo()
	if f.crc {
		at += 2
	}
	tagAt := func(at int, tags ...string) bool {
		if len(frame) < at+4 {
			return false
		}
		for _, tag := range tags {
			if string(frame[at:at+4]) == tag {
				return true
			}
		}
		return false
	}
	return tagAt(at, "Xing", "Info") || tagAt(36, "VBRI")
}

const (
	mp3TableEntries = 100
	// xingBody is the tag, the flags, the frame and byte counts and the seek table.
	xingBody = 4 + 4 + 4 + 4 + mp3TableEntries
	// The joiner remembers where at most this many frames start, evenly spread.
	mp3Marks = 2048
)

type mp3Joiner struct {
	out    *bufio.Writer
	first  mp3Frame
	lead   int  // length of the new header frame
	leadAt byte // its bitrate, as the frame header numbers it
	frames int64
	bytes  int64
	marks  []int64
	stride int64
}

// JoinMP3 writes the audio of every part to w as one MP3 file and returns its
// size. The parts are read in order, each to its end, and never held in memory.
func JoinMP3(w io.WriteSeeker, parts []io.Reader) (int64, error) {
	j := mp3Joiner{out: bufio.NewWriterSize(w, 1<<16), stride: 1}
	for _, part := range parts {
		if err := j.add(bufio.NewReaderSize(part, 1<<16)); err != nil {
			return 0, err
		}
	}
	if j.frames == 0 {
		return 0, ErrMP3Invalid
	}
	if err := j.out.Flush(); err != nil {
		return 0, err
	}
	total := int64(j.lead) + j.bytes
	if total > math.MaxUint32 || j.frames > math.MaxUint32 {
		return 0, ErrMP3TooLarge
	}
	if _, err := w.Seek(0, io.SeekStart); err != nil {
		return 0, err
	}
	if _, err := w.Write(j.header(total)); err != nil {
		return 0, err
	}
	return total, nil
}

// add copies the frames of one file, leaving out its tags and length header.
func (j *mp3Joiner) add(in *bufio.Reader) error {
	var stream mp3Frame
	started, synced := false, false
	for {
		head, err := in.Peek(4)
		if len(head) < 4 {
			if err != nil && err != io.EOF {
				return err
			}
			break
		}
		// An ID3v2 tag states its own length; an ID3v1 tag is always 128 bytes.
		if string(head[:3]) == "ID3" {
			tag, err := in.Peek(10)
			if len(tag) == 10 && tag[6]|tag[7]|tag[8]|tag[9] < 0x80 {
				size := 10 + int(tag[6])<<21 + int(tag[7])<<14 + int(tag[8])<<7 + int(tag[9])
				if tag[5]&0x10 != 0 {
					size += 10
				}
				if _, err := in.Discard(size); err != nil && err != io.EOF {
					return err
				}
				synced = false
				continue
			} else if err != nil && err != io.EOF {
				return err
			}
		}
		if string(head[:3]) == "TAG" {
			if _, err := in.Discard(128); err != nil && err != io.EOF {
				return err
			}
			synced = false
			continue
		}
		frame, ok := parseMP3Frame(head)
		if ok && started && !frame.sameStream(stream) {
			ok = false
		}
		if ok && !synced {
			// Two bytes of anything can look like a frame header. Believe it
			// only when another header of the same stream follows the frame.
			next, err := in.Peek(frame.size + 4)
			if len(next) == frame.size+4 {
				following, valid := parseMP3Frame(next[frame.size:])
				ok = valid && following.sameStream(frame)
			} else if err != nil && err != io.EOF {
				return err
			} else {
				ok = len(next) >= frame.size
			}
		}
		if !ok {
			if _, err := in.Discard(1); err != nil {
				return err
			}
			synced = false
			continue
		}
		body, err := in.Peek(frame.size)
		if len(body) < frame.size {
			if err != nil && err != io.EOF {
				return err
			}
			break // a frame cut short at the end of the file
		}
		synced = true
		if !started {
			started, stream = true, frame
			if j.frames == 0 && j.lead == 0 {
				if err := j.begin(frame); err != nil {
					return err
				}
			} else if !frame.sameStream(j.first) {
				return ErrMP3Mixed
			}
			if frame.lengthHeader(body) {
				if _, err := in.Discard(frame.size); err != nil {
					return err
				}
				continue
			}
		}
		if j.frames%j.stride == 0 {
			if len(j.marks) == mp3Marks {
				// Keep every other mark and take half as many from here on.
				for i := 0; i < mp3Marks/2; i++ {
					j.marks[i] = j.marks[2*i]
				}
				j.marks, j.stride = j.marks[:mp3Marks/2], j.stride*2
			}
			if j.frames%j.stride == 0 {
				j.marks = append(j.marks, j.bytes)
			}
		}
		if _, err := j.out.Write(body); err != nil {
			return err
		}
		if _, err := in.Discard(frame.size); err != nil {
			return err
		}
		j.frames++
		j.bytes += int64(frame.size)
	}
	if !started {
		return ErrMP3Invalid
	}
	return nil
}

// begin leaves room at the start for the new length header, which can only
// be filled in once every frame has been counted.
func (j *mp3Joiner) begin(first mp3Frame) error {
	j.first = first
	need := 4 + first.sideInfo() + xingBody
	for index := 1; index < 15; index++ {
		bitrate := mp3BitratesV2[index]
		if first.version == mpeg1 {
			bitrate = mp3BitratesV1[index]
		}
		if size := mp3FrameSize(first.version, first.rate, bitrate); size >= need {
			j.lead, j.leadAt = size, byte(index)
			break
		}
	}
	if j.lead == 0 {
		return ErrMP3Invalid
	}
	_, err := j.out.Write(make([]byte, j.lead))
	return err
}

// header builds the Xing frame: a silent frame carrying the number of frames,
// the size of the file and a table of where each hundredth of the Book starts.
func (j *mp3Joiner) header(total int64) []byte {
	frame := make([]byte, j.lead)
	frame[0] = 0xff
	frame[1] = 0xe0 | j.first.version<<3 | 1<<1 | 1
	frame[2] = j.leadAt<<4 | j.first.rate<<2
	frame[3] = j.first.mode << 6
	at := 4 + j.first.sideInfo()
	copy(frame[at:], "Xing")
	binary.BigEndian.PutUint32(frame[at+4:], 0x7) // frames, bytes and the table are present
	binary.BigEndian.PutUint32(frame[at+8:], uint32(j.frames))
	binary.BigEndian.PutUint32(frame[at+12:], uint32(total))
	for i := range mp3TableEntries {
		mark := int64(i) * j.frames / mp3TableEntries / j.stride
		mark = min(mark, int64(len(j.marks)-1))
		frame[at+16+i] = byte(min(255, (int64(j.lead)+j.marks[mark])*256/total))
	}
	return frame
}
