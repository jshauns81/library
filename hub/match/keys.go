package match

import (
	"regexp"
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

const sequenceNumber = "(?:[0-9]+(?:\\.[0-9]+)?|one|two|three|four|five|six|seven|eight|nine|ten|[ivxlcdm]{1,6})"
const sequenceLabel = "(?:book|vol(?:ume)?\\.?|part)[[:space:]]*#?[[:space:]]*"

var (
	seriesNumber        = regexp.MustCompile(`(?i)[[:space:]]+(?:(?:` + sequenceLabel + `|#[[:space:]]*)` + sequenceNumber + `|[0-9]+(?:\.[0-9]+)?)$`)
	formatTag           = regexp.MustCompile(`(?i)[(\[][[:space:]]*(?:unabridged|abridged|dramatized|dramatised|full[[:space:]-]cast|audiobook|audio edition|graphic audio)(?:[[:space:]]+(?:edition|adaptation|audiobook))?[[:space:]]*[)\]]`)
	narratorCredit      = regexp.MustCompile(`(?i)[[:space:][:punct:]–—]+(?:narrated by|read by|performed by|narrator[[:space:]]*:)[[:space:]]*.*$`)
	leadingNumber       = regexp.MustCompile(`(?i)^(?:[^:–—]+?[[:space:]]+)?(?:` + sequenceLabel + `|#[[:space:]]*)` + sequenceNumber + `[[:space:]]*[-:–—.][[:space:]]*`)
	leadingSeriesNumber = regexp.MustCompile(`(?i)^.+?[[:space:]]+[0-9]+(?:\.[0-9]+)?[[:space:]]+[-–—][[:space:]]*`)
	standaloneNumber    = regexp.MustCompile(`(?i)^(?:` + sequenceLabel + `|#[[:space:]]*)` + sequenceNumber + `[[:space:]]+`)
	trailingNumber      = regexp.MustCompile(`(?i)[[:space:],;–—-]+(?:[(\[][[:space:]]*)?(?:` + sequenceLabel + `|#[[:space:]]*)(` + sequenceNumber + `)[[:space:]]*[)\]]?[[:space:]]*$`)
)

// NormalizedTitle is a secondary key, used only with a full author match.
func NormalizedTitle(value, series string) string {
	title, _ := normalizedTitle(value, series)
	return title
}

func normalizedTitle(value, series string) (key, number string) {
	title, _, number := TitleVariants(value, series)
	return titleKey(title), number
}

// TitleSeriesPrefix returns a possible Series name for a decorated title.
// The Match index verifies it against known Hardcover Series.
func TitleSeriesPrefix(title string) string {
	prefix, _ := splitSeriesTitle(title)
	return prefix
}

func splitSeriesTitle(title string) (string, string) {
	prefix, rest := "", title
	for _, separator := range []string{":", " – ", " — ", " - "} {
		if first, remaining, found := strings.Cut(title, separator); found && (prefix == "" || len(first) < len(prefix)) {
			prefix, rest = first, remaining
		}
	}
	return strings.TrimSpace(prefix), strings.TrimSpace(rest)
}

// CleanTitle removes common catalogue decorations while retaining the title's spelling.
func CleanTitle(value, series string) string {
	title, _, _ := TitleVariants(value, series)
	return title
}

// TitleVariants retains the trailing sequence number and the spelling used
// for a catalogue lookup when one is present.
func TitleVariants(value, series string) (title, numberedTitle, number string) {
	title = strings.TrimSpace(formatTag.ReplaceAllString(narratorCredit.ReplaceAllString(value, ""), " "))
	prefix, rest := splitSeriesTitle(title)
	if series != "" && titleKey(prefix) == titleKey(series) {
		title = strings.TrimSpace(rest)
	}
	title = leadingNumber.ReplaceAllString(title, "")
	title = leadingSeriesNumber.ReplaceAllString(title, "")
	title = standaloneNumber.ReplaceAllString(title, "")
	base, _, _ := strings.Cut(title, ":")
	if suffix := trailingNumber.FindStringSubmatchIndex(base); suffix != nil {
		return strings.TrimSpace(base[:suffix[0]]), strings.TrimSpace(base), strings.ToLower(base[suffix[2]:suffix[3]])
	}
	if suffix := trailingNumber.FindStringSubmatchIndex(title); suffix != nil {
		return strings.TrimSpace(base), title, strings.ToLower(title[suffix[2]:suffix[3]])
	}
	return strings.TrimSpace(base), "", ""
}

// EditionIdentifiers returns both ISBN spellings where possible for catalogue queries.
func EditionIdentifiers(book Identity) (isbn10, isbn13, asins []string) {
	book.editionKeys(func(key string) {
		kind, value, _ := strings.Cut(key, ":")
		if kind == "asin" {
			asins = append(asins, value)
			return
		}
		isbn13 = append(isbn13, value)
		if strings.HasPrefix(value, "978") {
			digits := value[3:12]
			sum := 0
			for i := range len(digits) {
				sum += int(digits[i]-'0') * (10 - i)
			}
			isbn10 = append(isbn10, digits+string("0123456789X"[(11-sum%11)%11]))
		}
	})
	return
}

// FullAuthorAgreement requires a shared full name before accepting model evidence.
func FullAuthorAgreement(left, right []string) bool {
	for _, author := range left {
		name := authorKey(author).full
		if name == "" {
			continue
		}
		for _, other := range right {
			if name == authorKey(other).full {
				return true
			}
		}
	}
	return false
}
