package adapters

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
)

// What Sharing reads and writes in Audiobookshelf with the hub's own admin
// key: where each Book is filed and the tags that open it to a Reader on the
// tag allow-list (the sharing trial, "the tag allow-list").

// absCopyPage is how many Books one request lists or changes.
const absCopyPage = 200

// ABSCopy is one Book as Audiobookshelf files it: its library, its folder
// inside the library and the tags it carries.
type ABSCopy struct {
	ID, Library, Folder string
	Tags                []string
	Title, Author       string
	// Explicit is Audiobookshelf's own mark: it hides such a Book from a
	// user who is not shown explicit Books, whatever tags the Book carries.
	Explicit bool
}

// LibraryCopies lists every Book of one library.
func (a *Audiobookshelf) LibraryCopies(ctx context.Context, library string) ([]ABSCopy, error) {
	if !validABSID(library) {
		return nil, Failure{Code: "invalid_request"}
	}
	copies := []ABSCopy{}
	for page := 0; ; page++ {
		var listed struct {
			Total   *int `json:"total"`
			Results []struct {
				ID      string `json:"id"`
				Library string `json:"libraryId"`
				Folder  string `json:"relPath"`
				Media   struct {
					Tags     []string `json:"tags"`
					Metadata struct {
						Title    string `json:"title"`
						Author   string `json:"authorName"`
						Explicit bool   `json:"explicit"`
					} `json:"metadata"`
				} `json:"media"`
			} `json:"results"`
		}
		err := func() error {
			ctx, cancel := context.WithTimeout(ctx, a.timeout)
			defer cancel()
			query := "?minified=1&limit=" + strconv.Itoa(absCopyPage) + "&page=" + strconv.Itoa(page)
			return a.json(ctx, http.MethodGet, "/api/libraries/"+library+"/items"+query, a.token, nil, &listed)
		}()
		if err != nil {
			return nil, err
		}
		if listed.Total == nil || *listed.Total < 0 || listed.Results == nil {
			return nil, invalidResponse()
		}
		for _, entry := range listed.Results {
			// A Book filed under another library than the one asked for is not this library's.
			if !validABSID(entry.ID) || entry.Library != library {
				return nil, invalidResponse()
			}
			tags := entry.Media.Tags
			if tags == nil {
				tags = []string{}
			}
			copies = append(copies, ABSCopy{ID: entry.ID, Library: entry.Library, Folder: entry.Folder, Tags: tags,
				Title: entry.Media.Metadata.Title, Author: entry.Media.Metadata.Author, Explicit: entry.Media.Metadata.Explicit})
		}
		if len(listed.Results) < absCopyPage || len(copies) >= *listed.Total {
			return copies, nil
		}
	}
}

// ABSTags is the whole list of tags one Book is to carry.
type ABSTags struct {
	ID   string
	Tags []string
}

// TagItems sets the tags of Books. Audiobookshelf replaces a Book's list
// with the one sent, so each list must hold the tags the Book keeps as well
// as the ones it gains.
func (a *Audiobookshelf) TagItems(ctx context.Context, items []ABSTags) error {
	type update struct {
		ID      string `json:"id"`
		Payload struct {
			Tags []string `json:"tags"`
		} `json:"mediaPayload"`
	}
	for start := 0; start < len(items); start += absCopyPage {
		batch := make([]update, 0, absCopyPage)
		for _, item := range items[start:min(start+absCopyPage, len(items))] {
			if !validABSID(item.ID) {
				return Failure{Code: "invalid_request"}
			}
			entry := update{ID: item.ID}
			if entry.Payload.Tags = item.Tags; entry.Payload.Tags == nil {
				entry.Payload.Tags = []string{}
			}
			batch = append(batch, entry)
		}
		body, err := json.Marshal(batch)
		if err != nil {
			return Failure{Code: "invalid_request"}
		}
		err = func() error {
			ctx, cancel := context.WithTimeout(ctx, a.timeout)
			defer cancel()
			_, err := a.request(ctx, http.MethodPost, "/api/items/batch/update", a.token, body)
			return err
		}()
		if err != nil {
			return err
		}
	}
	return nil
}
