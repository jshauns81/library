package adapters

import (
	"context"
	"net/http"
	"strconv"
)

// What Sharing reads and asks of Grimmory as its admin: the Books of a
// library with the file each is a record of, and a scan of one library. A
// Share library holds second records of files the household library already
// holds (ADR 0023), and the file's path is what pairs the two.

// GrimmoryCopy is one record of a Book in one library and the file it is a record of.
type GrimmoryCopy struct {
	ID, Library int
	File, Type  string
	Title       string
	Authors     []string
}

// LibraryBooks lists the records of one library.
func (g *GrimmoryAdmin) LibraryBooks(ctx context.Context, library int) ([]GrimmoryCopy, error) {
	if library <= 0 {
		return nil, Failure{Code: "invalid_request"}
	}
	var listed []struct {
		ID   int `json:"id"`
		File *struct {
			Path string `json:"filePath"`
			Type string `json:"bookType"`
		} `json:"primaryFile"`
		Metadata *struct {
			Title   string   `json:"title"`
			Authors []string `json:"authors"`
		} `json:"metadata"`
	}
	if err := g.do(ctx, http.MethodGet, "/api/v1/libraries/"+strconv.Itoa(library)+"/book", nil, &listed); err != nil {
		return nil, err
	}
	if listed == nil {
		return nil, invalidResponse()
	}
	copies := make([]GrimmoryCopy, 0, len(listed))
	for _, entry := range listed {
		if entry.ID <= 0 {
			return nil, invalidResponse()
		}
		copy := GrimmoryCopy{ID: entry.ID, Library: library}
		// A record whose file Grimmory has lost is listed without one.
		if entry.File != nil {
			copy.File, copy.Type = entry.File.Path, entry.File.Type
		}
		if entry.Metadata != nil {
			copy.Title, copy.Authors = entry.Metadata.Title, entry.Metadata.Authors
		}
		copies = append(copies, copy)
	}
	return copies, nil
}

// Refresh asks Grimmory to scan one library's folder again. It does not wait for the scan.
func (g *GrimmoryAdmin) Refresh(ctx context.Context, library int) error {
	if library <= 0 {
		return Failure{Code: "invalid_request"}
	}
	return g.do(ctx, http.MethodPut, "/api/v1/libraries/"+strconv.Itoa(library)+"/refresh", nil, nil)
}
