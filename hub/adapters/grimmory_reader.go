package adapters

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
)

// The hub opens an ebook as the Reader (ADR 0020). It signs in to Grimmory
// with the login it keeps sealed for them, so Grimmory applies the Reader's
// own library access and keeps their own place. Grimmory unpacks an EPUB
// itself; the hub never opens the file.

// GrimmoryReader calls Grimmory as one Reader, with the login the hub keeps
// sealed for them.
type GrimmoryReader struct {
	client
	username, password string
	mu                 sync.Mutex
	token              string
}

// AsReader returns a client that signs in to the same Grimmory as a Reader.
func (g *Grimmory) AsReader(username, password string) *GrimmoryReader {
	return &GrimmoryReader{client: g.client, username: username, password: password}
}

// BadCredentials is the Code of the Failure a Reader's client answers when
// Grimmory turns their login away.
const BadCredentials = "bad_credentials"

var grimmoryRecord = regexp.MustCompile(`^[0-9]{1,12}$`)

// GrimmoryRecord reports whether text can be the id of a Book in Grimmory.
func GrimmoryRecord(text string) bool { return grimmoryRecord.MatchString(text) }

// readSession returns the token Grimmory gave this Reader at sign-in,
// signing in when there is none or when stale, the one Grimmory just
// refused, is still the one held.
func (r *GrimmoryReader) readSession(ctx context.Context, stale string) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.token != "" && r.token != stale {
		return r.token, nil
	}
	r.token = ""
	if r.username == "" || r.password == "" {
		return "", Failure{Code: BadCredentials, Status: http.StatusUnauthorized}
	}
	body, err := json.Marshal(map[string]string{"username": r.username, "password": r.password})
	if err != nil {
		return "", Failure{Code: "invalid_request"}
	}
	var login struct {
		Token string `json:"accessToken"`
	}
	err = r.json(ctx, http.MethodPost, "/api/v1/auth/login", "", body, &login)
	if statusIs(err, http.StatusUnauthorized) || statusIs(err, http.StatusForbidden) || statusIs(err, http.StatusBadRequest) {
		return "", Failure{Code: BadCredentials, Status: http.StatusUnauthorized}
	}
	if err != nil {
		return "", err
	}
	if login.Token == "" {
		return "", invalidResponse()
	}
	r.token = login.Token
	return r.token, nil
}

// readCall sends one request as the Reader, signing in again once when
// Grimmory no longer knows the session.
func (r *GrimmoryReader) readCall(ctx context.Context, method, path string, body []byte, accept string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()
	headers := http.Header{"Accept": {accept}}
	token, err := r.readSession(ctx, "")
	if err != nil {
		return nil, err
	}
	answer, err := r.requestWithHeaders(ctx, method, path, token, body, headers)
	if !statusIs(err, http.StatusUnauthorized) {
		return answer, err
	}
	if token, err = r.readSession(ctx, token); err != nil {
		return nil, err
	}
	return r.requestWithHeaders(ctx, method, path, token, body, headers)
}

func (r *GrimmoryReader) readJSON(ctx context.Context, path string, dst any) error {
	answer, err := r.readCall(ctx, http.MethodGet, path, nil, "application/json")
	if err != nil {
		return err
	}
	if json.Unmarshal(answer, dst) != nil {
		return invalidResponse()
	}
	return nil
}

func notFound() error { return Failure{Code: "http_error", Status: http.StatusNotFound} }

// GrimmoryBook is one Book as its Reader may open it. Type is the kind of
// file Grimmory holds first, in capitals: EPUB, PDF and so on.
type GrimmoryBook struct {
	ID, Title, Author, Type string
}

// Book returns a Book's title and the kind of file it is. Grimmory answers
// 403 for a Book outside the Reader's libraries.
func (r *GrimmoryReader) Book(ctx context.Context, id string) (GrimmoryBook, error) {
	if !GrimmoryRecord(id) {
		return GrimmoryBook{}, notFound()
	}
	var detail struct {
		ID       json.Number `json:"id"`
		Title    string      `json:"title"`
		Metadata struct {
			Title   string   `json:"title"`
			Authors []string `json:"authors"`
		} `json:"metadata"`
		PrimaryFile *struct {
			Type string `json:"bookType"`
		} `json:"primaryFile"`
	}
	if err := r.readJSON(ctx, "/api/v1/books/"+id, &detail); err != nil {
		return GrimmoryBook{}, err
	}
	if detail.ID.String() != id {
		return GrimmoryBook{}, invalidResponse()
	}
	book := GrimmoryBook{ID: id, Title: detail.Metadata.Title, Author: strings.Join(detail.Metadata.Authors, ", ")}
	if book.Title == "" {
		book.Title = detail.Title
	}
	if detail.PrimaryFile != nil {
		book.Type = strings.ToUpper(strings.TrimSpace(detail.PrimaryFile.Type))
	}
	return book, nil
}

// EPUBFile is one file inside an EPUB, named as the EPUB names it.
type EPUBFile struct {
	Href, Type string
	Size       int64
}

// EPUBEntry is one line of an EPUB's contents list. Href may end in a
// fragment, "#place", within the file.
type EPUBEntry struct {
	Label, Href string
	Depth       int
}

// GrimmoryEPUB is an EPUB as Grimmory unpacks it: its files, the reading
// order of its chapters, and its contents list laid flat.
type GrimmoryEPUB struct {
	Spine    []string
	Files    []EPUBFile
	Contents []EPUBEntry
}

// The most an EPUB may hold before the hub takes Grimmory's answer for a mistake.
const (
	epubFilesLimit    = 5000
	epubContentsLimit = 2000
	epubDepthLimit    = 6
)

// validEPUBHref reports whether a name can be a file inside an EPUB: a
// relative path that climbs nowhere.
func validEPUBHref(href string) bool {
	if href == "" || len(href) > 1024 || strings.HasPrefix(href, "/") || strings.ContainsAny(href, "\\?#") {
		return false
	}
	for _, part := range strings.Split(href, "/") {
		if part == "" || part == "." || part == ".." {
			return false
		}
	}
	return !strings.ContainsFunc(href, func(c rune) bool { return c < ' ' || c == 0x7f })
}

type grimmoryContents struct {
	Label    string             `json:"label"`
	Href     *string            `json:"href"`
	Children []grimmoryContents `json:"children"`
}

// EPUB returns the files, reading order and contents list of a Book held as
// an EPUB. Grimmory answers 403 for a Book outside the Reader's libraries
// and cannot answer at all for a Book that is not an EPUB. An EPUB that
// names no chapter to read comes back with an empty Spine: the caller says
// what becomes of a Book with nothing to open.
func (r *GrimmoryReader) EPUB(ctx context.Context, id string) (GrimmoryEPUB, error) {
	if !GrimmoryRecord(id) {
		return GrimmoryEPUB{}, notFound()
	}
	var info struct {
		Spine []struct {
			Href string `json:"href"`
		} `json:"spine"`
		Manifest []struct {
			Href string  `json:"href"`
			Type string  `json:"mediaType"`
			Size float64 `json:"size"`
		} `json:"manifest"`
		Contents *grimmoryContents `json:"toc"`
	}
	if err := r.readJSON(ctx, "/api/v1/epub/"+id+"/info", &info); err != nil {
		return GrimmoryEPUB{}, err
	}
	if len(info.Manifest) == 0 || len(info.Manifest) > epubFilesLimit || len(info.Spine) > epubFilesLimit {
		return GrimmoryEPUB{}, invalidResponse()
	}
	epub := GrimmoryEPUB{}
	known := make(map[string]bool, len(info.Manifest))
	for _, file := range info.Manifest {
		if !validEPUBHref(file.Href) || file.Size < 0 || known[file.Href] {
			return GrimmoryEPUB{}, invalidResponse()
		}
		known[file.Href] = true
		epub.Files = append(epub.Files, EPUBFile{Href: file.Href, Type: strings.ToLower(strings.TrimSpace(file.Type)), Size: int64(file.Size)})
	}
	for _, chapter := range info.Spine {
		if !known[chapter.Href] {
			return GrimmoryEPUB{}, invalidResponse()
		}
		epub.Spine = append(epub.Spine, chapter.Href)
	}
	var walk func(node grimmoryContents, depth int)
	walk = func(node grimmoryContents, depth int) {
		if len(epub.Contents) >= epubContentsLimit {
			return
		}
		// the root names the list itself and leads nowhere
		if depth >= 0 && node.Href != nil {
			file, _, _ := strings.Cut(*node.Href, "#")
			if label := strings.TrimSpace(node.Label); label != "" && known[file] && len(*node.Href) <= 1024 {
				if len(label) > 300 {
					label = strings.ToValidUTF8(label[:300], "")
				}
				epub.Contents = append(epub.Contents, EPUBEntry{Label: label, Href: *node.Href, Depth: min(depth, epubDepthLimit)})
			}
		}
		if depth < 64 {
			for _, child := range node.Children {
				walk(child, depth+1)
			}
		}
	}
	if info.Contents != nil {
		walk(*info.Contents, -1)
	}
	return epub, nil
}

// File returns one file of an EPUB as Grimmory unpacks it. href is the name
// the EPUB's own list gives the file.
func (r *GrimmoryReader) File(ctx context.Context, id, href string) ([]byte, error) {
	if !GrimmoryRecord(id) || !validEPUBHref(href) {
		return nil, notFound()
	}
	parts := strings.Split(href, "/")
	for i, part := range parts {
		parts[i] = url.PathEscape(part)
	}
	return r.readCall(ctx, http.MethodGet, "/api/v1/epub/"+id+"/file/"+strings.Join(parts, "/"), nil, "*/*")
}

// GrimmoryPlace is a Reader's place in one ebook. Percent runs from 0 to 100
// through the whole Book. Href names the chapter and CFI the spot in it,
// where the reader that wrote the place said. Updated is in milliseconds
// since the epoch, and zero for a Book never opened.
type GrimmoryPlace struct {
	CFI, Href string
	Percent   float64
	Finished  bool
	Updated   int64
}

// grimmoryTime reads a time Grimmory wrote: as text, or as a count of
// seconds or milliseconds.
func grimmoryTime(raw json.RawMessage) int64 {
	var text string
	if json.Unmarshal(raw, &text) == nil {
		for _, layout := range []string{time.RFC3339Nano, "2006-01-02T15:04:05.999999999"} {
			if at, err := time.Parse(layout, text); err == nil {
				return at.UnixMilli()
			}
		}
		return 0
	}
	var count float64
	if json.Unmarshal(raw, &count) != nil || count <= 0 {
		return 0
	}
	if count < 1e11 {
		count *= 1000
	}
	return int64(count)
}

// Progress returns the Reader's place in an ebook: the later of the place a
// reader in a browser wrote and the place an e-reader synced, which carries
// a percentage alone. It is the zero value for a Book never opened.
func (r *GrimmoryReader) Progress(ctx context.Context, id string) (GrimmoryPlace, error) {
	if !GrimmoryRecord(id) {
		return GrimmoryPlace{}, notFound()
	}
	var stored struct {
		Status   string          `json:"readStatus"`
		LastRead json.RawMessage `json:"lastReadTime"`
		EPUB     *struct {
			CFI     *string         `json:"cfi"`
			Href    *string         `json:"href"`
			Percent *float64        `json:"percentage"`
			Updated json.RawMessage `json:"updatedAt"`
		} `json:"epubProgress"`
		EReader *struct {
			Percent *float64        `json:"percentage"`
			Updated json.RawMessage `json:"timestamp"`
		} `json:"koreaderProgress"`
	}
	if err := r.readJSON(ctx, "/api/v1/app/books/"+id+"/progress", &stored); err != nil {
		return GrimmoryPlace{}, err
	}
	last := grimmoryTime(stored.LastRead)
	place := GrimmoryPlace{Finished: strings.EqualFold(stored.Status, "READ")}
	if epub := stored.EPUB; epub != nil && epub.Percent != nil {
		place.Percent, place.Updated = *epub.Percent, max(grimmoryTime(epub.Updated), 0)
		if place.Updated == 0 {
			place.Updated = last
		}
		if epub.CFI != nil {
			place.CFI = *epub.CFI
		}
		if epub.Href != nil {
			place.Href = *epub.Href
		}
	}
	if synced := stored.EReader; synced != nil && synced.Percent != nil {
		at := grimmoryTime(synced.Updated)
		if at == 0 && stored.EPUB == nil {
			at = last
		}
		if at > place.Updated || (stored.EPUB == nil && place.Updated == 0) {
			place.CFI, place.Href, place.Percent, place.Updated = "", "", *synced.Percent, at
		}
	}
	place.Percent = max(0, min(place.Percent, 100))
	return place, nil
}

// SaveProgress writes the Reader's place in an ebook. Grimmory stamps the
// change itself. It also takes a place for a Book the Reader cannot open, so
// the caller asks for the Book first.
func (r *GrimmoryReader) SaveProgress(ctx context.Context, id string, place GrimmoryPlace, finishedAt time.Time) error {
	if !GrimmoryRecord(id) {
		return notFound()
	}
	fields := map[string]any{
		"bookId":       json.Number(id),
		"epubProgress": map[string]any{"cfi": place.CFI, "href": place.Href, "percentage": place.Percent},
	}
	if place.Finished {
		fields["dateFinished"] = finishedAt.UTC().Format(time.RFC3339)
	}
	body, err := json.Marshal(fields)
	if err != nil {
		return Failure{Code: "invalid_request"}
	}
	_, err = r.readCall(ctx, http.MethodPost, "/api/v1/books/progress", body, "application/json")
	return err
}
