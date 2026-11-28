package app

import (
	"bytes"
	"context"
	"crypto/rand"
	"embed"
	"encoding/json"
	"html/template"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"
)

//go:embed page.html
var pageHTML string

//go:embed series.html
var seriesHTML string

//go:embed assets/*
var assets embed.FS

const contentSecurityPolicy = "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self'; connect-src 'self'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'"

var page = template.Must(template.Must(template.New("hub").Funcs(template.FuncMap{
	"stageLabel":        stageLabel,
	"pageTime":          formatPageTime,
	"novelsURL":         novelsURL,
	"actionLinks":       actionLinks,
	"dialogFormats":     func() formatChoices { return formatChoices{QueueEbook: true, QueueAudio: true, Dialog: true} },
	"collapseCompleted": collapseCompleted,
}).Parse(pageHTML)).Parse(seriesHTML))

type Options struct {
	ConfigPath                                   string
	Title, Version                               string
	AdminGroup                                   string
	DBPath                                       string
	Upstreams                                    Upstreams
	WantedLimit, DownloadingLimit, BookdropLimit time.Duration
	// TrustedProxies limits which peers may send requests (and so the
	// X-authentik-* identity headers). Empty trusts every peer, which is only
	// safe when nothing but the auth proxy can reach the hub.
	TrustedProxies []netip.Prefix
}

type Server struct {
	configPath    string
	title         string
	version       string
	adminGroup    string
	trusted       []netip.Prefix
	cache         statusCache
	poller        *poller
	intervals     map[string]time.Duration
	series        *seriesHub
	journeyLimits journeyLimits
	csrfKey       [32]byte
	stop          context.CancelFunc
	workers       sync.WaitGroup
}

func Open(ctx context.Context, opts Options) (*Server, error) {
	if opts.Version == "" {
		opts.Version = "dev"
	}
	startup, done := context.WithTimeout(ctx, databaseTimeout)
	defer done()
	db, err := openSnapshotDB(startup, opts.DBPath)
	if err != nil {
		return nil, err
	}
	h := &Server{
		configPath: opts.ConfigPath, title: opts.Title, version: opts.Version, adminGroup: opts.AdminGroup, trusted: opts.TrustedProxies,
		poller:        &poller{clock: wallClock{}, db: db, data: make(map[string]snapshot)},
		intervals:     make(map[string]time.Duration),
		journeyLimits: journeyLimits{opts.WantedLimit, opts.DownloadingLimit, opts.BookdropLimit},
	}
	clients := opts.Upstreams.connect()
	h.series, err = newSeriesHub(startup, db, clients, h.poller.clock)
	if err != nil {
		db.db.Close()
		return nil, err
	}
	rand.Read(h.csrfKey[:])
	jobs := clients.jobs
	for i, job := range jobs {
		if job.id == lazyLibrarianID {
			jobs[i].observed = h.series.observations.active
		}
		value, err := db.load(startup, job)
		if err != nil {
			logFailure("load snapshot "+job.id, err)
		}
		h.poller.data[job.id] = value
		h.intervals[job.id] = job.interval
	}

	runCtx, stop := context.WithCancel(ctx)
	h.stop = stop
	h.workers.Go(func() { h.series.run(runCtx, h.poller.clock, opts.Upstreams.LibraryInterval) })
	if h.series.source != nil {
		h.workers.Go(func() { h.series.loadPreviews(runCtx) })
	}
	for _, job := range jobs {
		h.workers.Go(func() {
			schedule(runCtx, h.poller.clock, job.interval, nil, func(ctx context.Context) error {
				return h.poller.refresh(ctx, job)
			})
		})
	}
	h.workers.Go(func() {
		client := &http.Client{Timeout: probeTimeout, CheckRedirect: checkRedirect}
		schedule(runCtx, h.poller.clock, cacheTTL, nil, func(ctx context.Context) error {
			cfg, err := loadConfig(h.configPath)
			if err == nil {
				h.cache.refresh(ctx, client, cfg.Services, h.poller.clock)
			} else if ctx.Err() == nil {
				logFailure("load services configuration", err)
			}
			return err
		})
	})
	startObserver := func(refresh func(context.Context, pollClock) error) {
		h.workers.Go(func() {
			schedule(runCtx, h.poller.clock, clients.upstreams.DownloadInterval, nil, func(ctx context.Context) error {
				return refresh(ctx, h.poller.clock)
			})
		})
	}
	if h.series.observations.bookdrop != nil {
		startObserver(h.series.refreshBookdrop)
	}
	if h.series.observations.syncthing != nil {
		startObserver(h.series.refreshSyncthing)
	}
	return h, nil
}

func (h *Server) EnabledSources() []string {
	var names []string
	for _, id := range []string{absID, grimmoryID, lazyLibrarianID, bookBridgeID} {
		if _, ok := h.intervals[id]; ok {
			names = append(names, id)
		}
	}
	if h.series.observations.bookdrop != nil {
		names = append(names, bookdropObserver)
	}
	if h.series.observations.syncthing != nil {
		names = append(names, syncthingObserver)
	}
	if h.series.source != nil {
		names = append(names, hardcoverObserver)
	}
	if h.series.bridge != nil {
		names = append(names, bridgeObserver)
	}
	return names
}

func (h *Server) Close() error {
	h.stop()
	h.workers.Wait()
	return h.poller.db.db.Close()
}

func (h *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Security-Policy", contentSecurityPolicy)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		send(w, http.StatusNotImplemented, "text/plain", []byte("unsupported method"))
		return
	}
	path := r.URL.EscapedPath()
	if !h.trustedPeer(r.RemoteAddr, path) {
		send(w, http.StatusForbidden, "text/plain", []byte("forbidden"))
		return
	}
	who := readVisitor(r.Header, h.adminGroup)
	if r.Method == http.MethodPost && !h.validPost(w, r, who) {
		return
	}
	if strings.HasPrefix(path, "/books/reading/") {
		h.serveReadingBook(w, r, who)
		return
	}
	if strings.HasPrefix(path, "/books/acquisition/") {
		h.serveAcquisitionBook(w, r, who)
		return
	}
	if strings.HasPrefix(path, "/series/") {
		h.serveSeries(w, r, who)
		return
	}
	if r.Method != http.MethodGet {
		send(w, http.StatusNotImplemented, "text/plain", []byte("unsupported method"))
		return
	}
	switch path {
	case "/assets/dragon-32.webp", "/assets/dragon-192.webp":
		serveAsset(w, path, "image/webp")
		return
	case "/assets/hoard.css":
		serveAsset(w, path, "text/css; charset=utf-8")
		return
	case "/assets/hoard.js":
		serveAsset(w, path, "text/javascript; charset=utf-8")
		return
	case "/healthz":
		send(w, http.StatusOK, "text/plain", []byte("ok"))
		return
	case "/", "/api/status", "/api/continue", "/api/services":
	default:
		if strings.HasPrefix(path, "/api/") {
			send(w, http.StatusNotFound, "text/plain", []byte("not found"))
		} else {
			h.renderPageError(w, who, http.StatusNotFound)
		}
		return
	}

	cfg, err := loadConfig(h.configPath)
	if err != nil {
		logFailure("load services configuration", err)
		http.Error(w, "could not load services", http.StatusInternalServerError)
		return
	}
	services := visibleServices(cfg.Services, who)
	switch path {
	case "/api/status":
		data, _ := h.cache.get()
		visible := make(map[string]status)
		for _, tile := range services {
			if value, ok := data[tile.ID]; ok && tile.Health != "" {
				visible[tile.ID] = value
			}
		}
		sendJSON(w, struct {
			User   visitor           `json:"user"`
			Status map[string]status `json:"status"`
		}{who, visible})
	case "/api/continue":
		sendJSON(w, struct {
			Sections []continueSection `json:"sections"`
		}{h.continueSections(cfg, who, services)})
	case "/api/services":
		sendJSON(w, struct {
			Services []dashboardTile `json:"services"`
		}{h.dashboardTiles(who, services)})
	default:
		h.render(w, r, cfg, who, services)
	}
}

func (h *Server) render(w http.ResponseWriter, r *http.Request, cfg config, who visitor, services []service) {
	title := h.title
	if title == "" {
		title = cfg.Title
	}
	if title == "Library" || title == "Book Hoard" {
		title = ""
	}
	continueReading := h.continueSections(cfg, who, services)
	next, err := h.homeSeries(r, cfg, who, continueReading)
	if err != nil {
		logFailure("load followed series", err)
	}
	tiles := h.dashboardTiles(who, services)
	var journeys []journeyCard
	var attention []attentionItem
	var syncingFolders []string
	var acquisitionErr error
	admin := who.Admin && strings.TrimSpace(who.Username) != "" && h.series != nil
	if admin {
		syncingFolders = h.series.observations.syncingFolders()
		journeys, attention, acquisitionErr = h.journeyOverview(r.Context(), tiles)
		if acquisitionErr != nil {
			logFailure("load Journeys and Needs attention", acquisitionErr)
		}
	}
	pageData := struct {
		pageIdentity
		Now              time.Time
		Admin            bool
		Journeys         []journeyCard
		SyncingFolders   []string
		Attention        []attentionItem
		AcquisitionError bool
		Continue         continueShelf
		Services         []dashboardTile
		Next             []nextSeries
		SeriesSearch     bool
		SeriesError      bool
		RefreshMillis    int64
	}{
		pageIdentity: pageIdentity{Title: title, Name: who.Name, CacheSeconds: int(cacheTTL / time.Second), Version: h.version},
		Now:          h.pageNow(),
		Admin:        admin, Continue: homeContinue(continueReading), Services: tiles, Next: next,
		Journeys: journeys, SyncingFolders: syncingFolders, Attention: attention, AcquisitionError: acquisitionErr != nil,
		SeriesSearch: who.Admin && strings.TrimSpace(who.Username) != "" && h.series != nil && h.series.source != nil,
		SeriesError:  err != nil, RefreshMillis: cacheTTL.Milliseconds(),
	}
	renderTemplate(w, http.StatusOK, "hub", pageData)
}

func (h *Server) pageNow() time.Time {
	if h.poller == nil {
		return nowUTC(wallClock{})
	}
	return nowUTC(h.poller.clock)
}

func executeTemplate(w http.ResponseWriter, code int, name string, data any) error {
	var body bytes.Buffer
	if err := page.ExecuteTemplate(&body, name, data); err != nil {
		return err
	}
	send(w, code, "text/html; charset=utf-8", body.Bytes())
	return nil
}

func serveAsset(w http.ResponseWriter, path, contentType string) {
	data, err := assets.ReadFile(strings.TrimPrefix(path, "/"))
	if err != nil {
		http.Error(w, "asset unavailable", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Cache-Control", "public, max-age=300")
	send(w, http.StatusOK, contentType, data)
}

func sendJSON(w http.ResponseWriter, response any) {
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(response); err != nil {
		logFailure("write API response", err)
	}
}

func send(w http.ResponseWriter, code int, contentType string, body []byte) {
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(code)
	_, _ = w.Write(body)
}

// trustedPeer reports whether a request may be served. Identity comes from
// headers set by the auth proxy, so when trusted proxies are configured every
// other peer is refused; the container healthcheck may still reach /healthz
// over loopback.
func (h *Server) trustedPeer(remoteAddr, path string) bool {
	if len(h.trusted) == 0 {
		return true
	}
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		return false
	}
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return false
	}
	addr = addr.Unmap()
	if path == "/healthz" && addr.IsLoopback() {
		return true
	}
	for _, prefix := range h.trusted {
		if prefix.Contains(addr) {
			return true
		}
	}
	return false
}
