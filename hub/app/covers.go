package app

import (
	"bytes"
	"encoding/binary"
	"image"
)

// Every cover the hub shows is one portrait shape, the shape of a printed
// Book (ADR 0022). An image wider than four to five is not a Book cover: the
// widest common trim is 8 by 10 inches, novels run from about 0.62 (mass
// market) to 0.67 (6 by 9), and an audiobook's cover is square.
const coverWidestBy, coverWidestOver = 4, 5

func portraitCover(width, height int) bool {
	return width > 0 && height > 0 && width*coverWidestOver <= height*coverWidestBy
}

// coverSize reads an image's width and height from its header.
func coverSize(data []byte) (width, height int, ok bool) {
	if config, _, err := image.DecodeConfig(bytes.NewReader(data)); err == nil {
		return config.Width, config.Height, config.Width > 0 && config.Height > 0
	}
	return webpSize(data)
}

// webpSize reads the size of a WebP image, which the standard library cannot
// decode. Each of the three layouts states its size at the start of the file.
func webpSize(data []byte) (width, height int, ok bool) {
	if len(data) < 16 || string(data[:4]) != "RIFF" || string(data[8:12]) != "WEBP" {
		return 0, 0, false
	}
	layout := string(data[12:16])
	if need := map[string]int{"VP8 ": 30, "VP8L": 25, "VP8X": 30}[layout]; need == 0 || len(data) < need {
		return 0, 0, false
	}
	switch layout {
	case "VP8 ": // lossy: a frame tag, a start code, then 14-bit sizes
		if data[23] != 0x9d || data[24] != 0x01 || data[25] != 0x2a {
			return 0, 0, false
		}
		width = int(binary.LittleEndian.Uint16(data[26:]) & 0x3fff)
		height = int(binary.LittleEndian.Uint16(data[28:]) & 0x3fff)
	case "VP8L": // lossless: a signature byte, then both sizes less one in 14 bits each
		if data[20] != 0x2f {
			return 0, 0, false
		}
		bits := binary.LittleEndian.Uint32(data[21:])
		width, height = int(bits&0x3fff)+1, int(bits>>14&0x3fff)+1
	case "VP8X": // extended: flags, then the canvas sizes less one in 24 bits each
		width = (int(data[24]) | int(data[25])<<8 | int(data[26])<<16) + 1
		height = (int(data[27]) | int(data[28])<<8 | int(data[29])<<16) + 1
	}
	return width, height, width > 0 && height > 0
}
