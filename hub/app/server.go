package app

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"html/template"
	"log"
	"net/http"
	"strconv"
	"time"
)

//go:embed page.html
var pageHTML string

var page = template.Must(template.New("hub").Parse(pageHTML))

type handler struct {
	configPath string
	title      string
	adminGroup string
	cache      statusCache
}

func New(configPath, title, adminGroup string) http.Handler {
	return &handler{
		configPath: configPath,
		title:      title,
		adminGroup: adminGroup,
		cache:      statusCache{client: &http.Client{Timeout: probeTimeout, CheckRedirect: checkRedirect}},
	}
}

func (h *handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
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
	case "/", "/api/status":
	default:
		send(w, http.StatusNotFound, "text/plain", []byte("not found"))
		return
	}

	cfg, err := loadConfig(h.configPath)
	if err != nil {
		log.Printf("load config: %v", err)
		http.Error(w, "could not load services", http.StatusInternalServerError)
		return
	}
	who := readVisitor(r.Header, h.adminGroup)
	services := visibleServices(cfg.Services, who)
	if path == "/api/status" {
		data := h.cache.statuses(cfg.Services)
		visible := make(map[string]status)
		for _, tile := range services {
			if value, ok := data[tile.ID]; ok {
				visible[tile.ID] = value
			}
		}
		response := struct {
			User   visitor           `json:"user"`
			Status map[string]status `json:"status"`
		}{who, visible}
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(response); err != nil {
			log.Printf("write status: %v", err)
		}
		return
	}

	title := h.title
	if title == "" {
		title = cfg.Title
	}
	pageData := struct {
		Title         string
		Name          string
		Services      []service
		CacheSeconds  int
		RefreshMillis int64
	}{title, who.Name, services, int(cacheTTL / time.Second), cacheTTL.Milliseconds()}
	var body bytes.Buffer
	if err := page.Execute(&body, pageData); err != nil {
		log.Printf("render page: %v", err)
		http.Error(w, "could not render page", http.StatusInternalServerError)
		return
	}
	send(w, http.StatusOK, "text/html; charset=utf-8", body.Bytes())
}

func send(w http.ResponseWriter, code int, contentType string, body []byte) {
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(code)
	_, _ = w.Write(body)
}
