package app

import (
	"encoding/xml"
	"errors"
	"io"
	"regexp"
	"strings"
	"testing"
)

// A chapter of an ebook is somebody else's HTML, and the hub shows it inside
// the app. These tests hold the sanitiser to what it lets through: its own
// short list of elements and attributes, and no address but the hub's own.

const testFileRoute = "/api/read/7/file/"

// testAddress stands in for a Book's manifest: three chapters, one image and
// one stylesheet, all beside the chapter being read.
func testAddress(kind readRef, ref string) string {
	ref, fragment, _ := strings.Cut(ref, "#")
	known := map[string]readRef{
		"chapter-2.xhtml": refChapter, "chapter-3.xhtml": refChapter,
		"images/plate.png": refImage, "style.css": refStyle,
	}
	if ref == "" && fragment != "" && kind == refChapter {
		return "#" + fragment
	}
	if known[ref] != kind || kind == 0 {
		return ""
	}
	address := testFileRoute + "OEBPS/" + ref + "?v=ab12cd34ef56ab78"
	if fragment != "" && kind == refChapter {
		address += "#" + fragment
	}
	return address
}

const testPageStyle = "/assets/read-page.css?v=0123456789ab"

func sanitised(t *testing.T, body string) string {
	t.Helper()
	out, err := sanitiseChapter([]byte(body), testAddress, testPageStyle)
	if err != nil {
		t.Fatalf("sanitise %q: %v", body, err)
	}
	return string(out)
}

// chapter wraps a body the way an EPUB does.
func chapter(body string) string {
	return `<?xml version="1.0" encoding="utf-8"?><!DOCTYPE html>` +
		`<html xmlns="http://www.w3.org/1999/xhtml" xmlns:epub="http://www.idpf.org/2007/ops" xmlns:xlink="http://www.w3.org/1999/xlink" lang="en">` +
		`<head><title>Chapter</title></head><body>` + body + `</body></html>`
}

var (
	testQuoted   = regexp.MustCompile(`"[^"]*"`)
	testHandler  = regexp.MustCompile(`(?i)[\s"'/]on[a-z]+\s*=`)
	testDangers  = []string{"<script", "javascript:", "vbscript:", "<style", "style=", "<iframe", "<frame", "<object", "<embed", "<form", "<input", "<button", "<textarea", "<select", "http-equiv", "<base", "<audio", "<video", "<source", "<applet", "<link rel=\"import", "srcset", "<foreignobject", "<use", "<animate", "<set", "<math", "<template", "<noscript", "formaction", "target=", "ping=", "background=", "manifest=", "xml:base", "srcdoc", "<?", "<![", "<!--"}
	testAllowed  = map[string]bool{}
	testAttrs    = map[string]bool{"id": true, "class": true, "lang": true, "dir": true, "title": true, "alt": true, "href": true, "src": true, "colspan": true, "rowspan": true, "width": true, "height": true, "start": true, "viewbox": true, "preserveaspectratio": true, "x": true, "y": true, "rel": true, "charset": true, "name": true, "content": true}
	testOwnMetas = regexp.MustCompile(`^<!doctype html>\n<html[^>]*><head><meta charset="utf-8"><meta name="color-scheme" content="light dark"><title>[^<]*</title>`)
)

func init() {
	for _, name := range strings.Fields("html head body meta title link " +
		"p div span br hr h1 h2 h3 h4 h5 h6 em strong b i u s small sub sup blockquote q cite code pre kbd samp var abbr dfn mark del ins bdi bdo wbr address time " +
		"section article aside nav header footer main hgroup ul ol li dl dt dd " +
		"table caption colgroup col thead tbody tfoot tr th td figure figcaption img a ruby rt rp rb rtc svg image") {
		testAllowed[name] = true
	}
}

// holdsToTheList reads what the sanitiser wrote the way a parser would, and
// fails on anything outside the list: an element, an attribute, or an
// address that is not the hub's own.
func holdsToTheList(t *testing.T, in, out string) {
	t.Helper()
	low := strings.ToLower(out)
	for _, danger := range testDangers {
		if strings.Contains(low, danger) {
			t.Errorf("%q let %q through:\n%s", in, danger, out)
		}
	}
	if testHandler.MatchString(testQuoted.ReplaceAllString(tagsOnly(out), `""`)) {
		t.Errorf("%q let an event handler through:\n%s", in, out)
	}
	if !testOwnMetas.MatchString(out) {
		t.Errorf("%q: the page does not begin as the hub writes it:\n%s", in, out)
	}
	decoder := xml.NewDecoder(strings.NewReader(out))
	decoder.Strict, decoder.Entity, decoder.AutoClose = false, xml.HTMLEntity, xml.HTMLAutoClose
	metas, links := 0, 0
	for {
		token, err := decoder.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Errorf("%q: what was written does not read back: %v\n%s", in, err, out)
			return
		}
		start, ok := token.(xml.StartElement)
		if !ok {
			continue
		}
		name := strings.ToLower(start.Name.Local)
		if !testAllowed[name] || start.Name.Space != "" {
			t.Errorf("%q let <%s> through:\n%s", in, start.Name.Local, out)
		}
		attrs := map[string]string{}
		for _, attr := range start.Attr {
			key := strings.ToLower(attr.Name.Local)
			if !testAttrs[key] || attr.Name.Space != "" {
				t.Errorf("%q let the attribute %s through on <%s>:\n%s", in, attr.Name.Local, name, out)
			}
			attrs[key] = attr.Value
		}
		switch name {
		case "meta":
			metas++
			if !(attrs["charset"] == "utf-8" && len(attrs) == 1) && !(attrs["name"] == "color-scheme" && len(attrs) == 2) {
				t.Errorf("%q let a meta through: %v", in, attrs)
			}
		case "link":
			links++
			if attrs["rel"] != "stylesheet" || len(attrs) != 2 || (attrs["href"] != testPageStyle && !strings.HasPrefix(attrs["href"], testFileRoute)) {
				t.Errorf("%q let a link through: %v", in, attrs)
			}
			continue
		}
		for _, key := range []string{"href", "src"} {
			address, set := attrs[key]
			if !set {
				continue
			}
			own := strings.HasPrefix(address, testFileRoute) && !strings.Contains(address, "..") && !strings.Contains(address, "//")
			within := key == "href" && name == "a" && strings.HasPrefix(address, "#")
			if !own && !within {
				t.Errorf("%q let the address %q through on <%s>:\n%s", in, address, name, out)
			}
		}
		if _, set := attrs["rel"]; set && name != "link" {
			t.Errorf("%q let rel through on <%s>", in, name)
		}
	}
	if metas != 2 || links < 1 {
		t.Errorf("%q: %d metas and %d links:\n%s", in, metas, links, out)
	}
}

// tagsOnly keeps what stands inside the tags of a page, where a handler would be.
func tagsOnly(page string) string {
	var tags strings.Builder
	for {
		open := strings.IndexByte(page, '<')
		if open < 0 {
			return tags.String()
		}
		shut := strings.IndexByte(page[open:], '>')
		if shut < 0 {
			tags.WriteString(page[open:])
			return tags.String()
		}
		tags.WriteString(page[open : open+shut+1])
		page = page[open+shut+1:]
	}
}

func TestSanitiserRefusesHostileChapters(t *testing.T) {
	for _, test := range []struct {
		name, in string
		// want must be in what is written, and not must not be.
		want, not []string
	}{
		{"a script", `<p>before</p><script>document.title='ran'</script><p>after</p>`, []string{"<p>before</p><p>after</p>"}, []string{"ran", "document"}},
		{"a script with a type", `<script type="text/plain">alert(1)</script>`, nil, []string{"alert"}},
		{"a script from elsewhere", `<script src="https://evil.example.net/x.js"></script>`, nil, []string{"evil"}},
		{"a script in a namespace", `<x:script xmlns:x="http://www.w3.org/1999/xhtml">alert(1)</x:script>`, nil, []string{"alert"}},
		{"a script in capitals", `<SCRIPT>alert(1)</SCRIPT><ScRiPt>alert(2)</ScRiPt>`, nil, []string{"alert"}},
		{"a script inside a script", `<script><script>alert(1)</script></script><p>kept</p>`, []string{"<p>kept</p>"}, []string{"alert"}},
		{"a handler", `<p id="tapped" onclick="document.title='ran'">Tap</p>`, []string{`<p id="tapped">Tap</p>`}, []string{"ran"}},
		{"handlers in every case", `<p ONCLICK="a()" OnMouseOver="b()" onfocus = "c()" on="d">x</p>`, []string{"<p>x</p>"}, []string{"a()", "b()", "c()"}},
		{"a handler on the body", `<html onload="y()"><body onload="x()" background="https://evil.example.net/b.png"><p>x</p></body></html>`, []string{"<p>x</p>"}, []string{"x()", "evil"}},
		{"a style attribute", `<p id="styled" style="color:#c00;position:fixed;top:0">Red</p>`, []string{`<p id="styled">Red</p>`}, []string{"fixed", "#c00"}},
		{"a style element", `<style>body{background:url(https://evil.example.net/x.png)}</style><p>x</p>`, []string{"<p>x</p>"}, []string{"evil", "background"}},
		{"a style element in the head", `<html><head><style>@import "https://evil.example.net/x.css";</style></head><body><p>x</p></body></html>`, []string{"<p>x</p>"}, []string{"evil", "import"}},
		{"a frame", `<iframe src="https://evil.example.net/"></iframe><iframe srcdoc="&lt;script&gt;alert(1)&lt;/script&gt;">inside</iframe>`, nil, []string{"evil", "alert", "inside"}},
		{"an object and an embed", `<object data="https://evil.example.net/x.swf"><param name="a" value="b"/>fallback</object><embed src="https://evil.example.net/x.svg"/>`, nil, []string{"evil", "fallback"}},
		{"a form", `<form action="https://evil.example.net/take" method="post"><input name="password" type="password"/><button formaction="https://evil.example.net/b">Go</button><textarea>t</textarea><select><option>o</option></select><label>Name</label></form>`, []string{"Name"}, []string{"evil", "password", "Go"}},
		{"a meta refresh", `<meta http-equiv="refresh" content="0;url=https://evil.example.net/"/><p>x</p>`, []string{"<p>x</p>"}, []string{"evil", "refresh"}},
		{"a meta refresh in the head", `<html><head><meta http-equiv="Refresh" content="0; URL=https://evil.example.net/"/><base href="https://evil.example.net/"/></head><body><a href="chapter-2.xhtml">next</a></body></html>`, []string{`<a href="` + testFileRoute + `OEBPS/chapter-2.xhtml?v=ab12cd34ef56ab78">next</a>`}, []string{"evil"}},
		{"a base", `<base href="https://evil.example.net/"/><img src="images/plate.png" alt="plate"/>`, []string{`<img src="` + testFileRoute + `OEBPS/images/plate.png?v=ab12cd34ef56ab78" alt="plate">`}, []string{"evil"}},
		{"a link elsewhere", `<a href="https://evil.example.net/notes">outside</a>`, []string{"<a>outside</a>"}, []string{"evil"}},
		{"a link with no scheme", `<a href="//evil.example.net/notes">outside</a>`, []string{"<a>outside</a>"}, []string{"evil"}},
		{"a link with backslashes", `<a href="\\evil.example.net\notes">outside</a><a href="/\evil.example.net">o</a>`, []string{"<a>outside</a>"}, []string{"evil"}},
		{"a link into the hub", `<a href="/api/case">case</a><a href="/readers/approve">approve</a><a href="../../../../readers">up</a>`, []string{"<a>case</a><a>approve</a><a>up</a>"}, []string{"/api/case", "readers"}},
		{"a script link", `<a href="javascript:alert(1)">a</a><a href="JaVaScRiPt:alert(1)">b</a><a href=" javascript:alert(1)">c</a><a href="java&#9;script:alert(1)">d</a><a href="&#106;avascript:alert(1)">e</a><a href="%6Aavascript:alert(1)">f</a><a href="vbscript:x">g</a>`, []string{"<a>a</a><a>b</a><a>c</a><a>d</a><a>e</a><a>f</a><a>g</a>"}, []string{"alert"}},
		{"a data link", `<a href="data:text/html;base64,PHNjcmlwdD5hbGVydCgxKTwvc2NyaXB0Pg==">a</a><img src="data:image/svg+xml,&lt;svg onload=alert(1)&gt;"/>`, []string{"<a>a</a>"}, []string{"data:", "base64", "alert"}},
		{"other schemes", `<a href="mailto:someone@example.org">m</a><a href="tel:000">t</a><a href="file:///etc/passwd">f</a><a href="blob:x">b</a><a href="http:evil">h</a>`, []string{"<a>m</a><a>t</a><a>f</a><a>b</a><a>h</a>"}, []string{"mailto", "passwd", "blob"}},
		{"a link to another chapter", `<a href="chapter-2.xhtml#lamp" target="_top" ping="https://evil.example.net/p" rel="opener" download="x">next</a>`, []string{`<a href="` + testFileRoute + `OEBPS/chapter-2.xhtml?v=ab12cd34ef56ab78#lamp">next</a>`}, []string{"evil", "_top", "download"}},
		{"a link within the chapter", `<a href="#note-1">1</a><p id="note-1">note</p>`, []string{`<a href="#note-1">1</a><p id="note-1">note</p>`}, nil},
		{"a link to a file that is no chapter", `<a href="images/plate.png">plate</a><a href="style.css">s</a><a href="missing.xhtml">m</a>`, []string{"<a>plate</a><a>s</a><a>m</a>"}, nil},
		{"an image elsewhere", `<img src="https://evil.example.net/x.png"/><img src="//evil.example.net/x.png"/><img src="/covers/12"/><img src="../../../../api/case"/><img src="chapter-2.xhtml"/>`, nil, []string{"evil", "<img", "covers", "api/case"}},
		{"an image with extras", `<img src="images/plate.png" onerror="x()" srcset="https://evil.example.net/x.png 2x" usemap="#m" longdesc="https://evil.example.net/d" width="240" height="160" loading="lazy"/><map name="m"><area href="javascript:alert(1)"/></map>`, []string{`<img src="` + testFileRoute + `OEBPS/images/plate.png?v=ab12cd34ef56ab78" width="240" height="160">`}, []string{"evil", "x()", "usemap", "alert", "lazy"}},
		{"an image of no size", `<img src="images/plate.png" width="100%" height="1e9"/><img src="images/plate.png" width="expression(1)" height="99999999"/>`, []string{`width="100%"`}, []string{"1e9", "expression", "99999999"}},
		{"a picture", `<picture><source srcset="https://evil.example.net/x.webp"/><img src="images/plate.png" alt="p"/></picture>`, []string{`alt="p"`}, []string{"evil"}},
		{"sound and film", `<audio src="https://evil.example.net/a.mp3" autoplay="autoplay">a</audio><video poster="https://evil.example.net/p.png"><source src="https://evil.example.net/v.mp4"/><track src="https://evil.example.net/t.vtt"/>v</video>`, nil, []string{"evil"}},
		{"a drawing", `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 240 160" width="100%" onload="x()"><script>alert(1)</script><image xlink:href="images/plate.png" width="240" height="160"/><image href="https://evil.example.net/x.png"/><foreignObject><iframe src="https://evil.example.net/"></iframe><p>inside</p></foreignObject><a xlink:href="javascript:alert(2)"><text>tap</text></a><use href="https://evil.example.net/x.svg#y"/><animate attributeName="href" to="javascript:alert(3)"/><set attributeName="onload" to="x()"/><style>*{fill:url(https://evil.example.net/f)}</style></svg>`,
			[]string{`<svg viewBox="0 0 240 160" width="100%"><image href="` + testFileRoute + `OEBPS/images/plate.png?v=ab12cd34ef56ab78" width="240" height="160"></image></svg>`}, []string{"evil", "alert", "x()", "inside", "tap"}},
		{"a drawing that names a script", `<svg><image href="javascript:alert(1)"/><image xlink:href="data:image/svg+xml;base64,AAAA"/></svg>`, []string{"<svg></svg>"}, []string{"alert", "data:"}},
		{"mathematics", `<math><maction actiontype="statusline#" xlink:href="javascript:alert(1)">x<mi>y</mi></maction><annotation-xml encoding="text/html"><script>alert(2)</script></annotation-xml></math>`, nil, []string{"alert", "xlink"}},
		{"a stylesheet link in the body", `<link rel="stylesheet" href="https://evil.example.net/x.css"/><link rel="import" href="chapter-2.xhtml"/><link rel="preload" as="script" href="https://evil.example.net/x.js"/>`, nil, []string{"evil", "import", "preload"}},
		{"what a parser treats as raw text", `<noscript><p>n</p></noscript><template><p>t</p></template><xmp>&lt;script&gt;alert(1)&lt;/script&gt;</xmp><plaintext>p</plaintext><noembed>e</noembed><noframes>f</noframes><title>&lt;/title&gt;&lt;script&gt;alert(2)&lt;/script&gt;</title><p>kept</p>`, []string{"<p>kept</p>"}, []string{"alert", "<p>n", "<p>t"}},
		{"markup in a comment", `<!--<script>alert(1)</script>--><p>x<!-- --></p>`, []string{"<p>x</p>"}, []string{"alert"}},
		{"markup in a marked section", `<p><![CDATA[<script>alert(1)</script><img src=x onerror=alert(2)>]]></p>`, []string{"&lt;script&gt;alert(1)&lt;/script&gt;&lt;img src=x onerror=alert(2)&gt;"}, []string{"<img"}},
		{"markup written as text", `<p>&lt;script&gt;alert(1)&lt;/script&gt; &amp;lt;b&amp;gt; &#60;i&#62;</p>`, []string{"<p>&lt;script&gt;alert(1)&lt;/script&gt; &amp;lt;b&amp;gt; &lt;i&gt;</p>"}, nil},
		{"markup in an attribute", `<p title='"&gt;&lt;script&gt;alert(1)&lt;/script&gt;' class="a&quot; onclick=&quot;x()">x</p>`, []string{`title="&quot;&gt;&lt;script&gt;alert(1)&lt;/script&gt;"`, `class="a&quot; onclick=&quot;x()"`}, nil},
		{"an instruction", `<?xml-stylesheet href="https://evil.example.net/x.css" type="text/css"?><?php echo 1 ?><p>x</p>`, []string{"<p>x</p>"}, []string{"evil", "php"}},
		{"an entity from a file", `<!DOCTYPE html [<!ENTITY secret SYSTEM "file:///etc/passwd">]><html><body><p>&secret;</p></body></html>`, nil, []string{"root:", "/etc/passwd"}},
		{"attributes from other vocabularies", `<p xml:base="https://evil.example.net/" epub:type="footnote" xml:lang="fr" data-x="1" aria-label="l" role="button" contenteditable="true" tabindex="0" draggable="true" is="x-y" slot="s" part="p" autofocus="autofocus" accesskey="a" hidden="hidden" itemprop="url" nonce="n" popover="auto" inert="inert">x</p>`, []string{`<p lang="fr">x</p>`}, []string{"evil"}},
		{"a table", `<table background="https://evil.example.net/b.png" border="1"><tr><td colspan="2" rowspan="x" style="width:1px" bgcolor="red">a</td><th colspan="9999">b</th></tr></table>`, []string{`<table><tr><td colspan="2">a</td><th>b</th></tr></table>`}, []string{"evil", "bgcolor"}},
		{"elements the list does not know", `<blink>one</blink><marquee onstart="x()">two</marquee><center><font color="red" face="x">three</font></center><details open="open"><summary>four</summary></details><dialog open="open">five</dialog>`, []string{"onetwothreefourfive"}, []string{"x()", "red"}},
		{"what the list keeps", `<section id="s1" class="chapter intro" dir="rtl" title="A title"><h1>One</h1><p>a <em>b</em> <strong>c</strong><br/>d <ruby>e<rt>f</rt></ruby></p><ol start="3"><li>g</li></ol><blockquote lang="en-GB">h</blockquote><hr/><figure><figcaption>i</figcaption></figure></section>`,
			[]string{`<section id="s1" class="chapter intro" dir="rtl" title="A title"><h1>One</h1><p>a <em>b</em> <strong>c</strong><br>d <ruby>e<rt>f</rt></ruby></p><ol start="3"><li>g</li></ol><blockquote lang="en-GB">h</blockquote><hr><figure><figcaption>i</figcaption></figure></section>`}, nil},
		{"attributes that say too much", `<p id="a b" dir="sideways" lang="en&quot;x">x</p><p id="` + strings.Repeat("i", 300) + `">y</p>`, []string{"<p>x</p><p>y</p>"}, nil},
		{"tags that never close", `<div><p><b>bold<i>both</p><img src="images/plate.png"><p>after`, []string{"after"}, nil},
		{"an attribute said twice", `<a href="chapter-2.xhtml" href="https://evil.example.net/">x</a>`, nil, []string{"evil"}},
		{"a link with a question", `<a href="chapter-2.xhtml?next=https://evil.example.net/#lamp">x</a>`, nil, []string{"evil"}},
		{"a fragment that says too much", `<a href="chapter-2.xhtml#&quot;&gt;&lt;script&gt;alert(1)&lt;/script&gt;">x</a><a href="#a b">y</a>`, nil, []string{"<script"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			inputs := []string{chapter(test.in), test.in}
			if strings.HasPrefix(test.in, "<html") || strings.HasPrefix(test.in, "<!DOCTYPE") {
				inputs = inputs[1:]
			}
			for _, in := range inputs {
				out := sanitised(t, in)
				holdsToTheList(t, in, out)
				for _, want := range test.want {
					if !strings.Contains(out, want) {
						t.Errorf("%q lost %q:\n%s", in, want, out)
					}
				}
				for _, not := range test.not {
					if strings.Contains(strings.ToLower(out), strings.ToLower(not)) {
						t.Errorf("%q let %q through:\n%s", in, not, out)
					}
				}
			}
		})
	}
}

func TestSanitiserWritesThePageItself(t *testing.T) {
	out := sanitised(t, `<?xml version="1.0" encoding="utf-8"?><!DOCTYPE html>`+
		`<html xmlns="http://www.w3.org/1999/xhtml" lang="en-GB" dir="ltr" class="theirs" onload="x()"><head><meta charset="utf-8"/><title>The &lt;Arrival&gt;</title>`+
		`<link rel="stylesheet" type="text/css" href="style.css"/><link rel="alternate stylesheet" href="style.css"/><link rel="stylesheet" href="https://evil.example.net/x.css"/>`+
		`<meta name="viewport" content="width=1"/><script src="x.js"></script></head><body class="theirs"><p>Text</p></body></html>`)
	want := "<!doctype html>\n" + `<html lang="en-GB" dir="ltr"><head><meta charset="utf-8"><meta name="color-scheme" content="light dark"><title>The &lt;Arrival&gt;</title>` +
		`<link rel="stylesheet" href="` + testFileRoute + `OEBPS/style.css?v=ab12cd34ef56ab78"><link rel="stylesheet" href="` + testPageStyle + `"></head><body><p>Text</p></body></html>` + "\n"
	if out != want {
		t.Errorf("the page:\n%s\nwant:\n%s", out, want)
	}
	// the hub's own stylesheet comes last, so the Reader's text size and theme win
	if strings.LastIndex(out, "<link") != strings.Index(out, `<link rel="stylesheet" href="`+testPageStyle) {
		t.Error("the hub's stylesheet is not the last one")
	}
}

func TestSanitiserReadsOtherEncodings(t *testing.T) {
	latin := "<?xml version=\"1.0\" encoding=\"ISO-8859-1\"?><html><body><p>caf\xe9</p></body></html>"
	if out := sanitised(t, latin); !strings.Contains(out, "<p>café</p>") {
		t.Errorf("a Latin-1 chapter: %s", out)
	}
	if _, err := sanitiseChapter([]byte(`<?xml version="1.0" encoding="utf-7"?><html><body><p>+ADw-script+AD4-</p></body></html>`), testAddress, testPageStyle); err == nil {
		t.Error("a chapter in an encoding the hub cannot read was let through")
	}
}

func TestSanitiserBoundsAChapter(t *testing.T) {
	deep := strings.Repeat("<div>", 5000) + "x" + strings.Repeat("</div>", 5000)
	if _, err := sanitiseChapter([]byte(chapter(deep)), testAddress, testPageStyle); err == nil {
		t.Error("a chapter nested 5000 deep was let through")
	}
	out := sanitised(t, chapter(strings.Repeat("<div>", 200)+"x"+strings.Repeat("</div>", 200)))
	holdsToTheList(t, "200 deep", out)
	// a chapter cut short is closed where it stops, and stays inside the list
	whole := chapter(`<p>kept</p><div><p onclick="x()">half</p></div>`)
	for _, stop := range []string{"half", `<p oncl`, `onclick="x`, "<di"} {
		cut := sanitised(t, whole[:strings.Index(whole, stop)+len(stop)])
		holdsToTheList(t, "cut short at "+stop, cut)
		if !strings.Contains(cut, "<p>kept</p>") || !strings.HasSuffix(cut, "</body></html>\n") {
			t.Errorf("a chapter cut short at %q: %s", stop, cut)
		}
	}
}

// What a browser would make of a stylesheet: its escapes read, in lower case.
func asABrowserReadsCSS(sheet string) string {
	escape := regexp.MustCompile(`\\([0-9a-fA-F]{1,6})[ \t\n]?|\\(.)`)
	return strings.ToLower(escape.ReplaceAllStringFunc(sheet, func(found string) string {
		parts := escape.FindStringSubmatch(found)
		if parts[1] == "" {
			return parts[2]
		}
		var point rune
		for _, digit := range parts[1] {
			point = point*16 + rune(strings.IndexRune("0123456789abcdef", rune(strings.ToLower(string(digit))[0])))
		}
		return string(point)
	}))
}

func TestStylesheetFetchesNothingButTheBooksOwnImages(t *testing.T) {
	plate := `url("` + testFileRoute + `OEBPS/images/plate.png?v=ab12cd34ef56ab78")`
	loads := regexp.MustCompile(`url\s*\(\s*([^)]*)\)`)
	for _, test := range []struct {
		in   string
		want []string
	}{
		{`body{font-family:serif;line-height:1.5}h1{font-size:1.4em}`, []string{`body{font-family:serif;line-height:1.5}h1{font-size:1.4em}`}},
		{`@import url(https://evil.example.net/x.css);p{color:red}`, []string{"p{color:red}"}},
		{`@import "https://evil.example.net/x.css";`, nil},
		{`@IMPORT 'style.css';@\69mport "https://evil.example.net/x.css";@im\70ort "x";@\0069 mport "y";`, nil},
		{`body{background:url(https://evil.example.net/x.png)}`, []string{"body{background:none}"}},
		{`body{background:url('//evil.example.net/x.png')}`, nil},
		{`body{background:URL( "/api/case" )}`, nil},
		{`body{background:u\72l(https://evil.example.net/x.png)}`, nil},
		{`body{background:\75rl(https://evil.example.net/x.png)}`, nil},
		{`body{background:\000075\000072\00006c(https://evil.example.net/x.png)}`, nil},
		{`body{background:u\rl(https://evil.example.net/x.png)}`, nil},
		{`body{background:url(images/plate.png) no-repeat}`, []string{"body{background:" + plate + " no-repeat}"}},
		{`body{background:url( 'images/plate.png' )}`, []string{plate}},
		{`body{background:url(../../../../api/case)}`, nil},
		{`body{background:url(data:image/svg+xml;base64,AAAA)}`, nil},
		{`body{background:url(javascript:alert(1))}`, nil},
		{`body{background:image-set("https://evil.example.net/x.png" 1x)}`, nil},
		{`body{background:-webkit-image-set("https://evil.example.net/x.png" 1x);list-style:image("https://evil.example.net/y.png")}`, nil},
		{`body{background:IMAGE-SET("https://evil.example.net/x.png" 1x);content:src("https://evil.example.net/z")}`, nil},
		{`body{background:image\2d set("https://evil.example.net/x.png" 1x)}`, nil},
		{`body{background:url(https://evil.example.net/x.png`, nil},
		{`body{background:url("a)b");color:red}`, nil},
		{`body{background:url(/**/https://evil.example.net/x.png)}`, nil},
		{`@font-face{font-family:x;src:url(fonts/x.woff2) format("woff2"),url("https://evil.example.net/x.woff")}`, nil},
		{`p{width:expression(alert(1));behavior:url(x.htc);-moz-binding:url("https://evil.example.net/x.xml#y")}`, nil},
		{`p::before{content:"\201C";quotes:"\"" "'"}`, []string{`content:"\201C"`}},
		{`p{background:url(images/plate.png)}/* url(https://evil.example.net/c) */q{background:url(  images/plate.png  )}`, []string{plate}},
		{"p{background:url(\nhttps://evil.example.net/x.png\n)}", nil},
		{`p{color:red}\`, []string{"p{color:red}"}},
		{`@charset "utf-7";@namespace url(https://evil.example.net/ns);p{color:red}`, []string{"p{color:red}"}},
	} {
		out := string(sanitiseStylesheet([]byte(test.in), testAddress))
		seen := asABrowserReadsCSS(out)
		for _, danger := range []string{"@import", "image-set(", "image(", "src(", "expression(", "javascript", "data:", "/api/case", "cross-fade(", "element("} {
			if strings.Contains(seen, danger) {
				t.Errorf("%q let %q through: %s", test.in, danger, out)
			}
		}
		for _, load := range loads.FindAllStringSubmatch(seen, -1) {
			if address := strings.Trim(strings.TrimSpace(load[1]), `"`); !strings.HasPrefix(address, testFileRoute) {
				t.Errorf("%q fetches %q: %s", test.in, address, out)
			}
		}
		for _, want := range test.want {
			if !strings.Contains(out, want) {
				t.Errorf("%q lost %q: %s", test.in, want, out)
			}
		}
	}
	if big := sanitiseStylesheet([]byte("p{color:red}"+strings.Repeat(" ", readStyleLimit)), testAddress); len(big) != 0 {
		t.Errorf("a stylesheet over the limit was passed on, %d bytes", len(big))
	}
}
