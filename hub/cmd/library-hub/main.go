package main

import (
	"log"
	"net"
	"net/http"
	"os"
	"strconv"
	"time"

	"github.com/jshauns81/library/hub/app"
)

func main() {
	port := env("PORT", "8080")
	if !validPort(port) {
		log.Fatal("PORT must be a TCP port from 1 to 65535")
	}
	if len(os.Args) > 1 {
		if len(os.Args) != 2 || os.Args[1] != "healthcheck" {
			log.Fatal("usage: library-hub [healthcheck]")
		}
		if !healthy(port) {
			os.Exit(1)
		}
		return
	}

	handler := app.New(env("HUB_CONFIG", "/config/services.json"), os.Getenv("HUB_TITLE"), env("HUB_ADMIN_GROUP", "authentik Admins"))
	srv := &http.Server{
		Addr:              net.JoinHostPort("0.0.0.0", port),
		Handler:           accessLog(handler),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		// /api/status may wait for a full probe round (4 s per batch of 8).
		WriteTimeout: 60 * time.Second,
		IdleTimeout:  60 * time.Second,
	}
	log.Fatal(srv.ListenAndServe())
}

func validPort(port string) bool {
	p, err := strconv.ParseUint(port, 10, 16)
	return err == nil && p != 0
}

// accessLog logs every request except container healthchecks, as the Python hub did.
func accessLog(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/healthz" {
			log.Printf("%s %s %s", r.RemoteAddr, r.Method, r.URL.RequestURI())
		}
		next.ServeHTTP(w, r)
	})
}

func env(name, fallback string) string {
	if value, ok := os.LookupEnv(name); ok {
		return value
	}
	return fallback
}

func healthy(port string) bool {
	client := http.Client{
		Timeout: 4 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	resp, err := client.Get("http://" + net.JoinHostPort("127.0.0.1", port) + "/healthz")
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}
