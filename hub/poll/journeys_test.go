package poll

import (
	"slices"
	"testing"
	"time"

	"github.com/jshauns81/library/hub/adapters"
	"github.com/jshauns81/library/hub/store"
)

var journeyTestTime = time.Date(2026, 1, 4, 12, 0, 0, 0, time.UTC)

func TestBookdropAuthorAndHardcoverMatching(t *testing.T) {
	book := adapters.CatalogBook{Title: "Harbor of Lanterns", Authors: []string{"Example Writer"}, HardcoverID: 101}
	target := store.Journey{ID: "harbor", Format: "ebook", Book: book}
	surnameOnly := store.Journey{ID: "surname", Format: "ebook", Book: adapters.CatalogBook{
		Title: book.Title, Authors: []string{"Writer"},
	}}
	for _, test := range []struct {
		name, author string
		hardcoverID  int
		journeys     []store.Journey
		want         string
	}{
		{name: "different given name", author: "Another Writer", journeys: []store.Journey{target}},
		{name: "full name preferred", author: "Writer, Example", journeys: []store.Journey{target, surnameOnly}, want: target.ID},
		{name: "surname-only metadata", author: "Writer", journeys: []store.Journey{target}, want: target.ID},
		{name: "conflicting Hardcover ID", author: book.Authors[0], hardcoverID: 102, journeys: []store.Journey{target}},
		{name: "exact Hardcover ID", hardcoverID: 101, journeys: []store.Journey{target}, want: target.ID},
	} {
		t.Run(test.name, func(t *testing.T) {
			file := adapters.BookdropFile{FileName: "harbor.epub", CreatedAt: journeyTestTime,
				Metadata: []adapters.CatalogBook{{Title: book.Title, Authors: []string{test.author}, HardcoverID: test.hardcoverID}}}
			got := matchBookdrop(test.journeys, []adapters.BookdropFile{file})
			if test.want == "" {
				if len(got) != 0 {
					t.Fatalf("unexpected Bookdrop Match: %v", got)
				}
			} else if len(got) != 1 || !got[test.want].Equal(journeyTestTime) {
				t.Fatalf("Bookdrop Matches = %v, want %s", got, test.want)
			}
		})
	}
}

func TestSyncthingPDFInSeparateFolderIsAnEbook(t *testing.T) {
	book := adapters.CatalogBook{Title: "Harbor of Lanterns", Authors: []string{"Example Writer"}}
	journeys := []store.Journey{{ID: "ebook", Format: "ebook", Book: book}, {ID: "audio", Format: "audiobook", Book: book}}
	transfers := []adapters.FolderTransfer{
		{Folder: "audio", Paths: []string{"Example Writer/Harbor of Lanterns/track.m4b"}},
		{Folder: "ebooks", Paths: []string{"Example Writer/Harbor of Lanterns/harbor.pdf"}},
	}
	got, folders := matchTransfers(journeys, transfers, journeyTestTime)
	if len(got) != 2 || !got["ebook"].Equal(journeyTestTime) || !got["audio"].Equal(journeyTestTime) || len(folders) != 0 {
		t.Fatalf("transfers = %v, unmatched folders = %v", got, folders)
	}
}

func TestObserversRejectAmbiguousMatches(t *testing.T) {
	now := journeyTestTime
	book := adapters.CatalogBook{Title: "Harbor of Lanterns", Authors: []string{"Example Writer"}}
	unique := store.Journey{ID: "one", Format: "ebook", Book: book}
	other := store.Journey{ID: "two", Format: "ebook", Book: book}
	file := adapters.BookdropFile{FileName: "harbor.epub", CreatedAt: now, Metadata: []adapters.CatalogBook{book}}
	if got := matchBookdrop([]store.Journey{unique}, []adapters.BookdropFile{file}); len(got) != 1 || !got["one"].Equal(now) {
		t.Errorf("title and author match = %v", got)
	}
	if got := matchBookdrop([]store.Journey{unique, other}, []adapters.BookdropFile{file}); len(got) != 0 {
		t.Errorf("ambiguous match advanced a journey: %v", got)
	}
	transfers := []adapters.FolderTransfer{{Folder: "demo", Paths: []string{"Example Writer/Harbor of Lanterns/harbor.epub"}}}
	if got, folders := matchTransfers([]store.Journey{unique, other}, transfers, now); len(got) != 0 || !slices.Equal(folders, []string{"demo"}) {
		t.Errorf("ambiguous transfer = %v, %v", got, folders)
	}
}
