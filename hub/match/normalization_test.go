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
		{"Inland Cycle: Signal at Dusk, #3", "Example Writer", 3, NormalizedTitleAuthor},
		{"Vol. 2 – The Moth Gate: A Harbor Story", "Unrelated Writer", 0, ""},
		{"Vol. 2 – The Moth Gate: A Harbor Story", "Writer", 0, ""},
		{"The Moth Gate (Unabridged)", "Example Writer", 4, TitleAuthor},
		{"Cipher Tide — Narrated by Sample Performer", "Example Writer", 5, NormalizedTitleAuthor},
		{"#3 – Cipher Tide [Dramatized]", "Example Writer", 5, NormalizedTitleAuthor},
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
