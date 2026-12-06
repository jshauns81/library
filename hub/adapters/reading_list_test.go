package adapters

import (
	"reflect"
	"testing"
)

func readingMember(id int, title string, position float64, isbn string) SeriesBook {
	member := SeriesBook{Position: &position, Book: Book{ID: id, Title: title, Category: 1}}
	if isbn != "" {
		member.Book.Editions = append(member.Book.Editions, struct {
			ISBN10       string `json:"isbn_10"`
			ISBN13       string `json:"isbn_13"`
			ASIN         string `json:"asin"`
			Pages        int    `json:"pages,omitempty"`
			AudioSeconds int    `json:"audio_seconds,omitempty"`
		}{ISBN13: isbn})
	}
	return member
}

func readingOmnibus(id int, title, details string) SeriesBook {
	return SeriesBook{Details: details, Compilation: true, Book: Book{ID: id, Title: title, Category: 8}}
}

func readingIDs(books []SeriesBook) []int {
	var ids []int
	for _, member := range books {
		ids = append(ids, member.Book.ID)
	}
	return ids
}

func TestEnglishGoesByISBN(t *testing.T) {
	for name, test := range map[string]struct {
		isbns []string
		want  bool
	}{
		"English group 0":            {[]string{"978-0-00-000000-2"}, true},
		"English group 1":            {[]string{"9781000000000"}, true},
		"English 979-8":              {[]string{"9798000000000"}, true},
		"English ISBN-10":            {[]string{"0-00-000000-0"}, true},
		"German only":                {[]string{"978-3-00-000000-1", "3000000000"}, false},
		"Finnish and French":         {[]string{"9789510000000", "9782000000000"}, false},
		"a translation of English":   {[]string{"9783000000002", "9780000000003"}, true},
		"no ISBN yet":                {nil, true},
		"a malformed number only":    {[]string{"97830"}, true},
		"French 979-10 is not 979-8": {[]string{"9791000000000"}, false},
	} {
		book := Book{}
		for _, isbn := range test.isbns {
			book.Editions = append(book.Editions, readingMember(0, "", 0, isbn).Book.Editions...)
		}
		if got := book.English(); got != test.want {
			t.Errorf("%s: English() = %v, want %v", name, got, test.want)
		}
	}
}

func TestMostSpecificSeriesSkipsARenumberedCopy(t *testing.T) {
	member := func(id, books int, position float64) BookSeries {
		var m BookSeries
		m.Series.ID, m.Series.Books, m.Position = id, books, &position
		return m
	}
	// A translation's numbering repeats the main Series' Position with fewer Books.
	heresy := Book{Series: []BookSeries{member(8, 14, 1), member(2, 64, 1), member(9, 900, 40)}}
	if got := heresy.MostSpecificSeries(); got != 2 {
		t.Fatalf("renumbered copy chosen: %d", got)
	}
	// A smaller run with its own numbering is still preferred to its umbrella.
	kings := Book{Series: []BookSeries{member(5, 60, 7), member(3, 12, 1)}}
	if got := kings.MostSpecificSeries(); got != 3 {
		t.Fatalf("umbrella chosen over its own run: %d", got)
	}
}

func TestOmnibusPositions(t *testing.T) {
	for details, want := range map[string][]float64{
		"1-3":      {1, 2, 3},
		"1–3":      {1, 2, 3},
		"1, 8":     {1, 8},
		"1-4, 2.5": {1, 2, 3, 4, 2.5},
		"0-2":      {0, 1, 2},
		"2.5":      {2.5},
		"1.1-2.2":  {1.1, 2, 2.2},
		"Books":    nil,
		"":         nil,
		"3-1":      nil,
		// Values that parse as floats but are no Position must not loop.
		"Inf":             nil,
		"NaN":             nil,
		"1e17":            nil,
		"1e17-1e17":       nil,
		"10001":           nil,
		"0-500, 501-1000": nil,
	} {
		if got := omnibusPositions(details); !reflect.DeepEqual(got, want) {
			t.Errorf("omnibusPositions(%q) = %v, want %v", details, got, want)
		}
	}
}

func TestReadingListKeepsOneEnglishBookPerPosition(t *testing.T) {
	books := []SeriesBook{
		readingMember(1, "The Lantern Road", 1, "9780000000001"),
		readingOmnibus(10, "Boxed Set #1", "1-3"),
		readingOmnibus(11, "Books Two and Three", "2-3"),
		readingMember(2, "The Ember Gate", 2, ""),
		readingMember(3, "The Salt Crown", 3, ""),
		readingOmnibus(12, "Lost Stories", "7-8"),
		readingOmnibus(13, "Prequel and First Book", "0-1"),
		readingOmnibus(14, "Box Set", ""),
		readingMember(4, "Die Laternenstraße", 4, "9783000000001"),
		{Book: Book{ID: 5, Title: "The Lantern Road"}},
		{Book: Book{ID: 6, Title: "A Companion"}},
	}
	// An Omnibus goes once any Book of its range stands alone, or when it has
	// no range; one covering only Positions no single Book holds stays.
	// The German Book and the unnumbered second record of Book 1 go too.
	if got := readingIDs(ReadingList(books, nil)); !reflect.DeepEqual(got, []int{1, 2, 3, 12, 6}) {
		t.Fatalf("reading list = %v", got)
	}
	held := func(member SeriesBook) bool { return member.Book.ID == 10 || member.Book.ID == 4 }
	if got := readingIDs(ReadingList(books, held)); !reflect.DeepEqual(got, []int{1, 10, 2, 3, 12, 6}) {
		t.Fatalf("a held Omnibus left the list, or a held German Book stayed: %v", got)
	}
}
