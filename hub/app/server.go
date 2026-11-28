package app

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"html/template"
	"log"
	"net/http"
	"strconv"
	"sync"
	"time"
)

//go:embed page.html
var pageHTML string

var page = template.Must(template.New("hub").Funcs(template.FuncMap{
	"shortTime": func(t *time.Time) string { return t.Local().Format("15:04") },
}).Parse(pageHTML))

type Options struct {
	ConfigPath string
	Title      string
	AdminGroup string
	DBPath     string
	Upstreams  Upstreams
}

type Server struct {
	configPath string
	title      string
	adminGroup string
	cache      statusCache
	poller     *poller
	intervals  map[string]time.Duration
	stop       context.CancelFunc
	workers    sync.WaitGroup
}

func Open(ctx context.Context, opts Options) (*Server, error) {
	startup, done := context.WithTimeout(ctx, databaseTimeout)
	defer done()
	db, err := openSnapshotDB(startup, opts.DBPath)
	if err != nil {
		return nil, err
	}
	h := &Server{
		configPath: opts.ConfigPath, title: opts.Title, adminGroup: opts.AdminGroup,
		poller:    &poller{clock: wallClock{}, db: db, data: make(map[string]snapshot)},
		intervals: make(map[string]time.Duration),
	}
	jobs := opts.Upstreams.jobs()
	for _, job := range jobs {
		value, err := db.load(startup, job)
		if err != nil {
			log.Printf("could not load snapshot for %s", job.id)
		}
		h.poller.data[job.id] = value
		h.intervals[job.id] = job.interval
	}

	runCtx, stop := context.WithCancel(ctx)
	h.stop = stop
	for _, job := range jobs {
		h.workers.Go(func() {
			schedule(runCtx, h.poller.clock, job.interval, func(ctx context.Context) {
				h.poller.refresh(ctx, job)
			})
		})
	}
	h.workers.Go(func() {
		client := &http.Client{Timeout: probeTimeout, CheckRedirect: checkRedirect}
		schedule(runCtx, h.poller.clock, cacheTTL, func(ctx context.Context) {
			cfg, err := loadConfig(h.configPath)
			if err == nil {
				h.cache.refresh(ctx, client, cfg.Services)
			}
		})
	})
	return h, nil
}

func (h *Server) Close() error {
	h.stop()
	h.workers.Wait()
	return h.poller.db.db.Close()
}

func (h *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodGet {
		send(w, http.StatusNotImplemented, "text/plain", []byte("unsupported method"))
		return
	}
	path := r.URL.EscapedPath()
	switch path {
	case "/healthz":
		send(w, http.StatusOK, "text/plain", []byte("ok"))
		return
	case "/", "/api/status", "/api/continue", "/api/services":
	default:
		send(w, http.StatusNotFound, "text/plain", []byte("not found"))
		return
	}

	cfg, err := loadConfig(h.configPath)
	if err != nil {
		log.Print("could not load services configuration")
		http.Error(w, "could not load services", http.StatusInternalServerError)
		return
	}
	who := readVisitor(r.Header, h.adminGroup)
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
		h.render(w, cfg, who, services)
	}
}

func (h *Server) render(w http.ResponseWriter, cfg config, who visitor, services []service) {
	title := h.title
	if title == "" {
		title = cfg.Title
	}
	pageData := struct {
		Title         string
		Name          string
		Admin         bool
		Continue      []continueSection
		Services      []dashboardTile
		CacheSeconds  int
		RefreshMillis int64
	}{title, who.Name, who.Admin, h.continueSections(cfg, who, services), h.dashboardTiles(who, services),
		int(cacheTTL / time.Second), cacheTTL.Milliseconds()}
	var body bytes.Buffer
	if err := page.Execute(&body, pageData); err != nil {
		log.Print("could not render page")
		http.Error(w, "could not render page", http.StatusInternalServerError)
		return
	}
	send(w, http.StatusOK, "text/html; charset=utf-8", body.Bytes())
}

func sendJSON(w http.ResponseWriter, response any) {
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(response); err != nil {
		log.Print("could not write API response")
	}
}

func send(w http.ResponseWriter, code int, contentType string, body []byte) {
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(code)
	_, _ = w.Write(body)
}
