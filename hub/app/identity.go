package app

import (
	"net/http"
	"strings"
)

type visitor struct {
	Username string `json:"username"`
	Name     string `json:"name"`
	Admin    bool   `json:"admin"`
}

func readVisitor(headers http.Header, adminGroup string) visitor {
	who := visitor{
		Username: headers.Get("X-authentik-username"),
		Name:     headers.Get("X-authentik-name"),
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
