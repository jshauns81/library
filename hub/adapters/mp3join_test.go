package adapters

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
)

// testMP3Frame builds one Layer III frame from its two descriptive header
// bytes, filled with a byte that can never look like a header.
func testMP3Frame(t *testing.T, second, third byte) []byte {
	t.Helper()
	frame, ok := parseMP3Frame([]byte{0xff, second, third, 0})
	if !ok {
		t.Fatalf("test frame header %#x %#x is not valid", second, third)
	}
	return append([]byte{0xff, second, third, 0}, bytes.Repeat([]byte{0x55}, frame.size-4)...)
}

// testLengthHeader turns a frame into the header a file's encoder wrote.
func testLengthHeader(frame []byte, tag string, at int) []byte {
	header := bytes.Clone(frame)
	copy(header[at:], tag)
	return header
}

func testID3v2(size int) []byte {
	tag := []byte{'I', 'D', '3', 4, 0, 0, byte(size >> 21 & 0x7f), byte(size >> 14 & 0x7f), byte(size >> 7 & 0x7f), byte(size & 0x7f)}
	// The tag's own bytes include some that look like the start of a frame.
	return append(tag, bytes.Repeat([]byte{0xff, 0xfb, 0x90, 0x00, 0x20}, size/5)...)
}

func joinMP3(t *testing.T, parts ...[]byte) ([]byte, int64, error) {
	t.Helper()
	file, err := os.Create(filepath.Join(t.TempDir(), "joined.mp3"))
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	readers := make([]io.Reader, len(parts))
	for i, part := range parts {
		readers[i] = bytes.NewReader(part)
	}
	size, err := JoinMP3(file, readers)
	if err != nil {
		return nil, 0, err
	}
	data, readErr := os.ReadFile(file.Name())
	if readErr != nil {
		t.Fatal(readErr)
	}
	return data, size, nil
}

func repeatFrames(frame []byte, n int) []byte { return bytes.Repeat(frame, n) }

func TestJoinMP3(t *testing.T) {
	// MPEG-1, 44.1 kHz, 128 kbit/s: 417 bytes, or 418 with the padding bit.
	plain, padded := testMP3Frame(t, 0xfb, 0x90), testMP3Frame(t, 0xfb, 0x92)
	if len(plain) != 417 || len(padded) != 418 {
		t.Fatalf("test frames are %d and %d bytes", len(plain), len(padded))
	}
	id3v1 := append([]byte("TAG"), bytes.Repeat([]byte{0x20}, 125)...)
	first := bytes.Join([][]byte{testID3v2(300), testLengthHeader(plain, "Xing", 36), repeatFrames(plain, 50), id3v1}, nil)
	second := bytes.Join([][]byte{testLengthHeader(plain, "Info", 36), repeatFrames(padded, 30)}, nil)
	third := bytes.Join([][]byte{testID3v2(40), testLengthHeader(plain, "VBRI", 36), repeatFrames(plain, 20), id3v1}, nil)

	joined, size, err := joinMP3(t, first, second, third)
	if err != nil {
		t.Fatal(err)
	}
	const lead = 156 // the smallest MPEG-1 44.1 kHz frame that holds the header: 48 kbit/s
	want := int64(lead + 50*417 + 30*418 + 20*417)
	if size != want || int64(len(joined)) != want {
		t.Fatalf("joined size = %d and %d bytes, want %d", size, len(joined), want)
	}
	for _, gone := range []string{"ID3", "TAG", "Info", "VBRI"} {
		if bytes.Contains(joined, []byte(gone)) {
			t.Errorf("the joined file still carries %q", gone)
		}
	}
	if bytes.Count(joined, []byte("Xing")) != 1 {
		t.Error("the joined file does not carry exactly one length header")
	}

	// The whole file is frames, one after another, with nothing between them.
	frames := 0
	for at := 0; at < len(joined); frames++ {
		frame, ok := parseMP3Frame(joined[at:])
		if !ok || at+frame.size > len(joined) {
			t.Fatalf("no frame at byte %d", at)
		}
		at += frame.size
	}
	if frames != 101 {
		t.Errorf("the joined file has %d frames, want 100 and the header", frames)
	}

	header, ok := parseMP3Frame(joined)
	if !ok || header.size != lead || !bytes.Equal(joined[:4], []byte{0xff, 0xfb, 0x30, 0x00}) {
		t.Fatalf("header frame = %+v % x", header, joined[:4])
	}
	if string(joined[36:40]) != "Xing" || binary.BigEndian.Uint32(joined[40:]) != 7 ||
		binary.BigEndian.Uint32(joined[44:]) != 100 || int64(binary.BigEndian.Uint32(joined[48:])) != want {
		t.Errorf("length header = % x", joined[36:52])
	}
	table := joined[52 : 52+mp3TableEntries]
	for i := 1; i < len(table); i++ {
		if table[i] < table[i-1] {
			t.Fatalf("the seek table goes backwards at %d: %v", i, table)
		}
	}
	// Half-way through 100 frames is the start of frame 50: the end of the first file.
	if half := (lead + 50*417) * 256 / int(want); table[0] != 0 || int(table[50]) != half || table[99] < 250 {
		t.Errorf("seek table starts %d, is %d at half (want %d) and ends %d", table[0], table[50], half, table[99])
	}
}

func TestJoinMP3KeepsALongSeekTable(t *testing.T) {
	// MPEG-2.5, 8 kHz, 8 kbit/s mono: 72-byte frames, more than the joiner marks one by one.
	frame := testMP3Frame(t, 0xe3, 0x18)
	frame[3] = 0xc0
	const count = 3*mp3Marks + 17
	joined, size, err := joinMP3(t, repeatFrames(frame, count/2), repeatFrames(frame, count-count/2))
	if err != nil {
		t.Fatal(err)
	}
	header, _ := parseMP3Frame(joined)
	if size != int64(header.size+count*len(frame)) || joined[3] != 0xc0 {
		t.Fatalf("joined size = %d, header frame %d bytes, mode byte %#x", size, header.size, joined[3])
	}
	at := 4 + 9
	if string(joined[at:at+4]) != "Xing" || binary.BigEndian.Uint32(joined[at+8:]) != count {
		t.Fatalf("length header = % x", joined[at:at+16])
	}
	table := joined[at+16 : at+16+mp3TableEntries]
	for i := range table {
		// Every frame is the same size, so the table is a straight line.
		want := (header.size + i*count/100*len(frame)) * 256 / int(size)
		if diff := int(table[i]) - want; diff < -2 || diff > 2 {
			t.Fatalf("seek table entry %d = %d, want about %d", i, table[i], want)
		}
	}
}

type brokenReader struct{ data []byte }

func (b *brokenReader) Read(p []byte) (int, error) {
	if len(b.data) == 0 {
		return 0, io.ErrUnexpectedEOF
	}
	n := copy(p, b.data)
	b.data = b.data[n:]
	return n, nil
}

func TestJoinMP3Refuses(t *testing.T) {
	plain := testMP3Frame(t, 0xfb, 0x90)
	slower := testMP3Frame(t, 0xf3, 0x90) // MPEG-2, 22.05 kHz
	if _, _, err := joinMP3(t, repeatFrames(plain, 5), repeatFrames(slower, 5)); !errors.Is(err, ErrMP3Mixed) {
		t.Errorf("two sample rates joined: %v", err)
	}
	for name, parts := range map[string][][]byte{
		"nothing":       nil,
		"no audio":      {bytes.Repeat([]byte("not audio "), 400)},
		"one bad file":  {repeatFrames(plain, 5), []byte("not audio")},
		"lone sync":     {{0xff, 0xfb, 0x90, 0x00, 1, 2, 3}},
		"tags and that": {testID3v2(200)},
	} {
		if _, _, err := joinMP3(t, parts...); !errors.Is(err, ErrMP3Invalid) {
			t.Errorf("%s: joined, error = %v", name, err)
		}
	}
	// A file that stops arriving is an error, never a shorter Book.
	file, err := os.Create(filepath.Join(t.TempDir(), "joined.mp3"))
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	cut := &brokenReader{data: repeatFrames(plain, 5)[:1000]}
	if _, err := JoinMP3(file, []io.Reader{bytes.NewReader(repeatFrames(plain, 5)), cut}); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Errorf("a file cut short joined: %v", err)
	}
	// Noise between frames is dropped and the frames after it are kept.
	noisy := bytes.Join([][]byte{repeatFrames(plain, 3), []byte("LYRICSBEGIN and other things"), repeatFrames(plain, 2)}, nil)
	joined, size, err := joinMP3(t, noisy)
	if err != nil || size != int64(156+5*417) || bytes.Contains(joined, []byte("LYRICSBEGIN")) {
		t.Errorf("noise between frames: size %d, error %v", size, err)
	}
}
