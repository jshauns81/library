package app

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"mime"
	"net/http"
	"net/url"
	"strings"
)

func (h *Server) csrfToken(who reader) string {
	mac := hmac.New(sha256.New, h.csrfKey[:])
	mac.Write([]byte(strings.TrimSpace(who.Username)))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func sameOrigin(r *http.Request) bool {
	origins := r.Header.Values("Origin")
	if len(origins) == 0 || (len(origins) == 1 && origins[0] == "null") {
		// The no-referrer policy can hide the Origin of a browser form POST.
		// Fetch Metadata still identifies a navigation from this origin.
		sites := r.Header.Values("Sec-Fetch-Site")
		return len(sites) == 1 && sites[0] == "same-origin"
	}
	if len(origins) != 1 {
		return false
	}
	origin, err := url.Parse(origins[0])
	if err != nil || origin.User != nil || origin.Opaque != "" || origin.Path != "" ||
		origin.RawQuery != "" || origin.Fragment != "" || origin.ForceQuery || origin.Hostname() == "" {
		return false
	}
	scheme := "http"
	forwardedProto, _, _ := strings.Cut(r.Header.Get("X-Forwarded-Proto"), ",")
	if r.TLS != nil || strings.EqualFold(strings.TrimSpace(forwardedProto), "https") {
		scheme = "https"
	}
	return origin.Scheme == scheme && strings.EqualFold(origin.Host, r.Host)
}

func (h *Server) validPost(w http.ResponseWriter, r *http.Request, who reader) bool {
	if strings.TrimSpace(who.Username) == "" {
		http.Error(w, "sign in to continue", http.StatusUnauthorized)
		return false
	}
	contentType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if !sameOrigin(r) || contentType != "application/x-www-form-urlencoded" {
		http.Error(w, "invalid form origin", http.StatusForbidden)
		return false
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "invalid form", http.StatusBadRequest)
		return false
	}
	values := r.PostForm["csrf"]
	if len(values) != 1 || !hmac.Equal([]byte(values[0]), []byte(h.csrfToken(who))) {
		http.Error(w, "invalid form token", http.StatusForbidden)
		return false
	}
	return true
}
