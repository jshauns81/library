package match

import (
	"strconv"
	"testing"
)

func TestSourceLead(t *testing.T) {
	const title = "The Lantern Keeper's Daughter"
	for _, tc := range []struct {
		name, result, title, want string
	}{
		{"plain", "Mira Calloway The Lantern Keeper's Daughter.epub", title, "Mira Calloway"},
		{"dash separator and extras", "Mira Calloway - The Lantern Keeper's Daughter (retail).EPUB", title, "Mira Calloway"},
		{"no apostrophe in the result", "Mira Calloway The Lantern Keepers Daughter [2021].mobi", title, "Mira Calloway"},
		{"typographic apostrophe", "Mira Calloway The Lantern Keeper’s Daughter.azw3", title, "Mira Calloway"},
		{"various authors", "Various Authors - The Lantern Keeper's Daughter.epub", title, "Various Authors"},
		{"several contributors", "Mira Calloway, Tobias Wren & Odile Marsh The Lantern Keeper's Daughter.epub", title, "Mira Calloway, Tobias Wren & Odile Marsh"},
		{"dotted name", "Mira.Calloway - The Lantern Keeper's Daughter.epub", title, "Mira Calloway"},
		{"title punctuation", "Tobias Wren Salt, Cinder & Ash (Book 2).epub", "Salt, Cinder & Ash", "Tobias Wren"},
		{"punctuation ends the title", "Various authors Harbour Lights! Volume 5.epub", "Harbour Lights! Volume 5", "Various authors"},
		{"trailing dots", "Mira Calloway & Tobias Wren The Lantern Keeper's Daughter....epub", title, "Mira Calloway & Tobias Wren"},
		{"bracket then a number", "Mira Calloway The Lantern Keeper's Daughter (The Tideway Saga)  18002660.epub", title, "Mira Calloway"},
		{"dash then a longer title", "Tobias Wren - Northwind Rising - The Second Voyage.epub", "Northwind Rising", ""},
		{"dash then a volume", "Tobias Wren Salt, Cinder & Ash - Book 2.epub", "Salt, Cinder & Ash", ""},
		{"dash then a bracket", "Tobias Wren - Northwind Rising - (retail).epub", "Northwind Rising", "Tobias Wren"},
		{"audiobook file", "Mira Calloway The Lantern Keeper's Daughter.m4b", title, ""},
		{"no extension", "Mira Calloway The Lantern Keeper's Daughter", title, ""},
		{"longer title sharing words", "Mira Calloway The Lantern Keeper's Daughter Returns.epub", title, ""},
		{"other book sharing words", "Jonas Pell The Lantern Daughter.epub", title, ""},
		{"possessive of the last word", "Jonas Pell The Lantern Keeper's Daughter's Vow.epub", title, ""},
		{"title with no author", "The Lantern Keeper's Daughter.epub", title, ""},
		{"empty title", "Mira Calloway Untitled.epub", " ", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := SourceLead(tc.result, tc.title)
			if got != tc.want || ok != (tc.want != "") {
				t.Errorf("SourceLead = %q, %v; want %q", got, ok, tc.want)
			}
		})
	}
}

// listed builds one distinct result for each lead.
func listed(title string, leads ...string) []Listing {
	var listings []Listing
	for i, lead := range leads {
		listings = append(listings, Listing{Name: lead + " " + title + ".epub", Size: strconv.Itoa(1000 + i)})
	}
	return listings
}

func TestRefileTarget(t *testing.T) {
	const title = "The Lantern Keeper's Daughter"
	for _, tc := range []struct {
		name    string
		leads   []string
		current string
		want    string
		reason  string
	}{
		{"two results under Various", []string{"Various", "various"}, "Mira Calloway", "Various", ""},
		{"Various authors counts as Various", []string{"Various Authors", "Various authors", "Tobias Wren"}, "Mira Calloway", "Various", ""},
		{"Various outranks an agreed name", []string{"Various", "Various Authors", "Tobias Wren", "Tobias Wren"}, "Mira Calloway", "Various", ""},
		{"one Various result is not enough", []string{"Various", "Tobias Wren"}, "Mira Calloway", "", RefileNoAgreement},
		{"Various with more words is not Various", []string{"Various Artists", "Various Writers", "Various et al"}, "Mira Calloway", "", RefileNoAgreement},
		{"record already under Various", []string{"Various", "Various"}, "Various", "", RefileCurrentAuthor},
		{"record under Various authors", []string{"Various", "Various"}, "Various Authors", "", RefileCurrentAuthor},
		{"existing but different author", []string{"Tobias Wren", "tobias wren", "Odile Marsh"}, "Mira Calloway", "Tobias Wren", ""},
		{"the capitalised spelling is kept", []string{"tobias wren", "Tobias Wren"}, "Mira Calloway", "Tobias Wren", ""},
		{"inverted current author is the same person", []string{"Mira Calloway", "Mira Calloway"}, "Calloway, Mira", "", RefileCurrentAuthor},
		{"results agree with the record", []string{"Mira Calloway", "Mira Calloway", "Tobias Wren"}, "Mira Calloway", "", RefileCurrentAuthor},
		{"one result under the record outvotes a wrong name", []string{"Tobias Wren", "Tobias Wren", "Tobias Wren", "Calloway, Mira"}, "Mira Calloway", "", RefileCurrentAuthor},
		{"the record among several contributors does not", []string{"Tobias Wren", "Tobias Wren", "Mira Calloway & Tobias Wren"}, "Mira Calloway", "Tobias Wren", ""},
		{"multi-author strings are ignored", []string{"Tobias Wren, Odile Marsh", "Tobias Wren, Odile Marsh", "Tobias Wren & Odile Marsh", "Tobias Wren and Odile Marsh", "Tobias Wren; Odile Marsh"}, "Mira Calloway", "", RefileNoAgreement},
		{"two names both agreed", []string{"Tobias Wren", "Tobias Wren", "Odile Marsh", "Odile Marsh"}, "Mira Calloway", "", RefileNoAgreement},
		{"single result", []string{"Tobias Wren"}, "Mira Calloway", "", RefileNoAgreement},
		{"single word is not a personal name", []string{"Retail", "Retail"}, "Mira Calloway", "", RefileNoAgreement},
		{"lead ending in a title word", []string{"Tobias Wren The", "Tobias Wren The"}, "Mira Calloway", "", RefileNoAgreement},
		{"lead with a number", []string{"Tobias Wren 02", "Tobias Wren 02"}, "Mira Calloway", "", RefileNoAgreement},
		{"a Series the hub does not know", []string{"The Tideway", "The Tideway"}, "Mira Calloway", "", RefileNoAgreement},
		{"a Series joined with of", []string{"Wheel of Tides", "Wheel of Tides"}, "Mira Calloway", "", RefileNoAgreement},
		{"an uploader's tag", []string{"Retail eBooks", "Retail eBooks"}, "Mira Calloway", "", RefileNoAgreement},
		{"an editor credit", []string{"Edited by Tobias Wren", "Edited by Tobias Wren", "Tobias (EDT) Wren", "Tobias (EDT) Wren"}, "Mira Calloway", "", RefileNoAgreement},
		{"no results", nil, "Mira Calloway", "", RefileNoResults},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := RefileTarget(title, tc.current, nil, listed(title, tc.leads...))
			if got.Target != tc.want || got.Reason != tc.reason {
				t.Errorf("RefileTarget = %+v, want %q %q", got, tc.want, tc.reason)
			}
		})
	}
}

// Each wrong author here was chosen before the rules were tightened.
func TestRefileTargetRejectsAnotherBookASeriesOrATag(t *testing.T) {
	twice := func(name string) []Listing { return []Listing{{Name: name, Size: "100"}, {Name: name, Size: "200"}} }
	for _, tc := range []struct {
		name, title string
		series      []string
		listings    []Listing
		reason      string
		matched     int
	}{
		{"a longer title by another author", "Ember", nil, twice("Tobias Wren - Ember - House of Cinders.epub"), RefileGenericTitle, 0},
		{"a longer title, distinctive wanted title", "Northwind Rising", nil, twice("Tobias Wren - Northwind Rising - The Second Voyage.epub"), RefileNoResults, 0},
		{"a one-word title shared by another Book", "Northwind", nil,
			[]Listing{{Name: "Odile Marsh - Northwind.epub", Size: "100"}, {Name: "Odile Marsh - Northwind.mobi", Size: "200"}}, RefileGenericTitle, 0},
		{"a short two-word title", "The Tide", nil, twice("Retail eBooks - The Tide.epub"), RefileGenericTitle, 0},
		{"the Series the hub knows", "Leviathan of Glass", []string{"Corin Deepwater"}, twice("Corin Deepwater - Leviathan of Glass.epub"), RefileNoAgreement, 2},
		{"a Series that reads like a title", "The Glass Orchard Gate", nil, twice("Wheel of Tides - The Glass Orchard Gate.epub"), RefileNoAgreement, 2},
		{"a Series led by an article", "Leviathan of Glass", nil, twice("The Deepwater - Leviathan of Glass.epub"), RefileNoAgreement, 2},
		{"an uploader's tag", "The Glass Orchard", nil, twice("Retail eBooks - The Glass Orchard.epub"), RefileNoAgreement, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := RefileTarget(tc.title, "Mira Calloway", tc.series, tc.listings)
			if got.Target != "" || got.Reason != tc.reason || got.Matched != tc.matched {
				t.Errorf("RefileTarget = %+v, want no target, %s, %d matched", got, tc.reason, tc.matched)
			}
		})
	}
}

func TestRefileTargetCountsEachResultOnce(t *testing.T) {
	const title = "The Lantern Keeper's Daughter"
	same := Listing{Name: "Tobias Wren The Lantern Keeper's Daughter.epub", Size: "4096"}
	got := RefileTarget(title, "Mira Calloway", nil, []Listing{same, same, {Name: "TOBIAS WREN  the lantern keepers daughter.EPUB", Size: " 4096 "}})
	if got.Target != "" || got.Reason != RefileNoAgreement || got.Matched != 1 {
		t.Errorf("one upload listed three times chose %+v", got)
	}
	// One provider is enough: the same name with another size is another upload.
	got = RefileTarget(title, "Mira Calloway", nil, []Listing{same, {Name: same.Name, Size: "8192"}})
	if got.Target != "Tobias Wren" || got.Matched != 2 {
		t.Errorf("two uploads chose %+v", got)
	}
	// A source that reports no size cannot tell two uploads apart.
	got = RefileTarget(title, "Mira Calloway", nil, []Listing{{Name: same.Name}, {Name: same.Name}})
	if got.Target != "" || got.Matched != 1 {
		t.Errorf("results without a size chose %+v", got)
	}
}

// The shapes below are those a download source returned for real Books, with
// invented names and titles.
func TestRefileTargetSourceShapes(t *testing.T) {
	t.Run("one author among joint listings", func(t *testing.T) {
		const title = "Alpha's Reckoning"
		got := RefileTarget(title, "Jonas Pell", []string{"The Tideway Saga"}, []Listing{
			{Name: "Mira Calloway Alpha's Reckoning (The Tideway Saga)  18002660.epub", Size: "501"},
			{Name: "Mira Calloway Alpha's Reckoning (The Tideway Saga)  18002660.epub", Size: "502"},
			{Name: "Mira Calloway Alpha's Reckoning (The Tideway Saga)  18002660.epub", Size: "503"},
			{Name: "Mira Calloway & T W & O M & C V Alpha's Reckoning....epub", Size: "504"},
			{Name: "Mira Calloway & Tobias Wren & Odile Marsh Alpha's Reckoning.epub", Size: "505"},
			{Name: "Various Authors Alpha's Reckoning.epub", Size: "506"},
			{Name: "Mira Calloway Alpha's Reckoning.m4b", Size: "507"},
		})
		if got.Target != "Mira Calloway" || got.Matched != 6 {
			t.Errorf("RefileTarget = %+v", got)
		}
	})
	t.Run("an anthology filed under one contributor", func(t *testing.T) {
		const title = "Twelve Tales of the Tideway"
		many := "Odile Marsh & Ines Hartwell & Corin Vale & Tobias Wren & Mira Calloway & Ada Finch & Bram Oake & Cleo Dunmore"
		got := RefileTarget(title, "Jonas Pell", []string{"The Tideway Saga"}, []Listing{
			{Name: "Various Twelve Tales of the Tideway.epub", Size: "601"},
			{Name: "Various Twelve Tales of the Tideway (33) (The Tideway Saga).mobi", Size: "602"},
			{Name: many + " Twelve Tales of the Tideway.epub", Size: "603"},
			{Name: many + " & Jonas Pell & Edda Rook & Finn Hale Twelve Tales of the Tideway.epub", Size: "604"},
			{Name: "Odile Marsh, Ines Hartwell, Corin Vale, Tobias Wren, Mira Calloway, Ada Finch, Bram Oake, Cleo Dunmore Twelve Tales of the Tideway.epub", Size: "605"},
			{Name: "Marsh, Odile; Hartwell, Ines; Vale, Corin; Pell, Jonas Twelve Tales of the Tideway.epub", Size: "606"},
			{Name: "Odile (EDT) Marsh Twelve Tales of the Tideway.epub", Size: "607"},
			{Name: "Odile (EDT) Marsh Twelve Tales of the Tideway.epub", Size: "608"},
			{Name: "Edited by Odile Marsh & Ines Hartwell Twelve Tales of the Tideway.epub", Size: "609"},
			{Name: "Edited by Odile Marsh & Ines Hartwell Twelve Tales of the Tideway.epub", Size: "610"},
		})
		if got.Target != VariousAuthor || got.Matched != 10 {
			t.Errorf("RefileTarget = %+v", got)
		}
	})
	t.Run("Various authors with a numbered title", func(t *testing.T) {
		const title = "Harbour Lights! Volume 5"
		name := "Various authors Harbour Lights! Volume 5.epub"
		got := RefileTarget(title, "Jonas Pell", nil, []Listing{{Name: name, Size: "701"}, {Name: name, Size: "702"}})
		if got.Target != VariousAuthor || got.Matched != 2 {
			t.Errorf("RefileTarget = %+v", got)
		}
	})
}

func TestDistinctiveTitle(t *testing.T) {
	for title, want := range map[string]bool{
		"Twelve Tales of the Tideway": true, "Alpha's Reckoning": true, "Salt and Cinder": true, "Northwind Rising": true,
		"Northwind": false, "Ember": false, "The Tide": false, "It Is So": false, "1984 2001": false, "": false,
	} {
		if DistinctiveTitle(title) != want {
			t.Errorf("DistinctiveTitle(%q) = %v", title, !want)
		}
	}
}

func TestPersonKeyAndAuthorSlug(t *testing.T) {
	if PersonKey("Calloway, Mira") != PersonKey("mira  CALLOWAY") || PersonKey("Mira Calloway") == PersonKey("Calloway") {
		t.Error("PersonKey does not compare whole names")
	}
	for name, want := range map[string]string{"Mira Calloway": "mira-calloway", " M. R. Calloway ": "m-r-calloway", "O'Marsh-Vale": "o-marsh-vale", "": ""} {
		if got := AuthorSlug(name); got != want {
			t.Errorf("AuthorSlug(%q) = %q, want %q", name, got, want)
		}
	}
}
