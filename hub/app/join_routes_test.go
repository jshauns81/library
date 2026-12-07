package app

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/jshauns81/library/hub/adapters"
	"github.com/jshauns81/library/hub/poll"
	"github.com/jshauns81/library/hub/store"
)

// joinGateServer is a hub with Join requests on, a Reader in each state and
// one person, reader-one, whom Audiobookshelf already knows.
func joinGateServer(t *testing.T) *Server {
	t.Helper()
	h := newJoinServer(t, newJoinStack(t))
	h.poller = poll.New(poll.WallClock{})
	h.intervals = map[string]time.Duration{absID: time.Hour}
	h.poller.Seed(absID, poll.Snapshot{Data: adapters.Data{Readers: []adapters.Reader{{Username: "reader-one", Email: "reader-one@example.org"}}},
		UpdatedAt: time.Now().UTC()})
	for name, state := range map[string]string{"asked-person": store.ReaderAsked, "approving-person": store.ReaderApproving,
		"ready-person": store.ReaderReady, "declined-person": store.ReaderDeclined} {
		if err := h.db.SaveReaderRecord(t.Context(), store.ReaderRecord{Reader: name, State: state, AskedAt: time.Now().UTC()}); err != nil {
			t.Fatal(err)
		}
	}
	return h
}

var joinHeadings = map[string]string{
	"none":      "Ask to join",
	"asked":     "An Admin has been told",
	"approving": "Your library is being set up",
	"declined":  "An Admin declined this request",
}

func TestGateShowsOnlyTheSetupPage(t *testing.T) {
	h := joinGateServer(t)
	pages := []string{"/", "/workshop", "/series/12", "/books/catalog/12", "/books/reading/abs/item-1", "/books/acquisition/1", "/trial",
		"/readers", "/somewhere-else", "/matches/1"}
	for username, state := range map[string]string{"Stranger": "none", "Asked-Person": "asked", "approving-person": "approving", "declined-person": "declined"} {
		for _, target := range pages {
			response := hubRequest(h, http.MethodGet, target, username, false, nil)
			body := response.Body.String()
			if response.Code != http.StatusOK || !strings.Contains(body, `<main id="setup" data-state="`+state+`">`) ||
				!strings.Contains(body, "<h1>"+joinHeadings[state]+"</h1>") || strings.Contains(body, `id="case"`) || strings.Contains(body, "data-case") {
				t.Errorf("%s at %s: %d, not the %s page", username, target, response.Code, state)
			}
			for other, heading := range joinHeadings {
				if other != state && strings.Contains(body, heading) {
					t.Errorf("%s at %s: the page also says %q", username, target, heading)
				}
			}
		}
		// Nothing but the page: no read model, no cover, no Book's audio, no action.
		for _, target := range []string{"/api/case", "/api/find?q=x", "/api/status", "/api/listen", "/api/listen/item-1", "/api/readers", "/api/share",
			"/api/notices", "/api/read/12", "/covers/abs-item-1", "/api/health", "/api/proposals/export"} {
			response := hubRequest(h, http.MethodGet, target, username, false, nil)
			if response.Code != http.StatusForbidden || strings.TrimSpace(response.Body.String()) != `{"error":"not_ready"}` {
				t.Errorf("%s GET %s: %d %s", username, target, response.Code, response.Body)
			}
		}
		for _, target := range []string{"/case/get", "/case/ask", "/readers/approve", "/share/give", "/notices/seen", "/api/listen/item-1/progress", "/series/follow"} {
			response := hubRequest(h, http.MethodPost, target, username, false, url.Values{"reader": {"asked-person"}})
			if response.Code != http.StatusForbidden || strings.TrimSpace(response.Body.String()) != `{"error":"not_ready"}` {
				t.Errorf("%s POST %s: %d %s", username, target, response.Code, response.Body)
			}
		}
		// The page's own files, the health check and its own two routes still answer.
		for _, target := range []string{"/assets/case.css", "/assets/setup.css", "/healthz"} {
			if code := hubRequest(h, http.MethodGet, target, username, false, nil).Code; code != http.StatusOK {
				t.Errorf("%s GET %s: %d", username, target, code)
			}
		}
		if got := joinSetupState(t, h, username); got != state {
			t.Errorf("%s: /api/setup says %s", username, got)
		}
	}
	// Only a person with no record may ask; the others are told they have.
	for username, want := range map[string]int{"asked-person": http.StatusConflict, "declined-person": http.StatusConflict, "ready-person": http.StatusConflict,
		"reader-one": http.StatusConflict} {
		if code := hubRequest(h, http.MethodPost, "/join", username, false, nil).Code; code != want {
			t.Errorf("%s asking to join: %d", username, code)
		}
	}

	// The page a waiting person is shown asks again by itself; the others stay as they are.
	for username, refresh := range map[string]string{"asked-person": "30", "approving-person": "5", "stranger": "", "declined-person": ""} {
		body := hubRequest(h, http.MethodGet, "/", username, false, nil).Body.String()
		if has := strings.Contains(body, `<meta http-equiv="refresh" content="`+refresh+`">`); refresh != "" && !has || refresh == "" && strings.Contains(body, `http-equiv="refresh"`) {
			t.Errorf("%s: the page's refresh is wrong", username)
		}
	}
	// Ask to join is a form with the person's own token and nothing a script must do.
	body := hubRequest(h, http.MethodGet, "/", "stranger", false, nil).Body.String()
	if !strings.Contains(body, `<form method="post" action="/join">`) || !strings.Contains(body, `name="csrf" value="`+h.csrfToken(reader{Username: "stranger"})+`"`) ||
		strings.Contains(body, "<script") {
		t.Errorf("the Ask to join page: %s", body)
	}
}

func TestGateLetsReadersAndAdminsThrough(t *testing.T) {
	h := joinGateServer(t)
	for _, who := range []struct {
		username, email string
		admin           bool
	}{{"admin-reader", "", true}, {"ready-person", "", false}, {"Reader-One", "", false}, {"renamed", "reader-one@example.org", false},
		{"asked-person", "", true}} {
		for _, target := range []string{"/", "/workshop", "/api/case", "/api/listen", "/readers", "/api/notices", "/assets/case.js", "/healthz"} {
			request := testRequest(http.MethodGet, target, nil)
			request.Header.Set("X-authentik-email", who.email)
			person := reader{Username: who.username, Email: who.email, Admin: who.admin}
			if response := httptest.NewRecorder(); h.serveGate(response, request, person, target) || response.Body.Len() != 0 {
				t.Errorf("the gate answered %s for %s", target, who.username)
			}
		}
		if who.admin || who.username == "ready-person" {
			continue
		}
		if got := joinSetupState(t, h, who.username); who.email == "" && got != "ready" {
			t.Errorf("%s: /api/setup says %s", who.username, got)
		}
	}
	// Nobody signed in is the sign-in check's to answer, and a hub with Join requests off gates nobody.
	for _, target := range []string{"/assets/case.js", "/healthz", "/"} {
		if response := httptest.NewRecorder(); h.serveGate(response, testRequest(http.MethodGet, target, nil), reader{}, target) || response.Body.Len() != 0 {
			t.Errorf("the gate answered %s for nobody", target)
		}
	}
	h.join = nil
	for _, target := range []string{"/", "/workshop", "/api/case", "/join", "/api/setup"} {
		if response := httptest.NewRecorder(); h.serveGate(response, testRequest(http.MethodGet, target, nil), reader{Username: "stranger"}, target) || response.Body.Len() != 0 {
			t.Errorf("with Join requests off the gate answered %s", target)
		}
	}
	if response := httptest.NewRecorder(); (&Server{}).serveGate(response, testRequest(http.MethodGet, "/", nil), reader{Username: "stranger"}, "/") {
		t.Error("a hub with nothing set gated someone")
	}
}

func TestGateFailsShutWhenTheHubCannotTell(t *testing.T) {
	h := joinGateServer(t)
	h.db.Close()
	if response := hubRequest(h, http.MethodGet, "/", "ready-person", false, nil); response.Code != http.StatusServiceUnavailable || strings.Contains(response.Body.String(), `id="case"`) {
		t.Errorf("the bookcase: %d", response.Code)
	}
	if response := hubRequest(h, http.MethodGet, "/api/case", "ready-person", false, nil); response.Code != http.StatusServiceUnavailable ||
		strings.TrimSpace(response.Body.String()) != `{"error":"busy"}` {
		t.Errorf("/api/case: %d %s", response.Code, response.Body)
	}
}

func TestReadersRoutesAreForAdmins(t *testing.T) {
	s := newJoinStack(t)
	h := newJoinServer(t, s)
	if err := h.joinLook(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := h.db.SaveReaderRecord(t.Context(), store.ReaderRecord{Reader: "ready-person", State: store.ReaderReady, AskedAt: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	form := url.Values{"reader": {"new-reader"}, "step": {"abs_user"}, "young": {"1"}}
	posts := []string{"/readers/approve", "/readers/retry", "/readers/decline", "/readers/young"}
	// A Reader who is not an Admin is told there is nothing here, whatever they send.
	for _, target := range []string{"/readers", "/api/readers"} {
		if response := hubRequest(h, http.MethodGet, target, "ready-person", false, nil); response.Code != http.StatusNotFound || strings.Contains(response.Body.String(), "new-reader") {
			t.Errorf("a Reader GET %s: %d", target, response.Code)
		}
	}
	for _, target := range posts {
		if code := hubRequest(h, http.MethodPost, target, "ready-person", false, form).Code; code != http.StatusNotFound {
			t.Errorf("a Reader POST %s: %d", target, code)
		}
	}
	// An Admin's POST needs the Admin's own token from the hub's own origin, as a form.
	send := func(target string, change func(*http.Request, url.Values)) int {
		values := url.Values{"csrf": {h.csrfToken(reader{Username: "admin-reader"})}}
		for key, value := range form {
			values[key] = value
		}
		request := testRequest(http.MethodPost, target, nil)
		request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		request.Header.Set("Origin", "http://example.com")
		request.Header.Set("X-authentik-username", "admin-reader")
		request.Header.Set("X-authentik-groups", familyAdminGroup)
		change(request, values)
		request.Body = http.NoBody
		if request.Header.Get("Content-Type") == "application/x-www-form-urlencoded" {
			request = cloneWithBody(request, values.Encode())
		}
		response := httptest.NewRecorder()
		h.ServeHTTP(response, request)
		return response.Code
	}
	for _, target := range posts {
		for name, change := range map[string]func(*http.Request, url.Values){
			"no token":         func(_ *http.Request, v url.Values) { v.Del("csrf") },
			"a Reader's token": func(_ *http.Request, v url.Values) { v.Set("csrf", h.csrfToken(reader{Username: "ready-person"})) },
			"another origin":   func(r *http.Request, _ url.Values) { r.Header.Set("Origin", "http://elsewhere.example.org") },
			"another site, no origin": func(r *http.Request, _ url.Values) {
				r.Header.Del("Origin")
				r.Header.Set("Sec-Fetch-Site", "cross-site")
			},
			"not a form": func(r *http.Request, _ url.Values) { r.Header.Set("Content-Type", "application/json") },
		} {
			if code := send(target, change); code != http.StatusForbidden {
				t.Errorf("%s with %s: %d", target, name, code)
			}
		}
	}
	// Nothing above reached the sign-on or a Service, and the request is as it was.
	if changed := s.changes(); len(changed) != 0 {
		t.Errorf("a refused request changed something: %v", changed)
	}
	if record, _ := h.db.ReaderRecord(t.Context(), "new-reader"); record.State != store.ReaderAsked || record.Young {
		t.Errorf("record = %+v", record)
	}

	// A page on another site cannot read the list or a person's state; the hub's own page can.
	for _, target := range []string{"/api/readers", "/api/setup"} {
		request := testRequest(http.MethodGet, target, nil)
		request.Header.Set("X-authentik-username", "admin-reader")
		request.Header.Set("X-authentik-groups", familyAdminGroup)
		request.Header.Set("Sec-Fetch-Site", "cross-site")
		response := httptest.NewRecorder()
		h.ServeHTTP(response, request)
		if response.Code != http.StatusForbidden || strings.TrimSpace(response.Body.String()) != `{"error":"cross_site"}` {
			t.Errorf("cross-site GET %s: %d %s", target, response.Code, response.Body)
		}
		if response.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("%s may be kept", target)
		}
	}
	// What an Admin sends is checked before anything is done.
	for target, bad := range map[string]url.Values{
		"/readers/approve": {"reader": {"new-reader"}, "young": {"yes"}},
		"/readers/young":   {"reader": {"new-reader"}, "young": {""}},
		"/readers/retry":   {"reader": {"../x"}, "step": {"abs_user"}},
	} {
		if code := joinPost(h, target, bad); code != http.StatusBadRequest && code != http.StatusNotFound {
			t.Errorf("%s with %v: %d", target, bad, code)
		}
	}
	for _, target := range []string{"/readers/", "/readers/approve", "/readers/else", "/join", "/api/readers/1"} {
		if code := hubRequest(h, http.MethodGet, target, "admin-reader", true, nil).Code; code != http.StatusNotFound {
			t.Errorf("GET %s: %d", target, code)
		}
	}
	for _, target := range []string{"/readers", "/api/readers", "/api/setup", "/readers/else"} {
		if code := joinPost(h, target, form); code != http.StatusNotFound {
			t.Errorf("POST %s: %d", target, code)
		}
	}
}

func cloneWithBody(r *http.Request, body string) *http.Request {
	request := testRequest(r.Method, r.URL.String(), strings.NewReader(body))
	request.Header = r.Header
	return request
}

func TestReadersPage(t *testing.T) {
	h := newJoinServer(t, newJoinStack(t))
	response := hubRequest(h, http.MethodGet, "/readers", "admin-reader", true, nil)
	body := response.Body.String()
	if response.Code != http.StatusOK || !strings.HasPrefix(response.Header().Get("Content-Type"), "text/html") {
		t.Fatalf("the Readers page: %d %v", response.Code, response.Header())
	}
	for _, name := range []string{"case.css", "readers.css", "readers.js"} {
		link, err := assetURL(name)
		if err != nil || !strings.Contains(body, `"`+link+`"`) {
			t.Errorf("the page does not link %s", name)
		}
	}
	for _, want := range []string{`<main id="readers" data-csrf="` + h.csrfToken(reader{Username: "admin-reader"}) + `">`, "<h1>Readers</h1>",
		`<a class="back" href="/">Bookcase</a>`, "<title>Readers</title>", `<noscript>`} {
		if !strings.Contains(body, want) {
			t.Errorf("the page lacks %s", want)
		}
	}
	// No script or style in the page itself: the policy allows none.
	if strings.Contains(body, "<style") || strings.Contains(body, " style=") || strings.Contains(body, " onclick=") || strings.Count(body, "<script") != 1 {
		t.Error("the page carries a script or a style of its own")
	}
	if response.Header().Get("Content-Security-Policy") != contentSecurityPolicy || response.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("headers = %v", response.Header())
	}
}

// The words the pages use are the glossary's.
func TestJoinPagesUseTheGlossary(t *testing.T) {
	script := listenAsset(t, "readers.js")
	var pages strings.Builder
	for _, state := range []string{"none", "asked", "approving", "declined"} {
		if err := joinPages.ExecuteTemplate(&pages, "setup", joinSetupPage{State: state, CSRF: "token", Name: "New Reader"}); err != nil {
			t.Fatal(err)
		}
	}
	if err := joinPages.ExecuteTemplate(&pages, "readers", struct{ CSRF string }{"token"}); err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{script, pages.String()} {
		for _, avoid := range []string{"Sign-up", "sign-up", "Registration", "registration", "Invite", "invite", "Activate", "Provision", "provision",
			"Retry", ">Refresh<", "Granted", "granted", "Dashboard", "Backend", "backend", "Member", "member", "ABS "} {
			if strings.Contains(text, avoid) {
				t.Errorf("a page says %q", avoid)
			}
		}
	}
	for _, want := range []string{"Join requests", "Being set up", "Readers", "Approve", "Decline", "Try again", "Young Reader", "Personal library", "Stop sharing"} {
		if !strings.Contains(script+pages.String(), want) {
			t.Errorf("the Readers page lacks %q", want)
		}
	}
}
