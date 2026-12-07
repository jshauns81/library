package app

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jshauns81/library/hub/poll"
)

// Stand-ins for the sign-on and the three Services Approve sets a Reader up
// in. Each answers in the shapes the real one was seen to use on the test
// stack, keeps what it was told, and can be switched off like a Service that
// is down. Every person in them is invented.

const (
	joinSSOToken    = "fixture-sso-token"
	joinABSToken    = "fixture-abs-token"
	joinBridgeToken = "fixture-bridge-token-of-32-chars-xx"
	joinGroupID     = "5c9d2a10-7b3e-4f61-8a2d-0e1f2a3b4c5d"
)

type joinPerson struct {
	pk                    int
	username, name, email string
	active                bool
	path                  string
	confirmed             bool
}

type joinABSUser struct {
	id, username, email, kind string
	libraries, tags           []string
	allLibraries, allTags     bool
	explicit                  bool
}

type joinABSKey struct{ id, name, account, token string }

type joinLibrary struct {
	id   int
	name string
	path string
}

type joinGrimUser struct {
	id                              int
	username, name, email, password string
	libraries                       []int
}

type joinStack struct {
	t     *testing.T
	mutex sync.Mutex
	calls []string
	// down names the stand-ins that drop every connection.
	down map[string]bool
	// held names the stand-ins that keep every caller waiting until the channel is closed.
	held map[string]chan struct{}
	// waiting counts the callers each held stand-in keeps waiting.
	waiting map[string]int

	sso, abs, grimmory, bridge *httptest.Server

	people  map[int]*joinPerson
	members []int

	absUsers     []*joinABSUser
	absLibraries []joinLibrary
	absKeys      map[string]joinABSKey
	minted       int

	grimUsers     []*joinGrimUser
	grimLibraries []joinLibrary
	grimFolders   []string
	grimSessions  map[string]string
	// grimEnded makes Grimmory refuse the next session it is shown, once.
	grimEnded bool
	syncLogin map[string][2]string
	syncOn    map[string]bool
	// grimAdmins are Grimmory's admins beside fixture-admin, and grimMarked
	// the users that carry its default-password mark, by id.
	grimAdmins []string
	grimMarked map[int]bool
	// grimKeepsMark makes Grimmory refuse a user's change of their own password.
	grimKeepsMark bool

	bridgeUsers  map[string]string
	bridgeAdmins []string
	bridgeFields map[string]map[string]any
}

func newJoinStack(t *testing.T) *joinStack {
	t.Helper()
	s := &joinStack{t: t, down: map[string]bool{}, held: map[string]chan struct{}{}, waiting: map[string]int{}, grimMarked: map[int]bool{},
		people: map[int]*joinPerson{
			4: {4, "admin-reader", "Admin Reader", "admin-reader@example.org", true, "users", false},
			5: {5, "reader-one", "Reader One", "reader-one@example.org", true, "users", false},
			8: {8, "new-reader", "New Reader", "new-reader@example.org", false, "book-hoard/join", true},
		},
		members: []int{4, 5},
		absUsers: []*joinABSUser{
			{id: "abs-root", username: "root", kind: "root", allLibraries: true, allTags: true, explicit: true},
			{id: "abs-one", username: "reader-one", email: "reader-one@example.org", kind: "user", libraries: []string{"lib-one"}, allTags: true, explicit: true},
		},
		absLibraries: []joinLibrary{{0, "Household", "/audiobooks/household"}, {1, "Reader One", "/audiobooks/readers/reader-one"}},
		absKeys:      map[string]joinABSKey{},
		grimUsers: []*joinGrimUser{
			{1, "fixture-admin", "Admin", "admin@example.org", "fixture-admin-password", []int{3, 4}},
			{2, "hub-reader", "Book Hoard hub", "hub-reader@example.org", "fixture-hub-password", []int{3, 4}},
			{7, "reader-one", "Reader One", "reader-one@example.org", "fixture-reader-one-password", []int{4}},
		},
		grimLibraries: []joinLibrary{{3, "Household", "/books/household"}, {4, "Reader One", "/books/readers/reader-one"}},
		grimFolders:   []string{"/books/readers/reader-one", "/books/readers/new-reader"},
		grimSessions:  map[string]string{},
		syncLogin:     map[string][2]string{}, syncOn: map[string]bool{},
		bridgeUsers: map[string]string{}, bridgeAdmins: []string{"e2e-admin"}, bridgeFields: map[string]map[string]any{},
	}
	s.sso = s.serve("sso", s.serveSSO)
	s.abs = s.serve("abs", s.serveABS)
	s.grimmory = s.serve("grimmory", s.serveGrimmory)
	s.bridge = s.serve("bridge", s.serveBridge)
	return s
}

func (s *joinStack) serve(name string, answer func(w http.ResponseWriter, r *http.Request, body []byte)) *httptest.Server {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		s.mutex.Lock()
		wait := s.held[name]
		if wait != nil {
			s.waiting[name]++
		}
		s.mutex.Unlock()
		if wait != nil {
			<-wait
		}
		s.mutex.Lock()
		defer s.mutex.Unlock()
		if s.down[name] {
			panic(http.ErrAbortHandler)
		}
		s.calls = append(s.calls, name+" "+r.Method+" "+r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		answer(w, r, body)
	}))
	server.Config.ErrorLog = nil
	s.t.Cleanup(server.Close)
	return server
}

// setDown switches a stand-in off or on.
func (s *joinStack) setDown(name string, down bool) {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	s.down[name] = down
}

// hold keeps every caller of a stand-in waiting until the func it returns is called.
func (s *joinStack) hold(name string) (release func()) {
	wait := make(chan struct{})
	s.mutex.Lock()
	s.held[name] = wait
	s.mutex.Unlock()
	return func() {
		s.mutex.Lock()
		delete(s.held, name)
		s.mutex.Unlock()
		close(wait)
	}
}

// reached waits until a held stand-in keeps a caller waiting.
func (s *joinStack) reached(name string) {
	s.t.Helper()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		s.mutex.Lock()
		waiting := s.waiting[name]
		s.mutex.Unlock()
		if waiting > 0 {
			return
		}
		if time.Now().After(deadline) {
			s.t.Fatalf("nothing called %s", name)
		}
	}
}

// count is how many calls so far begin with prefix.
func (s *joinStack) count(prefix string) int {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	return s.tally(prefix)
}

// tally is count for a test that holds the stand-ins already.
func (s *joinStack) tally(prefix string) int {
	n := 0
	for _, call := range s.calls {
		if strings.HasPrefix(call, prefix) {
			n++
		}
	}
	return n
}

// changes lists the calls so far that are not a GET or a sign-in.
func (s *joinStack) changes() []string {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	var changed []string
	for _, call := range s.calls {
		if !strings.Contains(call, " GET ") && !strings.HasSuffix(call, "/auth/login") {
			changed = append(changed, call)
		}
	}
	return changed
}

func (s *joinStack) locked(work func()) {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	work()
}

func joinJSON(w http.ResponseWriter, status int, value any) {
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func (s *joinStack) personView(p *joinPerson) map[string]any {
	attributes := map[string]any{}
	if p.confirmed {
		attributes["book_hoard_join"] = "confirmed"
	}
	groups := []string{}
	if slices.Contains(s.members, p.pk) {
		groups = append(groups, joinGroupID)
	}
	return map[string]any{"pk": p.pk, "username": p.username, "name": p.name, "email": p.email, "is_active": p.active,
		"path": p.path, "attributes": attributes, "groups": groups, "uid": fmt.Sprintf("uid-%d", p.pk), "type": "internal"}
}

func (s *joinStack) serveSSO(w http.ResponseWriter, r *http.Request, body []byte) {
	if r.Header.Get("Authorization") != "Bearer "+joinSSOToken {
		joinJSON(w, http.StatusForbidden, map[string]string{"detail": "Authentication credentials were not provided."})
		return
	}
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/v3/core/"), "/")
	if !strings.HasPrefix(r.URL.Path, "/api/v3/core/") || parts[len(parts)-1] != "" {
		joinJSON(w, http.StatusNotFound, map[string]string{"detail": "Not found."})
		return
	}
	parts = parts[:len(parts)-1]
	query := r.URL.Query()
	switch {
	case len(parts) == 1 && parts[0] == "users" && r.Method == http.MethodGet:
		results := []map[string]any{}
		for _, pk := range slices.Sorted(func(yield func(int) bool) {
			for pk := range s.people {
				if !yield(pk) {
					return
				}
			}
		}) {
			p := s.people[pk]
			if query.Get("is_active") == "false" && p.active || query.Get("path") != "" && query.Get("path") != p.path ||
				strings.Contains(query.Get("attributes"), "confirmed") && !p.confirmed {
				continue
			}
			results = append(results, s.personView(p))
		}
		joinJSON(w, http.StatusOK, map[string]any{"pagination": map[string]int{"next": 0, "count": len(results)}, "results": results})
	case len(parts) == 1 && parts[0] == "groups" && r.Method == http.MethodGet:
		results := []map[string]any{}
		if query.Get("name") == "readers" {
			results = append(results, map[string]any{"pk": joinGroupID, "num_pk": 1, "name": "readers", "users": s.members})
		}
		joinJSON(w, http.StatusOK, map[string]any{"pagination": map[string]int{}, "results": results})
	case len(parts) == 2 && parts[0] == "users":
		pk, _ := strconv.Atoi(parts[1])
		p := s.people[pk]
		if p == nil {
			joinJSON(w, http.StatusNotFound, map[string]string{"detail": "Not found."})
			return
		}
		switch r.Method {
		case http.MethodGet:
			joinJSON(w, http.StatusOK, s.personView(p))
		case http.MethodPatch:
			var change struct {
				Active *bool `json:"is_active"`
			}
			if json.Unmarshal(body, &change) != nil || change.Active == nil {
				joinJSON(w, http.StatusBadRequest, map[string]string{"detail": "Bad request."})
				return
			}
			p.active = *change.Active
			joinJSON(w, http.StatusOK, s.personView(p))
		case http.MethodDelete:
			delete(s.people, pk)
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	case len(parts) == 3 && parts[0] == "groups" && parts[1] == joinGroupID && parts[2] == "add_user" && r.Method == http.MethodPost:
		var add struct {
			PK int `json:"pk"`
		}
		if json.Unmarshal(body, &add) != nil || s.people[add.PK] == nil {
			joinJSON(w, http.StatusNotFound, map[string]string{"detail": "Not found."})
			return
		}
		if !slices.Contains(s.members, add.PK) {
			s.members = append(s.members, add.PK)
		}
		w.WriteHeader(http.StatusNoContent)
	default:
		joinJSON(w, http.StatusNotFound, map[string]string{"detail": "Not found."})
	}
}

func (s *joinStack) absUser(id string) *joinABSUser {
	for _, user := range s.absUsers {
		if user.id == id {
			return user
		}
	}
	return nil
}

func (s *joinStack) serveABS(w http.ResponseWriter, r *http.Request, body []byte) {
	token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	route := r.Method + " " + r.URL.Path
	if token != joinABSToken {
		// A Reader's own key answers who it acts as, and nothing an admin may do.
		for _, key := range s.absKeys {
			if key.token == token && route == "GET /api/me" {
				user := s.absUser(key.account)
				joinJSON(w, http.StatusOK, map[string]any{"id": user.id, "username": user.username, "email": user.email})
				return
			}
		}
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	switch {
	case route == "GET /api/users":
		users := []map[string]any{}
		for _, u := range s.absUsers {
			users = append(users, map[string]any{"id": u.id, "username": u.username, "email": u.email, "type": u.kind, "isActive": true,
				"isLocked": false, "librariesAccessible": append([]string{}, u.libraries...), "itemTagsSelected": append([]string{}, u.tags...),
				"permissions": map[string]bool{"download": true, "accessAllLibraries": u.allLibraries, "accessAllTags": u.allTags,
					"accessExplicitContent": u.explicit, "selectedTagsNotAccessible": false}})
		}
		joinJSON(w, http.StatusOK, map[string]any{"users": users})
	case route == "POST /api/users":
		var made struct {
			Username, Email, Password, Type string
			Libraries                       []string `json:"librariesAccessible"`
			Tags                            []string `json:"itemTagsSelected"`
			Permissions                     map[string]bool
		}
		if json.Unmarshal(body, &made) != nil || made.Username == "" || made.Password == "" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		for _, u := range s.absUsers {
			if strings.EqualFold(u.username, made.Username) {
				w.WriteHeader(http.StatusInternalServerError)
				fmt.Fprint(w, "Username already taken")
				return
			}
		}
		user := &joinABSUser{id: fmt.Sprintf("abs-made-%d", len(s.absUsers)), username: made.Username, email: made.Email, kind: made.Type,
			libraries: made.Libraries, tags: made.Tags, allLibraries: made.Permissions["accessAllLibraries"],
			allTags: made.Permissions["accessAllTags"], explicit: made.Permissions["accessExplicitContent"]}
		s.absUsers = append(s.absUsers, user)
		joinJSON(w, http.StatusOK, map[string]any{"user": map[string]any{"id": user.id, "username": user.username}})
	case r.Method == http.MethodPatch && len(parts) == 3 && parts[1] == "users":
		user := s.absUser(parts[2])
		var change struct {
			Libraries   []string `json:"librariesAccessible"`
			Tags        []string `json:"itemTagsSelected"`
			Permissions map[string]bool
		}
		if user == nil || json.Unmarshal(body, &change) != nil {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		user.libraries, user.tags = change.Libraries, change.Tags
		user.allLibraries, user.allTags, user.explicit = change.Permissions["accessAllLibraries"], change.Permissions["accessAllTags"], change.Permissions["accessExplicitContent"]
		joinJSON(w, http.StatusOK, map[string]any{"success": true})
	case r.Method == http.MethodDelete && len(parts) == 3 && parts[1] == "users":
		if s.absUser(parts[2]) == nil {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		s.absUsers = slices.DeleteFunc(s.absUsers, func(u *joinABSUser) bool { return u.id == parts[2] })
		joinJSON(w, http.StatusOK, map[string]any{"success": true})
	case route == "GET /api/libraries":
		libraries := []map[string]any{}
		for _, l := range s.absLibraries {
			libraries = append(libraries, map[string]any{"id": "lib-" + strconv.Itoa(l.id), "name": l.name, "mediaType": "book",
				"folders": []map[string]string{{"id": "fol-" + strconv.Itoa(l.id), "fullPath": l.path}}})
		}
		joinJSON(w, http.StatusOK, map[string]any{"libraries": libraries})
	case route == "POST /api/libraries":
		var made struct {
			Name    string
			Folders []struct {
				Path string `json:"fullPath"`
			}
		}
		if json.Unmarshal(body, &made) != nil || len(made.Folders) != 1 {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		// Audiobookshelf makes the folder when it is not there.
		library := joinLibrary{len(s.absLibraries), made.Name, made.Folders[0].Path}
		s.absLibraries = append(s.absLibraries, library)
		joinJSON(w, http.StatusOK, map[string]any{"id": "lib-" + strconv.Itoa(library.id), "name": library.name, "mediaType": "book",
			"folders": []map[string]string{{"fullPath": library.path}}})
	case route == "GET /api/api-keys":
		keys := []map[string]any{}
		for _, key := range s.absKeys {
			keys = append(keys, map[string]any{"id": key.id, "name": key.name, "userId": key.account, "isActive": true})
		}
		joinJSON(w, http.StatusOK, map[string]any{"apiKeys": keys})
	case route == "POST /api/api-keys":
		var made struct{ Name, UserID string }
		if json.Unmarshal(body, &made) != nil || s.absUser(made.UserID) == nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		s.minted++
		key := joinABSKey{fmt.Sprintf("key-%d", s.minted), made.Name, made.UserID, fmt.Sprintf("fixture-reader-key-%d-secret", s.minted)}
		s.absKeys[key.id] = key
		joinJSON(w, http.StatusOK, map[string]any{"apiKey": map[string]any{"id": key.id, "name": key.name, "userId": key.account, "apiKey": key.token}})
	case r.Method == http.MethodDelete && len(parts) == 3 && parts[1] == "api-keys":
		delete(s.absKeys, parts[2])
		joinJSON(w, http.StatusOK, map[string]any{"success": true})
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func (s *joinStack) grimUser(match func(*joinGrimUser) bool) *joinGrimUser {
	for _, user := range s.grimUsers {
		if match(user) {
			return user
		}
	}
	return nil
}

func (s *joinStack) grimByName(username string) *joinGrimUser {
	return s.grimUser(func(u *joinGrimUser) bool { return u.username == username })
}

func (s *joinStack) grimIsAdmin(username string) bool {
	return username == "fixture-admin" || slices.Contains(s.grimAdmins, username)
}

func (s *joinStack) serveGrimmory(w http.ResponseWriter, r *http.Request, body []byte) {
	route := r.Method + " " + r.URL.Path
	if route == "POST /api/v1/auth/login" {
		var login struct{ Username, Password string }
		user := (*joinGrimUser)(nil)
		if json.Unmarshal(body, &login) == nil {
			user = s.grimByName(login.Username)
		}
		if user == nil || login.Password == "" || user.password != login.Password {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		token := fmt.Sprintf("grimmory-session-%d", len(s.grimSessions)+1)
		s.grimSessions[token] = user.username
		joinJSON(w, http.StatusOK, map[string]string{"accessToken": token, "refreshToken": "unused"})
		return
	}
	who := s.grimByName(s.grimSessions[strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")])
	if who == nil || s.grimEnded {
		s.grimEnded = false
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	admin := who.username == "fixture-admin"
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	switch {
	case route == "GET /api/v1/users/me":
		joinJSON(w, http.StatusOK, map[string]any{"id": who.id, "username": who.username, "name": who.name, "email": who.email,
			"permissions": map[string]bool{"admin": s.grimIsAdmin(who.username)}, "defaultPassword": s.grimMarked[who.id]})
	case route == "PUT /api/v1/users/change-password":
		var change struct{ CurrentPassword, NewPassword string }
		if s.grimKeepsMark || json.Unmarshal(body, &change) != nil || change.CurrentPassword != who.password || len(change.NewPassword) < 6 ||
			change.NewPassword == who.password {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		// Only a user's own change takes the mark off.
		who.password = change.NewPassword
		delete(s.grimMarked, who.id)
	case route == "PUT /api/v1/koreader-users/me":
		var login struct{ Username, Password string }
		if json.Unmarshal(body, &login) != nil || login.Username == "" || login.Password == "" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		s.syncLogin[who.username] = [2]string{login.Username, login.Password}
		joinJSON(w, http.StatusOK, map[string]any{"id": who.id, "username": login.Username, "password": login.Password, "passwordMD5": "unused",
			"syncEnabled": s.syncOn[who.username], "syncWithWebReader": false})
	case route == "PATCH /api/v1/koreader-users/me/sync":
		if _, set := s.syncLogin[who.username]; !set || r.URL.Query().Get("enabled") != "true" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		s.syncOn[who.username] = true
		w.WriteHeader(http.StatusNoContent)
	case !admin:
		w.WriteHeader(http.StatusForbidden)
	case route == "GET /api/v1/users":
		users := []map[string]any{}
		for _, u := range s.grimUsers {
			assigned := []map[string]any{}
			for _, id := range u.libraries {
				assigned = append(assigned, map[string]any{"id": id, "name": "Library " + strconv.Itoa(id)})
			}
			users = append(users, map[string]any{"id": u.id, "username": u.username, "name": u.name, "email": u.email,
				"permissions": map[string]bool{"admin": s.grimIsAdmin(u.username), "canDownload": true}, "assignedLibraries": assigned,
				"defaultPassword": s.grimMarked[u.id]})
		}
		joinJSON(w, http.StatusOK, users)
	case route == "POST /api/v1/auth/register":
		var made struct {
			Username, Password, Name, Email string
			Kobo                            bool `json:"permissionSyncKobo"`
			Admin                           bool `json:"permissionAdmin"`
		}
		if json.Unmarshal(body, &made) != nil || len(made.Password) < 8 || made.Name == "" || made.Email == "" || made.Kobo || made.Admin ||
			s.grimByName(made.Username) != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		// A user an admin makes carries the default-password mark.
		user := &joinGrimUser{id: 20 + len(s.grimUsers) + s.tally("grimmory DELETE"), username: made.Username, name: made.Name, email: made.Email, password: made.Password}
		s.grimUsers = append(s.grimUsers, user)
		s.grimMarked[user.id] = true
		w.WriteHeader(http.StatusNoContent)
	case route == "PUT /api/v1/users/change-user-password":
		var change struct {
			UserID   int    `json:"userId"`
			Password string `json:"newPassword"`
		}
		user := (*joinGrimUser)(nil)
		if json.Unmarshal(body, &change) == nil {
			user = s.grimUser(func(u *joinGrimUser) bool { return u.id == change.UserID })
		}
		if user == nil || len(change.Password) < 6 {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		user.password = change.Password
	case r.Method == http.MethodDelete && len(parts) == 4 && parts[2] == "users":
		id, _ := strconv.Atoi(parts[3])
		if s.grimUser(func(u *joinGrimUser) bool { return u.id == id }) == nil {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		s.grimUsers = slices.DeleteFunc(s.grimUsers, func(u *joinGrimUser) bool { return u.id == id })
		w.WriteHeader(http.StatusNoContent)
	case r.Method == http.MethodPut && len(parts) == 4 && parts[2] == "users":
		id, _ := strconv.Atoi(parts[3])
		user := s.grimUser(func(u *joinGrimUser) bool { return u.id == id })
		var change struct {
			Permissions json.RawMessage `json:"permissions"`
			Libraries   []int           `json:"assignedLibraries"`
		}
		if user == nil || json.Unmarshal(body, &change) != nil || len(change.Permissions) == 0 {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		user.libraries = change.Libraries
		joinJSON(w, http.StatusOK, map[string]any{"id": user.id})
	case route == "GET /api/v1/libraries":
		libraries := []map[string]any{}
		for _, l := range s.grimLibraries {
			libraries = append(libraries, map[string]any{"id": l.id, "name": l.name, "paths": []map[string]any{{"id": l.id, "path": l.path}}})
		}
		joinJSON(w, http.StatusOK, libraries)
	case route == "POST /api/v1/libraries":
		var made struct {
			Name  string
			Paths []struct{ Path string }
		}
		if json.Unmarshal(body, &made) != nil || len(made.Paths) != 1 {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		// Grimmory makes the library whether or not its folder is there.
		library := joinLibrary{10 + len(s.grimLibraries), made.Name, made.Paths[0].Path}
		s.grimLibraries = append(s.grimLibraries, library)
		joinJSON(w, http.StatusOK, map[string]any{"id": library.id, "name": library.name, "paths": []map[string]any{{"id": library.id, "path": library.path}}})
	case route == "GET /api/v1/path":
		inside := []string{}
		for _, folder := range s.grimFolders {
			if strings.HasPrefix(folder, strings.TrimRight(r.URL.Query().Get("path"), "/")+"/") {
				inside = append(inside, folder)
			}
		}
		joinJSON(w, http.StatusOK, inside)
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func (s *joinStack) serveBridge(w http.ResponseWriter, r *http.Request, body []byte) {
	if r.Header.Get("Authorization") != "Bearer "+joinBridgeToken {
		joinJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/v1/admin/"), "/")
	if !strings.HasPrefix(r.URL.Path, "/api/v1/admin/users") {
		joinJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
		return
	}
	switch {
	case len(parts) == 1 && r.Method == http.MethodGet:
		users := []map[string]any{}
		for _, name := range s.bridgeAdmins {
			users = append(users, map[string]any{"id": 1, "username": name, "role": "admin", "active": true})
		}
		for name := range s.bridgeUsers {
			users = append(users, map[string]any{"id": 2, "username": name, "role": "user", "active": true})
		}
		joinJSON(w, http.StatusOK, map[string]any{"users": users})
	case len(parts) == 2 && r.Method == http.MethodPut:
		var put struct {
			Password string
			Active   *bool
		}
		if slices.Contains(s.bridgeAdmins, parts[1]) {
			joinJSON(w, http.StatusForbidden, map[string]string{"error": "the admin API manages reader accounts only; admin accounts are changed in the dashboard"})
			return
		}
		if json.Unmarshal(body, &put) != nil || put.Password == "" {
			joinJSON(w, http.StatusBadRequest, map[string]string{"error": "password is required to create a user"})
			return
		}
		_, known := s.bridgeUsers[parts[1]]
		s.bridgeUsers[parts[1]] = put.Password
		status := http.StatusCreated
		if known {
			status = http.StatusOK
		}
		joinJSON(w, status, map[string]any{"id": 2, "username": parts[1], "role": "user", "active": true, "created": !known})
	case len(parts) == 3 && parts[2] == "integrations" && r.Method == http.MethodPatch:
		var fields map[string]any
		if _, known := s.bridgeUsers[parts[1]]; !known {
			joinJSON(w, http.StatusNotFound, map[string]string{"error": "user not found"})
			return
		}
		if json.Unmarshal(body, &fields) != nil || len(fields) == 0 {
			joinJSON(w, http.StatusBadRequest, map[string]string{"error": "body must be a non-empty JSON object"})
			return
		}
		for key, value := range fields {
			// A switch is a JSON boolean and everything else text, as BookBridge checks them.
			if _, isBool := value.(bool); isBool != strings.HasSuffix(key, "_ENABLED") {
				joinJSON(w, http.StatusBadRequest, map[string]string{"error": key + " must be true or false"})
				return
			}
			if s.bridgeFields[parts[1]] == nil {
				s.bridgeFields[parts[1]] = map[string]any{}
			}
			s.bridgeFields[parts[1]][key] = value
		}
		joinJSON(w, http.StatusOK, map[string]any{"username": parts[1], "updated": []string{}, "off_server_wide": []string{}})
	default:
		joinJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
	}
}

// newJoinServer is a hub with Listen and Join requests on, talking to the
// stand-ins. It runs no worker of its own: a test looks at the sign-on when
// it chooses to, and waits for an Approve with joinSettle.
func newJoinServer(t *testing.T, s *joinStack) *Server {
	t.Helper()
	h := familyServer(t)
	h.configPath = writeConfig(t, config{Services: []service{}})
	upstreams := Upstreams{
		ABSURL: s.abs.URL, ABSToken: joinABSToken,
		GrimmoryURL: s.grimmory.URL, GrimmoryUsername: "hub-reader", GrimmoryPassword: "fixture-hub-password",
		GrimmoryAdminUsername: "fixture-admin", GrimmoryAdminPassword: "fixture-admin-password",
		BookBridgeURL: s.bridge.URL, BookBridgeAdminToken: joinBridgeToken,
		AuthentikURL: s.sso.URL, AuthentikToken: joinSSOToken, Timeout: 5 * time.Second,
	}
	opts := Options{ConfigPath: h.configPath, DBPath: t.TempDir() + "/hub.db", SecretKey: testSecret(1), Upstreams: upstreams,
		ReaderGroup: "readers", JoinPath: "book-hoard/join", PersonalEbookRoot: "/books/readers", PersonalAudioRoot: "/audiobooks/readers"}
	clients := upstreams.connect()
	h.startListen(opts, h.vault, clients.abs, poll.WallClock{})
	h.join = newJoinHub(opts, clients, func() time.Time { return poll.NowUTC(poll.WallClock{}) })
	if h.join == nil || h.listen == nil {
		t.Fatal("Join requests did not start")
	}
	t.Cleanup(func() {
		h.closing.Lock()
		h.closed = true
		h.closing.Unlock()
		h.workers.Wait()
	})
	return h
}

// joinSettle waits until the hub has done everything an Admin's request started.
func joinSettle(h *Server) { h.workers.Wait() }
