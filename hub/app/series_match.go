package app

import (
	"strconv"
	"strings"
	"unicode"

	"github.com/jshauns81/library/hub/adapters"
)

type bookMatch struct {
	BookID           int
	Source, ItemID   string
	Ebook, Audiobook string
	Provenance       string
}

type matchIndex struct {
	byID        map[int]bool
	hardcover   map[int]int
	byHardcover map[int]map[int]bool
	byEdition   map[string]map[int]bool
	byTitle     map[string]map[int]bool
	titles      map[string]map[int]bool
	surnames    map[string]bool
}

func newMatchIndex() matchIndex {
	return matchIndex{
		byID: make(map[int]bool), hardcover: make(map[int]int), byHardcover: make(map[int]map[int]bool), byEdition: make(map[string]map[int]bool),
		byTitle: make(map[string]map[int]bool), titles: make(map[string]map[int]bool),
		surnames: make(map[string]bool),
	}
}

func (x matchIndex) add(id int, book adapters.CatalogBook) {
	add := func(target map[string]map[int]bool, key string) {
		if key == "" {
			return
		}
		if target[key] == nil {
			target[key] = make(map[int]bool)
		}
		target[key][id] = true
	}
	x.byID[id] = true
	if book.HardcoverID > 0 {
		x.hardcover[id] = book.HardcoverID
		if x.byHardcover[book.HardcoverID] == nil {
			x.byHardcover[book.HardcoverID] = make(map[int]bool)
		}
		x.byHardcover[book.HardcoverID][id] = true
	}
	for _, raw := range book.ISBNs {
		add(x.byEdition, isbnKey(raw))
	}
	for _, raw := range book.ASINs {
		add(x.byEdition, asinKey(raw))
	}
	add(x.titles, strings.Join(normalizedWords(book.Title), " "))
	for _, author := range book.Authors {
		if last := surname(author); last != "" {
			x.surnames[last] = true
			add(x.byTitle, titleNameKey(book.Title, last))
		}
	}
}

func indexSeries(series []cachedSeries) matchIndex {
	index := newMatchIndex()
	for _, entry := range series {
		for _, member := range entry.Books {
			book := member.Book
			keys := adapters.CatalogBook{HardcoverID: book.ID, Title: book.Title,
				Authors: memberAuthors(member, entry.SeriesInfo)}
			for _, edition := range book.Editions {
				keys.ISBNs = append(keys.ISBNs, edition.ISBN10, edition.ISBN13)
				keys.ASINs = append(keys.ASINs, edition.ASIN)
			}
			index.add(book.ID, keys)
		}
	}
	return index
}

func memberAuthors(member adapters.SeriesBook, series adapters.SeriesInfo) []string {
	var authors []string
	for _, contribution := range member.Book.Contributions {
		if name := contribution.Author.Name; name != "" {
			authors = append(authors, name)
		}
	}
	if len(authors) == 0 && series.Author.Name != "" {
		authors = append(authors, series.Author.Name)
	}
	return authors
}

type matchDecision struct {
	id         int
	provenance string
	candidates map[int]bool
	issue      string
}

func (x matchIndex) find(candidate adapters.CatalogBook) (int, string) {
	result := x.resolve(candidate)
	return result.id, result.provenance
}

func (x matchIndex) resolve(candidate adapters.CatalogBook) matchDecision {
	direct := x.byHardcover[candidate.HardcoverID]
	if len(direct) > 1 {
		return matchDecision{candidates: direct, issue: "ambiguous"}
	}
	for id := range direct {
		return matchDecision{id: id, provenance: "hardcover_id"}
	}
	matches := make(map[int]bool)
	add := func(ids map[int]bool) {
		for id := range ids {
			matches[id] = true
		}
	}
	for _, raw := range candidate.ISBNs {
		add(x.byEdition[isbnKey(raw)])
	}
	for _, raw := range candidate.ASINs {
		add(x.byEdition[asinKey(raw)])
	}
	provenance := "isbn_asin"
	if len(matches) == 0 {
		provenance = "title_author"
		for _, author := range candidate.Authors {
			add(x.byTitle[titleNameKey(candidate.Title, surname(author))])
		}
	}
	if len(matches) > 1 {
		return matchDecision{candidates: matches, issue: "ambiguous"}
	}
	for id := range matches {
		if known := x.hardcover[id]; known > 0 && candidate.HardcoverID > 0 && candidate.HardcoverID != known {
			return matchDecision{candidates: matches, issue: "failed"}
		}
		return matchDecision{id: id, provenance: provenance}
	}
	// A same-name copy is evidence of a possible failed Match. A missing Book
	// without any candidate is ordinary library state.
	return matchDecision{candidates: x.titles[strings.Join(normalizedWords(candidate.Title), " ")], issue: "failed"}
}

func normalizedWords(value string) []string {
	return strings.FieldsFunc(strings.ToLower(value), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && !unicode.IsMark(r)
	})
}

func nameSuffix(word string) bool {
	switch word {
	case "jr", "sr", "ii", "iii", "iv", "v", "vi":
		return true
	}
	return false
}

func surname(name string) string {
	if first, rest, ok := strings.Cut(name, ","); ok {
		// Both "Last, First" and "First Last, Jr." use the left side.
		// For "Last Jr., First" the suffix is stripped below.
		if strings.TrimSpace(first) != "" && strings.TrimSpace(rest) != "" {
			name = first
		}
	}
	words := normalizedWords(name)
	for len(words) > 1 && nameSuffix(words[len(words)-1]) {
		words = words[:len(words)-1]
	}
	if len(words) == 0 {
		return ""
	}
	return words[len(words)-1]
}

func titleNameKey(title, last string) string {
	if last == "" {
		return ""
	}
	words := normalizedWords(title)
	if len(words) == 0 {
		return ""
	}
	return strings.Join(words, " ") + "\x00" + last
}

func isbnKey(raw string) string {
	value := strings.ToUpper(strings.Map(func(r rune) rune {
		if r == '-' || unicode.IsSpace(r) {
			return -1
		}
		return r
	}, raw))
	if len(value) == 10 {
		digits := "978" + value[:9]
		sum := 0
		for i := range len(digits) {
			n := int(digits[i] - '0')
			if n > 9 {
				return ""
			}
			sum += n * (1 + 2*(i%2))
		}
		if tail := value[9]; (tail < '0' || tail > '9') && tail != 'X' {
			return ""
		}
		value = digits + strconv.Itoa((10-sum%10)%10)
	}
	if len(value) != 13 || strings.ContainsFunc(value, func(r rune) bool { return r < '0' || r > '9' }) {
		return ""
	}
	return "isbn:" + value
}

func asinKey(raw string) string {
	value := strings.ToUpper(strings.TrimSpace(raw))
	if len(value) != 10 || strings.ContainsFunc(value, func(r rune) bool {
		return (r < '0' || r > '9') && (r < 'A' || r > 'Z')
	}) {
		return ""
	}
	return "asin:" + value
}
