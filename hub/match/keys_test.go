package match

import (
	"reflect"
	"testing"
)

func TestSurnameFormats(t *testing.T) {
	for name, want := range map[string]string{
		"Sample, Casey":     "sample",
		"Casey Sample Jr.":  "sample",
		"Casey Sample, Jr.": "sample",
		"Sample III, Casey": "sample",
	} {
		if got := authorKey(name).last; got != want {
			t.Errorf("surname(%q) = %q, want %q", name, got, want)
		}
	}
}

func TestAudiobookshelfCatalogueAuthors(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		want []string
	}{
		{"Anonymous, Example Writer", []string{"Anonymous", "Example Writer"}},
		{"Baum, L. Frank", []string{"Baum, L. Frank"}},
		{"Smith Jr., John", []string{"Smith Jr., John"}},
		{"Smith Jr., John; Anonymous, Example Writer", []string{"Smith Jr., John", "Anonymous", "Example Writer"}},
	} {
		t.Run(tc.raw, func(t *testing.T) {
			if got := CatalogueAuthors(tc.raw); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("authors = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestHardcoverID(t *testing.T) {
	for raw, want := range map[string]int{
		"42": 42, ` "101" `: 101, "": 0, "0": 0, "-1": 0, "book-42": 0, "999999999999999999999": 0,
	} {
		if got := HardcoverID(raw); got != want {
			t.Errorf("HardcoverID(%q) = %d, want %d", raw, got, want)
		}
	}
}

func TestFileFormat(t *testing.T) {
	for want, extensions := range map[string][]string{
		Ebook:     {".EPUB", ".mobi", ".azw", ".azw3", ".pdf", ".fb2", ".kepub", ".cbz", ".cbr", ".cb7"},
		Audiobook: {".M4B", ".mp3", ".m4a", ".flac", ".opus", ".ogg", ".aac", ".wav"},
		"":        {"", ".jpg", "epub"},
	} {
		for _, ext := range extensions {
			if got := FileFormat(ext); got != want {
				t.Errorf("FileFormat(%q) = %q, want %q", ext, got, want)
			}
		}
	}
}
