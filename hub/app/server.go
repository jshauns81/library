package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"html/template"
	"net"
	"net/http"
	"net/netip"
	pathpkg "path"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jshauns81/library/hub/poll"
	"github.com/jshauns81/library/hub/store"
)

//go:embed page.html
var pageHTML string

//go:embed series.html
var seriesHTML string

//go:embed case.html
var caseHTML string

//go:embed assets/*
var assets embed.FS

// assetVersions maps each embedded asset path to a short hash of its bytes.
// Pages link to "/assets/<name>?v=<hash>", so browsers and a CDN may keep a
// versioned copy for a year while a release that changes a file changes its URL.
var assetVersions = func() map[string]string {
	entries, err := assets.ReadDir("assets")
	if err != nil {
		panic(err)
	}
	versions := make(map[string]string, len(entries))
	for _, entry := range entries {
		data, err := assets.ReadFile("assets/" + entry.Name())
		if err != nil {
			panic(err)
		}
		sum := sha256.Sum256(data)
		versions["/assets/"+entry.Name()] = hex.EncodeToString(sum[:6])
	}
	return versions
}()

const (
	assetCacheShort     = "public, max-age=300"
	assetCacheImmutable = "public, max-age=31536000, immutable"
)

// assetURL returns the versioned URL of an embedded asset for templates.
func assetURL(name string) (string, error) {
	path := "/assets/" + name
	version, ok := assetVersions[path]
	if !ok {
		return "", fmt.Errorf("unknown asset %q", name)
	}
	return path + "?v=" + version, nil
}

const contentSecurityPolicy = "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self'; font-src 'self'; connect-src 'self'; media-src 'self'; manifest-src 'self'; worker-src 'self'; frame-src 'self'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'"

var page = template.Must(template.Must(template.Must(template.New("hub").Funcs(template.FuncMap{
	"asset":      assetURL,
	"stageLabel": stageLabel,
	"pageTime":   formatPageTime,
	"cardAt": func(card continueCard, now time.Time) any {
		return struct {
			continueCard
			Now time.Time
		}{card, now}
	},
	"novelsURL":         novelsURL,
	"weaveURL":          weaveURL,
	"actionLinks":       actionLinks,
	"dialogFormats":     func() formatChoices { return formatChoices{QueueEbook: true, QueueAudio: true, Dialog: true} },
	"collapseCompleted": collapseCompleted,
}).Parse(pageHTML)).Parse(seriesHTML)).Parse(caseHTML))

type Server struct {
	configPath    string
	title         string
	version       string
	adminGroup    string
	trusted       []netip.Prefix
	allowAnyPeer  bool
	cache         poll.Probes
	poller        *poll.Poller
	db            *store.Store
	intervals     map[string]time.Duration
	series        *seriesHub
	journeyLimits journeyLimits
	shelf         caseMemory
	covers        *coverShelf
	listen        *listenHub
	// vault seals what the hub keeps to act as a Reader; nil without HUB_SECRET_KEY.
	vault *vault
	// Each of these is nil while its part is off.
	join *joinHub
	// joinOff says in plain words why Join requests are off though their
	// settings are given, for the Readers page. Empty otherwise.
	joinOff string
	sharing *shareHub
	notices *noticeHub
	read    *readHub
	csrfKey [32]byte
	stop    context.CancelFunc
	run     context.Context
	closing sync.Mutex
	closed  bool
	workers sync.WaitGroup
}

func (h *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Security-Policy", contentSecurityPolicy)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	path := r.URL.EscapedPath()
	if !h.trustedPeer(r.RemoteAddr, path) {
		send(w, http.StatusForbidden, "text/plain", []byte("forbidden"))
		return
	}
	who := readReader(r.Header, h.adminGroup)
	publicPath := path == "/healthz" || strings.HasPrefix(path, "/assets/")
	if who.Username == "" && !publicPath {
		if r.URL.Path == "/api" || strings.HasPrefix(r.URL.Path, "/api/") {
			send(w, http.StatusUnauthorized, "text/plain", []byte("sign in to continue"))
		} else {
			h.renderPageError(w, who, http.StatusUnauthorized)
		}
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		send(w, http.StatusNotImplemented, "text/plain", []byte("unsupported method"))
		return
	}
	if r.Method == http.MethodPost && !publicPath && !h.validPost(w, r, who) {
		return
	}
	if h.serveGate(w, r, who, path) {
		return
	}
	if strings.HasPrefix(path, "/matches/") {
		h.serveMatchAction(w, r, who)
		return
	}
	if strings.HasPrefix(path, "/books/catalog/") {
		h.serveCatalogBook(w, r, who)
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
	if path == "/api/listen" || strings.HasPrefix(path, "/api/listen/") {
		h.serveListen(w, r, who)
		return
	}
	if path == "/trial" || path == "/api/trial" {
		h.serveTrial(w, r, who)
		return
	}
	switch {
	case path == "/readers" || strings.HasPrefix(path, "/readers/") || path == "/api/readers" || path == "/join" || path == "/api/setup":
		h.serveReaders(w, r, who)
		return
	case path == "/api/share" || strings.HasPrefix(path, "/share/"):
		h.serveShare(w, r, who)
		return
	case path == "/case/ask" || path == "/case/ask-series":
		h.serveAsk(w, r, who)
		return
	case path == "/api/notices" || strings.HasPrefix(path, "/notices/"):
		h.serveNotices(w, r, who)
		return
	case path == "/api/read" || strings.HasPrefix(path, "/api/read/"):
		h.serveRead(w, r, who)
		return
	}
	if strings.HasPrefix(path, "/case/") {
		h.serveCaseAction(w, r, who)
		return
	}
	if r.Method != http.MethodGet {
		send(w, http.StatusNotImplemented, "text/plain", []byte("unsupported method"))
		return
	}
	if strings.HasPrefix(path, "/assets/") {
		serveAsset(w, r, path)
		return
	}
	if strings.HasPrefix(path, "/covers/") {
		h.serveCover(w, r, who)
		return
	}
	switch path {
	case "/api/proposals/export":
		if !who.Admin || h.series == nil {
			send(w, http.StatusNotFound, "text/plain", []byte("not found"))
			return
		}
		proposals, err := h.series.db.ModelProposalLog(r.Context())
		if err != nil {
			send(w, http.StatusServiceUnavailable, "text/plain", []byte("could not export Proposals"))
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Disposition", `attachment; filename="book-hoard-proposals.json"`)
		sendJSON(w, proposals)
		return
	case "/api/health":
		// Counts and reasons only, and only for an Admin.
		if !who.Admin {
			send(w, http.StatusNotFound, "text/plain", []byte("not found"))
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		sendJSON(w, h.health())
		return
	case "/healthz":
		send(w, http.StatusOK, "text/plain", []byte("ok"))
		return
	case "/", workshopPath, "/api/status", "/api/continue", "/api/services", "/api/case", "/api/find":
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
		poll.LogFailure("load services configuration", err)
		http.Error(w, "could not load services", http.StatusInternalServerError)
		return
	}
	services := visibleServices(cfg.Services, who)
	switch path {
	case "/api/status":
		data, _ := h.cache.Get()
		visible := make(map[string]poll.Status)
		for _, tile := range services {
			if value, ok := data[tile.ID]; ok && tile.Health != "" {
				visible[tile.ID] = value
			}
		}
		sendJSON(w, struct {
			User   reader                 `json:"user"`
			Status map[string]poll.Status `json:"status"`
		}{who, visible})
	case "/api/continue":
		sendJSON(w, struct {
			Sections []continueSection `json:"sections"`
		}{h.continueSections(cfg, who, services)})
	case "/api/services":
		sendJSON(w, struct {
			Services []dashboardTile `json:"services"`
		}{h.dashboardTiles(who, services)})
	case "/api/case":
		if view, ok := h.serveCase(w, r, cfg, who, services); ok {
			sendJSON(w, view)
		}
	case "/api/find":
		h.serveFind(w, r, cfg, who, services)
	case workshopPath:
		h.render(w, r, cfg, who, services)
	default:
		h.renderCase(w, r, cfg, who, services)
	}
}

// workshopPath serves the page that was Home before the bookcase. Nothing
// links to it; it stays as the place to read Service and Journey detail.
const workshopPath = "/workshop"

func (h *Server) render(w http.ResponseWriter, r *http.Request, cfg config, who reader, services []service) {
	title := h.title
	if title == "" {
		title = cfg.Title
	}
	if title == "Library" || title == "Book Hoard" {
		title = ""
	}
	continueReading := h.continueSections(cfg, who, services)
	var next []nextSeries
	var links map[string]string
	var seriesErr error
	if who.Admin {
		next, links, seriesErr = h.homeSeries(r, cfg, who)
		if seriesErr != nil {
			poll.LogFailure("load followed series", seriesErr)
		}
	}
	cards, arrived, coming, readingErr := h.continueCards(r, cfg, who, services)
	if readingErr != nil {
		poll.LogFailure("load Continue", readingErr)
		if cards == nil {
			cards = buildContinue(h.personalCopies(cfg, who, services), seriesReader{}, nil, nil, services)
		}
	}
	tiles := h.dashboardTiles(who, services)
	var journeys []journeyCard
	var attention []attentionItem
	var syncingFolders []string
	var acquisitionErr error
	admin := who.Admin && strings.TrimSpace(who.Username) != "" && h.series != nil
	if admin {
		syncingFolders = h.series.observations.SyncingFolders()
		journeys, attention, acquisitionErr = h.journeyOverview(r.Context(), tiles)
		if acquisitionErr != nil {
			poll.LogFailure("load Journeys and Needs attention", acquisitionErr)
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
		Cards            []continueCard
		Arrived, Coming  []readingNotice
		CSRF             string
		ShowAdmin        bool
		Services         []dashboardTile
		Next             []nextSeries
		SeriesSearch     bool
		SeriesError      bool
		RefreshMillis    int64
		Health           hubHealth
	}{
		pageIdentity: pageIdentity{Title: title, Name: who.Name, CacheSeconds: int(poll.ProbeInterval / time.Second), Version: h.version},
		Now:          h.pageNow(),
		Admin:        admin, ShowAdmin: who.Admin, Continue: h.homeRecents(cfg, continueReading, who, services, links), Services: tiles, Next: next,
		Cards: cards, Arrived: arrived, Coming: coming, CSRF: h.csrfToken(who),
		Journeys: journeys, SyncingFolders: syncingFolders, Attention: attention, AcquisitionError: acquisitionErr != nil,
		SeriesSearch: who.Admin && strings.TrimSpace(who.Username) != "" && h.series != nil && h.series.source != nil,
		SeriesError:  seriesErr != nil, RefreshMillis: poll.ProbeInterval.Milliseconds(),
		Health: h.health(),
	}
	renderTemplate(w, http.StatusOK, "hub", pageData)
}

func (h *Server) pageNow() time.Time {
	if h.poller == nil {
		return poll.NowUTC(poll.WallClock{})
	}
	return h.poller.Now()
}

func executeTemplate(w http.ResponseWriter, code int, name string, data any) error {
	var body bytes.Buffer
	if err := page.ExecuteTemplate(&body, name, data); err != nil {
		return err
	}
	send(w, code, "text/html; charset=utf-8", body.Bytes())
	return nil
}

// serviceWorkerPath is the service worker script of the installable app.
const serviceWorkerPath = "/assets/sw.js"

// assetTypes lists the media types the hub serves from its embedded assets.
var assetTypes = map[string]string{
	".css":         "text/css; charset=utf-8",
	".js":          "text/javascript; charset=utf-8",
	".png":         "image/png",
	".webmanifest": "application/manifest+json",
	".webp":        "image/webp",
	".woff2":       "font/woff2",
}

// serveAsset sends an embedded asset. Only a request carrying the asset's
// current version may be cached long-term; unversioned or stale-version URLs
// keep the short lifetime so they pick up a new release. The service worker
// script is always checked again, and is allowed to control the whole site
// although it is served from /assets/.
func serveAsset(w http.ResponseWriter, r *http.Request, path string) {
	contentType := assetTypes[pathpkg.Ext(path)]
	if _, known := assetVersions[path]; !known || contentType == "" {
		send(w, http.StatusNotFound, "text/plain", []byte("not found"))
		return
	}
	data, err := assets.ReadFile(strings.TrimPrefix(path, "/"))
	if err != nil {
		http.Error(w, "asset unavailable", http.StatusInternalServerError)
		return
	}
	cache := assetCacheShort
	if version := r.URL.Query().Get("v"); version != "" && version == assetVersions[path] {
		cache = assetCacheImmutable
	}
	if path == serviceWorkerPath {
		cache = "no-cache"
		w.Header().Set("Service-Worker-Allowed", "/")
	}
	w.Header().Set("Cache-Control", cache)
	send(w, http.StatusOK, contentType, data)
}

func sendJSON(w http.ResponseWriter, response any) {
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(response); err != nil {
		poll.LogFailure("write API response", err)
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
	if h.allowAnyPeer {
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
	if len(h.trusted) == 0 {
		return addr == netip.MustParseAddr("127.0.0.1") || addr == netip.IPv6Loopback()
	}
	for _, prefix := range h.trusted {
		if prefix.Contains(addr) {
			return true
		}
	}
	return false
}
