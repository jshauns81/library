package app

import (
	"net/http"
	"slices"
	"testing"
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
