package adapters

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Authentik calls the sign-on's API with a token, to read Join requests and
// to switch a person's sign-in on. Every route it calls ends in a slash: the
// sign-on answers none without one.
type Authentik struct {
	client
	token string
}

func NewAuthentik(base, token string, timeout time.Duration) (*Authentik, error) {
	c, err := newClient(base, timeout)
	return &Authentik{client: c, token: token}, err
}

// The mark the sign-on's enrollment flow leaves on a person once the link
// mailed to them was opened. A request without it is not shown to an Admin.
const (
	JoinAttribute = "book_hoard_join"
	JoinConfirmed = "confirmed"
)

// ssoPages bounds how many pages of people the hub reads in one call.
const ssoPages = 20

// SSOUser is a person as the sign-on holds them. Confirmed says the address
// they gave was confirmed by the mailed link.
type SSOUser struct {
	ID                          int
	Username, Name, Email, Path string
	Active, Confirmed           bool
}

type ssoUser struct {
	ID         int                        `json:"pk"`
	Username   string                     `json:"username"`
	Name       string                     `json:"name"`
	Email      string                     `json:"email"`
	Path       string                     `json:"path"`
	Active     *bool                      `json:"is_active"`
	Attributes map[string]json.RawMessage `json:"attributes"`
}

func (u ssoUser) user() (SSOUser, error) {
	if u.ID <= 0 || u.Username == "" || u.Active == nil {
		return SSOUser{}, invalidResponse()
	}
	var mark string
	// Any other kind of value is not the mark.
	_ = json.Unmarshal(u.Attributes[JoinAttribute], &mark)
	return SSOUser{ID: u.ID, Username: u.Username, Name: u.Name, Email: u.Email, Path: u.Path,
		Active: *u.Active, Confirmed: mark == JoinConfirmed}, nil
}

// Pending lists the people who asked to join and confirmed their address:
// not active, filed under path, and carrying the mark. The sign-on is asked
// for exactly those, and each answer is checked again here, so a filter the
// sign-on did not apply cannot put anyone else in front of an Admin.
func (a *Authentik) Pending(ctx context.Context, path string) ([]SSOUser, error) {
	if path == "" {
		return nil, Failure{Code: "invalid_request"}
	}
	ctx, cancel := context.WithTimeout(ctx, a.timeout)
	defer cancel()
	mark, err := json.Marshal(map[string]string{JoinAttribute: JoinConfirmed})
	if err != nil {
		return nil, Failure{Code: "invalid_request"}
	}
	query := url.Values{"is_active": {"false"}, "path": {path}, "attributes": {string(mark)}, "page_size": {"100"}}
	pending := []SSOUser{}
	for page := 1; page <= ssoPages; page++ {
		query.Set("page", strconv.Itoa(page))
		var listed struct {
			Pagination struct {
				Next int `json:"next"`
			} `json:"pagination"`
			Results []ssoUser `json:"results"`
		}
		if err := a.json(ctx, http.MethodGet, "/api/v3/core/users/?"+query.Encode(), a.token, nil, &listed); err != nil {
			return nil, err
		}
		if listed.Results == nil {
			return nil, invalidResponse()
		}
		for _, entry := range listed.Results {
			user, err := entry.user()
			if err != nil {
				return nil, err
			}
			if !user.Active && user.Confirmed && user.Path == path {
				pending = append(pending, user)
			}
		}
		if listed.Pagination.Next <= page {
			return pending, nil
		}
	}
	return pending, nil
}

func ssoUserPath(id int) string { return "/api/v3/core/users/" + strconv.Itoa(id) + "/" }

// User returns one person. A person who is not there answers a Failure with status 404.
func (a *Authentik) User(ctx context.Context, id int) (SSOUser, error) {
	if id <= 0 {
		return SSOUser{}, Failure{Code: "invalid_request"}
	}
	ctx, cancel := context.WithTimeout(ctx, a.timeout)
	defer cancel()
	var found ssoUser
	if err := a.json(ctx, http.MethodGet, ssoUserPath(id), a.token, nil, &found); err != nil {
		return SSOUser{}, err
	}
	if found.ID != id {
		return SSOUser{}, invalidResponse()
	}
	return found.user()
}

// Group returns the id of the group with exactly this name. No such group
// answers a Failure with status 404.
func (a *Authentik) Group(ctx context.Context, name string) (string, error) {
	if name == "" {
		return "", Failure{Code: "invalid_request"}
	}
	ctx, cancel := context.WithTimeout(ctx, a.timeout)
	defer cancel()
	var listed struct {
		Results []struct {
			ID   string `json:"pk"`
			Name string `json:"name"`
		} `json:"results"`
	}
	if err := a.json(ctx, http.MethodGet, "/api/v3/core/groups/?"+url.Values{"name": {name}}.Encode(), a.token, nil, &listed); err != nil {
		return "", err
	}
	if listed.Results == nil {
		return "", invalidResponse()
	}
	for _, group := range listed.Results {
		if group.Name == name {
			if !validSSOGroup(group.ID) {
				return "", invalidResponse()
			}
			return group.ID, nil
		}
	}
	return "", Failure{Code: "not_found", Status: http.StatusNotFound}
}

// validSSOGroup reports whether text can be a group's id: it becomes part of an address.
func validSSOGroup(text string) bool {
	return text != "" && len(text) <= 64 && !strings.ContainsFunc(text, func(c rune) bool {
		return !(c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F' || c >= '0' && c <= '9' || c == '-')
	})
}

// Activate lets a person sign in. Doing it again changes nothing.
func (a *Authentik) Activate(ctx context.Context, id int) error {
	if id <= 0 {
		return Failure{Code: "invalid_request"}
	}
	ctx, cancel := context.WithTimeout(ctx, a.timeout)
	defer cancel()
	_, err := a.request(ctx, http.MethodPatch, ssoUserPath(id), a.token, []byte(`{"is_active":true}`))
	return err
}

// Deactivate stops a person signing in. Doing it again changes nothing.
func (a *Authentik) Deactivate(ctx context.Context, id int) error {
	if id <= 0 {
		return Failure{Code: "invalid_request"}
	}
	ctx, cancel := context.WithTimeout(ctx, a.timeout)
	defer cancel()
	_, err := a.request(ctx, http.MethodPatch, ssoUserPath(id), a.token, []byte(`{"is_active":false}`))
	return err
}

// AddToGroup puts a person in a group. Doing it again changes nothing.
func (a *Authentik) AddToGroup(ctx context.Context, group string, id int) error {
	if id <= 0 || !validSSOGroup(group) {
		return Failure{Code: "invalid_request"}
	}
	ctx, cancel := context.WithTimeout(ctx, a.timeout)
	defer cancel()
	body, err := json.Marshal(map[string]int{"pk": id})
	if err != nil {
		return Failure{Code: "invalid_request"}
	}
	_, err = a.request(ctx, http.MethodPost, "/api/v3/core/groups/"+group+"/add_user/", a.token, body)
	return err
}

// Remove deletes a person from the sign-on. One who is already gone is not an error.
func (a *Authentik) Remove(ctx context.Context, id int) error {
	if id <= 0 {
		return Failure{Code: "invalid_request"}
	}
	ctx, cancel := context.WithTimeout(ctx, a.timeout)
	defer cancel()
	_, err := a.request(ctx, http.MethodDelete, ssoUserPath(id), a.token, nil)
	if statusIs(err, http.StatusNotFound) {
		return nil
	}
	return err
}
