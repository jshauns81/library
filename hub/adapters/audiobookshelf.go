package adapters

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
)

type Audiobookshelf struct {
	client
	token string
}

func NewAudiobookshelf(base, token string, timeout time.Duration) (*Audiobookshelf, error) {
	c, err := newClient(base, timeout)
	return &Audiobookshelf{client: c, token: token}, err
}

type absItem struct {
	ID      string `json:"id"`
	AddedAt int64  `json:"addedAt"`
	Missing bool   `json:"isMissing"`
	Invalid bool   `json:"isInvalid"`
	Media   struct {
		Duration    float64 `json:"duration"`
		NumTracks   int     `json:"numTracks"`
		EbookFormat string  `json:"ebookFormat"`
		Metadata    struct {
			Title      string `json:"title"`
			AuthorName string `json:"authorName"`
			SeriesName string `json:"seriesName"`
			Series     []struct {
				Name     string `json:"name"`
				Sequence string `json:"sequence"`
			} `json:"series"`
			ISBN      string          `json:"isbn"`
			ASIN      string          `json:"asin"`
			Hardcover json.RawMessage `json:"hardcoverId"`
		} `json:"metadata"`
	} `json:"media"`
}

func (a *Audiobookshelf) Fetch(ctx context.Context) (Data, error) {
	if a.token == "" {
		return Data{}, Failure{Code: "missing_credentials"}
	}
	ctx, cancel := context.WithTimeout(ctx, a.timeout)
	defer cancel()

	recent, counts, err := a.libraryItems(ctx)
	if err != nil {
		return Data{}, err
	}
	readers, err := a.readers(ctx)
	if err != nil {
		return Data{}, err
	}
	return Data{Counts: counts, Recent: recent, Readers: readers}, nil
}

type absLibrary struct {
	ID        string `json:"id"`
	MediaType string `json:"mediaType"`
}

func (a *Audiobookshelf) libraries(ctx context.Context) ([]absLibrary, error) {
	var catalog struct {
		Libraries []absLibrary `json:"libraries"`
	}
	if err := a.json(ctx, http.MethodGet, "/api/libraries", a.token, nil, &catalog); err != nil {
		return nil, err
	}
	if catalog.Libraries == nil {
		return nil, invalidResponse()
	}
	for _, library := range catalog.Libraries {
		if !validABSID(library.ID) {
			return nil, invalidResponse()
		}
	}
	return catalog.Libraries, nil
}

func (a *Audiobookshelf) libraryItems(ctx context.Context) ([]Item, []Count, error) {
	libraries, err := a.libraries(ctx)
	if err != nil {
		return nil, nil, err
	}
	var recent []Item
	bookCount, podcastCount := 0, 0
	var hasPodcasts bool
	for _, library := range libraries {
		var items struct {
			Total   *int      `json:"total"`
			Results []absItem `json:"results"`
		}
		query := "?limit=" + strconv.Itoa(RecentLimit) + "&sort=addedAt&desc=1&minified=1"
		if library.MediaType != "book" {
			query = "?limit=1&minified=1"
		}
		if err := a.json(ctx, http.MethodGet, "/api/libraries/"+library.ID+"/items"+query, a.token, nil, &items); err != nil {
			return nil, nil, err
		}
		if items.Total == nil || *items.Total < 0 || items.Results == nil {
			return nil, nil, invalidResponse()
		}
		switch library.MediaType {
		case "podcast":
			hasPodcasts = true
			podcastCount += *items.Total
		case "book":
			bookCount += *items.Total
			for _, entry := range items.Results {
				if !validABSID(entry.ID) || entry.Media.Metadata.Title == "" {
					continue
				}
				kind := "Audiobook"
				if entry.Media.NumTracks == 0 && entry.Media.EbookFormat != "" {
					kind = "Ebook"
				}
				recent = append(recent, Item{
					ID: entry.ID, Title: entry.Media.Metadata.Title, Author: entry.Media.Metadata.AuthorName,
					Kind: kind, Time: time.UnixMilli(entry.AddedAt).UTC(), Library: library.ID,
				})
			}
		}
	}
	// Every library keeps its newest Books: which of them one Reader is shown
	// depends on the libraries that Reader's account can open.
	sortItems(recent)
	counts := []Count{{Label: "Books", Value: bookCount}}
	if hasPodcasts {
		counts = append(counts, Count{Label: "Podcasts", Value: podcastCount})
	}
	return recent, counts, nil
}

type absProgress struct {
	LibraryItemID string  `json:"libraryItemId"`
	EpisodeID     string  `json:"episodeId"`
	MediaItemType string  `json:"mediaItemType"`
	DisplayTitle  string  `json:"displayTitle"`
	Progress      float64 `json:"progress"`
	EbookProgress float64 `json:"ebookProgress"`
	Finished      bool    `json:"isFinished"`
	Hidden        bool    `json:"hideFromContinueListening"`
	StartedAt     int64   `json:"startedAt"`
	LastUpdate    int64   `json:"lastUpdate"`
}

func (a *Audiobookshelf) readers(ctx context.Context) ([]Reader, error) {
	var accounts struct {
		Users []struct {
			ID       string `json:"id"`
			Username string `json:"username"`
			Email    string `json:"email"`
			Active   bool   `json:"isActive"`
			Locked   bool   `json:"isLocked"`
			// What Audiobookshelf itself checks before it opens a library.
			Permissions struct {
				AllLibraries bool `json:"accessAllLibraries"`
			} `json:"permissions"`
			Libraries []string `json:"librariesAccessible"`
		} `json:"users"`
	}
	if err := a.json(ctx, http.MethodGet, "/api/users", a.token, nil, &accounts); err != nil {
		return nil, err
	}
	if accounts.Users == nil {
		return nil, invalidResponse()
	}
	readers := make([]Reader, 0, len(accounts.Users))
	for _, user := range accounts.Users {
		if !user.Active || user.Locked {
			continue
		}
		if !validABSID(user.ID) || user.Username == "" {
			return nil, invalidResponse()
		}
		var detail struct {
			MediaProgress []absProgress `json:"mediaProgress"`
		}
		if err := a.json(ctx, http.MethodGet, "/api/users/"+user.ID, a.token, nil, &detail); err != nil {
			// The account may have been removed between the two requests.
			if statusIs(err, http.StatusNotFound) {
				continue
			}
			return nil, err
		}
		if detail.MediaProgress == nil {
			return nil, invalidResponse()
		}
		reader := Reader{Username: user.Username, Email: user.Email, SeriesProgress: make(map[string]ReadPosition),
			AllLibraries: user.Permissions.AllLibraries}
		for _, library := range user.Libraries {
			if validABSID(library) {
				reader.Libraries = append(reader.Libraries, library)
			}
		}
		for _, progress := range detail.MediaProgress {
			if progress.EpisodeID != "" || progress.MediaItemType != "book" || !validABSID(progress.LibraryItemID) {
				continue
			}
			fraction := max(progress.Progress, progress.EbookProgress)
			if progress.Finished || fraction > 0 {
				position := reader.SeriesProgress[progress.LibraryItemID]
				position.Fraction = max(position.Fraction, fraction)
				position.Finished = position.Finished || progress.Finished
				if progress.LastUpdate > 0 {
					at := time.UnixMilli(progress.LastUpdate).UTC()
					if at.After(position.At) {
						position.At = at
					}
				}
				if progress.StartedAt > 0 {
					since := time.UnixMilli(progress.StartedAt).UTC()
					if position.Since.IsZero() || since.Before(position.Since) {
						position.Since = since
					}
				}
				reader.SeriesProgress[progress.LibraryItemID] = position
			}
			if progress.Finished || progress.Hidden || progress.DisplayTitle == "" {
				continue
			}
			appendProgress := func(kind string, fraction float64) {
				if fraction > 0 && fraction < 1 {
					reader.Items = append(reader.Items, Item{
						ID: progress.LibraryItemID, Title: progress.DisplayTitle, Kind: kind,
						Time: reader.SeriesProgress[progress.LibraryItemID].At, Progress: &fraction,
					})
				}
			}
			appendProgress("Audiobook", progress.Progress)
			appendProgress("Ebook", progress.EbookProgress)
		}
		sortItems(reader.Items)
		readers = append(readers, reader)
	}
	return readers, nil
}

func validABSID(id string) bool {
	return id != "" && !strings.ContainsFunc(id, func(c rune) bool {
		return !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_')
	})
}

func sortItems(items []Item) {
	slices.SortStableFunc(items, func(a, b Item) int { return b.Time.Compare(a.Time) })
}
