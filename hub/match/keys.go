package match

import (
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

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

func HardcoverID(raw string) int {
	value, err := strconv.Atoi(strings.Trim(raw, "\" "))
	if err != nil || value < 1 {
		return 0
	}
	return value
}

func CatalogueAuthors(raw string) []string {
	var authors []string
	// Minified metadata flattens the authors into one string. Explicit
	// separators take precedence over the comma used in an inverted name.
	raw = strings.ReplaceAll(strings.ReplaceAll(raw, " & ", ";"), " and ", ";")
	for group := range strings.SplitSeq(raw, ";") {
		group = strings.TrimSpace(group)
		if invertedCatalogAuthor(group) {
			authors = append(authors, group)
			continue
		}
		for author := range strings.SplitSeq(group, ",") {
			if author = strings.TrimSpace(author); author != "" {
				authors = append(authors, author)
			}
		}
	}
	return authors
}

func invertedCatalogAuthor(group string) bool {
	first, rest, comma := strings.Cut(group, ",")
	surname, given := strings.Fields(first), strings.Fields(rest)
	if !comma || len(given) == 0 || strings.Contains(rest, ",") {
		return false
	}
	if len(surname) == 2 {
		if nameSuffix(strings.ToLower(strings.TrimSuffix(surname[1], "."))) {
			return true
		}
	}
	if len(surname) != 1 {
		return false
	}
	// A full name after the comma is usually a second author. An initial
	// followed by a given name is a common inverted-name form.
	initial, size := utf8.DecodeRuneInString(given[0])
	return len(given) == 1 || (unicode.IsLetter(initial) && given[0][size:] == ".")
}

type nameKey struct {
	full string
	last string
}

func authorKey(raw string) nameKey {
	left, right, inverted := strings.Cut(raw, ",")
	family := stripSuffix(normalizedWords(left))
	given := stripSuffix(normalizedWords(right))
	if len(family) == 0 {
		family, given = given, nil
	}
	if len(family) == 0 {
		return nameKey{}
	}

	last := family[len(family)-1]
	words := family
	if inverted && len(given) != 0 && !(len(given) == 1 && nameSuffix(given[0])) {
		words = append(given, family...)
	}
	if len(words) == 1 {
		return nameKey{last: last}
	}
	return nameKey{full: strings.Join(words, " "), last: last}
}

func stripSuffix(words []string) []string {
	for len(words) > 1 && nameSuffix(words[len(words)-1]) {
		words = words[:len(words)-1]
	}
	return words
}

func titleKey(title string) string {
	return strings.Join(normalizedWords(title), " ")
}
