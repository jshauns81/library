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
	if _, err := strconv.ParseUint(port, 10, 16); err != nil {
		log.Fatal("PORT must be a valid TCP port")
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
	log.Fatal(http.ListenAndServe(net.JoinHostPort("0.0.0.0", port), handler))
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
