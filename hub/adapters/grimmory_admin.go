package adapters

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"time"
)

// GrimmoryAdmin calls Grimmory with an admin's own sign-in. The hub's Service
// account reads every library and changes nothing; making users and libraries
// and assigning one to the other needs an admin, kept apart from it.
type GrimmoryAdmin struct {
	account *Grimmory
}

func NewGrimmoryAdmin(base, username, password string, timeout time.Duration) (*GrimmoryAdmin, error) {
	account, err := NewGrimmory(base, username, password, timeout)
	return &GrimmoryAdmin{account: account}, err
}

// do sends one call as the admin and reads the answer into dst. body is sent
// as JSON, or not at all when nil; a nil dst ignores what Grimmory answers.
// It signs in when it holds no session, and once more when Grimmory refuses
// the session it holds.
func (g *GrimmoryAdmin) do(ctx context.Context, method, path string, body, dst any) error {
	a := g.account
	if a.username == "" || a.password == "" {
		return Failure{Code: "missing_credentials"}
	}
	ctx, cancel := context.WithTimeout(ctx, a.timeout)
	defer cancel()
	var payload []byte
	if body != nil {
		var err error
		if payload, err = json.Marshal(body); err != nil {
			return Failure{Code: "invalid_request"}
		}
	}
	send := func(token string) error {
		answer, err := a.request(ctx, method, path, token, payload)
		if err != nil || dst == nil {
			return err
		}
		if json.Unmarshal(answer, dst) != nil {
			return invalidResponse()
		}
		return nil
	}
	token, err := a.session(ctx, "")
	if err != nil {
		return err
	}
	if err = send(token); !statusIs(err, http.StatusUnauthorized) {
		return err
	}
	if token, err = a.session(ctx, token); err != nil {
		return err
	}
	return send(token)
}

// GrimmoryUser is a Grimmory user and the libraries assigned to it.
type GrimmoryUser struct {
	ID              int
	Username, Email string
	Libraries       []int
}

// GrimmoryLibrary is a Grimmory library and the folders it reads.
type GrimmoryLibrary struct {
	ID    int
	Name  string
	Paths []string
}

// grimmoryUser is a user as Grimmory lists it. Name, Email and Permissions
// are kept as they came, because changing a user sends them back.
type grimmoryUser struct {
	ID          int               `json:"id"`
	Username    string            `json:"username"`
	Name        json.RawMessage   `json:"name"`
	Email       json.RawMessage   `json:"email"`
	Permissions json.RawMessage   `json:"permissions"`
	Libraries   []json.RawMessage `json:"assignedLibraries"`
}

func (g *GrimmoryAdmin) users(ctx context.Context) ([]grimmoryUser, error) {
	var listed []grimmoryUser
	if err := g.do(ctx, http.MethodGet, "/api/v1/users", nil, &listed); err != nil {
		return nil, err
	}
	if listed == nil {
		return nil, invalidResponse()
	}
	for _, user := range listed {
		if user.ID <= 0 || user.Username == "" {
			return nil, invalidResponse()
		}
	}
	return listed, nil
}

// Users lists every Grimmory user.
func (g *GrimmoryAdmin) Users(ctx context.Context) ([]GrimmoryUser, error) {
	listed, err := g.users(ctx)
	if err != nil {
		return nil, err
	}
	users := make([]GrimmoryUser, 0, len(listed))
	for _, entry := range listed {
		user := GrimmoryUser{ID: entry.ID, Username: entry.Username}
		// A user made without an email has none; that is not a broken answer.
		_ = json.Unmarshal(entry.Email, &user.Email)
		for _, raw := range entry.Libraries {
			// Grimmory lists an assigned library whole; an id alone is read too.
			var library struct {
				ID int `json:"id"`
			}
			if json.Unmarshal(raw, &library.ID) != nil && json.Unmarshal(raw, &library) != nil || library.ID <= 0 {
				return nil, invalidResponse()
			}
			user.Libraries = append(user.Libraries, library.ID)
		}
		users = append(users, user)
	}
	return users, nil
}

type grimmoryLibrary struct {
	ID    int    `json:"id"`
	Name  string `json:"name"`
	Paths []struct {
		Path string `json:"path"`
	} `json:"paths"`
}

func (l grimmoryLibrary) library() (GrimmoryLibrary, error) {
	if l.ID <= 0 {
		return GrimmoryLibrary{}, invalidResponse()
	}
	library := GrimmoryLibrary{ID: l.ID, Name: l.Name}
	for _, path := range l.Paths {
		library.Paths = append(library.Paths, path.Path)
	}
	return library, nil
}

// Libraries lists every Grimmory library.
func (g *GrimmoryAdmin) Libraries(ctx context.Context) ([]GrimmoryLibrary, error) {
	var listed []grimmoryLibrary
	if err := g.do(ctx, http.MethodGet, "/api/v1/libraries", nil, &listed); err != nil {
		return nil, err
	}
	if listed == nil {
		return nil, invalidResponse()
	}
	libraries := make([]GrimmoryLibrary, 0, len(listed))
	for _, entry := range listed {
		library, err := entry.library()
		if err != nil {
			return nil, err
		}
		libraries = append(libraries, library)
	}
	return libraries, nil
}

// CreateLibrary makes a library that reads one folder, as Grimmory sees the
// folder. Grimmory does not watch it: the hub asks for a scan when it needs one.
func (g *GrimmoryAdmin) CreateLibrary(ctx context.Context, name, path string) (GrimmoryLibrary, error) {
	if name == "" || path == "" {
		return GrimmoryLibrary{}, Failure{Code: "invalid_request"}
	}
	body := map[string]any{"name": name, "icon": "book", "iconType": "LUCIDE", "paths": []map[string]string{{"path": path}}, "watch": false}
	var made grimmoryLibrary
	if err := g.do(ctx, http.MethodPost, "/api/v1/libraries", body, &made); err != nil {
		return GrimmoryLibrary{}, err
	}
	return made.library()
}

// Assign sets the libraries a user may open, replacing the ones it had.
// Grimmory takes a user whole, so the user is read first and its name, email
// and permissions are sent back as they were. A user that is not there
// answers a Failure with status 404.
func (g *GrimmoryAdmin) Assign(ctx context.Context, userID int, libraries []int) error {
	listed, err := g.users(ctx)
	if err != nil {
		return err
	}
	for _, user := range listed {
		if user.ID != userID {
			continue
		}
		if len(bytes.TrimSpace(user.Permissions)) == 0 {
			return invalidResponse()
		}
		if libraries == nil {
			libraries = []int{}
		}
		body := map[string]any{"name": user.Name, "email": user.Email, "permissions": user.Permissions, "assignedLibraries": libraries}
		return g.do(ctx, http.MethodPut, "/api/v1/users/"+strconv.Itoa(userID), body, nil)
	}
	return Failure{Code: "not_found", Status: http.StatusNotFound}
}
