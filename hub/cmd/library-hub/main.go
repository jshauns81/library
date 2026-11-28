package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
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

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := serve(ctx, port); err != nil {
		log.Fatal(err)
	}
}

func serve(ctx context.Context, port string) error {
	libraryInterval, err := durationEnv("HUB_LIBRARY_INTERVAL", app.DefaultLibraryInterval)
	if err != nil {
		return err
	}
	downloadInterval, err := durationEnv("HUB_DOWNLOAD_INTERVAL", app.DefaultDownloadInterval)
	if err != nil {
		return err
	}
	timeout, err := durationEnv("HUB_ADAPTER_TIMEOUT", app.DefaultAdapterTimeout)
	if err != nil {
		return err
	}
	wantedLimit, err := durationEnv("HUB_WANTED_LIMIT", app.DefaultWantedLimit)
	if err != nil {
		return err
	}
	downloadingLimit, err := durationEnv("HUB_DOWNLOADING_LIMIT", app.DefaultDownloadingLimit)
	if err != nil {
		return err
	}
	bookdropLimit, err := durationEnv("HUB_BOOKDROP_LIMIT", app.DefaultBookdropLimit)
	if err != nil {
		return err
	}
	var bookdrop bool
	if raw := strings.TrimSpace(os.Getenv("GRIMMORY_BOOKDROP")); raw != "" {
		bookdrop, err = strconv.ParseBool(raw)
		if err != nil {
			return errors.New("GRIMMORY_BOOKDROP must be true or false")
		}
	}
	trusted, err := parseTrustedProxies(os.Getenv("HUB_TRUSTED_PROXIES"))
	if err != nil {
		return err
	}
	handler, err := app.Open(ctx, app.Options{
		ConfigPath:     env("HUB_CONFIG", "/config/services.json"),
		Title:          os.Getenv("HUB_TITLE"),
		AdminGroup:     env("HUB_ADMIN_GROUP", "authentik Admins"),
		DBPath:         env("HUB_DB", "/data/hub.db"),
		TrustedProxies: trusted,
		WantedLimit:    wantedLimit, DownloadingLimit: downloadingLimit, BookdropLimit: bookdropLimit,
		Upstreams: app.Upstreams{
			ABSURL: os.Getenv("ABS_URL"), ABSToken: os.Getenv("ABS_TOKEN"),
			GrimmoryURL: os.Getenv("GRIMMORY_URL"), GrimmoryUsername: os.Getenv("GRIMMORY_USERNAME"),
			GrimmoryPassword: os.Getenv("GRIMMORY_PASSWORD"),
			GrimmoryBookdrop: bookdrop,
			SyncthingURL:     os.Getenv("SYNCTHING_URL"), SyncthingAPIKey: os.Getenv("SYNCTHING_API_KEY"),
			SyncthingFolders: os.Getenv("SYNCTHING_FOLDERS"),
			LazyLibrarianURL: os.Getenv("LAZYLIBRARIAN_URL"), LazyAPIKey: os.Getenv("LAZYLIBRARIAN_API_KEY"),
			BookBridgeURL:              os.Getenv("BOOKBRIDGE_URL"),
			BookBridgeProgressReaders:  os.Getenv("BOOKBRIDGE_PROGRESS_READERS"),
			BookBridgeRemoteAuthHeader: os.Getenv("BOOKBRIDGE_REMOTE_AUTH_HEADER"),
			HardcoverToken:             os.Getenv("HARDCOVER_TOKEN"),
			LibraryInterval:            libraryInterval, DownloadInterval: downloadInterval, Timeout: timeout,
		},
	})
	if err != nil {
		return fmt.Errorf("initialize hub: %w", err)
	}
	defer handler.Close()
	srv := &http.Server{
		Addr:              net.JoinHostPort("0.0.0.0", port),
		Handler:           accessLog(handler),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      10 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	stopped := make(chan error, 1)
	go func() { stopped <- srv.ListenAndServe() }()
	select {
	case err := <-stopped:
		return err
	case <-ctx.Done():
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := srv.Shutdown(shutdown); err != nil && !errors.Is(err, http.ErrServerClosed) {
			return err
		}
		return nil
	}
}

func durationEnv(name string, fallback time.Duration) (time.Duration, error) {
	raw := os.Getenv(name)
	if raw == "" {
		return fallback, nil
	}
	d, err := time.ParseDuration(raw)
	const maxInterval = 365 * 24 * time.Hour
	if err != nil || d <= 0 || d > maxInterval {
		return 0, fmt.Errorf("%s must be a positive Go duration up to 365 days", name)
	}
	return d, nil
}

func validPort(port string) bool {
	p, err := strconv.ParseUint(port, 10, 16)
	return err == nil && p != 0
}

// accessLog logs every request except container healthchecks, as the Python hub did.
func accessLog(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/healthz" {
			log.Printf("%s %s %s", r.RemoteAddr, r.Method, r.URL.EscapedPath())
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

// parseTrustedProxies reads a comma-separated list of IP addresses or CIDR
// prefixes allowed to send requests to the hub.
func parseTrustedProxies(value string) ([]netip.Prefix, error) {
	var prefixes []netip.Prefix
	for item := range strings.SplitSeq(value, ",") {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		if prefix, err := netip.ParsePrefix(item); err == nil {
			prefixes = append(prefixes, prefix.Masked())
			continue
		}
		addr, err := netip.ParseAddr(item)
		if err != nil {
			return nil, fmt.Errorf("HUB_TRUSTED_PROXIES: invalid address or prefix %q", item)
		}
		prefixes = append(prefixes, netip.PrefixFrom(addr.Unmap(), addr.Unmap().BitLen()))
	}
	return prefixes, nil
}
