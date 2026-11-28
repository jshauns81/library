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
	byID      map[int]bool
	byEdition map[string]map[int]bool
	byTitle   map[string]map[int]bool
	surnames  map[string]bool
}

func indexSeries(series []cachedSeries) matchIndex {
	index := matchIndex{make(map[int]bool), make(map[string]map[int]bool),
		make(map[string]map[int]bool), make(map[string]bool)}
	add := func(target map[string]map[int]bool, key string, id int) {
		if key == "" {
			return
		}
		if target[key] == nil {
			target[key] = make(map[int]bool)
		}
		target[key][id] = true
	}
	for _, entry := range series {
		for _, member := range entry.Books {
			book := member.Book
			index.byID[book.ID] = true
			for _, edition := range book.Editions {
				add(index.byEdition, isbnKey(edition.ISBN10), book.ID)
				add(index.byEdition, isbnKey(edition.ISBN13), book.ID)
				add(index.byEdition, asinKey(edition.ASIN), book.ID)
			}
			for _, author := range memberAuthors(member, entry.SeriesInfo) {
				if last := surname(author); last != "" {
					index.surnames[last] = true
					add(index.byTitle, titleNameKey(book.Title, last), book.ID)
				}
			}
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

func (x matchIndex) find(candidate adapters.CatalogBook) (int, string) {
	if x.byID[candidate.HardcoverID] {
		return candidate.HardcoverID, "hardcover_id"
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
	if len(matches) != 0 {
		for id := range matches {
			if len(matches) == 1 {
				return id, "isbn_asin"
			}
		}
		return 0, ""
	}
	for _, author := range candidate.Authors {
		add(x.byTitle[titleNameKey(candidate.Title, surname(author))])
	}
	for id := range matches {
		if len(matches) == 1 {
			return id, "title_author"
		}
	}
	return 0, ""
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
