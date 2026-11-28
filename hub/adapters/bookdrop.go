package adapters

import (
	"context"
	"net/url"
	"strconv"
	"time"

	"github.com/jshauns81/library/hub/match"
)

type BookdropFile struct {
	FileName  string
	CreatedAt time.Time
	Metadata  []CatalogBook
}

type bookdropMetadata struct {
	Title           string   `json:"title"`
	Authors         []string `json:"authors"`
	ISBN10          string   `json:"isbn10"`
	ISBN13          string   `json:"isbn13"`
	HardcoverBookID string   `json:"hardcoverBookId"`
}

func (g *Grimmory) BookdropPendingCount(ctx context.Context) (int, error) {
	if g.username == "" || g.password == "" {
		return 0, Failure{Code: "missing_credentials"}
	}
	ctx, cancel := context.WithTimeout(ctx, g.timeout)
	defer cancel()
	var notification struct {
		PendingCount *int `json:"pendingCount"`
	}
	if err := g.get(ctx, "/api/v1/bookdrop/notification", &notification); err != nil {
		return 0, err
	}
	if notification.PendingCount == nil || *notification.PendingCount < 0 {
		return 0, invalidResponse()
	}
	return *notification.PendingCount, nil
}

func (g *Grimmory) PendingBookdrop(ctx context.Context) ([]BookdropFile, error) {
	if g.username == "" || g.password == "" {
		return nil, Failure{Code: "missing_credentials"}
	}
	ctx, cancel := context.WithTimeout(ctx, g.timeout)
	defer cancel()
	var files []BookdropFile
	const size = 50
	for number := 0; ; number++ {
		query := url.Values{"status": {"pending"}, "size": {strconv.Itoa(size)},
			"page": {strconv.Itoa(number)}, "sort": {"id,asc"}}
		var page struct {
			Content []struct {
				Status    string           `json:"status"`
				FileName  string           `json:"fileName"`
				CreatedAt time.Time        `json:"createdAt"`
				Original  bookdropMetadata `json:"originalMetadata"`
				Fetched   bookdropMetadata `json:"fetchedMetadata"`
			} `json:"content"`
			Page *struct {
				TotalPages *int `json:"totalPages"`
			} `json:"page"`
		}
		if err := g.get(ctx, "/api/v1/bookdrop/files?"+query.Encode(), &page); err != nil {
			return nil, err
		}
		if page.Content == nil || page.Page == nil || page.Page.TotalPages == nil || *page.Page.TotalPages < 0 {
			return nil, invalidResponse()
		}
		for _, entry := range page.Content {
			if entry.Status != "PENDING_REVIEW" {
				continue
			}
			file := BookdropFile{FileName: entry.FileName, CreatedAt: entry.CreatedAt}
			for _, metadata := range []bookdropMetadata{entry.Original, entry.Fetched} {
				file.Metadata = append(file.Metadata, CatalogBook{Title: metadata.Title, Authors: metadata.Authors,
					ISBNs: []string{metadata.ISBN10, metadata.ISBN13}, HardcoverID: match.HardcoverID(metadata.HardcoverBookID)})
			}
			files = append(files, file)
		}
		if len(page.Content) == 0 || number+1 >= *page.Page.TotalPages {
			return files, nil
		}
	}
}
