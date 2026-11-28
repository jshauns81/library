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
