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

var version = "dev"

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

	opts, err := loadOptions()
	if err != nil {
		log.Fatal(err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := serve(ctx, port, opts); err != nil {
		log.Fatalf("hub stopped error_class=%T", err)
	}
}

func loadOptions() (app.Options, error) {
	libraryInterval, err := durationEnv("HUB_LIBRARY_INTERVAL", app.DefaultLibraryInterval)
	if err != nil {
		return app.Options{}, err
	}
	downloadInterval, err := durationEnv("HUB_DOWNLOAD_INTERVAL", app.DefaultDownloadInterval)
	if err != nil {
		return app.Options{}, err
	}
	timeout, err := durationEnv("HUB_ADAPTER_TIMEOUT", app.DefaultAdapterTimeout)
	if err != nil {
		return app.Options{}, err
	}
	wantedLimit, err := durationEnv("HUB_WANTED_LIMIT", app.DefaultWantedLimit)
	if err != nil {
		return app.Options{}, err
	}
	downloadingLimit, err := durationEnv("HUB_DOWNLOADING_LIMIT", app.DefaultDownloadingLimit)
	if err != nil {
		return app.Options{}, err
	}
	bookdropLimit, err := durationEnv("HUB_BOOKDROP_LIMIT", app.DefaultBookdropLimit)
	if err != nil {
		return app.Options{}, err
	}
	keeperMode := env("HUB_KEEPER_MODE", app.KeeperOff)
	if keeperMode == "" {
		keeperMode = app.KeeperOff
	}
	if !app.ValidKeeperMode(keeperMode) {
		return app.Options{}, errors.New("HUB_KEEPER_MODE must be off, observe or act")
	}
	refileAfter, err := durationEnv("HUB_KEEPER_REFILE_AFTER", app.DefaultKeeperRefileAfter)
	if err != nil {
		return app.Options{}, err
	}
	giveUpAfter, err := durationEnv("HUB_KEEPER_GIVE_UP_AFTER", app.DefaultKeeperGiveUpAfter)
	if err != nil {
		return app.Options{}, err
	}
	var bookdrop bool
	if raw := strings.TrimSpace(os.Getenv("GRIMMORY_BOOKDROP")); raw != "" {
		bookdrop, err = strconv.ParseBool(raw)
		if err != nil {
			return app.Options{}, errors.New("GRIMMORY_BOOKDROP must be true or false")
		}
	}
	secretKey := os.Getenv("HUB_SECRET_KEY")
	if err := app.CheckSecretKey(secretKey); err != nil {
		return app.Options{}, err
	}
	joinBytes := int64(app.DefaultListenJoinBytes)
	if raw := strings.TrimSpace(os.Getenv("HUB_LISTEN_JOIN_BYTES")); raw != "" {
		joinBytes, err = strconv.ParseInt(raw, 10, 64)
		if err != nil || joinBytes <= 0 {
			return app.Options{}, errors.New("HUB_LISTEN_JOIN_BYTES must be a whole number of bytes above zero")
		}
	}
	joinKeep, err := durationEnv("HUB_LISTEN_JOIN_KEEP", app.DefaultListenJoinKeep)
	if err != nil {
		return app.Options{}, err
	}
	pushSubject := strings.TrimSpace(os.Getenv("HUB_PUSH_SUBJECT"))
	if pushSubject != "" && !strings.HasPrefix(pushSubject, "https://") && !strings.HasPrefix(pushSubject, "mailto:") {
		return app.Options{}, errors.New("HUB_PUSH_SUBJECT must be an https:// or mailto: address")
	}
	trusted, err := parseTrustedProxies(os.Getenv("HUB_TRUSTED_PROXIES"))
	if err != nil {
		return app.Options{}, err
	}
	allowAnyPeer := strings.TrimSpace(os.Getenv("HUB_ALLOW_ANY_PEER"))
	if allowAnyPeer != "" && allowAnyPeer != "false" && allowAnyPeer != "true" {
		return app.Options{}, errors.New("HUB_ALLOW_ANY_PEER must be true or false")
	}
	return app.Options{
		Version:        version,
		ConfigPath:     env("HUB_CONFIG", "/config/services.json"),
		Title:          os.Getenv("HUB_TITLE"),
		AdminGroup:     env("HUB_ADMIN_GROUP", "authentik Admins"),
		DBPath:         env("HUB_DB", "/data/hub.db"),
		TrustedProxies: trusted,
		AllowAnyPeer:   allowAnyPeer == "true",
		WantedLimit:    wantedLimit, DownloadingLimit: downloadingLimit, BookdropLimit: bookdropLimit,
		Keeper:    app.KeeperOptions{Mode: keeperMode, RefileAfter: refileAfter, GiveUpAfter: giveUpAfter},
		SecretKey: secretKey, ListenJoinBytes: joinBytes, ListenJoinKeep: joinKeep,
		ReaderGroup: strings.TrimSpace(os.Getenv("HUB_READER_GROUP")), JoinPath: strings.Trim(strings.TrimSpace(os.Getenv("HUB_JOIN_PATH")), "/"),
		PersonalEbookRoot: personalRoot("HUB_PERSONAL_EBOOK_ROOT"), PersonalAudioRoot: personalRoot("HUB_PERSONAL_AUDIO_ROOT"),
		PushSubject: pushSubject,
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
			OllamaURL:                  os.Getenv("OLLAMA_URL"),
			OllamaModel:                os.Getenv("OLLAMA_MODEL"),
			OllamaEmbedModel:           os.Getenv("OLLAMA_EMBED_MODEL"),
			BLCatalogURL:               os.Getenv("BL_CATALOG_URL"),
			LazyHardcoverIDs:           strings.TrimSpace(os.Getenv("LAZYLIBRARIAN_BOOK_IDS")) == "hardcover",
			AuthentikURL:               strings.TrimSpace(os.Getenv("AUTHENTIK_URL")),
			AuthentikToken:             strings.TrimSpace(os.Getenv("AUTHENTIK_TOKEN")),
			GrimmoryAdminUsername:      os.Getenv("GRIMMORY_ADMIN_USERNAME"),
			GrimmoryAdminPassword:      os.Getenv("GRIMMORY_ADMIN_PASSWORD"),
			BookBridgeAdminToken:       strings.TrimSpace(os.Getenv("BOOKBRIDGE_ADMIN_TOKEN")),
			LibraryInterval:            libraryInterval, DownloadInterval: downloadInterval, Timeout: timeout,
		},
	}, nil
}

func logStartup(logger *log.Logger, port string, opts app.Options, sources []string) {
	mode := "restricted"
	if opts.AllowAnyPeer {
		mode = "trust-all"
		logger.Print("WARNING: HUB_ALLOW_ANY_PEER=true. Sign-in headers are accepted from every peer.")
	}
	dbPath := opts.DBPath
	if strings.ContainsAny(dbPath, "?:#@") {
		dbPath = "(local path)"
	}
	keeper := opts.Keeper.Mode
	if !app.ValidKeeperMode(keeper) {
		keeper = app.KeeperOff
	}
	logger.Printf("library-hub started version=%q port=%s db_path=%q sources=%q trusted_proxies=%s keeper=%s",
		opts.Version, port, dbPath, strings.Join(sources, ", "), mode, keeper)
	if strings.TrimSpace(opts.SecretKey) == "" {
		logger.Print("Listen is off: HUB_SECRET_KEY is not set, so audiobooks open in Audiobookshelf.")
	}
}

// partNeeds says, for each part the hub may leave off, what switches it on.
var partNeeds = map[string]string{
	"Join requests": "HUB_SECRET_KEY, AUTHENTIK_URL and AUTHENTIK_TOKEN, and for each Service a Reader is set up in: ABS_TOKEN, the GRIMMORY_ADMIN login, BOOKBRIDGE_ADMIN_TOKEN",
	"Sharing":       "HUB_SECRET_KEY, ABS_TOKEN and the GRIMMORY_ADMIN login",
	"Notices":       "HUB_SECRET_KEY, and HUB_PUSH_SUBJECT to reach a phone",
	"Read":          "HUB_SECRET_KEY and GRIMMORY_URL",
}

// logParts writes one line for each part that is off. It names settings and
// never a value.
func logParts(logger *log.Logger, parts []app.Part) {
	for _, part := range parts {
		if !part.On {
			logger.Printf("%s: off. Needs %s.", part.Name, partNeeds[part.Name])
		}
	}
}

// personalRoot reads the folder that holds every Reader's Personal library,
// as the Service sees it, without a slash at its end.
func personalRoot(name string) string {
	root := strings.TrimSpace(os.Getenv(name))
	if trimmed := strings.TrimRight(root, "/"); trimmed != "" {
		return trimmed
	}
	return root
}

func serve(ctx context.Context, port string, opts app.Options) error {
	handler, err := app.Open(ctx, opts)
	if err != nil {
		return err
	}
	logStartup(log.Default(), port, opts, handler.EnabledSources())
	logParts(log.Default(), handler.Parts())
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
			log.Print("HTTP request")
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
			return nil, errors.New("HUB_TRUSTED_PROXIES must contain only IP addresses or CIDR prefixes")
		}
		prefixes = append(prefixes, netip.PrefixFrom(addr.Unmap(), addr.Unmap().BitLen()))
	}
	return prefixes, nil
}
