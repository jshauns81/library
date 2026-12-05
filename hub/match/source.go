package match

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// VariousAuthor is the author a source uses for a Book with many contributors.
const VariousAuthor = "Various"

// Listing is one search result as a download source lists it.
type Listing struct {
	Name string
	// Size is the size the source reports, as text. It tells apart two
	// uploads that carry the same name.
	Size string
}

// Reasons RefileTarget gives for choosing no author.
const (
	RefileGenericTitle  = "title_too_generic"
	RefileNoResults     = "no_results"
	RefileCurrentAuthor = "current_author_listed"
	RefileNoAgreement   = "no_agreement"
)

// Refile is the author a source files a Book under. Target is empty when the
// results do not settle it, and Reason then says why.
type Refile struct {
	Target, Reason string
	// Matched counts the distinct results that list the Book.
	Matched int
}

// DistinctiveTitle reports whether a title is long enough to tell a Book from
// the others a source lists: two words and ten letters.
func DistinctiveTitle(title string) bool {
	letters := 0
	for _, r := range title {
		if unicode.IsLetter(r) {
			letters++
		}
	}
	return len(plainWords(title)) >= 2 && letters >= 10
}

// SourceLead returns the author text a source result puts before the Book's
// title. The result must be an ebook file whose name contains the whole title,
// followed by nothing or by a bracketed extra. More words after the title,
// with or without a dash, make a longer title, which is a different Book.
func SourceLead(name, title string) (string, bool) {
	dot := strings.LastIndexByte(name, '.')
	if dot < 0 {
		return "", false
	}
	switch strings.ToLower(name[dot+1:]) {
	case "epub", "mobi", "azw3":
	default:
		return "", false
	}
	name = name[:dot]
	want := plainWords(title)
	words, spans := wordSpans(name)
	if len(want) == 0 {
		return "", false
	}
	for i := 0; i+len(want) <= len(words); i++ {
		if !slices.Equal(words[i:i+len(want)], want) {
			continue
		}
		// Punctuation and dashes that end the title carry no words.
		rest := strings.TrimLeft(name[spans[i+len(want)-1][1]:], " .,!?:;_-–—")
		if rest != "" && !strings.ContainsRune("([{", firstRune(rest)) {
			continue
		}
		lead := strings.TrimRight(strings.TrimSpace(name[:spans[i][0]]), " -–—_:|")
		if !strings.Contains(lead, " ") {
			// Some sources join the words of a name with dots or underscores.
			lead = strings.TrimSpace(strings.NewReplacer(".", " ", "_", " ").Replace(lead))
		}
		return lead, lead != ""
	}
	return "", false
}

func firstRune(value string) rune {
	r, _ := utf8.DecodeRuneInString(value)
	return r
}

// wordSpans splits like plainWords and reports each word's byte range.
func wordSpans(value string) (words []string, spans [][2]int) {
	var word strings.Builder
	start, end := 0, 0
	flush := func() {
		if word.Len() != 0 {
			words, spans = append(words, word.String()), append(spans, [2]int{start, end})
			word.Reset()
		}
	}
	for i, r := range value {
		switch {
		case unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.IsMark(r):
			if word.Len() == 0 {
				start = i
			}
			word.WriteRune(unicode.ToLower(r))
			end = i + utf8.RuneLen(r)
		case strings.ContainsRune("'’‘`", r) && word.Len() != 0:
		default:
			flush()
		}
	}
	flush()
	return words, spans
}

// RefileTarget picks the author a source files a Book under. The series are
// the names of every Series the hub knows the Book belongs to.
//
// Results are counted once for each name and size. One result under the
// current author alone means the record may already be right, so nothing is
// chosen. Otherwise two results under Various choose VariousAuthor, and two
// under the same personal name choose that name when no other name has two.
// The caller must still confirm that a personal name is a real author.
func RefileTarget(title, current string, series []string, listings []Listing) Refile {
	if !DistinctiveTitle(title) {
		return Refile{Reason: RefileGenericTitle}
	}
	currentKey := personKey(current)
	seriesKeys := make(map[string]bool, len(series))
	for _, name := range series {
		if key := titleKey(name); key != "" {
			seriesKeys[key] = true
		}
	}
	var result Refile
	seen := make(map[string]bool)
	counts := make(map[string]int)
	names := make(map[string]string)
	various, listed := 0, false
	for _, listing := range listings {
		lead, ok := SourceLead(listing.Name, title)
		if !ok {
			continue
		}
		id := plainTitle(listing.Name) + "\x00" + strings.TrimSpace(listing.Size)
		if seen[id] {
			continue
		}
		seen[id] = true
		result.Matched++
		key := personKey(lead)
		switch {
		case key != "" && key == currentKey, variousLead(lead) && variousName(currentKey):
			listed = true
		case variousLead(lead):
			various++
		case seriesKeys[titleKey(lead)]:
		case personalName(lead):
			name := strings.Join(strings.Fields(lead), " ")
			if counts[key] == 0 || (!capitalised(names[key]) && capitalised(name)) {
				names[key] = name
			}
			counts[key]++
		}
	}
	switch {
	case result.Matched == 0:
		result.Reason = RefileNoResults
		return result
	case listed:
		result.Reason = RefileCurrentAuthor
		return result
	case various >= 2:
		result.Target = VariousAuthor
		return result
	}
	for key, count := range counts {
		if count < 2 {
			continue
		}
		if result.Target != "" {
			result.Target = ""
			break
		}
		result.Target = names[key]
	}
	if result.Target == "" {
		result.Reason = RefileNoAgreement
	}
	return result
}

// variousLead accepts exactly Various or Various authors.
func variousLead(lead string) bool {
	return variousName(strings.ToLower(strings.Join(strings.Fields(lead), " ")))
}

func capitalised(name string) bool {
	for word := range strings.FieldsSeq(name) {
		if !unicode.IsUpper(firstRune(word)) {
			return false
		}
	}
	return true
}

// notNameWords belong to a title, a Series or an uploader's tag, never to a
// person's name.
var notNameWords = map[string]bool{
	"the": true, "a": true, "an": true, "of": true, "in": true, "to": true, "for": true, "by": true, "and": true,
	"with": true, "from": true, "on": true, "at": true,
	"retail": true, "ebook": true, "ebooks": true, "book": true, "books": true, "epub": true, "mobi": true, "azw3": true,
	"series": true, "saga": true, "trilogy": true, "collection": true, "anthology": true, "omnibus": true, "edition": true,
	"complete": true, "volume": true, "vol": true, "part": true, "various": true, "author": true, "authors": true,
	"edited": true, "editor": true, "unknown": true, "anonymous": true, "press": true, "publishing": true,
	"library": true, "release": true, "scan": true, "scans": true,
}

// personalName accepts two to four words that could be one person's name,
// with no sign of a second contributor and no word that belongs to a title,
// a Series or an uploader's tag.
func personalName(lead string) bool {
	words := strings.Fields(lead)
	if len(words) < 2 || len(words) > 4 {
		return false
	}
	for _, word := range words {
		if !unicode.IsLetter(firstRune(word)) || notNameWords[strings.ToLower(strings.Trim(word, "."))] {
			return false
		}
		if strings.ContainsFunc(word, func(r rune) bool {
			return !unicode.IsLetter(r) && !unicode.IsMark(r) && !strings.ContainsRune(".'’-", r)
		}) {
			return false
		}
	}
	return true
}

// PersonKey is the form in which two spellings of one person's name compare
// equal: case, punctuation and an inverted order are ignored.
func PersonKey(name string) string { return personKey(name) }

// AuthorSlug is the form of a name that ends an author's page address, such
// as "first-last".
func AuthorSlug(name string) string { return strings.Join(normalizedWords(name), "-") }
