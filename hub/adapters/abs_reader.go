package adapters

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
)

// The hub plays an audiobook as the Reader (ADR 0020). It makes one
// Audiobookshelf key bound to the Reader's account with its own admin key,
// then calls Audiobookshelf with the Reader's key, so Audiobookshelf applies
// the Reader's own library access and keeps their own progress.

// ABSAccount is an Audiobookshelf account that can sign in.
type ABSAccount struct {
	ID, Username, Email string
}

// ABSKey is an API key as Audiobookshelf lists it. The key itself is shown
// only once, when it is made.
type ABSKey struct {
	ID, Name, Account string
}

// Accounts lists the active accounts, with the hub's own key.
func (a *Audiobookshelf) Accounts(ctx context.Context) ([]ABSAccount, error) {
	if a.token == "" {
		return nil, Failure{Code: "missing_credentials"}
	}
	ctx, cancel := context.WithTimeout(ctx, a.timeout)
	defer cancel()
	var listed struct {
		Users []struct {
			ID       string `json:"id"`
			Username string `json:"username"`
			Email    string `json:"email"`
			Active   bool   `json:"isActive"`
			Locked   bool   `json:"isLocked"`
		} `json:"users"`
	}
	if err := a.json(ctx, http.MethodGet, "/api/users", a.token, nil, &listed); err != nil {
		return nil, err
	}
	if listed.Users == nil {
		return nil, invalidResponse()
	}
	var accounts []ABSAccount
	for _, user := range listed.Users {
		if !user.Active || user.Locked {
			continue
		}
		if !validABSID(user.ID) || user.Username == "" {
			return nil, invalidResponse()
		}
		accounts = append(accounts, ABSAccount{ID: user.ID, Username: user.Username, Email: user.Email})
	}
	return accounts, nil
}

// Keys lists every API key by name and account.
func (a *Audiobookshelf) Keys(ctx context.Context) ([]ABSKey, error) {
	ctx, cancel := context.WithTimeout(ctx, a.timeout)
	defer cancel()
	var listed struct {
		Keys []struct {
			ID     string `json:"id"`
			Name   string `json:"name"`
			UserID string `json:"userId"`
		} `json:"apiKeys"`
	}
	if err := a.json(ctx, http.MethodGet, "/api/api-keys", a.token, nil, &listed); err != nil {
		return nil, err
	}
	keys := make([]ABSKey, 0, len(listed.Keys))
	for _, key := range listed.Keys {
		if !validABSID(key.ID) {
			return nil, invalidResponse()
		}
		keys = append(keys, ABSKey{ID: key.ID, Name: key.Name, Account: key.UserID})
	}
	return keys, nil
}

// MintKey makes an API key that acts as one account and never expires.
func (a *Audiobookshelf) MintKey(ctx context.Context, name, userID string) (id, key string, err error) {
	if !validABSID(userID) || name == "" {
		return "", "", Failure{Code: "invalid_request"}
	}
	ctx, cancel := context.WithTimeout(ctx, a.timeout)
	defer cancel()
	body, err := json.Marshal(map[string]any{"name": name, "userId": userID, "isActive": true})
	if err != nil {
		return "", "", Failure{Code: "invalid_request"}
	}
	var made struct {
		Key struct {
			ID     string `json:"id"`
			Key    string `json:"apiKey"`
			UserID string `json:"userId"`
		} `json:"apiKey"`
	}
	if err := a.json(ctx, http.MethodPost, "/api/api-keys", a.token, body, &made); err != nil {
		return "", "", err
	}
	if !validABSID(made.Key.ID) || made.Key.Key == "" {
		return "", "", invalidResponse()
	}
	return made.Key.ID, made.Key.Key, nil
}

// RevokeKey deletes an API key. A key that is already gone is not an error.
func (a *Audiobookshelf) RevokeKey(ctx context.Context, id string) error {
	if !validABSID(id) {
		return Failure{Code: "invalid_request"}
	}
	ctx, cancel := context.WithTimeout(ctx, a.timeout)
	defer cancel()
	_, err := a.request(ctx, http.MethodDelete, "/api/api-keys/"+id, a.token, nil)
	if statusIs(err, http.StatusNotFound) {
		return nil
	}
	return err
}

// ABSReader calls Audiobookshelf as one Reader, with that Reader's key.
type ABSReader struct {
	client
	key string
}

// AsReader returns a client that acts as the account the key belongs to.
func (a *Audiobookshelf) AsReader(key string) *ABSReader {
	return &ABSReader{client: a.client, key: key}
}

// Me returns the account the key acts as.
func (r *ABSReader) Me(ctx context.Context) (ABSAccount, error) {
	ctx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()
	var me struct {
		ID       string `json:"id"`
		Username string `json:"username"`
		Email    string `json:"email"`
	}
	if err := r.json(ctx, http.MethodGet, "/api/me", r.key, nil, &me); err != nil {
		return ABSAccount{}, err
	}
	if !validABSID(me.ID) {
		return ABSAccount{}, invalidResponse()
	}
	return ABSAccount{ID: me.ID, Username: me.Username, Email: me.Email}, nil
}

// ABSBook is one audiobook as its Reader may play it.
type ABSBook struct {
	ID, Title, Author string
	Duration          float64
	Chapters          []ABSChapter
	Files             []ABSFile
}

type ABSChapter struct {
	Start, End float64
	Title      string
}

// ABSFile is one audio file of an audiobook, in playing order.
type ABSFile struct {
	Ino, Mime, Codec string
	Size, ModifiedMs int64
	Duration         float64
	Index            int
}

// Book returns an audiobook's chapters and audio files. Audiobookshelf
// refuses a Book outside the Reader's libraries.
func (r *ABSReader) Book(ctx context.Context, item string) (ABSBook, error) {
	if !validABSID(item) {
		return ABSBook{}, Failure{Code: "http_error", Status: http.StatusNotFound}
	}
	ctx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()
	var detail struct {
		ID    string `json:"id"`
		Media struct {
			Duration float64 `json:"duration"`
			Metadata struct {
				Title      string `json:"title"`
				AuthorName string `json:"authorName"`
			} `json:"metadata"`
			Chapters []struct {
				Start float64 `json:"start"`
				End   float64 `json:"end"`
				Title string  `json:"title"`
			} `json:"chapters"`
			AudioFiles []struct {
				Ino      string  `json:"ino"`
				Index    int     `json:"index"`
				Duration float64 `json:"duration"`
				Mime     string  `json:"mimeType"`
				Codec    string  `json:"codec"`
				Exclude  bool    `json:"exclude"`
				Metadata struct {
					Size       float64 `json:"size"`
					ModifiedMs float64 `json:"mtimeMs"`
				} `json:"metadata"`
			} `json:"audioFiles"`
		} `json:"media"`
	}
	if err := r.json(ctx, http.MethodGet, "/api/items/"+item+"?expanded=1", r.key, nil, &detail); err != nil {
		return ABSBook{}, err
	}
	if detail.ID != item {
		return ABSBook{}, invalidResponse()
	}
	book := ABSBook{ID: item, Title: detail.Media.Metadata.Title, Author: detail.Media.Metadata.AuthorName,
		Duration: detail.Media.Duration}
	for _, chapter := range detail.Media.Chapters {
		book.Chapters = append(book.Chapters, ABSChapter{Start: chapter.Start, End: chapter.End, Title: chapter.Title})
	}
	for _, file := range detail.Media.AudioFiles {
		if file.Exclude {
			continue
		}
		if !validABSID(file.Ino) || file.Metadata.Size <= 0 {
			return ABSBook{}, invalidResponse()
		}
		book.Files = append(book.Files, ABSFile{Ino: file.Ino, Mime: file.Mime, Codec: file.Codec,
			Size: int64(file.Metadata.Size), ModifiedMs: int64(file.Metadata.ModifiedMs),
			Duration: file.Duration, Index: file.Index})
	}
	slices.SortStableFunc(book.Files, func(a, b ABSFile) int { return a.Index - b.Index })
	return book, nil
}

// File opens one audio file of an audiobook, passing a Range header through.
// The answer is 200, 206 or 416 and the caller closes its body. There is no
// size limit and no timeout: an audiobook plays for as long as it is listened to.
func (r *ABSReader) File(ctx context.Context, item, ino, rangeHeader string) (*http.Response, error) {
	if !validABSID(item) || !validABSID(ino) {
		return nil, Failure{Code: "http_error", Status: http.StatusNotFound}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, r.base+"/api/items/"+item+"/file/"+ino, nil)
	if err != nil {
		return nil, Failure{Code: "invalid_request"}
	}
	req.Header.Set("Authorization", "Bearer "+r.key)
	if rangeHeader != "" {
		req.Header.Set("Range", rangeHeader)
	}
	resp, err := r.http.Do(req)
	if err != nil {
		return nil, requestFailure(ctx)
	}
	switch resp.StatusCode {
	case http.StatusOK, http.StatusPartialContent, http.StatusRequestedRangeNotSatisfiable:
		return resp, nil
	}
	resp.Body.Close()
	return nil, Failure{Code: "http_error", Status: resp.StatusCode}
}

// ABSProgress is a Reader's place in one audiobook. LastUpdate is in
// milliseconds since the epoch and is zero for a Book never started.
type ABSProgress struct {
	CurrentTime, Duration, Progress float64
	Finished                        bool
	LastUpdate                      int64
}

// Progress returns the Reader's place in an audiobook, or the zero value
// when they have none.
func (r *ABSReader) Progress(ctx context.Context, item string) (ABSProgress, error) {
	if !validABSID(item) {
		return ABSProgress{}, Failure{Code: "http_error", Status: http.StatusNotFound}
	}
	ctx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()
	var stored struct {
		CurrentTime float64 `json:"currentTime"`
		Duration    float64 `json:"duration"`
		Progress    float64 `json:"progress"`
		Finished    bool    `json:"isFinished"`
		LastUpdate  float64 `json:"lastUpdate"`
	}
	err := r.json(ctx, http.MethodGet, "/api/me/progress/"+item, r.key, nil, &stored)
	if statusIs(err, http.StatusNotFound) {
		return ABSProgress{}, nil
	}
	if err != nil {
		return ABSProgress{}, err
	}
	return ABSProgress{CurrentTime: stored.CurrentTime, Duration: stored.Duration, Progress: stored.Progress,
		Finished: stored.Finished, LastUpdate: int64(stored.LastUpdate)}, nil
}

// SaveProgress writes the Reader's place in an audiobook. LastUpdate is not
// sent: Audiobookshelf stamps the change itself.
//
// isFinished is sent only to finish a Book. Audiobookshelf 2.38 reads
// "isFinished": false as an order to start a finished Book again from the
// beginning, and drops the place and the fraction sent with it; left out, a
// new place in a finished Book makes it unfinished at that place.
func (r *ABSReader) SaveProgress(ctx context.Context, item string, p ABSProgress) error {
	if !validABSID(item) {
		return Failure{Code: "http_error", Status: http.StatusNotFound}
	}
	ctx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()
	fields := map[string]any{"duration": p.Duration, "currentTime": p.CurrentTime, "progress": p.Progress}
	if p.Finished {
		fields["isFinished"] = true
	}
	body, err := json.Marshal(fields)
	if err != nil {
		return Failure{Code: "invalid_request"}
	}
	_, err = r.request(ctx, http.MethodPatch, "/api/me/progress/"+item, r.key, body)
	return err
}
