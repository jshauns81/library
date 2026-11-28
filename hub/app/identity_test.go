package app

import (
	"net/http"
	"slices"
	"testing"

	"github.com/jshauns81/library/hub/adapters"
)

func TestReadVisitor(t *testing.T) {
	tests := []struct {
		name     string
		username string
		display  string
		groups   string
		want     visitor
	}{
		{name: "no headers", want: visitor{Name: "reader"}},
		{name: "username fallback", username: "test-reader", want: visitor{Username: "test-reader", Name: "test-reader"}},
		{
			name: "admin group in pipe-separated list", username: "test-admin", display: "Test Admin",
			groups: "readers||hub-admins|", want: visitor{Username: "test-admin", Name: "Test Admin", Admin: true},
		},
		{
			name: "exact group match", display: "Test Reader", groups: "other-hub-admins| hub-admins|Hub-Admins",
			want: visitor{Name: "Test Reader"},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			headers := make(http.Header)
			headers.Set("X-authentik-username", test.username)
			headers.Set("X-authentik-name", test.display)
			headers.Set("X-authentik-groups", test.groups)
			if got := readVisitor(headers, "hub-admins"); got != test.want {
				t.Errorf("readVisitor = %+v, want %+v", got, test.want)
			}
		})
	}
}

func TestVisibleServices(t *testing.T) {
	public := service{ID: "public"}
	hidden := service{ID: "hidden", Admin: true}
	services := []service{public, hidden}
	if got := visibleServices(services, visitor{}); !slices.Equal(got, []service{public}) {
		t.Errorf("reader sees %v, want only public", got)
	}
	if got := visibleServices(services, visitor{Admin: true}); !slices.Equal(got, services) {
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
		who     visitor
		aliases map[string]string
		want    string
	}{
		{name: "username before email", who: visitor{Username: "TEST-ALPHA", Email: "bravo@example.org"}, want: "test-alpha"},
		{name: "email fallback", who: visitor{Username: "unmatched", Email: "BRAVO@example.org"}, want: "test-bravo"},
		{name: "configured alias", who: visitor{Username: "auth-alpha"}, aliases: map[string]string{"auth-alpha": "test-alpha"}, want: "test-alpha"},
		{name: "case colliding aliases", who: visitor{Username: "auth-alpha"}, aliases: map[string]string{"auth-alpha": "test-alpha", "AUTH-ALPHA": "test-bravo"}},
		{name: "ambiguous email", who: visitor{Email: "shared@example.org"}},
		{name: "no match", who: visitor{Username: "unmatched"}},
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
