package adapters

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

type Syncthing struct {
	client
	key     string
	folders []string
}

// FolderTransfer holds transient observations from the receiving Syncthing device.
type FolderTransfer struct {
	Folder string
	Paths  []string
}

func NewSyncthing(base, key, folders string, timeout time.Duration) (*Syncthing, error) {
	c, err := newClient(base, timeout)
	if err != nil {
		return nil, err
	}
	s := &Syncthing{client: c, key: strings.TrimSpace(key)}
	seen := make(map[string]bool)
	for raw := range strings.SplitSeq(folders, ",") {
		if folder := strings.TrimSpace(raw); folder != "" && !seen[folder] {
			s.folders = append(s.folders, folder)
			seen[folder] = true
		}
	}
	if s.key == "" || len(s.folders) == 0 {
		return nil, Failure{Code: "missing_credentials_or_folders"}
	}
	return s, nil
}

func (s *Syncthing) Transfers(ctx context.Context) ([]FolderTransfer, error) {
	var transfers []FolderTransfer
	var failures []error
	for _, folder := range s.folders {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		transfer, syncing, err := s.transfer(ctx, folder)
		if err != nil {
			failures = append(failures, err)
		}
		if syncing {
			transfers = append(transfers, transfer)
		}
	}
	return transfers, errors.Join(failures...)
}

func (s *Syncthing) transfer(ctx context.Context, folder string) (FolderTransfer, bool, error) {
	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	query := url.Values{"folder": {folder}}
	var status struct {
		State string `json:"state"`
	}
	if err := s.get(ctx, "/rest/db/status?"+query.Encode(), &status); err != nil {
		return FolderTransfer{}, false, err
	}
	if status.State == "" {
		return FolderTransfer{}, false, invalidResponse()
	}
	if status.State != "syncing" {
		return FolderTransfer{}, false, nil
	}

	transfer := FolderTransfer{Folder: folder}
	const size = 100
	query.Set("perpage", strconv.Itoa(size))
	for number := 1; ; number++ {
		query.Set("page", strconv.Itoa(number))
		var page struct {
			Progress []struct {
				Name string `json:"name"`
			} `json:"progress"`
		}
		if err := s.get(ctx, "/rest/db/need?"+query.Encode(), &page); err != nil {
			return FolderTransfer{Folder: folder}, true, err
		}
		for _, file := range page.Progress {
			transfer.Paths = append(transfer.Paths, file.Name)
		}
		if len(page.Progress) < size {
			return transfer, true, nil
		}
	}
}

func (s *Syncthing) get(ctx context.Context, path string, dst any) error {
	body, err := s.requestWithHeaders(ctx, http.MethodGet, path, "", nil, http.Header{"X-Api-Key": {s.key}})
	if err != nil {
		return err
	}
	if err := json.Unmarshal(body, dst); err != nil {
		return invalidResponse()
	}
	return nil
}
