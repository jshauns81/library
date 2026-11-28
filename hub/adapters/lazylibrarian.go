package adapters

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"time"
)

type LazyLibrarian struct {
	client
	key string
}

// WantedBook records the current LazyLibrarian evidence for one Format.
type WantedBook struct {
	Book   CatalogBook
	Format string
	State  string
	Failed bool
}

func NewLazyLibrarian(base, key string, timeout time.Duration) (*LazyLibrarian, error) {
	c, err := newClient(base, timeout)
	return &LazyLibrarian{client: c, key: key}, err
}

func (l *LazyLibrarian) Fetch(ctx context.Context) (Data, error) {
	if l.key == "" {
		return Data{}, Failure{Code: "missing_credentials"}
	}
	ctx, cancel := context.WithTimeout(ctx, l.timeout)
	defer cancel()

	var data Data
	for _, state := range []string{"Wanted", "Snatched"} {
		books := make(map[string]struct{})
		// The upstream status columns track ebook and audio independently.
		for _, format := range []struct{ column, name string }{{"status", "ebook"}, {"audiostatus", "audiobook"}} {
			query := url.Values{"cmd": {"getAllBooks"}, "apikey": {l.key}, format.column: {state}}
			var entries []lazyBook
			if err := l.json(ctx, http.MethodGet, "/api?"+query.Encode(), "", nil, &entries); err != nil {
				return Data{}, err
			}
			if entries == nil {
				return Data{}, invalidResponse()
			}
			for _, entry := range entries {
				if entry.ID == "" {
					return Data{}, invalidResponse()
				}
				books[entry.ID] = struct{}{}
				data.WantedBooks = append(data.WantedBooks, WantedBook{
					Book: entry.catalog(""), Format: format.name, State: lazyStage(state),
				})
			}
		}
		data.Counts = append(data.Counts, Count{Label: state, Value: len(books)})
	}
	if len(data.WantedBooks) != 0 {
		l.addHistory(ctx, data.WantedBooks)
	}
	return data, nil
}

type downloadAttempt struct {
	BookID  string
	AuxInfo string
	Status  string
	NZBDate string
}

func (l *LazyLibrarian) addHistory(ctx context.Context, books []WantedBook) {
	// History is optional. A Service denying this command still has current
	// per-Format states, and no history entry is taken as evidence of failure.
	var history []downloadAttempt
	if err := l.json(ctx, http.MethodGet, l.apiPath("getHistory", "", ""), "", nil, &history); err != nil {
		return
	}
	latest := make(map[[2]string]downloadAttempt)
	for _, attempt := range history {
		format := strings.ToLower(strings.TrimSpace(attempt.AuxInfo))
		if format != "ebook" && format != "audiobook" {
			continue
		}
		key := [2]string{attempt.BookID, format}
		previous, found := latest[key]
		if !found || attempt.NZBDate > previous.NZBDate {
			latest[key] = attempt
		} else if attempt.NZBDate == previous.NZBDate && !strings.EqualFold(attempt.Status, previous.Status) {
			// The API doesn't sort equal timestamps by attempt. Keep the result unknown.
			latest[key] = downloadAttempt{NZBDate: attempt.NZBDate}
		}
	}
	for i := range books {
		book := &books[i]
		attempt := latest[[2]string{book.Book.ID, book.Format}]
		status := strings.ToLower(strings.TrimSpace(attempt.Status))
		book.Failed = book.State == "wanted" && (status == "failed" || status == "rejected")
	}
}
