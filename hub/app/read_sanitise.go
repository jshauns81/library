package app

import (
	"bytes"
	"encoding/xml"
	"errors"
	"io"
	"regexp"
	"strings"
)

// A chapter of an ebook is HTML somebody else wrote, and the app shows it
// under the hub's own address. The hub therefore never passes a chapter on:
// it reads the chapter as a run of tokens and writes a new page from the
// few it knows. What it writes holds
//
//   - only the elements and attributes listed below;
//   - no script, no event handler, no style attribute and no style element;
//   - no form, no frame, no object, no embed, no sound or film;
//   - no meta or base from the Book, so nothing refreshes or re-roots the page;
//   - no address but the hub's own: an image, a stylesheet and a link to
//     another chapter are rewritten to the hub's file route for that Book,
//     and every other address is dropped. A link that led outside the Book
//     keeps its words and loses its address.
//
// A drawing (svg) keeps only itself and the images laid in it, which is how
// an EPUB sets a cover or a plate; everything else inside one is dropped.

// readRef is what an address in a chapter is for.
type readRef int

const (
	refChapter readRef = iota + 1
	refImage
	refStyle
)

// readAddress turns an address written in a Book's file into the hub's own
// address for the file it names, or "" when it names nothing the hub serves.
type readAddress func(kind readRef, ref string) string

const (
	// readDepthLimit is how deep the elements of a chapter may nest.
	readDepthLimit = 256
	// readStyleLimit is the largest stylesheet of a Book the hub passes on.
	readStyleLimit = 1 << 20
)

var (
	errChapterShape    = errors.New("the chapter cannot be read")
	errChapterEncoding = errors.New("the chapter is in an encoding the hub does not read")
)

// readKept lists the elements a chapter keeps.
var readKept = fieldSet("p div span br hr h1 h2 h3 h4 h5 h6 em strong b i u s small sub sup blockquote q cite code pre kbd samp var abbr dfn mark del ins bdi bdo wbr address time " +
	"section article aside nav header footer main hgroup ul ol li dl dt dd " +
	"table caption colgroup col thead tbody tfoot tr th td figure figcaption img a ruby rt rp rb rtc")

// readVoid lists the kept elements that have no end tag.
var readVoid = fieldSet("br hr img col wbr")

// readDropped lists the elements that go with everything inside them. An
// element in neither list goes alone and leaves its words behind.
var readDropped = fieldSet("script style iframe frame frameset object embed applet param noscript noembed noframes template title meta base link " +
	"input button textarea select option optgroup datalist output progress meter audio video source track canvas map area math xmp plaintext listing")

func fieldSet(names string) map[string]bool {
	set := make(map[string]bool)
	for _, name := range strings.Fields(names) {
		set[name] = true
	}
	return set
}

var (
	readLang  = regexp.MustCompile(`^[A-Za-z]{1,8}(-[A-Za-z0-9]{1,8}){0,4}$`)
	readID    = regexp.MustCompile(`^[^\s\x00-\x1f"'<>&]{1,256}$`)
	readSize  = regexp.MustCompile(`^[0-9]{1,5}(\.[0-9]{1,3})?%?$`)
	readCount = regexp.MustCompile(`^[0-9]{1,3}$`)
	readStart = regexp.MustCompile(`^-?[0-9]{1,6}$`)
	readBox   = regexp.MustCompile(`^[-0-9., ]{1,64}$`)
	readWords = regexp.MustCompile(`^[A-Za-z ]{1,32}$`)
)

const (
	xmlSpace   = "http://www.w3.org/XML/1998/namespace"
	xlinkSpace = "http://www.w3.org/1999/xlink"
)

// plainAttr reports whether an attribute is one of HTML's own and not one
// from another vocabulary under the same name.
func plainAttr(attr xml.Attr) bool { return attr.Name.Space == "" }

// chapterWriter writes the page a chapter becomes.
type chapterWriter struct {
	out     bytes.Buffer
	address readAddress
	// open holds the end tag owed for each element being read, "" for one
	// that left no tag behind.
	open []string
	// dropping counts the elements open inside one that is dropped whole.
	dropping int
	// drawing counts the open svg elements.
	drawing int
	head    bool
	title   *strings.Builder
}

func (w *chapterWriter) attr(name, value string) {
	w.out.WriteByte(' ')
	w.out.WriteString(name)
	w.out.WriteString(`="`)
	w.out.WriteString(escapeAttr(value))
	w.out.WriteByte('"')
}

var (
	textEscaper = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")
	attrEscaper = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;")
)

func escapeAttr(value string) string { return attrEscaper.Replace(value) }

// general writes the attributes any kept element may carry.
func (w *chapterWriter) general(attrs []xml.Attr) {
	seen := map[string]bool{}
	for _, attr := range attrs {
		name, value := strings.ToLower(attr.Name.Local), attr.Value
		if name == "lang" && (attr.Name.Space == "xml" || attr.Name.Space == xmlSpace) {
			// xml:lang says what lang says
		} else if !plainAttr(attr) {
			continue
		}
		if seen[name] {
			continue
		}
		ok := false
		switch name {
		case "id":
			ok = readID.MatchString(value)
		case "class":
			ok = len(value) <= 512 && !strings.ContainsFunc(value, func(c rune) bool { return c < ' ' && c != '\t' && c != '\n' })
		case "lang":
			ok = readLang.MatchString(value)
		case "dir":
			value = strings.ToLower(value)
			ok = value == "ltr" || value == "rtl" || value == "auto"
		case "title":
			ok = len(value) <= 1024
		}
		if ok {
			seen[name] = true
			w.attr(name, value)
		}
	}
}

// one returns the first plain attribute of a name.
func one(attrs []xml.Attr, name string) (string, bool) {
	for _, attr := range attrs {
		if plainAttr(attr) && strings.EqualFold(attr.Name.Local, name) {
			return attr.Value, true
		}
	}
	return "", false
}

// sized writes an attribute whose value is a plain number or a percentage.
func (w *chapterWriter) sized(attrs []xml.Attr, names ...string) {
	for _, name := range names {
		if value, ok := one(attrs, name); ok && readSize.MatchString(value) {
			w.attr(name, value)
		}
	}
}

func (w *chapterWriter) start(element xml.StartElement) error {
	name := strings.ToLower(element.Name.Local)
	if w.dropping > 0 {
		w.dropping++
		return nil
	}
	if len(w.open) >= readDepthLimit {
		return errChapterShape
	}
	keep := func(end string) { w.open = append(w.open, end) }
	drop := func() { w.dropping = 1 }
	switch {
	case w.drawing > 0:
		// inside a drawing only an image is kept
		source, ok := one(element.Attr, "href")
		for _, attr := range element.Attr {
			if !ok && strings.EqualFold(attr.Name.Local, "href") && (attr.Name.Space == "xlink" || attr.Name.Space == xlinkSpace) {
				source, ok = attr.Value, true
			}
		}
		address := ""
		if name == "image" && ok {
			address = w.address(refImage, source)
		}
		if address == "" {
			drop()
			return nil
		}
		w.out.WriteString("<image")
		w.attr("href", address)
		w.sized(element.Attr, "x", "y", "width", "height")
		w.out.WriteString("></image>")
		// whatever an image holds is dropped with it
		drop()
	case name == "html" || name == "body":
		keep("")
	case name == "head":
		w.head = true
		keep("head")
	case w.head && name == "title" && w.title == nil:
		w.title = new(strings.Builder)
		keep("title")
	case w.head:
		// of a Book's head only its title is read; its stylesheets were read before
		drop()
	case readDropped[name]:
		drop()
	case name == "svg":
		w.out.WriteString("<svg")
		if box, ok := one(element.Attr, "viewBox"); ok && readBox.MatchString(box) {
			w.attr("viewBox", box)
		}
		w.sized(element.Attr, "width", "height")
		if fit, ok := one(element.Attr, "preserveAspectRatio"); ok && readWords.MatchString(fit) {
			w.attr("preserveAspectRatio", fit)
		}
		w.out.WriteByte('>')
		w.drawing++
		keep("svg")
	case name == "img":
		source, _ := one(element.Attr, "src")
		address := w.address(refImage, source)
		if address == "" {
			keep("")
			return nil
		}
		w.out.WriteString("<img")
		w.attr("src", address)
		if alt, ok := one(element.Attr, "alt"); ok && len(alt) <= 2048 {
			w.attr("alt", alt)
		}
		w.sized(element.Attr, "width", "height")
		w.general(element.Attr)
		w.out.WriteByte('>')
		keep("")
	case readKept[name]:
		w.out.WriteByte('<')
		w.out.WriteString(name)
		switch name {
		case "a":
			if link, ok := one(element.Attr, "href"); ok {
				if address := w.address(refChapter, link); address != "" {
					w.attr("href", address)
				}
			}
		case "td", "th":
			for _, span := range []string{"colspan", "rowspan"} {
				if value, ok := one(element.Attr, span); ok && readCount.MatchString(value) {
					w.attr(span, value)
				}
			}
		case "ol":
			if value, ok := one(element.Attr, "start"); ok && readStart.MatchString(value) {
				w.attr("start", value)
			}
		}
		w.general(element.Attr)
		w.out.WriteByte('>')
		if readVoid[name] {
			keep("")
		} else {
			keep(name)
		}
	default:
		keep("")
	}
	return nil
}

func (w *chapterWriter) end() {
	if w.dropping > 0 {
		w.dropping--
		return
	}
	if len(w.open) == 0 {
		return
	}
	end := w.open[len(w.open)-1]
	w.open = w.open[:len(w.open)-1]
	switch end {
	case "":
	case "head":
		w.head = false
	case "title":
	case "svg":
		w.drawing--
		w.out.WriteString("</svg>")
	default:
		w.out.WriteString("</" + end + ">")
	}
}

func (w *chapterWriter) text(text []byte) {
	if w.dropping > 0 || w.drawing > 0 {
		return
	}
	if w.head {
		if len(w.open) > 0 && w.open[len(w.open)-1] == "title" && w.title.Len() < 512 {
			w.title.Write(text)
		}
		return
	}
	w.out.WriteString(textEscaper.Replace(string(text)))
}

// readCharset reads the few encodings a chapter may name besides UTF-8.
func readCharset(label string, input io.Reader) (io.Reader, error) {
	switch strings.ToLower(strings.TrimSpace(label)) {
	case "utf-8", "utf8", "us-ascii", "ascii":
		return input, nil
	case "iso-8859-1", "latin1", "latin-1", "windows-1252", "cp1252":
		// read as Latin-1: every byte is the character of the same number
		raw, err := io.ReadAll(input)
		if err != nil {
			return nil, err
		}
		runes := make([]rune, len(raw))
		for i, b := range raw {
			runes[i] = rune(b)
		}
		return strings.NewReader(string(runes)), nil
	}
	return nil, errChapterEncoding
}

// sanitiseChapter writes the page the app shows for one chapter. pageStyle
// is the hub's own stylesheet, linked last so the Reader's text size and
// theme are the last word. A chapter that stops short is closed where it
// stops; one nested too deep, or in an encoding the hub cannot read, is
// refused.
func sanitiseChapter(src []byte, address readAddress, pageStyle string) ([]byte, error) {
	lang, dir, styles, err := chapterHead(src, address)
	if err != nil {
		return nil, err
	}
	w := chapterWriter{address: address}
	decoder := chapterDecoder(src)
	for {
		token, err := decoder.Token()
		if err != nil {
			// The end, or markup the decoder gives up on: what was read stands.
			break
		}
		switch token := token.(type) {
		case xml.StartElement:
			if err := w.start(token); err != nil {
				return nil, err
			}
		case xml.EndElement:
			w.end()
		case xml.CharData:
			w.text(token)
		}
	}
	for w.dropping = 0; len(w.open) > 0; {
		w.end()
	}
	var page bytes.Buffer
	page.WriteString("<!doctype html>\n<html")
	if lang != "" {
		page.WriteString(` lang="` + escapeAttr(lang) + `"`)
	}
	if dir != "" {
		page.WriteString(` dir="` + dir + `"`)
	}
	page.WriteString(`><head><meta charset="utf-8"><meta name="color-scheme" content="light dark"><title>`)
	if w.title != nil {
		page.WriteString(textEscaper.Replace(strings.TrimSpace(w.title.String())))
	}
	page.WriteString("</title>")
	for _, style := range append(styles, pageStyle) {
		page.WriteString(`<link rel="stylesheet" href="` + escapeAttr(style) + `">`)
	}
	page.WriteString("</head><body>")
	page.Write(w.out.Bytes())
	page.WriteString("</body></html>\n")
	return page.Bytes(), nil
}

func chapterDecoder(src []byte) *xml.Decoder {
	decoder := xml.NewDecoder(bytes.NewReader(src))
	decoder.Strict = false
	decoder.Entity = xml.HTMLEntity
	decoder.AutoClose = xml.HTMLAutoClose
	decoder.CharsetReader = readCharset
	return decoder
}

// chapterHead reads what the hub keeps of a chapter's own head: the
// language and direction of the page, and the Book's stylesheets it links.
func chapterHead(src []byte, address readAddress) (lang, dir string, styles []string, err error) {
	decoder := chapterDecoder(src)
	depth, head := 0, 0
	for {
		token, err := decoder.Token()
		if err != nil {
			// An encoding the hub cannot read fails on the first token. A
			// chapter read as the wrong characters is not shown at all.
			if errors.Is(err, errChapterEncoding) {
				return "", "", nil, errChapterShape
			}
			return lang, dir, styles, nil
		}
		switch token := token.(type) {
		case xml.StartElement:
			depth++
			name := strings.ToLower(token.Name.Local)
			switch {
			case name == "html" && depth == 1:
				for _, attr := range token.Attr {
					local := strings.ToLower(attr.Name.Local)
					if local == "lang" && (plainAttr(attr) || attr.Name.Space == "xml" || attr.Name.Space == xmlSpace) && readLang.MatchString(attr.Value) && lang == "" {
						lang = attr.Value
					}
					if value := strings.ToLower(attr.Value); local == "dir" && plainAttr(attr) && (value == "ltr" || value == "rtl") {
						dir = value
					}
				}
			case name == "head" && depth == 2:
				head = depth
			case name == "body":
				return lang, dir, styles, nil
			case name == "link" && head > 0 && depth == head+1 && len(styles) < 16:
				rel, _ := one(token.Attr, "rel")
				link, _ := one(token.Attr, "href")
				if strings.EqualFold(strings.TrimSpace(rel), "stylesheet") {
					if style := address(refStyle, link); style != "" {
						styles = append(styles, style)
					}
				}
			}
		case xml.EndElement:
			if depth == head {
				return lang, dir, styles, nil
			}
			depth--
		}
	}
}

// A Book's stylesheet is passed on only as text that can fetch nothing but
// the Book's own images. It is not read as rules: whatever it means to a
// browser, the three things that fetch are taken out of the text itself.
//
//   - Escapes. A browser reads \75rl( as url(. Every escape that could spell
//     a plain letter or sign is removed, so what is left means what it says.
//   - @import, and the functions that take an address as a plain string
//     (image-set, image, src and the like), are renamed to nothing a browser knows.
//   - url(...): each one is replaced by the hub's own address for the image
//     it names, or by none.
var (
	styleEscape = regexp.MustCompile(`\\([0-9a-fA-F]{1,6})[ \t\r\n\f]?|\\`)
	styleImport = regexp.MustCompile(`(?i)@(\s*)import`)
	styleFetch  = regexp.MustCompile(`(?i)(image-set|image|cross-fade|element|paint|src|expression)(\s*\()`)
	styleURL    = regexp.MustCompile(`(?i)url\s*\(`)
)

func sanitiseStylesheet(src []byte, address readAddress) []byte {
	if len(src) > readStyleLimit || bytes.IndexByte(src, 0) >= 0 {
		return nil
	}
	sheet := styleEscape.ReplaceAllStringFunc(string(src), func(found string) string {
		digits := strings.TrimRight(strings.TrimPrefix(found, `\`), " \t\r\n\f")
		var point rune
		for _, digit := range strings.ToLower(digits) {
			point = point*16 + rune(strings.IndexRune("0123456789abcdef", digit))
		}
		// a character outside ASCII spells no word a browser acts on
		if digits != "" && point >= 0x80 && point <= 0x10ffff {
			return found
		}
		return ""
	})
	sheet = styleImport.ReplaceAllString(sheet, "@${1}-hub-no-import")
	sheet = styleFetch.ReplaceAllString(sheet, "${1}-hub-no${2}")
	var out strings.Builder
	for {
		at := styleURL.FindStringIndex(sheet)
		if at == nil {
			out.WriteString(sheet)
			break
		}
		out.WriteString(sheet[:at[0]])
		end := strings.IndexByte(sheet[at[1]:], ')')
		if end < 0 {
			// never closed: nothing after it is passed on
			break
		}
		ref := strings.Trim(strings.TrimSpace(sheet[at[1]:at[1]+end]), `"'`)
		if own := address(refImage, strings.TrimSpace(ref)); own != "" {
			out.WriteString(`url("` + own + `")`)
		} else {
			out.WriteString("none")
		}
		sheet = sheet[at[1]+end+1:]
	}
	return []byte(out.String())
}
