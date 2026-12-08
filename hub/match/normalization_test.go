package match

import "testing"

func TestNormalisedSeriesTitles(t *testing.T) {
	// Both the catalogue and the copy can carry an expanded title.
	index := NewIndex[int]()
	index.Add(1, Identity{Title: "The Moth Gate: A Harbor Story", Series: "Harbor Cycle", Authors: []string{"Example Writer"}})
	index.Add(2, Identity{Title: "Signal at Dusk", Series: "Harbor Cycle", Authors: []string{"Example Writer"}})
	index.Add(3, Identity{Title: "Signal at Dusk: An Inland Story", Series: "Inland Cycle", Authors: []string{"Example Writer"}})
	index.Add(4, Identity{Title: "The Moth Gate (Unabridged)", Authors: []string{"Example Writer"}})
	index.Add(5, Identity{Title: "Cipher Tide: The Glass Letters", Series: "Harbor Cycle", Authors: []string{"Example Writer"}})
	for _, tc := range []struct {
		title, author string
		id            int
		proof         string
	}{
		{"Harbor Cycle 01 – The Moth Gate (Abridged)", "Writer, Example", 1, NormalizedTitleAuthor},
		{"Harbor Cycle: Signal at Dusk [Dramatized]", "Example Writer", 2, NormalizedTitleAuthor},
		{"Harbor Cycle — Signal at Dusk", "Example Writer", 2, NormalizedTitleAuthor},
		{"Book One – Signal at Dusk", "Example Writer", 0, ""},
		{"Inland Cycle: Signal at Dusk (Unabridged)", "Example Writer", 3, NormalizedTitleAuthor},
		{"Vol. 2 – The Moth Gate: A Harbor Story", "Unrelated Writer", 0, ""},
		{"Vol. 2 – The Moth Gate: A Harbor Story", "Writer", 0, ""},
		{"The Moth Gate (Unabridged)", "Example Writer", 4, TitleAuthor},
		{"Cipher Tide — Narrated by Sample Performer", "Example Writer", 5, NormalizedTitleAuthor},
		{"#3 – Cipher Tide [Dramatized]", "Example Writer", 5, NormalizedTitleAuthor},
		{"Cipher Tide (Full Cast)", "Example Writer", 5, NormalizedTitleAuthor},
		{"Cipher Tide (Full-Cast)", "Example Writer", 5, NormalizedTitleAuthor},
		{"Harbor Cycle: Signal at Dusk [Full-Cast Audiobook]", "Example Writer", 2, NormalizedTitleAuthor},
		{"Vol. 2 Cipher Tide", "Example Writer", 5, NormalizedTitleAuthor},
	} {
		t.Run(tc.title+"/"+tc.author, func(t *testing.T) {
			got := index.Resolve(Identity{Title: tc.title, Authors: []string{tc.author}})
			if got.ID != tc.id || got.Provenance != tc.proof {
				t.Fatalf("decision = %+v, wanted %d from %q", got, tc.id, tc.proof)
			}
		})
	}
}

func TestSeriesPrefixCanAlsoBeBookTitle(t *testing.T) {
	index := NewIndex[int]()
	authors := []string{"Example Writer"}
	index.Add(1, Identity{Title: "Harbor Cycle", Series: "Harbor Cycle", Authors: authors})
	index.Add(2, Identity{Title: "A Harbor Story", Series: "Harbor Cycle", Authors: authors})
	index.Add(3, Identity{Title: "Unabridged Edition", Series: "Harbor Cycle", Authors: authors})
	for _, title := range []string{"Harbor Cycle: A Harbor Story", "Harbor Cycle: Unabridged Edition", "Harbor Cycle — A Harbor Story"} {
		decision := index.Resolve(Identity{Title: title, Authors: authors})
		if decision.ID != 1 && (decision.Issue != Ambiguous || !decision.Candidates[1]) {
			t.Errorf("Resolve(%q) = %+v, want Book 1 or a question including it", title, decision)
		}
	}
}

func TestTrailingTitleNumberRequiresAgreement(t *testing.T) {
	authors := []string{"Example Writer"}
	for _, tc := range []struct {
		name, title, series, bookTitle string
		want                           int
		issue                          string
	}{
		{"missing part", "The Moth Gate, Part 2 (Unabridged)", "Harbor Cycle", "The Moth Gate", 0, Ambiguous},
		{"missing book number", "The Moth Gate, Book 2", "Harbor Cycle", "The Moth Gate", 0, Ambiguous},
		{"different volume", "The Moth Gate Vol. 2", "Harbor Cycle", "The Moth Gate Vol. 1", 0, Ambiguous},
		{"agreeing part", "The Moth Gate, Part 2 (Unabridged)", "", "The Moth Gate, Part 2", 1, ""},
		{"numbered standalone copy", "The Moth Gate, Part 2 (Unabridged)", "", "The Moth Gate", 0, Ambiguous},
	} {
		t.Run(tc.name, func(t *testing.T) {
			index := NewIndex[int]()
			index.Add(1, Identity{Title: tc.bookTitle, Series: tc.series, Authors: authors})
			got := index.Resolve(Identity{Title: tc.title, Authors: authors})
			if got.ID != tc.want || got.Issue != tc.issue || (tc.issue != "" && !got.Candidates[1]) {
				t.Fatalf("Resolve(%q) = %+v, want ID %d and issue %q", tc.title, got, tc.want, tc.issue)
			}
		})
	}
}
