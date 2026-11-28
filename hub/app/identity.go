package app

import (
	"net/http"
	"strings"

	"github.com/jshauns81/library/hub/adapters"
)

type visitor struct {
	Username string `json:"username"`
	Name     string `json:"name"`
	Email    string `json:"-"`
	Admin    bool   `json:"admin"`
}

func readVisitor(headers http.Header, adminGroup string) visitor {
	who := visitor{
		Username: headers.Get("X-authentik-username"),
		Name:     headers.Get("X-authentik-name"),
		Email:    headers.Get("X-authentik-email"),
	}
	if who.Name == "" {
		who.Name = who.Username
	}
	if who.Name == "" {
		who.Name = "reader"
	}
	for group := range strings.SplitSeq(headers.Get("X-authentik-groups"), "|") {
		if group != "" && group == adminGroup {
			who.Admin = true
			break
		}
	}
	return who
}

func visibleServices(services []service, who visitor) []service {
	if who.Admin {
		return services
	}
	var visible []service
	for _, tile := range services {
		if !tile.Admin {
			visible = append(visible, tile)
		}
	}
	return visible
}

// Match a single account. An ambiguous identity must never expose either account.
func matchReader(readers []adapters.Reader, who visitor, aliases map[string]string) *adapters.Reader {
	username := strings.TrimSpace(who.Username)
	email := strings.TrimSpace(who.Email)
	var mapped string
	var hasAlias bool
	for alias, target := range aliases {
		if username != "" && strings.EqualFold(alias, username) {
			if hasAlias {
				return nil
			}
			mapped, hasAlias = strings.TrimSpace(target), true
		}
	}
	if hasAlias {
		return uniqueReader(readers, mapped, func(r adapters.Reader) string { return r.Username })
	}
	if username != "" {
		match, ambiguous := findReader(readers, username, func(r adapters.Reader) string { return r.Username })
		if match != nil || ambiguous {
			return match
		}
	}
	return uniqueReader(readers, email, func(r adapters.Reader) string { return r.Email })
}

func uniqueReader(readers []adapters.Reader, identity string, field func(adapters.Reader) string) *adapters.Reader {
	match, _ := findReader(readers, identity, field)
	return match
}

func findReader(readers []adapters.Reader, identity string, field func(adapters.Reader) string) (*adapters.Reader, bool) {
	if identity == "" {
		return nil, false
	}
	var match *adapters.Reader
	for i := range readers {
		if strings.EqualFold(field(readers[i]), identity) {
			if match != nil {
				return nil, true
			}
			match = &readers[i]
		}
	}
	return match, false
}
