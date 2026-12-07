package adapters

import (
	"context"
	"encoding/json"
	"net/http"
)

// What the hub changes in Audiobookshelf with its own admin key to set up a
// Reader and to share with one: who may open which libraries and which tags.

// ABSUser is an Audiobookshelf user and what it may open. Libraries and Tags
// count only while AllLibraries and AllTags are false; Tags is then an
// allow-list. Explicit says whether the user is shown explicit Books.
type ABSUser struct {
	ID, Username, Email, Type string
	Libraries, Tags           []string
	AllLibraries, AllTags     bool
	Explicit                  bool
}

// ABSLibrary is an Audiobookshelf library of Books and the folders it reads.
type ABSLibrary struct {
	ID, Name string
	Folders  []string
}

// Users lists every user, whether or not it can sign in.
func (a *Audiobookshelf) Users(ctx context.Context) ([]ABSUser, error) {
	if a.token == "" {
		return nil, Failure{Code: "missing_credentials"}
	}
	ctx, cancel := context.WithTimeout(ctx, a.timeout)
	defer cancel()
	var listed struct {
		Users []struct {
			ID          string   `json:"id"`
			Username    string   `json:"username"`
			Email       string   `json:"email"`
			Type        string   `json:"type"`
			Libraries   []string `json:"librariesAccessible"`
			Tags        []string `json:"itemTagsSelected"`
			Permissions struct {
				AllLibraries bool `json:"accessAllLibraries"`
				AllTags      bool `json:"accessAllTags"`
				Explicit     bool `json:"accessExplicitContent"`
			} `json:"permissions"`
		} `json:"users"`
	}
	if err := a.json(ctx, http.MethodGet, "/api/users", a.token, nil, &listed); err != nil {
		return nil, err
	}
	if listed.Users == nil {
		return nil, invalidResponse()
	}
	users := make([]ABSUser, 0, len(listed.Users))
	for _, user := range listed.Users {
		if !validABSID(user.ID) || user.Username == "" {
			return nil, invalidResponse()
		}
		users = append(users, ABSUser{ID: user.ID, Username: user.Username, Email: user.Email, Type: user.Type,
			Libraries: user.Libraries, Tags: user.Tags, AllLibraries: user.Permissions.AllLibraries,
			AllTags: user.Permissions.AllTags, Explicit: user.Permissions.Explicit})
	}
	return users, nil
}

// UpdateUser sets what a user may open: its libraries, its tags and the four
// permissions that decide how they are read. Tags are always an allow-list.
// Nothing else about the user is changed, and its other permissions are kept.
func (a *Audiobookshelf) UpdateUser(ctx context.Context, u ABSUser) error {
	if !validABSID(u.ID) {
		return Failure{Code: "invalid_request"}
	}
	ctx, cancel := context.WithTimeout(ctx, a.timeout)
	defer cancel()
	libraries, tags := u.Libraries, u.Tags
	if libraries == nil {
		libraries = []string{}
	}
	if tags == nil {
		tags = []string{}
	}
	body, err := json.Marshal(map[string]any{
		"librariesAccessible": libraries, "itemTagsSelected": tags,
		"permissions": map[string]bool{"accessAllLibraries": u.AllLibraries, "accessAllTags": u.AllTags,
			"selectedTagsNotAccessible": false, "accessExplicitContent": u.Explicit},
	})
	if err != nil {
		return Failure{Code: "invalid_request"}
	}
	_, err = a.request(ctx, http.MethodPatch, "/api/users/"+u.ID, a.token, body)
	return err
}

type absBookLibrary struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	MediaType string `json:"mediaType"`
	Folders   []struct {
		Path string `json:"fullPath"`
	} `json:"folders"`
}

func (l absBookLibrary) library() (ABSLibrary, error) {
	if !validABSID(l.ID) {
		return ABSLibrary{}, invalidResponse()
	}
	library := ABSLibrary{ID: l.ID, Name: l.Name}
	for _, folder := range l.Folders {
		library.Folders = append(library.Folders, folder.Path)
	}
	return library, nil
}

// Libraries lists the libraries that hold Books. A library of podcasts is left out.
func (a *Audiobookshelf) Libraries(ctx context.Context) ([]ABSLibrary, error) {
	ctx, cancel := context.WithTimeout(ctx, a.timeout)
	defer cancel()
	var listed struct {
		Libraries []absBookLibrary `json:"libraries"`
	}
	if err := a.json(ctx, http.MethodGet, "/api/libraries", a.token, nil, &listed); err != nil {
		return nil, err
	}
	if listed.Libraries == nil {
		return nil, invalidResponse()
	}
	libraries := make([]ABSLibrary, 0, len(listed.Libraries))
	for _, entry := range listed.Libraries {
		library, err := entry.library()
		if err != nil {
			return nil, err
		}
		if entry.MediaType == "book" {
			libraries = append(libraries, library)
		}
	}
	return libraries, nil
}

// CreateLibrary makes a library of Books that reads one folder, as
// Audiobookshelf sees the folder.
func (a *Audiobookshelf) CreateLibrary(ctx context.Context, name, folder string) (ABSLibrary, error) {
	if name == "" || folder == "" {
		return ABSLibrary{}, Failure{Code: "invalid_request"}
	}
	ctx, cancel := context.WithTimeout(ctx, a.timeout)
	defer cancel()
	body, err := json.Marshal(map[string]any{"name": name, "folders": []map[string]string{{"fullPath": folder}}, "mediaType": "book"})
	if err != nil {
		return ABSLibrary{}, Failure{Code: "invalid_request"}
	}
	var made absBookLibrary
	if err := a.json(ctx, http.MethodPost, "/api/libraries", a.token, body, &made); err != nil {
		return ABSLibrary{}, err
	}
	return made.library()
}
