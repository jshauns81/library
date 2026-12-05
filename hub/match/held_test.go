package match

import (
	"slices"
	"testing"
)

func TestShelfHolds(t *testing.T) {
	shelf := NewShelf()
	for ref, book := range map[string]Identity{
		"edition":    {Title: "A Different Printing", Authors: []string{"Mira Calloway"}, ISBNs: []string{"9780000000019"}, ASINs: []string{"B0000000AA"}},
		"plain":      {Title: "The Lantern Keeper's Daughter", Authors: []string{"Calloway, Mira"}},
		"pair":       {Title: "Salt and Cinder", Authors: []string{"Tobias Wren", "Odile Marsh"}},
		"anthology":  {Title: "Twelve Tales of the Tideway", Authors: []string{"Tobias Wren", "Odile Marsh", "Ines Hartwell", "Corin Vale"}},
		"various":    {Title: "Harbour Lights Collected", Authors: []string{"Various Authors"}},
		"short":      {Title: "Ember", Authors: []string{"Tobias Wren", "Odile Marsh", "Ines Hartwell"}},
		"surname":    {Title: "The Glass Orchard", Authors: []string{"Hartwell"}},
		"subtitled":  {Title: "Northwind: The Second Voyage", Authors: []string{"Corin Vale"}},
		"generic":    {Title: "Collected Stories", Authors: []string{"Tobias Wren", "Odile Marsh", "Ines Hartwell"}},
		"generic-3":  {Title: "The Complete Short Stories Volume 2", Authors: []string{"Various"}},
		"labelled":   {Title: "Lanterns of the Deep: An Anthology", Authors: []string{"Tobias Wren", "Odile Marsh", "Ines Hartwell"}},
		"labelled-2": {Title: "Saltmarsh Nights: The Complete Collected Tales", Authors: []string{"Various Authors"}},
	} {
		shelf.Add(ref, book)
	}
	for _, tc := range []struct {
		name          string
		book          Identity
		ref, evidence string
	}{
		{"ISBN-13", Identity{Title: "Unrelated Title", Authors: []string{"Someone Else"}, ISBNs: []string{"978-0-00-000001-9"}}, "edition", Edition},
		{"ISBN-10 spelling of the same edition", Identity{ISBNs: []string{"0000000019"}}, "edition", Edition},
		{"ASIN", Identity{Title: "Unrelated Title", ASINs: []string{"b0000000aa"}}, "edition", Edition},
		{"title and inverted author", Identity{Title: "The Lantern Keeper's Daughter", Authors: []string{"Mira Calloway"}}, "plain", TitleAuthor},
		{"apostrophe and case differences", Identity{Title: "the lantern keepers daughter", Authors: []string{"MIRA CALLOWAY"}}, "plain", TitleAuthor},
		{"typographic apostrophe and punctuation", Identity{Title: "The Lantern Keeper’s Daughter!", Authors: []string{"Mira Calloway"}}, "plain", TitleAuthor},
		{"one author in common", Identity{Title: "Salt and Cinder", Authors: []string{"Odile Marsh"}}, "pair", TitleAuthor},
		{"record under Various, copy lists its contributors", Identity{Title: "Twelve Tales of the Tideway", Authors: []string{"Various"}}, "anthology", TitleContributors},
		{"record and copy both under Various", Identity{Title: "Harbour Lights Collected", Authors: []string{"Various"}}, "various", TitleContributors},
		{"record filed under one of the contributors", Identity{Title: "Twelve Tales of the Tideway", Authors: []string{"Hartwell, Ines"}}, "anthology", TitleAuthor},
		{"record filed under someone the copy does not list", Identity{Title: "Twelve Tales of the Tideway", Authors: []string{"Jonas Pell"}}, "", ""},
		{"copy under Various, record under a person", Identity{Title: "Harbour Lights Collected", Authors: []string{"Jonas Pell"}}, "", ""},
		{"generic title, several contributors", Identity{Title: "Collected Stories", Authors: []string{"Various"}}, "", ""},
		{"generic title of many words", Identity{Title: "The Complete Short Stories, Volume 2", Authors: []string{"Various"}}, "", ""},
		{"generic title still counts with a shared author", Identity{Title: "Collected Stories", Authors: []string{"Odile Marsh"}}, "generic", TitleAuthor},
		{"anthology label on the library title", Identity{Title: "Lanterns of the Deep", Authors: []string{"Various Authors"}}, "labelled", TitleContributors},
		{"anthology label, shared author", Identity{Title: "Lanterns of the Deep", Authors: []string{"Odile Marsh"}}, "labelled", TitleAuthor},
		{"anthology label on the wanted title", Identity{Title: "Twelve Tales of the Tideway: The Complete Anthology", Authors: []string{"Various"}}, "anthology", TitleContributors},
		{"generic subtitle of several words", Identity{Title: "Saltmarsh Nights", Authors: []string{"Various"}}, "", ""},
		{"same title, other author", Identity{Title: "The Lantern Keeper's Daughter", Authors: []string{"Jonas Pell"}}, "", ""},
		{"two contributors are not several", Identity{Title: "Salt and Cinder", Authors: []string{"Jonas Pell"}}, "", ""},
		{"short title with several contributors", Identity{Title: "Ember", Authors: []string{"Jonas Pell"}}, "", ""},
		{"surname alone is not a full name", Identity{Title: "The Glass Orchard", Authors: []string{"Ines Hartwell"}}, "", ""},
		{"longer title sharing words", Identity{Title: "The Lantern Keeper's Daughter Returns", Authors: []string{"Mira Calloway"}}, "", ""},
		{"subtitle is part of the title", Identity{Title: "Northwind", Authors: []string{"Corin Vale"}}, "", ""},
		{"different edition identifier, same title and author", Identity{Title: "Salt and Cinder", Authors: []string{"Tobias Wren"}, ISBNs: []string{"9780000000026"}}, "pair", TitleAuthor},
		{"no title or identifier", Identity{Authors: []string{"Mira Calloway"}}, "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if ref, evidence := shelf.Holds(tc.book, nil); ref != tc.ref || evidence != tc.evidence {
				t.Errorf("Holds = %q, %q; want %q, %q", ref, evidence, tc.ref, tc.evidence)
			}
		})
	}
}

// A copy that Hardcover knows as another Book never counts, whatever the evidence.
func TestShelfHoldsRejectsAHardcoverConflict(t *testing.T) {
	shelf := NewShelf()
	shelf.Add("known", Identity{Title: "Salt and Cinder", Authors: []string{"Tobias Wren"}, HardcoverID: 41,
		ISBNs: []string{"9780000000019"}})
	shelf.Add("unknown", Identity{Title: "The Glass Orchard", Authors: []string{"Ines Hartwell"}})
	shelf.Add("anthology", Identity{Title: "Twelve Tales of the Tideway", HardcoverID: 43,
		Authors: []string{"Tobias Wren", "Odile Marsh", "Ines Hartwell"}})
	// A later record of the same copy without an ID does not forget the first.
	shelf.Add("known", Identity{Title: "Salt and Cinder", Authors: []string{"Wren, Tobias"}})
	for _, tc := range []struct {
		name          string
		book          Identity
		ref, evidence string
	}{
		{"title and author, conflicting IDs", Identity{Title: "Salt and Cinder", Authors: []string{"Tobias Wren"}, HardcoverID: 42}, "", ""},
		{"title and author, equal IDs", Identity{Title: "Salt and Cinder", Authors: []string{"Tobias Wren"}, HardcoverID: 41}, "known", TitleAuthor},
		{"title and author, record without an ID", Identity{Title: "Salt and Cinder", Authors: []string{"Tobias Wren"}}, "known", TitleAuthor},
		{"title and author, copy without an ID", Identity{Title: "The Glass Orchard", Authors: []string{"Ines Hartwell"}, HardcoverID: 42}, "unknown", TitleAuthor},
		{"edition, conflicting IDs", Identity{ISBNs: []string{"9780000000019"}, HardcoverID: 42}, "", ""},
		{"edition, equal IDs", Identity{ISBNs: []string{"9780000000019"}, HardcoverID: 41}, "known", Edition},
		{"edition, record without an ID", Identity{ISBNs: []string{"9780000000019"}}, "known", Edition},
		{"contributors, conflicting IDs", Identity{Title: "Twelve Tales of the Tideway", Authors: []string{"Various"}, HardcoverID: 42}, "", ""},
		{"contributors, equal IDs", Identity{Title: "Twelve Tales of the Tideway", Authors: []string{"Various"}, HardcoverID: 43}, "anthology", TitleContributors},
		{"contributors, record without an ID", Identity{Title: "Twelve Tales of the Tideway", Authors: []string{"Various"}}, "anthology", TitleContributors},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if ref, evidence := shelf.Holds(tc.book, nil); ref != tc.ref || evidence != tc.evidence {
				t.Errorf("Holds = %q, %q; want %q, %q", ref, evidence, tc.ref, tc.evidence)
			}
		})
	}
}

// A copy the caller rules out never counts, whatever the evidence.
func TestShelfHoldsSkipsACopy(t *testing.T) {
	shelf := NewShelf()
	shelf.Add("first", Identity{Title: "Salt and Cinder", Authors: []string{"Tobias Wren"}, ISBNs: []string{"9780000000019"}})
	shelf.Add("second", Identity{Title: "Salt and Cinder", Authors: []string{"Wren, Tobias"}, ISBNs: []string{"9780000000019"}})
	book := Identity{Title: "Salt and Cinder", Authors: []string{"Tobias Wren"}, ISBNs: []string{"9780000000019"}}
	skip := func(refs ...string) func(string) bool {
		return func(ref string) bool { return slices.Contains(refs, ref) }
	}
	if ref, evidence := shelf.Holds(book, skip("first")); ref != "second" || evidence != Edition {
		t.Errorf("Holds = %q, %q", ref, evidence)
	}
	book.ISBNs = nil
	if ref, evidence := shelf.Holds(book, skip("first")); ref != "second" || evidence != TitleAuthor {
		t.Errorf("Holds = %q, %q", ref, evidence)
	}
	if ref, evidence := shelf.Holds(book, skip("first", "second")); ref != "" || evidence != "" {
		t.Errorf("Holds = %q, %q for a Book whose copies are ruled out", ref, evidence)
	}
}
