package match

import (
	"slices"
	"strings"
	"unicode"
)

// TitleContributors is the weakest evidence that a library holds a Book: the
// title is equal and distinctive, the copy lists several contributors, and the
// wanted record is filed under Various or one of them.
const TitleContributors = "title_contributors"

type shelfCopy struct {
	ref string
	// authors holds people only. Various is no person two records can share.
	authors map[string]bool
	several bool
}

// Shelf answers whether a library already holds a Book. It is stricter than
// the Match index: a wrong answer stops an acquisition, so doubt means no.
type Shelf struct {
	editions map[string][]string
	titles   map[string][]shelfCopy
	// hardcover holds the Hardcover ID of each copy that has one.
	hardcover map[string]int
}

func NewShelf() *Shelf {
	return &Shelf{editions: make(map[string][]string), titles: make(map[string][]shelfCopy),
		hardcover: make(map[string]int)}
}

// Add records one library copy. The ref identifies the copy to the caller.
func (s *Shelf) Add(ref string, book Identity) {
	if book.HardcoverID > 0 && s.hardcover[ref] == 0 {
		s.hardcover[ref] = book.HardcoverID
	}
	book.editionKeys(func(key string) {
		if !slices.Contains(s.editions[key], ref) {
			s.editions[key] = append(s.editions[key], ref)
		}
	})
	entry := shelfCopy{ref: ref}
	entry.authors, entry.several = people(book.Authors)
	entry.several = entry.several || len(entry.authors) >= 3
	for _, title := range heldTitles(book.Title) {
		s.titles[title] = append(s.titles[title], entry)
	}
}

// Holds returns the copy that holds the Book and the evidence for it. Both
// are empty when no copy qualifies. A copy for which skip reports true never
// qualifies; skip may be nil. Neither does a copy whose Hardcover ID differs
// from the Book's, whatever else they share.
func (s *Shelf) Holds(book Identity, skip func(ref string) bool) (ref, evidence string) {
	allowed := func(ref string) bool {
		if known := s.hardcover[ref]; known > 0 && book.HardcoverID > 0 && known != book.HardcoverID {
			return false
		}
		return skip == nil || !skip(ref)
	}
	book.editionKeys(func(key string) {
		for _, candidate := range s.editions[key] {
			if ref == "" && allowed(candidate) {
				ref = candidate
			}
		}
	})
	if ref != "" {
		return ref, Edition
	}
	titles := heldTitles(book.Title)
	wanted, various := people(book.Authors)
	shared := func(entry shelfCopy) bool {
		for name := range wanted {
			if entry.authors[name] {
				return true
			}
		}
		return false
	}
	for _, title := range titles {
		for _, entry := range s.titles[title] {
			if allowed(entry.ref) && shared(entry) {
				return entry.ref, TitleAuthor
			}
		}
	}
	for _, title := range titles {
		if words := strings.Fields(title); len(words) < 3 || genericWords(words) {
			continue
		}
		for _, entry := range s.titles[title] {
			if allowed(entry.ref) && entry.several && (various || shared(entry)) {
				return entry.ref, TitleContributors
			}
		}
	}
	return "", ""
}

// people returns the personal names among the authors and whether Various is
// one of them.
func people(authors []string) (names map[string]bool, various bool) {
	names = personKeys(authors)
	for name := range names {
		if variousName(name) {
			various = true
			delete(names, name)
		}
	}
	return names, various
}

// heldTitles returns the forms under which a title compares equal. A subtitle
// made only of collection words, as in "Title: An Anthology", adds the title
// without it.
func heldTitles(title string) []string {
	full := plainTitle(title)
	if full == "" {
		return nil
	}
	titles := []string{full}
	if base, subtitle, found := strings.Cut(title, ":"); found {
		short, extra := plainTitle(base), plainWords(subtitle)
		if short != "" && short != full && len(extra) != 0 && genericWords(extra) {
			titles = append(titles, short)
		}
	}
	return titles
}

var collectionWords = map[string]bool{
	"collected": true, "complete": true, "selected": true, "stories": true, "poems": true, "works": true, "tales": true,
	"anthology": true, "omnibus": true, "best": true, "of": true, "the": true, "short": true, "volume": true,
	"a": true, "an": true, "and": true,
}

// genericWords reports whether every word is a collection word or a numeral.
// Many unrelated Books share a title made of them.
func genericWords(words []string) bool {
	for _, word := range words {
		if !collectionWords[word] && strings.ContainsFunc(word, func(r rune) bool { return !unicode.IsDigit(r) }) {
			return false
		}
	}
	return true
}

// plainTitle keeps every word of the title. Apostrophes are dropped so that a
// possessive compares equal with or without one.
func plainTitle(title string) string {
	return strings.Join(plainWords(title), " ")
}

func plainWords(value string) []string {
	return normalizedWords(apostrophes.Replace(value))
}

var apostrophes = strings.NewReplacer("'", "", "’", "", "‘", "", "`", "")

// personKey compares whole names only. A surname alone never equals a full name.
func personKey(raw string) string {
	name := authorKey(raw)
	if name.full != "" {
		return name.full
	}
	return name.last
}

func personKeys(authors []string) map[string]bool {
	keys := make(map[string]bool, len(authors))
	for _, author := range authors {
		if key := personKey(author); key != "" {
			keys[key] = true
		}
	}
	return keys
}

func variousName(key string) bool { return key == "various" || key == "various authors" }
