package adapters

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
)

// What Approve needs of Grimmory beyond the admin calls Sharing uses too:
// making a user, giving one a new password, seeing which folders exist, and
// signing in as the Reader to set what only the Reader can.

// CreateUser makes a Grimmory user who may download, use OPDS and sync an
// e-reader, with no library assigned. Kobo sync is never given: library
// assignment was not shown to hold on it (ADR 0023). Grimmory wants a
// password of 8 to 72 characters, a name and an email address.
func (g *GrimmoryAdmin) CreateUser(ctx context.Context, username, password, name, email string) error {
	if username == "" || len(password) < 8 || len(password) > 72 || name == "" || email == "" {
		return Failure{Code: "invalid_request"}
	}
	body := map[string]any{"username": username, "password": password, "name": name, "email": email,
		"permissionDownload": true, "permissionAccessOpds": true, "permissionSyncKoreader": true, "selectedLibraries": []int{}}
	return g.do(ctx, http.MethodPost, "/api/v1/auth/register", body, nil)
}

// SetPassword gives a user a new password, as an admin.
func (g *GrimmoryAdmin) SetPassword(ctx context.Context, userID int, password string) error {
	if userID <= 0 || len(password) < 8 || len(password) > 72 {
		return Failure{Code: "invalid_request"}
	}
	return g.do(ctx, http.MethodPut, "/api/v1/users/change-user-password", map[string]any{"userId": userID, "newPassword": password}, nil)
}

// GrimmoryAccount is a Grimmory user as Approve needs to see one before it
// links or makes anything: who it is, whether it is an admin there, and
// whether it still carries the mark Grimmory puts on a password it wants
// changed at the next sign-in.
type GrimmoryAccount struct {
	ID                     int
	Username, Name, Email  string
	Admin, DefaultPassword bool
}

type grimmoryAccount struct {
	ID          int    `json:"id"`
	Username    string `json:"username"`
	Name        string `json:"name"`
	Email       string `json:"email"`
	Permissions *struct {
		Admin bool `json:"admin"`
	} `json:"permissions"`
	DefaultPassword bool `json:"defaultPassword"`
}

func (a grimmoryAccount) account() GrimmoryAccount {
	return GrimmoryAccount{ID: a.ID, Username: a.Username, Name: a.Name, Email: a.Email,
		Admin: a.Permissions != nil && a.Permissions.Admin, DefaultPassword: a.DefaultPassword}
}

// Accounts lists every Grimmory user with whether it is an admin. A user
// listed without its permissions is not an answer the hub goes on: it could
// not tell an admin from anyone else.
func (g *GrimmoryAdmin) Accounts(ctx context.Context) ([]GrimmoryAccount, error) {
	var listed []grimmoryAccount
	if err := g.do(ctx, http.MethodGet, "/api/v1/users", nil, &listed); err != nil {
		return nil, err
	}
	if listed == nil {
		return nil, invalidResponse()
	}
	accounts := make([]GrimmoryAccount, 0, len(listed))
	for _, user := range listed {
		if user.ID <= 0 || user.Username == "" || user.Permissions == nil {
			return nil, invalidResponse()
		}
		accounts = append(accounts, user.account())
	}
	return accounts, nil
}

// DeleteUser removes a user. One that is already gone is not an error.
func (g *GrimmoryAdmin) DeleteUser(ctx context.Context, userID int) error {
	if userID <= 0 {
		return Failure{Code: "invalid_request"}
	}
	err := g.do(ctx, http.MethodDelete, "/api/v1/users/"+strconv.Itoa(userID), nil, nil)
	if statusIs(err, http.StatusNotFound) {
		return nil
	}
	return err
}

// Folders lists the folders inside one folder, as Grimmory sees its disks.
// Grimmory makes a library on a folder that is not there without a word, so
// this is how the hub learns whether a Personal library has anywhere to be.
func (g *GrimmoryAdmin) Folders(ctx context.Context, path string) ([]string, error) {
	if path == "" {
		return nil, Failure{Code: "invalid_request"}
	}
	var folders []string
	if err := g.do(ctx, http.MethodGet, "/api/v1/path?"+url.Values{"path": {path}}.Encode(), nil, &folders); err != nil {
		return nil, err
	}
	return folders, nil
}

// GrimmoryLogin calls Grimmory as one user, with that user's own sign-in.
type GrimmoryLogin struct {
	as *GrimmoryAdmin
}

// Login returns a client for the same Grimmory that signs in as another user.
func (g *GrimmoryAdmin) Login(username, password string) *GrimmoryLogin {
	return &GrimmoryLogin{as: &GrimmoryAdmin{account: &Grimmory{client: g.account.client, username: username, password: password}}}
}

// Me returns the user the sign-in belongs to.
func (l *GrimmoryLogin) Me(ctx context.Context) (GrimmoryUser, error) {
	me, err := l.Account(ctx)
	return GrimmoryUser{ID: me.ID, Username: me.Username, Email: me.Email}, err
}

// Account returns the user the sign-in belongs to, with the mark Grimmory
// keeps on a password it wants changed.
func (l *GrimmoryLogin) Account(ctx context.Context) (GrimmoryAccount, error) {
	var me grimmoryAccount
	if err := l.as.do(ctx, http.MethodGet, "/api/v1/users/me", nil, &me); err != nil {
		return GrimmoryAccount{}, err
	}
	if me.ID <= 0 || me.Username == "" {
		return GrimmoryAccount{}, invalidResponse()
	}
	return me.account(), nil
}

// ChangePassword changes this user's own password. It is the call that
// takes Grimmory's default-password mark off a user: a user an admin made
// carries the mark, and Grimmory's own sign-in page then makes the person
// choose another password. current is the password this sign-in was made with.
func (l *GrimmoryLogin) ChangePassword(ctx context.Context, current, password string) error {
	if current == "" || len(password) < 8 || len(password) > 72 || password == current {
		return Failure{Code: "invalid_request"}
	}
	return l.as.do(ctx, http.MethodPut, "/api/v1/users/change-password", map[string]string{"currentPassword": current, "newPassword": password}, nil)
}

// SetSyncLogin sets the login this user's e-reader syncs with, and switches
// the sync on. Setting the same login again changes nothing.
func (l *GrimmoryLogin) SetSyncLogin(ctx context.Context, username, password string) error {
	if username == "" || password == "" {
		return Failure{Code: "invalid_request"}
	}
	if err := l.as.do(ctx, http.MethodPut, "/api/v1/koreader-users/me", map[string]string{"username": username, "password": password}, nil); err != nil {
		return err
	}
	return l.as.do(ctx, http.MethodPatch, "/api/v1/koreader-users/me/sync?enabled=true", nil, nil)
}
