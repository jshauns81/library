package app

import (
	"bytes"
	"context"
	_ "embed"
	"errors"
	"html/template"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/jshauns81/library/hub/adapters"
	"github.com/jshauns81/library/hub/poll"
	"github.com/jshauns81/library/hub/store"
)

// Join requests and Approve (ADR 0019). A person asks to join on the
// sign-on's public page; an Admin Approves or declines here. Approve is a
// list of steps, each safe to run again, because any Service can be down
// when an Admin presses the button. The hub's admin powers in the sign-on
// and the Services are used by these routes and nothing else of this part,
// so every one of them is for an Admin, from the hub's own origin, with the
// Admin's token, and every step that runs is recorded.

//go:embed readers.html
var readersHTML string

//go:embed setup.html
var setupHTML string

// joinPages holds the Readers page ("readers") and the page a person sees
// until their library is ready ("setup").
var joinPages = template.Must(template.Must(template.New("join").Funcs(template.FuncMap{"asset": assetURL}).Parse(readersHTML)).Parse(setupHTML))

// joinLookEvery is how often the hub asks the sign-on for new Join requests,
// and joinLookFor how long the Readers page trusts the last look.
const (
	joinLookEvery = time.Minute
	joinLookFor   = 10 * time.Second
)

// joinHub holds what Join requests and Approve need. The Server's is nil while they are off.
type joinHub struct {
	sso      *adapters.Authentik
	abs      *adapters.Audiobookshelf
	grimmory *adapters.GrimmoryAdmin
	bridge   *adapters.BookBridgeAdmin

	readerGroup, joinPath string
	ebookRoot, audioRoot  string
	// reserved are the Grimmory accounts the hub itself signs in with. No
	// Reader is ever linked to one: linking gives the account a new password.
	reserved []string
	// serviceAccount is the hub's own Grimmory account, which is assigned
	// every Personal library so the bookcase can show what is in it.
	serviceAccount string
	steps          []joinStep
	now            func() time.Time

	// work lets one Reader be set up at a time.
	work sync.Mutex
	// mutex guards every change to a Reader's record and what the hub last
	// read for the page. It is never held across a call to a Service or the
	// sign-on.
	mutex      sync.Mutex
	lookedAt   time.Time
	lookFailed bool
	libraries  []joinLibraryView
	listedAt   time.Time
	// accounts is who each Service was last seen to hold, by Service.
	accounts map[string]joinListed
}

// joinOffWhy says, for the Readers page, why Join requests stay off though
// every setting they need is given, or "" when that is not so. Approve puts
// a person in the Reader group. Were that the admin group, every Approve
// would make an Admin, so the hub does not start this part.
func joinOffWhy(opts Options, clients upstreamClients) string {
	if opts.SecretKey == "" || clients.sso == nil || opts.ReaderGroup == "" || opts.JoinPath == "" {
		return ""
	}
	if strings.EqualFold(strings.TrimSpace(opts.ReaderGroup), strings.TrimSpace(opts.AdminGroup)) {
		return "Join requests are off. HUB_READER_GROUP names the Admins' group, so every person you Approved would become an Admin. " +
			"Set HUB_READER_GROUP to another group of the sign-on and start the hub again."
	}
	return ""
}

// newJoinHub builds what Join requests need, or nothing when they are off:
// without the secret the hub can keep no Reader's login, and without the
// sign-on there is nobody to Approve. A Reader is set up in each Service
// the hub has an admin for.
func newJoinHub(opts Options, clients upstreamClients, now func() time.Time) *joinHub {
	if opts.SecretKey == "" || clients.sso == nil || opts.ReaderGroup == "" || opts.JoinPath == "" {
		return nil
	}
	if joinOffWhy(opts, clients) != "" {
		log.Print("join: HUB_READER_GROUP names the admin group. Join requests and Approve stay off until it names another group")
		return nil
	}
	j := &joinHub{sso: clients.sso, grimmory: clients.grimmoryAdmin, bridge: clients.bridgeAdmin, accounts: map[string]joinListed{},
		readerGroup: opts.ReaderGroup, joinPath: opts.JoinPath, ebookRoot: opts.PersonalEbookRoot, audioRoot: opts.PersonalAudioRoot,
		serviceAccount: opts.Upstreams.GrimmoryUsername, now: now,
		reserved: []string{opts.Upstreams.GrimmoryUsername, opts.Upstreams.GrimmoryAdminUsername}}
	if opts.Upstreams.ABSToken != "" {
		j.abs = clients.abs
	}
	j.steps = j.buildSteps()
	return j
}

// startJoin switches Join requests and Approve on when their settings are given.
func (h *Server) startJoin(opts Options, clients upstreamClients, clock poll.Clock) {
	if h.vault == nil || h.db == nil {
		return
	}
	h.join = newJoinHub(opts, clients, func() time.Time { return poll.NowUTC(clock) })
	if h.join == nil {
		h.joinOff = joinOffWhy(opts, clients)
		return
	}
	run := h.runContext()
	h.workers.Go(func() {
		// An Approve the last run of the hub did not finish goes on from where it stopped.
		h.joinResume(run)
		poll.Schedule(run, clock, joinLookEvery, nil, h.joinLook)
	})
}

// serveReaders answers /readers, the routes under it, /api/readers, /join and /api/setup.
func (h *Server) serveReaders(w http.ResponseWriter, r *http.Request, who reader) {
	path, get := r.URL.EscapedPath(), r.Method == http.MethodGet
	if h.join == nil || h.db == nil {
		// An Admin who opens the Readers page is told why there is nothing on it.
		if h.joinOff != "" && who.Admin && path == "/readers" && get {
			h.readersPage(w, who)
			return
		}
		h.notFound(w, r, who)
		return
	}
	// What any signed-in person may ask: where they stand, and to join.
	switch {
	case path == "/api/setup" && get:
		if crossSite(r) {
			apiError(w, http.StatusForbidden, "cross_site")
			return
		}
		state, err := h.joinState(r.Context(), who)
		if err != nil {
			if !errors.Is(err, errJoinUnknown) {
				poll.LogFailure("join: read a Reader's record", err)
			}
			apiError(w, http.StatusServiceUnavailable, "busy")
			return
		}
		sendJSON(w, struct {
			State string `json:"state"`
			CSRF  string `json:"csrf"`
		}{state, h.csrfToken(who)})
		return
	case path == "/join" && !get:
		h.serveJoinAsk(w, r, who)
		return
	case path == "/api/setup" || path == "/join":
		h.notFound(w, r, who)
		return
	}
	// Everything else is an Admin's. Anyone else is told there is nothing here.
	if !who.Admin {
		h.notFound(w, r, who)
		return
	}
	switch {
	case path == "/readers" && get:
		h.readersPage(w, who)
	case path == "/api/readers" && get:
		if crossSite(r) {
			apiError(w, http.StatusForbidden, "cross_site")
			return
		}
		h.serveReadersList(w, r, who)
	case path == "/readers/approve" && !get:
		h.serveApprove(w, r, who)
	case path == "/readers/retry" && !get:
		h.serveRetry(w, r, who)
	case path == "/readers/decline" && !get:
		h.serveDecline(w, r, who)
	case path == "/readers/young" && !get:
		h.serveYoung(w, r, who)
	default:
		h.notFound(w, r, who)
	}
}

// readersPage sends the Readers page. While Join requests are off it holds
// only the reason; otherwise its script draws the lists.
func (h *Server) readersPage(w http.ResponseWriter, who reader) {
	var body bytes.Buffer
	view := struct {
		CSRF, Off string
		Sharing   bool
	}{h.csrfToken(who), "", h.sharing != nil}
	if h.join == nil {
		view.Off = h.joinOff
	}
	if err := joinPages.ExecuteTemplate(&body, "readers", view); err != nil {
		poll.LogFailure("render the Readers page", err)
		http.Error(w, "could not render page", http.StatusInternalServerError)
		return
	}
	send(w, http.StatusOK, "text/html; charset=utf-8", body.Bytes())
}

// joinSetupPage is what the setup page is drawn from.
type joinSetupPage struct {
	State, CSRF, Name string
}

// Refresh is how many seconds pass before the page asks again by itself,
// or 0 for a page that waits for the person.
func (p joinSetupPage) Refresh() int {
	switch p.State {
	case store.ReaderAsked:
		return 30
	case store.ReaderApproving:
		return 5
	}
	return 0
}

// joinNone is where a signed-in person stands who has not asked to join.
const joinNone = "none"

// errJoinUnknown says the hub cannot tell yet whether a person with no
// record is one of the Readers a Service already knows.
var errJoinUnknown = errors.New("a Service has not answered since the hub started")

// joinState says where a signed-in person stands: store.ReaderReady lets them in.
// An Admin is always let in. So is a person with no record whom a Service
// already knows: the Readers of the hub before it kept records. While a
// Service has not answered once, the hub cannot tell such a Reader from a
// stranger and says so with errJoinUnknown: it neither opens the bookcase
// nor offers Ask to join, which would file a request for a Reader and keep
// them out after the Service is back.
func (h *Server) joinState(ctx context.Context, who reader) (string, error) {
	if who.Admin {
		return store.ReaderReady, nil
	}
	record, err := h.db.ReaderRecord(ctx, readerName(who))
	if err == nil {
		return record.State, nil
	}
	if !errors.Is(err, store.ErrNotFound) {
		return "", err
	}
	known, sure := h.knownToAService(who)
	switch {
	case known:
		return store.ReaderReady, nil
	case !sure:
		return "", errJoinUnknown
	}
	return joinNone, nil
}

// knownToAService reports whether Audiobookshelf or Grimmory lists an
// account under this person's username, or under the name the hub's own
// settings map that username to. The email address is not asked: a person
// can change their own at the sign-on, and one who took a Reader's address
// would pass as that Reader. sure is false when a Service that could have
// known them has never answered, so that no is not yet an answer. What a
// Service said before it stopped answering still counts.
func (h *Server) knownToAService(who reader) (known, sure bool) {
	var mappings map[string]map[string]string
	if cfg, err := loadConfig(h.configPath); err == nil {
		mappings = cfg.IdentityMappings
	}
	who.Email = ""
	sure = true
	for _, id := range []string{absID, grimmoryID} {
		data, ok := h.snapshot(id, who)
		if !ok {
			continue
		}
		if matchReader(data.Data.Readers, who, mappings[id]) != nil {
			return true, true
		}
		if data.UpdatedAt.IsZero() {
			sure = false
		}
	}
	return false, sure
}

// serveGate answers a request from a person whose library is not ready, and
// reports whether it did. It is asked for every request, signed in or not.
// A page path gets the setup page. Everything else such a person asks for is
// refused, so the page is all they see of the household's Books.
func (h *Server) serveGate(w http.ResponseWriter, r *http.Request, who reader, path string) bool {
	if h.join == nil || h.db == nil || who.Username == "" || who.Admin {
		return false
	}
	if path == "/healthz" || strings.HasPrefix(path, "/assets/") || path == "/join" || path == "/api/setup" {
		return false
	}
	api := r.Method != http.MethodGet || path == "/api" || strings.HasPrefix(path, "/api/") || strings.HasPrefix(path, "/covers/")
	state, err := h.joinState(r.Context(), who)
	if err != nil {
		// Not knowing is not a reason to open the bookcase.
		if r.Context().Err() == nil && !errors.Is(err, errJoinUnknown) {
			poll.LogFailure("join: read a Reader's record", err)
		}
		if api {
			apiError(w, http.StatusServiceUnavailable, "busy")
		} else {
			h.renderPageError(w, who, http.StatusServiceUnavailable)
		}
		return true
	}
	if state == store.ReaderReady {
		return false
	}
	if api {
		apiError(w, http.StatusForbidden, "not_ready")
		return true
	}
	var body bytes.Buffer
	if err := joinPages.ExecuteTemplate(&body, "setup", joinSetupPage{State: state, CSRF: h.csrfToken(who), Name: who.Name}); err != nil {
		poll.LogFailure("render the setup page", err)
		http.Error(w, "could not render page", http.StatusInternalServerError)
		return true
	}
	send(w, http.StatusOK, "text/html; charset=utf-8", body.Bytes())
	return true
}

// joinName turns a sign-on username into the name the hub keeps a Reader
// under, and reports whether it can be one. The name becomes a folder and
// part of an address, so it is letters, digits and a few marks, and never
// begins with a mark.
func joinName(username string) (string, bool) {
	name := strings.ToLower(strings.TrimSpace(username))
	if name == "" || len(name) > 64 || strings.Contains(name, "..") {
		return "", false
	}
	for i, c := range name {
		letter := c >= 'a' && c <= 'z' || c >= '0' && c <= '9'
		if !letter && (i == 0 || !strings.ContainsRune("._-@", c)) {
			return "", false
		}
	}
	return name, true
}

// joinFlag reads a form value that is 0 or 1. An absent one is the fallback.
func joinFlag(r *http.Request, name string, fallback bool) (value, ok bool) {
	switch text := r.PostForm.Get(name); {
	case text == "1":
		return true, true
	case text == "0":
		return false, true
	case text == "" && !r.PostForm.Has(name):
		return fallback, true
	}
	return false, false
}
