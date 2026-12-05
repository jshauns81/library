package match

import (
	"maps"
	"slices"
	"testing"
)

func TestResolveBestEvidence(t *testing.T) {
	const title = "Harbor of Lanterns"
	index := NewIndex[string]()
	index.Add("ebook", Identity{Title: title, Authors: []string{"Casey Sample Jr."}, HardcoverID: 42,
		ISBNs: []string{"0-00-000001-X"}, ASINs: []string{"B0000000OZ"}})
	index.Add("different-author", Identity{Title: title, Authors: []string{"Another Sample"}, HardcoverID: 43})
	index.Add("surname-only", Identity{Title: title, Authors: []string{"Sample"}})

	for _, test := range []struct {
		name       string
		metadata   []Identity
		id, via    string
		issue      string
		candidates int
	}{
		{"Hardcover before edition", []Identity{{HardcoverID: 43, ASINs: []string{"B0000000OZ"}}}, "different-author", Hardcover, "", 0},
		{"edition before full author", []Identity{{ISBNs: []string{"978-0-00-000001-9"}, Title: title, Authors: []string{"Another Sample"}}}, "ebook", Edition, "", 0},
		{"inverted full name before surname", []Identity{{Title: title, Authors: []string{"Sample, Casey"}}}, "ebook", TitleAuthor, "", 0},
		{"different full names never match via surname", []Identity{{Title: title, Authors: []string{"Third Sample"}}}, "surname-only", TitleAuthor, "", 0},
		{"incomplete name with multiple candidates", []Identity{{Title: title, Authors: []string{"Sample"}}}, "", "", Ambiguous, 3},
		{"conflicting Hardcover ID", []Identity{{HardcoverID: 44, ISBNs: []string{"000000001X"}}}, "", "", Conflict, 1},
		{"strongest alternative", []Identity{{Title: title, Authors: []string{"Casey Sample"}}, {HardcoverID: 43}}, "different-author", Hardcover, "", 0},
		{"equal alternatives", []Identity{{HardcoverID: 42}, {HardcoverID: 43}}, "", "", Ambiguous, 2},
	} {
		t.Run(test.name, func(t *testing.T) {
			got := index.Resolve(test.metadata...)
			if got.ID != test.id || got.Provenance != test.via || got.Issue != test.issue || len(got.Candidates) != test.candidates {
				t.Fatalf("decision = %+v", got)
			}
		})
	}
}

func TestResolveHardcoverConflictsAcrossAlternatives(t *testing.T) {
	const isbn = "9780000000019"
	index := NewIndex[string]()
	index.Add("edition", Identity{HardcoverID: 101, ISBNs: []string{isbn}, ASINs: []string{"B0000000OZ"}})
	index.Add("title", Identity{Title: "Other", Authors: []string{"Alice Example"}})
	index.Add("compatible", Identity{HardcoverID: 102, ASINs: []string{"B0000000OA"}})

	title := Identity{Title: "Other", Authors: []string{"Alice Example"}}
	conflict := Identity{HardcoverID: 999, ISBNs: []string{isbn}}
	for _, test := range []struct {
		name         string
		alternatives []Identity
		want         Decision[string]
	}{
		{"ISBN conflict stops the same record's fallback",
			[]Identity{{HardcoverID: 999, ISBNs: []string{isbn}, Title: title.Title, Authors: title.Authors}},
			Decision[string]{Issue: Conflict, Candidates: map[string]bool{"edition": true}}},
		{"ASIN conflict blocks a weaker alternative",
			[]Identity{title, {HardcoverID: 999, ASINs: []string{"B0000000OZ"}}},
			Decision[string]{Issue: Conflict, Candidates: map[string]bool{"edition": true}}},
		{"conflict disqualifies the same Book across alternatives",
			[]Identity{{HardcoverID: 101}, conflict},
			Decision[string]{Issue: Conflict, Candidates: map[string]bool{"edition": true}}},
		{"a compatible edition can still identify a different Book",
			[]Identity{{ISBNs: []string{isbn}, ASINs: []string{"B0000000OA"}}, conflict},
			Decision[string]{ID: "compatible", Provenance: Edition}},
		{"an exact Hardcover ID takes precedence for a compatible Book",
			[]Identity{{HardcoverID: 102, ISBNs: []string{isbn}}, {HardcoverID: 101}},
			Decision[string]{ID: "compatible", Provenance: Hardcover}},
	} {
		t.Run(test.name, func(t *testing.T) {
			reversed := slices.Clone(test.alternatives)
			slices.Reverse(reversed)
			for _, alternatives := range [][]Identity{test.alternatives, reversed} {
				got := index.Resolve(alternatives...)
				if got.ID != test.want.ID || got.Provenance != test.want.Provenance ||
					got.Issue != test.want.Issue || !maps.Equal(got.Candidates, test.want.Candidates) {
					t.Errorf("Resolve(%+v) = %+v, want %+v", alternatives, got, test.want)
				}
			}
		})
	}
}

func TestIncludesAuthor(t *testing.T) {
	index := NewIndex[int]()
	index.Add(1, Identity{Title: "Harbor of Lanterns", Authors: []string{"Sample III, Casey", "Example Writer", ""}})
	index.Add(2, Identity{Authors: []string{"Anonymous"}})
	for author, want := range map[string]bool{
		"Casey Sample Jr.": true,
		"Sample":           true,
		"Writer, Example":  true,
		"Anonymous":        true,
		"Casey Reader":     false,
		"":                 false,
	} {
		if got := index.IncludesAuthor(author); got != want {
			t.Errorf("IncludesAuthor(%q) = %t, want %t", author, got, want)
		}
	}
}

func TestProvenanceRank(t *testing.T) {
	for provenance, want := range map[string]int{
		Confirmed: 6, Hardcover: 5, Edition: 4, TitleAuthor: 3, NormalizedTitleAuthor: 2, ModelAccepted: 1, "": 0, "other": 0,
	} {
		if got := ProvenanceRank(provenance); got != want {
			t.Errorf("ProvenanceRank(%q) = %d, want %d", provenance, got, want)
		}
		if StrongProvenance(provenance) != (want >= 4) {
			t.Errorf("StrongProvenance(%q) = %v", provenance, want < 4)
		}
	}
}
