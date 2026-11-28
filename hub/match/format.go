package match

import "strings"

const (
	Ebook     = "ebook"
	Audiobook = "audiobook"
)

// FileFormat classifies an extension, including its leading dot.
func FileFormat(ext string) string {
	switch strings.ToLower(ext) {
	case ".epub", ".mobi", ".azw", ".azw3", ".pdf", ".fb2", ".kepub", ".cbz", ".cbr", ".cb7":
		return Ebook
	case ".m4b", ".mp3", ".m4a", ".flac", ".opus", ".ogg", ".aac", ".wav":
		return Audiobook
	}
	return ""
}
