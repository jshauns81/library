package app

import (
	"net/http"
	"slices"
	"testing"

	"github.com/jshauns81/library/hub/adapters"
)

func TestReadReader(t *testing.T) {
	tests := []struct {
		name     string
		username string
		display  string
		groups   string
		want     reader
	}{
		{name: "no headers"},
		{name: "groups without username", username: " ", groups: "hub-admins"},
		{name: "username fallback", username: "test-reader", want: reader{Username: "test-reader", Name: "test-reader"}},
		{
			name: "admin group in pipe-separated list", username: "test-admin", display: "Test Admin",
			groups: "readers||hub-admins|", want: reader{Username: "test-admin", Name: "Test Admin", Admin: true},
		},
		{
			name: "exact group match", username: "test-reader", display: "Test Reader", groups: "other-hub-admins| hub-admins|Hub-Admins",
			want: reader{Username: "test-reader", Name: "Test Reader"},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			headers := make(http.Header)
			headers.Set("X-authentik-username", test.username)
			headers.Set("X-authentik-name", test.display)
			headers.Set("X-authentik-groups", test.groups)
			if got := readReader(headers, "hub-admins"); got != test.want {
				t.Errorf("readReader = %+v, want %+v", got, test.want)
			}
		})
	}
}

func TestVisibleServices(t *testing.T) {
	public := service{ID: "public"}
	hidden := service{ID: "hidden", Admin: true}
	services := []service{public, hidden}
	if got := visibleServices(services, reader{}); !slices.Equal(got, []service{public}) {
		t.Errorf("reader sees %v, want only public", got)
	}
	if got := visibleServices(services, reader{Admin: true}); !slices.Equal(got, services) {
		t.Errorf("admin sees %v, want both services", got)
	}
}

func TestMatchReader(t *testing.T) {
	readers := []adapters.Reader{
		{Username: "test-alpha", Email: "alpha@example.org"},
		{Username: "test-bravo", Email: "bravo@example.org"},
		{Username: "test-shared-one", Email: "shared@example.org"},
		{Username: "test-shared-two", Email: "shared@example.org"},
	}
	cases := []struct {
		name    string
		who     reader
		aliases map[string]string
		want    string
	}{
		{name: "username before email", who: reader{Username: "TEST-ALPHA", Email: "bravo@example.org"}, want: "test-alpha"},
		{name: "email fallback", who: reader{Username: "unmatched", Email: "BRAVO@example.org"}, want: "test-bravo"},
		{name: "configured alias", who: reader{Username: "auth-alpha"}, aliases: map[string]string{"auth-alpha": "test-alpha"}, want: "test-alpha"},
		{name: "case colliding aliases", who: reader{Username: "auth-alpha"}, aliases: map[string]string{"auth-alpha": "test-alpha", "AUTH-ALPHA": "test-bravo"}},
		{name: "ambiguous email", who: reader{Email: "shared@example.org"}},
		{name: "no match", who: reader{Username: "unmatched"}},
		{name: "empty headers"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			user := matchReader(readers, tc.who, tc.aliases)
			got := ""
			if user != nil {
				got = user.Username
			}
			if got != tc.want {
				t.Errorf("matched %q, want %q", got, tc.want)
			}
		})
	}
}
