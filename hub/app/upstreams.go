package app

import (
	"context"
	"crypto/sha256"
	"fmt"
	"strings"
	"time"

	"github.com/jshauns81/library/hub/adapters"
	"github.com/jshauns81/library/hub/poll"
	"github.com/jshauns81/library/hub/store"
)

const (
	DefaultLibraryInterval  = 5 * time.Minute
	DefaultDownloadInterval = 30 * time.Second
	DefaultAdapterTimeout   = 20 * time.Second

	absID           = "abs"
	grimmoryID      = "grimmory"
	lazyLibrarianID = store.LazyLibrarianID
	bookBridgeID    = "bridge"
)

type Upstreams struct {
	ABSURL, ABSToken                           string
	GrimmoryURL, GrimmoryUsername              string
	GrimmoryPassword                           string
	GrimmoryBookdrop                           bool
	SyncthingURL, SyncthingAPIKey              string
	SyncthingFolders                           string
	LazyLibrarianURL, LazyAPIKey               string
	BookBridgeURL, BookBridgeProgressReaders   string
	BookBridgeRemoteAuthHeader, HardcoverToken string
	OllamaURL, OllamaModel, OllamaEmbedModel   string
	BLCatalogURL                               string
	LazyHardcoverIDs                           bool
	// AuthentikURL and AuthentikToken reach the sign-on's API, where Join
	// requests wait. The Grimmory admin login makes users and libraries and
	// assigns them; the hub's Service account, above, only reads.
	// BookBridgeAdminToken is the token BookBridge is given as ADMIN_API_TOKEN.
	AuthentikURL, AuthentikToken                 string
	GrimmoryAdminUsername, GrimmoryAdminPassword string
	BookBridgeAdminToken                         string
	LibraryInterval, DownloadInterval, Timeout   time.Duration
}

type adapterJob struct {
	id        string
	sourceKey string
	interval  time.Duration
	fetch     func(context.Context) (adapters.Data, error)
}

type upstreamClients struct {
	upstreams Upstreams
	jobs      []adapterJob
	abs       *adapters.Audiobookshelf
	grimmory  *adapters.Grimmory
	lazy      *adapters.LazyLibrarian
	bridge    *adapters.BookBridge
	bl        *adapters.BLCatalog
	// Each of these is nil unless its address and its secret are both set.
	sso           *adapters.Authentik
	grimmoryAdmin *adapters.GrimmoryAdmin
	bridgeAdmin   *adapters.BookBridgeAdmin
}

func (u Upstreams) connect() upstreamClients {
	if u.LibraryInterval <= 0 {
		u.LibraryInterval = DefaultLibraryInterval
	}
	if u.DownloadInterval <= 0 {
		u.DownloadInterval = DefaultDownloadInterval
	}
	if u.Timeout <= 0 {
		u.Timeout = DefaultAdapterTimeout
	}
	clients := upstreamClients{upstreams: u}
	add := func(id, key string, interval time.Duration, source adapters.Source, err error) {
		fetch := source.Fetch
		if err != nil {
			fetch = func(context.Context) (adapters.Data, error) { return adapters.Data{}, err }
		}
		clients.jobs = append(clients.jobs, adapterJob{id: id, sourceKey: key, interval: interval, fetch: fetch})
	}
	if u.ABSURL != "" {
		source, err := adapters.NewAudiobookshelf(u.ABSURL, u.ABSToken, u.Timeout)
		add(absID, sourceFingerprint(u.ABSURL), u.LibraryInterval, source, err)
		if err == nil {
			clients.abs = source
		}
	}
	if u.GrimmoryURL != "" {
		source, err := adapters.NewGrimmory(u.GrimmoryURL, u.GrimmoryUsername, u.GrimmoryPassword, u.Timeout)
		add(grimmoryID, sourceFingerprint(u.GrimmoryURL, u.GrimmoryUsername), u.LibraryInterval, source, err)
		if err == nil {
			clients.grimmory = source
		}
	}
	if u.LazyLibrarianURL != "" {
		source, err := adapters.NewLazyLibrarian(u.LazyLibrarianURL, u.LazyAPIKey, u.Timeout)
		add(lazyLibrarianID, sourceFingerprint(u.LazyLibrarianURL), u.DownloadInterval, source, err)
		if err == nil {
			clients.lazy = source
		}
	}
	if u.BookBridgeURL != "" {
		source, err := adapters.NewBookBridge(u.BookBridgeURL, poll.ProbeTimeout)
		add(bookBridgeID, sourceFingerprint(u.BookBridgeURL), u.DownloadInterval, source, err)
		if err == nil {
			clients.bridge = source
		}
	}
	if u.BLCatalogURL != "" {
		if source, err := adapters.NewBLCatalog(u.BLCatalogURL, u.Timeout); err == nil {
			clients.bl = source
		} else {
			poll.LogFailure("configure BL Catalog", err)
		}
	}
	if u.AuthentikURL != "" && u.AuthentikToken != "" {
		if source, err := adapters.NewAuthentik(u.AuthentikURL, u.AuthentikToken, u.Timeout); err == nil {
			clients.sso = source
		} else {
			poll.LogFailure("configure the sign-on", err)
		}
	}
	if u.GrimmoryURL != "" && u.GrimmoryAdminUsername != "" && u.GrimmoryAdminPassword != "" {
		if source, err := adapters.NewGrimmoryAdmin(u.GrimmoryURL, u.GrimmoryAdminUsername, u.GrimmoryAdminPassword, u.Timeout); err == nil {
			clients.grimmoryAdmin = source
		} else {
			poll.LogFailure("configure Grimmory's admin", err)
		}
	}
	if u.BookBridgeURL != "" && u.BookBridgeAdminToken != "" {
		if source, err := adapters.NewBookBridgeAdmin(u.BookBridgeURL, u.BookBridgeAdminToken, u.Timeout); err == nil {
			clients.bridgeAdmin = source
		} else {
			poll.LogFailure("configure BookBridge's admin", err)
		}
	}
	return clients
}

func sourceFingerprint(base string, identity ...string) string {
	return hashSource(strings.TrimRight(base, "/"), identity...)
}

func hashSource(base string, identity ...string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join(append([]string{base}, identity...), "\x00"))))
}
