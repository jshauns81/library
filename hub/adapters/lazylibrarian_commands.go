package adapters

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"regexp"
	"strings"
)

// LazyAuthor is one entry of LazyLibrarian's author index.
type LazyAuthor struct {
	ID     string `json:"AuthorID"`
	Name   string `json:"AuthorName"`
	Status string `json:"Status"`
}

// Paused reports whether LazyLibrarian leaves the author's new Books alone.
func (a LazyAuthor) Paused() bool { return strings.EqualFold(strings.TrimSpace(a.Status), "Paused") }

// DownloadAttempt is one entry of LazyLibrarian's download history.
type DownloadAttempt struct {
	BookID, Format, Status string
}

// Found reports whether LazyLibrarian accepted a search result for the attempt.
func (a DownloadAttempt) Found() bool { return a.Status == "snatched" || a.Status == "processed" }

// SourceResult is one search result as the download source lists it.
type SourceResult struct {
	Title    string
	Provider string
	// Size is the size the source reports, as text. Providers send it as a
	// number or as a string.
	Size string
}

func (r *SourceResult) UnmarshalJSON(data []byte) error {
	var raw struct {
		Title    string          `json:"title"`
		Provider string          `json:"provider"`
		Size     json.RawMessage `json:"size"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	size := strings.TrimSpace(strings.Trim(string(raw.Size), `"`))
	if size == "null" {
		size = ""
	}
	*r = SourceResult{Title: raw.Title, Provider: raw.Provider, Size: size}
	return nil
}

// AuthorRecord is what LazyLibrarian's information source knows about an
// author name. It is empty when the source knows nothing or the reply could
// not be read.
type AuthorRecord struct {
	ID, Link string
}

// Slug returns the last path segment of the author's page address.
func (r AuthorRecord) Slug() string {
	link, _, _ := strings.Cut(strings.TrimSpace(r.Link), "?")
	link, _, _ = strings.Cut(link, "#")
	link = strings.TrimRight(link, "/")
	return strings.ToLower(link[strings.LastIndexByte(link, '/')+1:])
}

func lazyKind(format string) string {
	switch format {
	case "ebook":
		return "eBook"
	case "audiobook":
		return "AudioBook"
	}
	return ""
}

// lazyText decodes a reply that may be plain text or a JSON string.
func lazyText(body []byte) string {
	var text string
	if json.Unmarshal(body, &text) != nil {
		text = string(body)
	}
	return strings.TrimSpace(text)
}

func (l *LazyLibrarian) command(ctx context.Context, command string, params url.Values) ([]byte, error) {
	if l.key == "" {
		return nil, Failure{Code: "missing_credentials"}
	}
	ctx, cancel := context.WithTimeout(ctx, l.timeout)
	defer cancel()
	return l.request(ctx, http.MethodGet, l.apiPath(command, params), "", nil)
}

// confirm runs a write command for one Format of one Book and requires the
// reply LazyLibrarian sends on success.
func (l *LazyLibrarian) confirm(ctx context.Context, command, id, format string) error {
	kind := lazyKind(format)
	if kind == "" || id == "" {
		return Failure{Code: "invalid_request"}
	}
	body, err := l.command(ctx, command, url.Values{"id": {id}, "type": {kind}})
	if err != nil {
		return err
	}
	if lazyText(body) != "OK" {
		return Failure{Code: "command_rejected"}
	}
	return nil
}

// AddBook adds a Book LazyLibrarian does not know yet by its catalogue ID.
// LazyLibrarian must use Hardcover as its book source for a Hardcover ID.
// LazyLibrarian adds the Book in the background and its reply says nothing
// about the result, so the caller's Queue is what confirms the Book exists.
func (l *LazyLibrarian) AddBook(ctx context.Context, id string) error {
	if id == "" {
		return Failure{Code: "invalid_request"}
	}
	_, err := l.command(ctx, "addBook", url.Values{"id": {id}})
	return err
}

// Queue marks one Format of a Book as Wanted.
func (l *LazyLibrarian) Queue(ctx context.Context, id, format string) error {
	return l.confirm(ctx, "queueBook", id, format)
}

// Unqueue marks one Format of a Book as Skipped, so LazyLibrarian stops looking for it.
func (l *LazyLibrarian) Unqueue(ctx context.Context, id, format string) error {
	return l.confirm(ctx, "unqueueBook", id, format)
}

// SearchBook starts a search for one Format of a Book.
func (l *LazyLibrarian) SearchBook(ctx context.Context, id, format string) error {
	return l.confirm(ctx, "searchBook", id, format)
}

// MoveBook files a Book under another author.
func (l *LazyLibrarian) MoveBook(ctx context.Context, id, authorID string) error {
	if id == "" || authorID == "" {
		return Failure{Code: "invalid_request"}
	}
	body, err := l.command(ctx, "moveBook", url.Values{"id": {id}, "toid": {authorID}})
	if err != nil {
		return err
	}
	if !strings.HasPrefix(lazyText(body), "Moved book") {
		return Failure{Code: "command_rejected"}
	}
	return nil
}

// AddAuthor adds an author without Books. It returns the author's ID and
// whether LazyLibrarian created the record: false means the name resolved to
// an author it already had, which the caller must leave as it is.
// LazyLibrarian adds authors as active, so the caller must pause a new one.
func (l *LazyLibrarian) AddAuthor(ctx context.Context, name string) (id string, created bool, err error) {
	if strings.TrimSpace(name) == "" {
		return "", false, Failure{Code: "invalid_request"}
	}
	body, err := l.command(ctx, "addAuthor", url.Values{"name": {name}})
	if err != nil {
		return "", false, err
	}
	// The reply is [name, id, new].
	var reply []any
	if json.Unmarshal(body, &reply) != nil || len(reply) < 3 {
		return "", false, Failure{Code: "command_rejected"}
	}
	id, _ = reply[1].(string)
	created, flagged := reply[2].(bool)
	if strings.TrimSpace(id) == "" || !flagged {
		return "", false, Failure{Code: "command_rejected"}
	}
	return id, created, nil
}

var (
	pythonAuthorID   = regexp.MustCompile(`['"]authorid['"]\s*:\s*(?:'([^']*)'|"([^"]*)")`)
	pythonAuthorLink = regexp.MustCompile(`['"]authorlink['"]\s*:\s*(?:'([^']*)'|"([^"]*)")`)
)

// FindAuthor asks LazyLibrarian's information source for the author with a
// name. The reply is an object, sent as JSON or as the text of a Python
// dictionary. A reply that cannot be read gives an empty record: the caller
// then has no confirmation that the author exists.
func (l *LazyLibrarian) FindAuthor(ctx context.Context, name string) (AuthorRecord, error) {
	if strings.TrimSpace(name) == "" {
		return AuthorRecord{}, Failure{Code: "invalid_request"}
	}
	body, err := l.command(ctx, "findAuthorID", url.Values{"name": {name}})
	if err != nil {
		return AuthorRecord{}, err
	}
	text := string(body)
	var quoted string
	if json.Unmarshal(body, &quoted) == nil {
		text = quoted
	}
	var object map[string]any
	if json.Unmarshal([]byte(text), &object) == nil {
		id, _ := object["authorid"].(string)
		link, _ := object["authorlink"].(string)
		return AuthorRecord{ID: strings.TrimSpace(id), Link: strings.TrimSpace(link)}, nil
	}
	// Only text shaped like a dictionary is searched for the two fields.
	text = strings.TrimSpace(text)
	if !strings.HasPrefix(text, "{") || !strings.HasSuffix(text, "}") {
		return AuthorRecord{}, nil
	}
	field := func(pattern *regexp.Regexp) string {
		found := pattern.FindStringSubmatch(text)
		if found == nil {
			return ""
		}
		return strings.TrimSpace(found[1] + found[2])
	}
	return AuthorRecord{ID: field(pythonAuthorID), Link: field(pythonAuthorLink)}, nil
}

// PauseAuthor stops LazyLibrarian wanting the author's newly found Books.
func (l *LazyLibrarian) PauseAuthor(ctx context.Context, id string) error {
	if id == "" {
		return Failure{Code: "invalid_request"}
	}
	body, err := l.command(ctx, "pauseAuthor", url.Values{"id": {id}})
	if err != nil {
		return err
	}
	if lazyText(body) != "OK" {
		return Failure{Code: "command_rejected"}
	}
	return nil
}

// Authors lists LazyLibrarian's author index.
func (l *LazyLibrarian) Authors(ctx context.Context) ([]LazyAuthor, error) {
	body, err := l.command(ctx, "getIndex", nil)
	if err != nil {
		return nil, err
	}
	var authors []LazyAuthor
	if json.Unmarshal(body, &authors) != nil || authors == nil {
		return nil, invalidResponse()
	}
	return authors, nil
}

// WantedAuthors maps each Wanted ebook to the author it is filed under.
func (l *LazyLibrarian) WantedAuthors(ctx context.Context) (map[string]string, error) {
	body, err := l.command(ctx, "getWanted", nil)
	if err != nil {
		return nil, err
	}
	var books []struct {
		ID     string `json:"BookID"`
		Author string `json:"AuthorID"`
	}
	if json.Unmarshal(body, &books) != nil || books == nil {
		return nil, invalidResponse()
	}
	authors := make(map[string]string, len(books))
	for _, book := range books {
		if book.ID != "" && book.Author != "" {
			authors[book.ID] = book.Author
		}
	}
	return authors, nil
}

// history reads the download history as LazyLibrarian sends it.
func (l *LazyLibrarian) history(ctx context.Context) ([]downloadAttempt, error) {
	body, err := l.command(ctx, "getHistory", nil)
	if err != nil {
		return nil, err
	}
	var history []downloadAttempt
	if json.Unmarshal(body, &history) != nil || history == nil {
		return nil, invalidResponse()
	}
	return history, nil
}

// Attempts lists the download history with Formats and statuses in lower case.
func (l *LazyLibrarian) Attempts(ctx context.Context) ([]DownloadAttempt, error) {
	history, err := l.history(ctx)
	if err != nil {
		return nil, err
	}
	attempts := make([]DownloadAttempt, 0, len(history))
	for _, attempt := range history {
		format := strings.ToLower(strings.TrimSpace(attempt.AuxInfo))
		if attempt.BookID == "" || (format != "ebook" && format != "audiobook") {
			continue
		}
		attempts = append(attempts, DownloadAttempt{BookID: attempt.BookID, Format: format,
			Status: strings.ToLower(strings.TrimSpace(attempt.Status))})
	}
	return attempts, nil
}

// SearchSource asks the download source how it lists a Book.
func (l *LazyLibrarian) SearchSource(ctx context.Context, title string) ([]SourceResult, error) {
	if strings.TrimSpace(title) == "" {
		return nil, Failure{Code: "invalid_request"}
	}
	body, err := l.command(ctx, "searchItem", url.Values{"item": {title}, "cat": {"book"}})
	if err != nil {
		return nil, err
	}
	var results []SourceResult
	if json.Unmarshal(body, &results) != nil {
		return nil, invalidResponse()
	}
	return results, nil
}
