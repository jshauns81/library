package adapters

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeGrimmoryUsers stands in for the Grimmory routes Approve calls, as an
// admin and as the Reader, with a session for each.
type fakeGrimmoryUsers struct {
	*httptest.Server
	mutex    sync.Mutex
	logins   map[string]string // password by username
	sessions map[string]string // username by token
	ended    bool
	requests []string
	bodies   []string
}

func newFakeGrimmoryUsers(t *testing.T) *fakeGrimmoryUsers {
	t.Helper()
	fake := &fakeGrimmoryUsers{logins: map[string]string{"fixture-admin": "fixture-password"}, sessions: map[string]string{}}
	fake.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fake.mutex.Lock()
		defer fake.mutex.Unlock()
		raw, _ := io.ReadAll(r.Body)
		route := r.Method + " " + r.URL.Path
		if route == "POST /api/v1/auth/login" {
			var login map[string]string
			if json.Unmarshal(raw, &login) != nil || login["password"] == "" || fake.logins[login["username"]] != login["password"] {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			token := fmt.Sprintf("session-%d", len(fake.sessions)+1)
			fake.sessions[token] = login["username"]
			fmt.Fprintf(w, `{"accessToken":%q}`, token)
			return
		}
		who := fake.sessions[strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")]
		if who == "" || fake.ended {
			fake.ended = false
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		fake.requests = append(fake.requests, who+" "+route)
		fake.bodies = append(fake.bodies, string(raw))
		admin := who == "fixture-admin"
		switch {
		case route == "POST /api/v1/auth/register" && admin:
			var made map[string]any
			_ = json.Unmarshal(raw, &made)
			fake.logins[made["username"].(string)] = made["password"].(string)
			fmt.Fprint(w, `{"message":"User registered successfully"}`)
		case route == "PUT /api/v1/users/change-user-password" && admin:
			var change struct {
				UserID   int    `json:"userId"`
				Password string `json:"newPassword"`
			}
			if json.Unmarshal(raw, &change) != nil || change.UserID != 9 {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			fake.logins["new-reader"] = change.Password
		case route == "GET /api/v1/path" && admin:
			if r.URL.Query().Get("path") != "/books/readers" {
				fmt.Fprint(w, `[]`)
				return
			}
			fmt.Fprint(w, `["/books/readers/reader-one","/books/readers/new-reader"]`)
		case route == "GET /api/v1/users/me":
			fmt.Fprintf(w, `{"id":9,"username":%q,"name":"New Reader","email":"new-reader@example.org","permissions":{"admin":false}}`, who)
		case route == "PUT /api/v1/koreader-users/me":
			fmt.Fprintf(w, `{"id":2,"username":"new-reader","password":"x","passwordMD5":"y","syncEnabled":false,"syncWithWebReader":false}`)
		case route == "PATCH /api/v1/koreader-users/me/sync" && r.URL.Query().Get("enabled") == "true":
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusForbidden)
		}
	}))
	t.Cleanup(fake.Close)
	return fake
}

func TestGrimmoryAdminMakesAUser(t *testing.T) {
	fake := newFakeGrimmoryUsers(t)
	admin, err := NewGrimmoryAdmin(fake.URL, "fixture-admin", "fixture-password", 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	if err := admin.CreateUser(ctx, "new-reader", "first-fixture-password", "New Reader", "new-reader@example.org"); err != nil {
		t.Fatal(err)
	}
	var made map[string]any
	if err := json.Unmarshal([]byte(fake.bodies[0]), &made); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"username": "new-reader", "password": "first-fixture-password", "name": "New Reader", "email": "new-reader@example.org",
		"permissionDownload": true, "permissionAccessOpds": true, "permissionSyncKoreader": true, "selectedLibraries": []any{}}
	if !reflect.DeepEqual(made, want) {
		t.Fatalf("the user was made with %v", made)
	}
	// The password the hub made signs the Reader in, and the sign-in is theirs.
	me, err := admin.Login("new-reader", "first-fixture-password").Me(ctx)
	if err != nil || me.ID != 9 || me.Username != "new-reader" {
		t.Fatalf("me = %+v, %v", me, err)
	}

	// A new password replaces the old one: the old sign-in is refused, without a second try.
	if err := admin.SetPassword(ctx, 9, "second-fixture-password"); err != nil {
		t.Fatal(err)
	}
	if _, err := admin.Login("new-reader", "first-fixture-password").Me(ctx); !statusIs(err, http.StatusUnauthorized) {
		t.Errorf("the old password answered %v", err)
	}
	reader := admin.Login("new-reader", "second-fixture-password")
	if err := reader.SetSyncLogin(ctx, "new-reader", "fixture-sync-key"); err != nil {
		t.Fatal(err)
	}
	if got := fake.requests[len(fake.requests)-2:]; !reflect.DeepEqual(got, []string{"new-reader PUT /api/v1/koreader-users/me", "new-reader PATCH /api/v1/koreader-users/me/sync"}) ||
		fake.bodies[len(fake.bodies)-2] != `{"password":"fixture-sync-key","username":"new-reader"}` {
		t.Errorf("the sync login was set with %v %q", got, fake.bodies[len(fake.bodies)-2:])
	}

	// A session Grimmory ends is renewed once, for the admin as for a Reader.
	fake.ended = true
	folders, err := admin.Folders(ctx, "/books/readers")
	if err != nil || !reflect.DeepEqual(folders, []string{"/books/readers/reader-one", "/books/readers/new-reader"}) {
		t.Fatalf("folders = %v, %v", folders, err)
	}
	if folders, err := admin.Folders(ctx, "/books/nowhere"); err != nil || len(folders) != 0 {
		t.Errorf("folders of nowhere = %v, %v", folders, err)
	}

	// What Grimmory would refuse is not sent, and a Reader's sign-in gets no admin route.
	before := len(fake.requests)
	for name, err := range map[string]error{
		"a short password": admin.CreateUser(ctx, "new-reader", "short", "New Reader", "new-reader@example.org"),
		"a long password":  admin.SetPassword(ctx, 9, strings.Repeat("p", 73)),
		"no email":         admin.CreateUser(ctx, "new-reader", "first-fixture-password", "New Reader", ""),
		"no user":          admin.SetPassword(ctx, 0, "second-fixture-password"),
		"no folder":        func() error { _, err := admin.Folders(ctx, ""); return err }(),
		"no sync login":    reader.SetSyncLogin(ctx, "", "fixture-sync-key"),
	} {
		if err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	if len(fake.requests) != before {
		t.Errorf("a refused call reached Grimmory: %v", fake.requests[before:])
	}
	for _, body := range fake.bodies {
		if strings.Contains(body, "permissionSyncKobo") || strings.Contains(body, "permissionAdmin") {
			t.Errorf("a user was given Kobo sync or admin: %s", body)
		}
	}
}

// grimmoryAccountsFake answers the three calls Approve uses to see who a
// user is, to take the default-password mark off one and to remove one.
func grimmoryAccountsFake(t *testing.T, users string) (*GrimmoryAdmin, *[]string) {
	t.Helper()
	var requests []string
	passwords := map[string]string{"fixture-admin": "fixture-password", "new-reader": "first-fixture-password"}
	marked := true
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		route := r.Method + " " + r.URL.Path
		if route == "POST /api/v1/auth/login" {
			var login map[string]string
			if json.Unmarshal(raw, &login) != nil || login["password"] == "" || passwords[login["username"]] != login["password"] {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			fmt.Fprintf(w, `{"accessToken":%q}`, "session-of-"+login["username"])
			return
		}
		who := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer session-of-")
		requests = append(requests, who+" "+route+" "+string(raw))
		switch {
		case route == "GET /api/v1/users" && who == "fixture-admin":
			fmt.Fprint(w, users)
		case route == "GET /api/v1/users/me" && who == "new-reader":
			fmt.Fprintf(w, `{"id":9,"username":"new-reader","name":"New Reader","email":"new-reader@example.org","permissions":{"admin":false},"defaultPassword":%v}`, marked)
		case route == "PUT /api/v1/users/change-password" && who == "new-reader":
			var change struct{ CurrentPassword, NewPassword string }
			if json.Unmarshal(raw, &change) != nil || change.CurrentPassword != passwords[who] || len(change.NewPassword) < 6 {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			passwords[who], marked = change.NewPassword, false
		case route == "DELETE /api/v1/users/9" && who == "fixture-admin":
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodDelete && who == "fixture-admin":
			w.WriteHeader(http.StatusNotFound)
		default:
			w.WriteHeader(http.StatusForbidden)
		}
	}))
	t.Cleanup(fake.Close)
	admin, err := NewGrimmoryAdmin(fake.URL, "fixture-admin", "fixture-password", 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	return admin, &requests
}

func TestGrimmoryAccountsSayWhoIsAnAdmin(t *testing.T) {
	admin, _ := grimmoryAccountsFake(t, `[
		{"id":1,"username":"fixture-admin","name":"Admin","email":"admin@example.org","permissions":{"admin":true,"canDownload":true},"defaultPassword":false},
		{"id":9,"username":"new-reader","name":null,"email":null,"permissions":{"admin":false},"defaultPassword":true}]`)
	accounts, err := admin.Accounts(t.Context())
	want := []GrimmoryAccount{
		{ID: 1, Username: "fixture-admin", Name: "Admin", Email: "admin@example.org", Admin: true},
		{ID: 9, Username: "new-reader", DefaultPassword: true}}
	if err != nil || !reflect.DeepEqual(accounts, want) {
		t.Fatalf("accounts = %+v, %v", accounts, err)
	}
	// A user listed without its permissions could be an admin: the hub does not go on that answer.
	for name, users := range map[string]string{
		"no permissions": `[{"id":9,"username":"new-reader"}]`,
		"no name":        `[{"id":9,"permissions":{"admin":false}}]`,
		"not a list":     `null`,
	} {
		admin, _ := grimmoryAccountsFake(t, users)
		if accounts, err := admin.Accounts(t.Context()); err == nil {
			t.Errorf("%s: accepted as %+v", name, accounts)
		}
	}
}

func TestGrimmoryDefaultPasswordMarkIsTakenOff(t *testing.T) {
	admin, requests := grimmoryAccountsFake(t, `[]`)
	ctx := t.Context()
	reader := admin.Login("new-reader", "first-fixture-password")
	me, err := reader.Account(ctx)
	if err != nil || me.ID != 9 || !me.DefaultPassword || me.Admin {
		t.Fatalf("me = %+v, %v", me, err)
	}
	if err := reader.ChangePassword(ctx, "first-fixture-password", "second-fixture-password"); err != nil {
		t.Fatal(err)
	}
	if got := (*requests)[len(*requests)-1]; got != `new-reader PUT /api/v1/users/change-password {"currentPassword":"first-fixture-password","newPassword":"second-fixture-password"}` {
		t.Errorf("the password was changed with %s", got)
	}
	me, err = admin.Login("new-reader", "second-fixture-password").Account(ctx)
	if err != nil || me.DefaultPassword {
		t.Errorf("after the change me = %+v, %v", me, err)
	}
	// What Grimmory would refuse is not sent.
	before := len(*requests)
	if reader.ChangePassword(ctx, "", "second-fixture-password") == nil || reader.ChangePassword(ctx, "first-fixture-password", "short") == nil ||
		reader.ChangePassword(ctx, "the-same-fixture-password", "the-same-fixture-password") == nil || len(*requests) != before {
		t.Error("a change Grimmory would refuse was sent")
	}
}

func TestGrimmoryAdminRemovesAUser(t *testing.T) {
	admin, requests := grimmoryAccountsFake(t, `[]`)
	ctx := t.Context()
	if err := admin.DeleteUser(ctx, 9); err != nil {
		t.Fatal(err)
	}
	// One who is already gone is not an error, and nobody is removed without an id.
	if err := admin.DeleteUser(ctx, 99); err != nil {
		t.Errorf("removing nobody answered %v", err)
	}
	if admin.DeleteUser(ctx, 0) == nil || len(*requests) != 2 || !strings.HasPrefix((*requests)[0], "fixture-admin DELETE /api/v1/users/9") {
		t.Errorf("requests = %v", *requests)
	}
}
