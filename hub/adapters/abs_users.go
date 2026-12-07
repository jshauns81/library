package adapters

import (
	"context"
	"encoding/json"
	"net/http"
)

// CreateUser makes an Audiobookshelf user for a Reader. It opens no library
// and no tag until the hub gives it some: tags are an allow-list from the
// start, so nothing is ever open by default. explicit says whether the user
// is shown explicit Books. The user may download, which Save for offline
// needs, and may change nothing.
func (a *Audiobookshelf) CreateUser(ctx context.Context, username, email, password string, explicit bool) error {
	if a.token == "" {
		return Failure{Code: "missing_credentials"}
	}
	if username == "" || password == "" {
		return Failure{Code: "invalid_request"}
	}
	ctx, cancel := context.WithTimeout(ctx, a.timeout)
	defer cancel()
	body, err := json.Marshal(map[string]any{
		"username": username, "email": email, "password": password, "type": "user", "isActive": true,
		"librariesAccessible": []string{}, "itemTagsSelected": []string{},
		"permissions": map[string]bool{"download": true, "update": false, "delete": false, "upload": false,
			"accessAllLibraries": false, "accessAllTags": false, "accessExplicitContent": explicit, "selectedTagsNotAccessible": false},
	})
	if err != nil {
		return Failure{Code: "invalid_request"}
	}
	_, err = a.request(ctx, http.MethodPost, "/api/users", a.token, body)
	return err
}

// DeleteUser removes a user and what Audiobookshelf keeps for it. One that
// is already gone is not an error.
func (a *Audiobookshelf) DeleteUser(ctx context.Context, id string) error {
	if a.token == "" {
		return Failure{Code: "missing_credentials"}
	}
	if !validABSID(id) {
		return Failure{Code: "invalid_request"}
	}
	ctx, cancel := context.WithTimeout(ctx, a.timeout)
	defer cancel()
	_, err := a.request(ctx, http.MethodDelete, "/api/users/"+id, a.token, nil)
	if statusIs(err, http.StatusNotFound) {
		return nil
	}
	return err
}
