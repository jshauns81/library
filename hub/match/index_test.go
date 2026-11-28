package match

import "testing"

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
