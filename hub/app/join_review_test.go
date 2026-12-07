package app

import (
	"bytes"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jshauns81/library/hub/adapters"
	"github.com/jshauns81/library/hub/poll"
	"github.com/jshauns81/library/hub/store"
)

// What a review of Join requests and Approve found, each as a test.

// joinGet sends a GET as a signed-in person, with what the sign-on says of them.
func joinGet(h *Server, target, username string, headers map[string]string) *httptest.ResponseRecorder {
	request := testRequest(http.MethodGet, target, nil)
	request.Header.Set("X-authentik-username", username)
	for name, value := range headers {
		request.Header.Set(name, value)
	}
	response := httptest.NewRecorder()
	h.ServeHTTP(response, request)
	return response
}

// joinBegun leaves new-reader with an Approve under way and no step run.
func joinBegun(t *testing.T, h *Server) {
	t.Helper()
	if err := h.joinLook(t.Context()); err != nil {
		t.Fatal(err)
	}
	if moved, err := h.db.DecideReader(t.Context(), "new-reader", store.ReaderAsked, store.ReaderApproving, time.Now().UTC(), "admin-reader"); err != nil || !moved {
		t.Fatalf("begin an Approve: %v, %v", moved, err)
	}
}

// joinSwitchedOn makes the sign-on hold new-reader as the old order of steps left them: able to sign in, a Reader.
func joinSwitchedOn(t *testing.T, h *Server, s *joinStack) {
	t.Helper()
	if err := h.db.SaveReaderStep(t.Context(), store.ReaderStep{Reader: "new-reader", Step: "sign_on", State: store.StepDone, UpdatedAt: time.Now().UTC()}, true); err != nil {
		t.Fatal(err)
	}
	s.locked(func() {
		s.people[8].active = true
		s.members = append(s.members, 8)
	})
}

// A step that stops at an account a Service already holds must leave the
// person unable to sign in: Grimmory would sign them in as that account.
func TestSignInIsSwitchedOnLast(t *testing.T) {
	s := newJoinStack(t)
	h := newJoinServer(t, s)
	s.locked(func() {
		s.grimUsers = append(s.grimUsers, &joinGrimUser{9, "New-Reader", "Someone", "someone@example.org", "a-password-somebody-typed", []int{3}})
	})
	joinApprove(t, h, nil)
	steps := joinSteps(t, h, "new-reader")
	if steps["grimmory_user"] != "choice found" || steps["sign_on"] != "waiting" || steps["ready"] != "waiting" {
		t.Fatalf("steps = %v", steps)
	}
	s.locked(func() {
		if s.people[8].active || len(s.members) != 2 || s.tally("sso PATCH") != 0 || s.tally("sso POST") != 0 {
			t.Errorf("the person can sign in while a choice waits: %+v, members %v", s.people[8], s.members)
		}
	})
	// Only once the Admin has answered, and every Service is set, is the sign-in switched on.
	if code := joinPost(h, "/readers/approve", url.Values{"reader": {"new-reader"}, "link_grimmory": {"1"}, "link_grimmory_account": {"9"}}); code != http.StatusAccepted {
		t.Fatalf("linking: %d", code)
	}
	joinSettle(h)
	record, _ := h.db.ReaderRecord(t.Context(), "new-reader")
	s.locked(func() {
		if record.State != store.ReaderReady || !s.people[8].active || len(s.members) != 3 {
			t.Errorf("after the choice: record %+v, person %+v, members %v", record, s.people[8], s.members)
		}
	})
	if last := h.join.steps[len(h.join.steps)-2:]; last[0].id != "sign_on" || last[1].id != "ready" {
		t.Errorf("the last steps are %s, %s", last[0].id, last[1].id)
	}
}

func TestAnApproveBegunWithTheSignInFirstStillFinishes(t *testing.T) {
	s := newJoinStack(t)
	h := newJoinServer(t, s)
	joinBegun(t, h)
	joinSwitchedOn(t, h, s)
	if code := joinPost(h, "/readers/approve", url.Values{"reader": {"new-reader"}}); code != http.StatusAccepted {
		t.Fatalf("approve: %d", code)
	}
	joinSettle(h)
	for step, state := range joinSteps(t, h, "new-reader") {
		if state != "done" {
			t.Errorf("%s: %s", step, state)
		}
	}
	if record, _ := h.db.ReaderRecord(t.Context(), "new-reader"); record.State != store.ReaderReady {
		t.Errorf("record = %+v", record)
	}
	// The step that was done is not run a second time.
	if s.count("sso PATCH") != 0 || s.count("sso POST") != 0 {
		t.Error("the sign-in was switched on twice")
	}
}

func TestAJoinRequestShowsTheAccountsServicesAlreadyHold(t *testing.T) {
	s := newJoinStack(t)
	h := newJoinServer(t, s)
	s.locked(func() {
		s.absUsers = append(s.absUsers, &joinABSUser{id: "abs-owner", username: "household-owner", email: "New-Reader@example.org", kind: "admin", allLibraries: true, allTags: true, explicit: true})
		s.grimUsers = append(s.grimUsers, &joinGrimUser{9, "New-Reader", "Someone", "someone@example.org", "a-password-somebody-typed", []int{3}})
		s.bridgeUsers["new-reader"] = "a-password-somebody-set"
	})
	if response := joinAsk(h, "signed-in", map[string]string{"X-authentik-email": "signed-in@example.org"}); response.Code != http.StatusNoContent {
		t.Fatalf("asking: %d", response.Code)
	}
	rows := func() (found map[string][]joinFoundView, unchecked map[string][]string) {
		view, _ := joinList(t, h)
		found, unchecked = map[string][]joinFoundView{}, map[string][]string{}
		for _, request := range view.Requests {
			found[request.Reader], unchecked[request.Reader] = request.Found, request.Unchecked
		}
		return found, unchecked
	}
	found, unchecked := rows()
	want := []joinFoundView{
		{Service: "Audiobookshelf", ID: "abs-owner", Username: "household-owner", Email: "New-Reader@example.org", Kind: "admin", Linkable: false},
		{Service: "Grimmory", ID: "9", Username: "New-Reader", Email: "someone@example.org", Kind: "user", Linkable: true},
		{Service: "BookBridge", ID: "2", Username: "new-reader", Kind: "user", Linkable: true},
	}
	if !reflect.DeepEqual(found["new-reader"], want) || len(unchecked["new-reader"]) != 0 {
		t.Fatalf("the request shows %+v, unchecked %v", found["new-reader"], unchecked["new-reader"])
	}
	if got, listed := found["signed-in"]; !listed || len(got) != 0 {
		t.Errorf("a person no Service holds is shown %+v", got)
	}
	// Looking changes nothing anywhere.
	if changed := s.changes(); len(changed) != 0 {
		t.Errorf("showing a request changed %v", changed)
	}

	// A Service that does not answer is named, never passed off as holding nobody, and asked again at the next look.
	h.join.joinForget()
	s.setDown("grimmory", true)
	found, unchecked = rows()
	if len(found["new-reader"]) != 2 || !reflect.DeepEqual(unchecked["new-reader"], []string{"Grimmory"}) || !reflect.DeepEqual(unchecked["signed-in"], []string{"Grimmory"}) {
		t.Errorf("with Grimmory down: %+v, unchecked %v", found["new-reader"], unchecked)
	}
	s.setDown("grimmory", false)
	if found, unchecked = rows(); !reflect.DeepEqual(found["new-reader"], want) || len(unchecked["new-reader"]) != 0 {
		t.Errorf("once Grimmory answers: %+v, unchecked %v", found["new-reader"], unchecked["new-reader"])
	}

	// The page says each of them in words.
	script := listenAsset(t, "readers.js")
	for _, want := range []string{"foundLines(r)", "already has ${account(f)}", "The hub never links that account", "The hub could not ask ${esc(name)}"} {
		if !strings.Contains(script, want) {
			t.Errorf("readers.js lacks %q", want)
		}
	}
}

func TestAnAdminsAccountIsNeverLinked(t *testing.T) {
	for name, c := range map[string]struct {
		arrange      func(s *joinStack)
		step, detail string
	}{
		"an Audiobookshelf admin by name": {func(s *joinStack) {
			s.absUsers = append(s.absUsers, &joinABSUser{id: "abs-admin", username: "New-Reader", kind: "admin", allLibraries: true, allTags: true, explicit: true})
		}, "abs_user", "abs_admin"},
		"the Audiobookshelf root by email address": {func(s *joinStack) {
			s.absUsers[0].email = "new-reader@example.org"
		}, "abs_user", "abs_admin"},
		"a Grimmory admin": {func(s *joinStack) {
			s.grimUsers = append(s.grimUsers, &joinGrimUser{9, "New-Reader", "Owner", "owner@example.org", "a-password-the-owner-typed", []int{3}})
			s.grimAdmins = []string{"New-Reader"}
		}, "grimmory_user", "grimmory_admin"},
	} {
		t.Run(name, func(t *testing.T) {
			s := newJoinStack(t)
			h := newJoinServer(t, s)
			s.locked(func() { c.arrange(s) })
			// The Admin presses every button there is.
			joinApprove(t, h, url.Values{"link_abs": {"1"}, "link_abs_account": {"any"}, "link_grimmory": {"1"}, "link_grimmory_account": {"9"}, "link_bridge": {"1"}, "link_bridge_account": {"2"}})
			if code := joinPost(h, "/readers/retry", url.Values{"reader": {"new-reader"}, "step": {c.step}}); code != http.StatusAccepted {
				t.Fatalf("Try again: %d", code)
			}
			joinSettle(h)
			steps := joinSteps(t, h, "new-reader")
			if steps[c.step] != "failed "+c.detail || steps["sign_on"] != "waiting" {
				t.Fatalf("steps = %v", steps)
			}
			view, _ := joinList(t, h)
			for _, step := range view.Readers[0].Steps {
				if step.Step == c.step && (!strings.Contains(step.Why, "is an admin there") || !strings.Contains(step.Why, "never links an admin's account") ||
					!strings.Contains(step.Why, "nothing was changed")) {
					t.Errorf("the step says %q", step.Why)
				}
			}
			record, _ := h.db.ReaderRecord(t.Context(), "new-reader")
			s.locked(func() {
				if s.people[8].active {
					t.Error("the person can sign in")
				}
				if record.ABSAccount == "abs-admin" || record.ABSAccount == "abs-root" || record.GrimmoryAccount == "9" {
					t.Errorf("the admin's account is kept as the Reader's: %+v", record)
				}
				for _, key := range s.absKeys {
					if key.account == "abs-admin" || key.account == "abs-root" {
						t.Error("a key was made for the admin's account")
					}
				}
				if s.tally("abs PATCH /api/users/abs-admin") != 0 || s.tally("abs PATCH /api/users/abs-root") != 0 ||
					s.tally("grimmory PUT /api/v1/users/change-user-password") != 0 || s.tally("grimmory PUT /api/v1/users/9") != 0 {
					t.Error("the admin's account was changed")
				}
				if owner := s.grimUser(func(u *joinGrimUser) bool { return u.id == 9 }); owner != nil && owner.password != "a-password-the-owner-typed" {
					t.Error("the admin was given a new password")
				}
			})
			if c.step == "grimmory_user" {
				if _, _, err := h.openCredential(t.Context(), "new-reader", grimmoryID); !errors.Is(err, store.ErrNotFound) {
					t.Errorf("a login for the admin's account was sealed: %v", err)
				}
			}
		})
	}
}

func TestAChoiceNamesTheAccountItWouldLink(t *testing.T) {
	s := newJoinStack(t)
	h := newJoinServer(t, s)
	s.locked(func() {
		s.absUsers = append(s.absUsers, &joinABSUser{id: "abs-old", username: "an-old-name", email: "New-Reader@example.org", kind: "user", allLibraries: true, allTags: true, explicit: true})
	})
	joinApprove(t, h, nil)
	target := func() *joinFoundView {
		view, _ := joinList(t, h)
		for _, step := range view.Readers[0].Steps[1:] {
			if step.Target != nil {
				t.Errorf("%s names an account though it waits for no choice", step.Step)
			}
		}
		if view.Readers[0].Steps[0].Step != "abs_user" || view.Readers[0].Steps[0].State != "choice" {
			t.Fatalf("the first step is %+v", view.Readers[0].Steps[0])
		}
		return view.Readers[0].Steps[0].Target
	}
	want := joinFoundView{Service: "Audiobookshelf", ID: "abs-old", Username: "an-old-name", Email: "New-Reader@example.org", Kind: "user", Linkable: true}
	if got := target(); got == nil || *got != want {
		t.Fatalf("the choice names %+v", got)
	}
	// An account the hub cannot read just now is not named, and the page then offers no link.
	h.join.joinForget()
	s.setDown("abs", true)
	if got := target(); got != nil {
		t.Errorf("with Audiobookshelf down the choice names %+v", got)
	}
	script := listenAsset(t, "readers.js")
	for _, want := range []string{"Link ${esc(t.username)}", "holds it as ${account(t)}", "esc(a.email), esc(a.kind)", "if (t && t.linkable && t.id && links[s.step])", "[button.dataset.link + '_account']: button.dataset.id", "They will be signed in as it."} {
		if !strings.Contains(script, want) {
			t.Errorf("readers.js lacks %q", want)
		}
	}
	if strings.Contains(script, "Link this user") {
		t.Error("readers.js still offers a link that names nobody")
	}
}

func TestABookBridgeReaderThatIsThereWaitsForTheAdminsChoice(t *testing.T) {
	s := newJoinStack(t)
	h := newJoinServer(t, s)
	s.locked(func() {
		s.bridgeUsers["new-reader"] = "a-password-somebody-set"
		s.bridgeFields["new-reader"] = map[string]any{"ABS_KEY": "somebody-elses-key"}
	})
	joinApprove(t, h, nil)
	if code := joinPost(h, "/readers/retry", url.Values{"reader": {"new-reader"}, "step": {"bridge"}}); code != http.StatusAccepted {
		t.Fatalf("Try again: %d", code)
	}
	joinSettle(h)
	steps := joinSteps(t, h, "new-reader")
	if steps["bridge"] != "choice found" || steps["sign_on"] != "waiting" || steps["ready"] != "waiting" {
		t.Fatalf("steps = %v", steps)
	}
	s.locked(func() {
		if s.bridgeUsers["new-reader"] != "a-password-somebody-set" || s.bridgeFields["new-reader"]["ABS_KEY"] != "somebody-elses-key" ||
			s.tally("bridge PUT") != 0 || s.tally("bridge PATCH") != 0 || s.people[8].active {
			t.Errorf("the reader was changed before the Admin chose: %v, calls %v", s.bridgeFields["new-reader"], s.calls)
		}
		for _, key := range s.absKeys {
			if key.name == joinBridgeKeyPrefix+"new-reader" {
				t.Error("a key was made for a reader nobody chose")
			}
		}
	})
	view, _ := joinList(t, h)
	for _, step := range view.Readers[0].Steps {
		if step.Step != "bridge" {
			continue
		}
		want := joinFoundView{Service: "BookBridge", ID: "2", Username: "new-reader", Kind: "user", Linkable: true}
		if step.Target == nil || *step.Target != want || !strings.Contains(step.Why, "Link it only if it is this person's own") {
			t.Errorf("the choice says %q and names %+v", step.Why, step.Target)
		}
	}
	// The Admin links it, and the rest runs.
	if code := joinPost(h, "/readers/approve", url.Values{"reader": {"new-reader"}, "link_bridge": {"1"}, "link_bridge_account": {"2"}}); code != http.StatusAccepted {
		t.Fatalf("linking: %d", code)
	}
	joinSettle(h)
	record, _ := h.db.ReaderRecord(t.Context(), "new-reader")
	s.locked(func() {
		if record.State != store.ReaderReady || len(s.bridgeUsers["new-reader"]) < 32 || s.bridgeFields["new-reader"]["ABS_ENABLED"] != true {
			t.Errorf("after linking: record %+v, BookBridge %v", record, s.bridgeFields["new-reader"])
		}
	})
	// A reader the hub set up is its own to set up again: Try again asks nothing.
	if code := joinPost(h, "/readers/retry", url.Values{"reader": {"new-reader"}, "step": {"bridge"}}); code != http.StatusAccepted {
		t.Fatalf("Try again: %d", code)
	}
	joinSettle(h)
	if got := joinSteps(t, h, "new-reader")["bridge"]; got != "done" {
		t.Errorf("the hub's own reader: %s", got)
	}
}

func TestABookBridgeAdminIsNeverSetUpAsAReader(t *testing.T) {
	s := newJoinStack(t)
	h := newJoinServer(t, s)
	s.locked(func() { s.bridgeAdmins = append(s.bridgeAdmins, "New-Reader") })
	joinApprove(t, h, url.Values{"link_bridge": {"1"}, "link_bridge_account": {"1"}})
	if got := joinSteps(t, h, "new-reader")["bridge"]; got != "failed bridge_admin" {
		t.Fatalf("bridge: %s", got)
	}
	s.locked(func() {
		if s.tally("bridge PUT") != 0 || s.tally("bridge PATCH") != 0 || s.people[8].active {
			t.Errorf("the hub acted on an admin's account: %v", s.calls)
		}
	})
}

func TestGateKnowsALegacyReaderByNameAndNotByEmailAddress(t *testing.T) {
	h := joinGateServer(t)
	// A signed-in person who gave themselves a Reader's address at the sign-on is still a stranger.
	theirs := map[string]string{"X-authentik-email": "reader-one@example.org"}
	page := joinGet(h, "/", "renamed", theirs)
	if page.Code != http.StatusOK || !strings.Contains(page.Body.String(), "<h1>Ask to join</h1>") || strings.Contains(page.Body.String(), `id="case"`) {
		t.Errorf("the bookcase answered %d to a borrowed address", page.Code)
	}
	if response := joinGet(h, "/api/case", "renamed", theirs); response.Code != http.StatusForbidden {
		t.Errorf("/api/case answered %d to a borrowed address", response.Code)
	}
	if response := joinGet(h, "/api/setup", "renamed", theirs); !strings.Contains(response.Body.String(), `"state":"none"`) {
		t.Errorf("/api/setup: %s", response.Body)
	}
	// The Reader's own name lets them in, whatever address the sign-on gives.
	if response := joinGet(h, "/api/setup", "Reader-One", map[string]string{"X-authentik-email": "another@example.org"}); !strings.Contains(response.Body.String(), `"state":"ready"`) {
		t.Errorf("/api/setup for the Reader: %s", response.Body)
	}
}

func TestGateSaysBusyUntilEveryServiceHasAnsweredOnce(t *testing.T) {
	h := joinGateServer(t)
	// Grimmory is on and has not answered since the hub started.
	h.intervals[grimmoryID] = time.Hour
	page := hubRequest(h, http.MethodGet, "/", "stranger", false, nil)
	if body := page.Body.String(); page.Code != http.StatusServiceUnavailable || strings.Contains(body, "Ask to join") || strings.Contains(body, `id="case"`) ||
		!strings.Contains(body, "Book Hoard is busy") {
		t.Errorf("a person the hub cannot place: %d", page.Code)
	}
	for _, target := range []string{"/api/case", "/api/setup"} {
		if response := hubRequest(h, http.MethodGet, target, "stranger", false, nil); response.Code != http.StatusServiceUnavailable ||
			strings.TrimSpace(response.Body.String()) != `{"error":"busy"}` {
			t.Errorf("GET %s: %d %s", target, response.Code, response.Body)
		}
	}
	// No request is filed for someone who may be a Reader already: it would keep them out once Grimmory is back.
	if code := hubRequest(h, http.MethodPost, "/join", "stranger", false, nil).Code; code != http.StatusServiceUnavailable {
		t.Errorf("asking to join: %d", code)
	}
	if _, err := h.db.ReaderRecord(t.Context(), "stranger"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("a request was filed: %v", err)
	}
	// Whoever the hub can place is not held up: a Reader with a record, one Audiobookshelf knows, a person who asked.
	for username, want := range map[string]string{"ready-person": "ready", "reader-one": "ready", "asked-person": "asked"} {
		if got := joinSetupState(t, h, username); got != want {
			t.Errorf("%s: %s", username, got)
		}
	}

	// Once Grimmory has answered, a stranger is a stranger and may ask.
	now := time.Now().UTC()
	h.poller.Seed(grimmoryID, poll.Snapshot{Data: adapters.Data{Readers: []adapters.Reader{{Username: "reader-two"}}}, UpdatedAt: now})
	if got := joinSetupState(t, h, "stranger"); got != "none" {
		t.Errorf("a stranger: %s", got)
	}
	// A Service that answered and then stopped still vouches for the Readers it listed.
	down := adapters.Failure{Code: "connection_error"}
	h.poller.Seed(absID, poll.Snapshot{Data: adapters.Data{Readers: []adapters.Reader{{Username: "reader-one"}}},
		UpdatedAt: now.Add(-48 * time.Hour), StaleSince: now.Add(-time.Hour), Failure: &down})
	for username, want := range map[string]string{"reader-one": "ready", "reader-two": "ready", "stranger": "none"} {
		if got := joinSetupState(t, h, username); got != want {
			t.Errorf("with Audiobookshelf down, %s: %s", username, got)
		}
	}
}

func TestJoinStaysOffWhenTheReaderGroupIsTheAdminGroup(t *testing.T) {
	s := newJoinStack(t)
	upstreams := Upstreams{AuthentikURL: s.sso.URL, AuthentikToken: joinSSOToken, Timeout: 5 * time.Second}
	clients := upstreams.connect()
	opts := Options{SecretKey: testSecret(1), Upstreams: upstreams, AdminGroup: "Household Admins", ReaderGroup: "readers", JoinPath: "book-hoard/join"}
	if newJoinHub(opts, clients, time.Now) == nil {
		t.Fatal("Join requests are off with good settings")
	}
	var logged bytes.Buffer
	log.SetOutput(&logged)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	// Approve would make every new Reader an Admin.
	for _, group := range []string{"Household Admins", " household admins "} {
		opts.ReaderGroup = group
		if newJoinHub(opts, clients, time.Now) != nil {
			t.Errorf("Join requests are on with the Reader group %q", group)
		}
	}
	log.SetOutput(os.Stderr)
	if !strings.Contains(logged.String(), "HUB_READER_GROUP names the admin group") {
		t.Errorf("the log says %q", logged.String())
	}
}

// While Join requests are off because the Reader group is the Admins', the
// Readers page says so to an Admin, and nothing else of the part answers.
func TestTheReadersPageSaysWhyJoinRequestsAreOff(t *testing.T) {
	s := newJoinStack(t)
	h := newJoinServer(t, s)
	upstreams := Upstreams{AuthentikURL: s.sso.URL, AuthentikToken: joinSSOToken, Timeout: 5 * time.Second}
	opts := Options{SecretKey: testSecret(1), Upstreams: upstreams, AdminGroup: "Household Admins", ReaderGroup: "household admins", JoinPath: "book-hoard/join"}
	clients := upstreams.connect()
	if why := joinOffWhy(opts, clients); !strings.Contains(why, "Join requests are off") || !strings.Contains(why, "HUB_READER_GROUP") {
		t.Fatalf("why = %q", why)
	}
	for name, change := range map[string]func(*Options){
		"another group": func(o *Options) { o.ReaderGroup = "readers" },
		"no secret":     func(o *Options) { o.SecretKey = "" },
		"no group":      func(o *Options) { o.ReaderGroup = "" },
		"no path":       func(o *Options) { o.JoinPath = "" },
	} {
		other := opts
		change(&other)
		if why := joinOffWhy(other, clients); why != "" {
			t.Errorf("%s: why = %q", name, why)
		}
	}
	on := hubRequest(h, http.MethodGet, "/readers", "admin-reader", true, nil)
	if on.Code != http.StatusOK || strings.Contains(on.Body.String(), "Join requests are off") || !strings.Contains(on.Body.String(), "readers.js") {
		t.Fatalf("with Join requests on: %d", on.Code)
	}
	h.join, h.joinOff = nil, joinOffWhy(opts, clients)
	off := hubRequest(h, http.MethodGet, "/readers", "admin-reader", true, nil)
	page := off.Body.String()
	if off.Code != http.StatusOK || !strings.Contains(page, "Join requests are off. HUB_READER_GROUP names the Admins") || strings.Contains(page, "readers.js") || strings.Contains(page, "h-requests") {
		t.Errorf("the page of a hub with Join requests off: %d %s", off.Code, page)
	}
	for _, target := range []string{"/api/readers", "/api/setup"} {
		if response := hubRequest(h, http.MethodGet, target, "admin-reader", true, nil); response.Code != http.StatusNotFound {
			t.Errorf("%s = %d", target, response.Code)
		}
	}
	if response := hubRequest(h, http.MethodGet, "/readers", "reader-one", false, nil); response.Code != http.StatusNotFound {
		t.Errorf("a Reader who is not an Admin = %d", response.Code)
	}
	// Off for want of a setting, the page stays as it was: not there.
	h.joinOff = ""
	if response := hubRequest(h, http.MethodGet, "/readers", "admin-reader", true, nil); response.Code != http.StatusNotFound {
		t.Errorf("with no reason to give = %d", response.Code)
	}
}

func TestADeclineAndAnApproveOfOneRequestNeverBothTakeEffect(t *testing.T) {
	s := newJoinStack(t)
	h := newJoinServer(t, s)
	if err := h.joinLook(t.Context()); err != nil {
		t.Fatal(err)
	}
	form := func() url.Values { return url.Values{"reader": {"new-reader"}} }
	// One Admin declines, and the sign-on is slow to answer.
	release := s.hold("sso")
	declined := make(chan int, 1)
	go func() { declined <- joinPost(h, "/readers/decline", form()) }()
	s.reached("sso")
	// Another Approves the same request meanwhile.
	approved := joinPost(h, "/readers/approve", form())
	release()
	if code := <-declined; code != http.StatusNoContent || approved != http.StatusConflict {
		t.Errorf("Decline answered %d and Approve %d", code, approved)
	}
	joinSettle(h)
	record, _ := h.db.ReaderRecord(t.Context(), "new-reader")
	if record.State != store.ReaderDeclined {
		t.Errorf("record = %+v", record)
	}
	// Nobody is left being set up with no person in the sign-on, and nothing was made for them.
	for _, call := range s.changes() {
		if !strings.HasPrefix(call, "sso DELETE") {
			t.Errorf("the request that lost called %s", call)
		}
	}
	if view, _ := joinList(t, h); len(view.Requests) != 0 || len(view.Readers) != 0 {
		t.Errorf("the page lists %+v", view)
	}
}

func TestDecliningAnApproveThatStoppedUndoesWhatTheHubMade(t *testing.T) {
	s := newJoinStack(t)
	h := newJoinServer(t, s)
	ctx := t.Context()
	// Grimmory holds someone else under this name: Approve makes the Audiobookshelf side and stops.
	s.locked(func() {
		s.grimUsers = append(s.grimUsers, &joinGrimUser{9, "New-Reader", "Someone", "someone@example.org", "a-password-somebody-typed", []int{3}})
	})
	joinApprove(t, h, nil)
	before, _ := h.db.ReaderRecord(ctx, "new-reader")
	s.locked(func() {
		if before.ABSAccount == "" || len(s.absUsers) != 3 || len(s.absKeys) != 1 || len(s.absLibraries) != 3 {
			t.Fatalf("before declining: record %+v, %d users, %d keys", before, len(s.absUsers), len(s.absKeys))
		}
	})
	decline := url.Values{"reader": {"new-reader"}}
	// A Service that does not answer leaves the Decline to be pressed again, and says so.
	s.setDown("abs", true)
	if response := hubRequest(h, http.MethodPost, "/readers/decline", "admin-reader", true, decline); response.Code != http.StatusBadGateway ||
		!strings.Contains(response.Body.String(), `"unfinished"`) {
		t.Fatalf("with Audiobookshelf down: %d %s", response.Code, response.Body)
	}
	if record, _ := h.db.ReaderRecord(ctx, "new-reader"); record.State != store.ReaderApproving {
		t.Fatalf("record = %+v", record)
	}
	s.setDown("abs", false)
	if code := joinPost(h, "/readers/decline", decline); code != http.StatusNoContent {
		t.Fatalf("decline: %d", code)
	}
	record, _ := h.db.ReaderRecord(ctx, "new-reader")
	if record.State != store.ReaderDeclined || record.DecidedBy != "admin-reader" || record.ABSAccount != "" {
		t.Errorf("record = %+v", record)
	}
	s.locked(func() {
		// What the hub made is gone: the person's sign-in to be, the user, the key.
		if s.people[8] != nil || s.absUser(before.ABSAccount) != nil || len(s.absUsers) != 2 || len(s.absKeys) != 0 {
			t.Errorf("after declining: person %+v, %d Audiobookshelf users, %d keys", s.people[8], len(s.absUsers), len(s.absKeys))
		}
		// What was there before is as it was, and the Personal library stays to be found again.
		if someone := s.grimUser(func(u *joinGrimUser) bool { return u.id == 9 }); someone == nil || someone.password != "a-password-somebody-typed" ||
			len(s.grimUsers) != 4 || len(s.absLibraries) != 3 || s.tally("grimmory DELETE") != 0 {
			t.Errorf("declining changed what the hub did not make: %+v", someone)
		}
	})
	if _, _, err := h.openCredential(ctx, "new-reader", absID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("the hub still keeps a key: %v", err)
	}
	if view, _ := joinList(t, h); len(view.Requests) != 0 || len(view.Readers) != 0 {
		t.Errorf("the page still lists %+v", view)
	}
	entries, _ := h.db.ProvisioningLog(ctx, "new-reader")
	if last := entries[len(entries)-1]; last.Step != "decline" || last.Outcome != "done" || last.Admin != "admin-reader" {
		t.Errorf("the record ends with %+v", last)
	}
	if state := joinSetupState(t, h, "new-reader"); state != store.ReaderDeclined {
		t.Errorf("the person's state = %s", state)
	}
	// Declined is declined: no Approve, no Try again, and a second Decline changes nothing.
	changed := len(s.changes())
	if code := joinPost(h, "/readers/approve", decline); code != http.StatusConflict {
		t.Errorf("Approve after declining: %d", code)
	}
	if code := joinPost(h, "/readers/retry", url.Values{"reader": {"new-reader"}, "step": {"abs_user"}}); code != http.StatusNotFound {
		t.Errorf("Try again after declining: %d", code)
	}
	if code := joinPost(h, "/readers/decline", decline); code != http.StatusNoContent || len(s.changes()) != changed {
		t.Errorf("declining twice: %d, %v", code, s.changes()[changed:])
	}
	joinSettle(h)
}

func TestDecliningLeavesAnAccountAnAdminLinked(t *testing.T) {
	s := newJoinStack(t)
	h := newJoinServer(t, s)
	s.locked(func() {
		s.absUsers = append(s.absUsers, &joinABSUser{id: "abs-old", username: "an-old-name", email: "new-reader@example.org", kind: "user", allLibraries: true, allTags: true, explicit: true})
		s.grimUsers = append(s.grimUsers, &joinGrimUser{9, "New-Reader", "Someone", "someone@example.org", "a-password-somebody-typed", []int{3}})
	})
	joinApprove(t, h, url.Values{"link_abs": {"1"}, "link_abs_account": {"abs-old"}})
	if steps := joinSteps(t, h, "new-reader"); steps["abs_user"] != "done" || steps["grimmory_user"] != "choice found" {
		t.Fatalf("steps = %v", steps)
	}
	if code := joinPost(h, "/readers/decline", url.Values{"reader": {"new-reader"}}); code != http.StatusNoContent {
		t.Fatalf("decline: %d", code)
	}
	s.locked(func() {
		if s.absUser("abs-old") == nil || s.tally("abs DELETE /api/users/") != 0 || len(s.absKeys) != 0 {
			t.Errorf("the linked account was removed, or its key kept: %v", s.calls)
		}
	})
}

func TestDecliningTakesBackASignInTheHubSwitchedOn(t *testing.T) {
	for name, hubSwitchedItOn := range map[string]bool{"switched on by the hub": true, "switched on by other means": false} {
		t.Run(name, func(t *testing.T) {
			s := newJoinStack(t)
			h := newJoinServer(t, s)
			joinBegun(t, h)
			if hubSwitchedItOn {
				joinSwitchedOn(t, h, s)
			} else {
				s.locked(func() { s.people[8].active = true })
			}
			s.setDown("grimmory", true)
			if code := joinPost(h, "/readers/approve", url.Values{"reader": {"new-reader"}}); code != http.StatusAccepted {
				t.Fatalf("approve: %d", code)
			}
			joinSettle(h)
			if got := joinSteps(t, h, "new-reader")["grimmory_user"]; got != "failed grimmory.no_answer" {
				t.Fatalf("grimmory_user: %s", got)
			}
			if code := joinPost(h, "/readers/decline", url.Values{"reader": {"new-reader"}}); code != http.StatusNoContent {
				t.Fatalf("decline: %d", code)
			}
			record, _ := h.db.ReaderRecord(t.Context(), "new-reader")
			s.locked(func() {
				gone := s.people[8] == nil
				if record.State != store.ReaderDeclined || gone != hubSwitchedItOn {
					t.Errorf("record %+v, person %+v", record, s.people[8])
				}
				// The hub never removes, nor switches off, a person it did not itself switch on.
				if !hubSwitchedItOn && (!s.people[8].active || s.tally("sso PATCH") != 0 || s.tally("sso DELETE") != 0) {
					t.Errorf("the hub changed a sign-in it did not switch on: %v", s.calls)
				}
				if hubSwitchedItOn && s.tally("sso PATCH /api/v3/core/users/8/") != 1 {
					t.Errorf("the sign-in was not switched off first: %v", s.calls)
				}
			})
		})
	}
}

func TestAPersonRemovedAtTheSignOnAfterApproveCanBeDeclined(t *testing.T) {
	s := newJoinStack(t)
	h := newJoinServer(t, s)
	ctx := t.Context()
	if err := h.joinLook(ctx); err != nil {
		t.Fatal(err)
	}
	s.locked(func() { delete(s.people, 8) })
	if code := joinPost(h, "/readers/approve", url.Values{"reader": {"new-reader"}}); code != http.StatusAccepted {
		t.Fatalf("approve: %d", code)
	}
	joinSettle(h)
	if got := joinSteps(t, h, "new-reader")["sign_on"]; got != "failed gone" {
		t.Fatalf("sign_on: %s", got)
	}
	// The Reader is not left being set up for ever: the Admin declines, and what the hub made goes.
	if code := joinPost(h, "/readers/decline", url.Values{"reader": {"new-reader"}}); code != http.StatusNoContent {
		t.Fatalf("decline: %d", code)
	}
	s.locked(func() {
		if len(s.absUsers) != 2 || len(s.grimUsers) != 3 || len(s.absKeys) != 0 {
			t.Errorf("left behind: %d Audiobookshelf users, %d Grimmory users, %d keys", len(s.absUsers), len(s.grimUsers), len(s.absKeys))
		}
	})
	for _, service := range []string{absID, grimmoryID} {
		if _, _, err := h.openCredential(ctx, "new-reader", service); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("the hub still keeps a login for %s: %v", service, err)
		}
	}
	// They ask again on the sign-on's page and are set up from the start, their Personal libraries found again.
	s.locked(func() {
		s.people[11] = &joinPerson{11, "new-reader", "New Reader", "new-reader@example.org", false, "book-hoard/join", true}
	})
	joinApprove(t, h, nil)
	record, _ := h.db.ReaderRecord(ctx, "new-reader")
	s.locked(func() {
		if record.State != store.ReaderReady || record.SSOID != "11" || !s.people[11].active || len(s.absUsers) != 3 || len(s.grimUsers) != 4 ||
			len(s.absLibraries) != 3 || len(s.grimLibraries) != 3 {
			t.Errorf("asked again: record %+v", record)
		}
	})
	if steps := joinSteps(t, h, "new-reader"); steps["bridge"] != "done" {
		t.Errorf("steps = %v", steps)
	}
}

func TestAnApproveThatIsStillRunningIsNotDeclined(t *testing.T) {
	s := newJoinStack(t)
	h := newJoinServer(t, s)
	joinBegun(t, h)
	response := hubRequest(h, http.MethodPost, "/readers/decline", "admin-reader", true, url.Values{"reader": {"new-reader"}})
	if response.Code != http.StatusConflict || !strings.Contains(response.Body.String(), `"running"`) {
		t.Errorf("declining a Reader whose steps have yet to run: %d %s", response.Code, response.Body)
	}
	if record, _ := h.db.ReaderRecord(t.Context(), "new-reader"); record.State != store.ReaderApproving || len(s.changes()) != 0 {
		t.Errorf("record = %+v, changes %v", record, s.changes())
	}
}

func TestListingLibrariesKeepsNoFailureAndHoldsNothingUp(t *testing.T) {
	s := newJoinStack(t)
	h := newJoinServer(t, s)
	// A Service that does not answer lists none of its libraries, and the next look asks it again.
	s.setDown("grimmory", true)
	if view, _ := joinList(t, h); len(view.Libraries) != 2 {
		t.Fatalf("with Grimmory down: %+v", view.Libraries)
	}
	s.setDown("grimmory", false)
	if view, _ := joinList(t, h); len(view.Libraries) != 4 {
		t.Fatalf("a failed look was kept: %+v", view.Libraries)
	}
	// A whole list is kept, so the page's next looks ask no Service.
	asked := s.count("abs GET /api/libraries")
	if view, _ := joinList(t, h); len(view.Libraries) != 4 || s.count("abs GET /api/libraries") != asked {
		t.Errorf("a whole list was asked for again")
	}

	// While a Service is slow to list, the rest of the hub's work on Readers goes on.
	h.join.mutex.Lock()
	h.join.libraries = nil
	h.join.mutex.Unlock()
	release := s.hold("abs")
	listed := make(chan int, 1)
	go func() { listed <- len(h.joinLibraries(t.Context())) }()
	s.reached("abs")
	kept := make(chan error, 1)
	go func() {
		_, err := h.joinUpdate(t.Context(), "new-reader", func(r *store.ReaderRecord) error { r.Young = true; return nil })
		kept <- err
	}()
	select {
	case err := <-kept:
		if err != nil {
			t.Error(err)
		}
	case <-time.After(3 * time.Second):
		t.Error("a Reader's record waited for a Service to list its libraries")
	}
	release()
	if got := <-listed; got != 4 {
		t.Errorf("the slow look listed %d libraries", got)
	}
}

func TestAGrimmoryUserTheHubMadeCarriesNoDefaultPasswordMark(t *testing.T) {
	s := newJoinStack(t)
	h := newJoinServer(t, s)
	ctx := t.Context()
	joinApprove(t, h, nil)
	check := func(changes int) {
		t.Helper()
		var login struct{ Username, Password string }
		_, plain, err := h.openCredential(ctx, "new-reader", grimmoryID)
		if err != nil || json.Unmarshal(plain, &login) != nil {
			t.Fatalf("the Grimmory row: %v", err)
		}
		s.locked(func() {
			user := s.grimByName("new-reader")
			if s.grimMarked[user.id] {
				t.Error("the user still carries the default-password mark")
			}
			// The password the hub keeps, and the one BookBridge was given, is the one that signs in.
			if user.password != login.Password || len(login.Password) < 32 || s.bridgeFields["new-reader"]["BOOKLORE_PASSWORD"] != user.password {
				t.Error("the hub or BookBridge holds a password that no longer signs in")
			}
			if got := s.tally("grimmory PUT /api/v1/users/change-password"); got != changes {
				t.Errorf("the user's own password was changed %d times, want %d", got, changes)
			}
		})
		if record, _ := h.db.ReaderRecord(ctx, "new-reader"); record.State != store.ReaderReady {
			t.Errorf("record = %+v, steps %v", record, joinSteps(t, h, "new-reader"))
		}
	}
	check(1)
	retry := func() {
		t.Helper()
		if code := joinPost(h, "/readers/retry", url.Values{"reader": {"new-reader"}, "step": {"grimmory_user"}}); code != http.StatusAccepted {
			t.Fatalf("Try again: %d", code)
		}
		joinSettle(h)
	}
	// A user with no mark keeps its password.
	retry()
	check(1)
	// A mark that comes back, as when an admin sets a password by hand, is taken off at the next run.
	s.locked(func() { s.grimMarked[s.grimByName("new-reader").id] = true })
	retry()
	check(2)
}

func TestAGrimmoryThatKeepsItsMarkDoesNotStopApprove(t *testing.T) {
	s := newJoinStack(t)
	h := newJoinServer(t, s)
	s.locked(func() { s.grimKeepsMark = true })
	joinApprove(t, h, nil)
	var login struct{ Username, Password string }
	_, plain, err := h.openCredential(t.Context(), "new-reader", grimmoryID)
	if err != nil || json.Unmarshal(plain, &login) != nil {
		t.Fatalf("the Grimmory row: %v", err)
	}
	record, _ := h.db.ReaderRecord(t.Context(), "new-reader")
	s.locked(func() {
		if user := s.grimByName("new-reader"); record.State != store.ReaderReady || user.password != login.Password || !s.grimMarked[user.id] {
			t.Errorf("record %+v; the kept login signs in: %v", record, user.password == login.Password)
		}
	})
}

// An Admin's choice to link is for the account the page named. When another
// account carries the name by the time the step runs, nothing is linked.
func TestALinkIsForTheAccountTheAdminSaw(t *testing.T) {
	s := newJoinStack(t)
	h := newJoinServer(t, s)
	s.locked(func() {
		s.grimUsers = append(s.grimUsers, &joinGrimUser{9, "New-Reader", "Someone", "someone@example.org", "a-password-somebody-typed", []int{3}})
	})
	joinApprove(t, h, nil)
	view, _ := joinList(t, h)
	var target *joinFoundView
	for _, step := range view.Readers[0].Steps {
		if step.Step == "grimmory_user" {
			target = step.Target
		}
	}
	if target == nil || target.ID != "9" {
		t.Fatalf("the choice names %+v", target)
	}
	// A choice that names no account is refused, and nothing is kept of it.
	if code := joinPost(h, "/readers/approve", url.Values{"reader": {"new-reader"}, "link_grimmory": {"1"}}); code != http.StatusBadRequest {
		t.Fatalf("a link with no account: %d", code)
	}
	joinSettle(h)
	if got := joinSteps(t, h, "new-reader")["grimmory_user"]; got != "choice found" {
		t.Fatalf("after a link with no account: %s", got)
	}
	// Between the page and the press, that user is removed and another is made under the name.
	s.locked(func() {
		s.grimUser(func(u *joinGrimUser) bool { return u.id == 9 }).id = 12
	})
	if code := joinPost(h, "/readers/approve", url.Values{"reader": {"new-reader"}, "link_grimmory": {"1"}, "link_grimmory_account": {"9"}}); code != http.StatusAccepted {
		t.Fatalf("linking: %d", code)
	}
	joinSettle(h)
	if got := joinSteps(t, h, "new-reader")["grimmory_user"]; got != "failed other_account" {
		t.Fatalf("grimmory_user: %s", got)
	}
	view, _ = joinList(t, h)
	for _, step := range view.Readers[0].Steps {
		if step.Step == "grimmory_user" && !strings.Contains(step.Why, "not the one you chose to link") {
			t.Errorf("the failure says %q", step.Why)
		}
	}
	record, _ := h.db.ReaderRecord(t.Context(), "new-reader")
	s.locked(func() {
		user := s.grimUser(func(u *joinGrimUser) bool { return u.id == 12 })
		if user.password != "a-password-somebody-typed" || record.GrimmoryAccount != "" || s.tally("grimmory PUT /api/v1/users/change-user-password") != 0 || s.people[8].active {
			t.Errorf("another account was linked: %+v, record %+v", user, record)
		}
	})
	// Try again asks about the account that is there now, and links only on a new choice.
	if code := joinPost(h, "/readers/retry", url.Values{"reader": {"new-reader"}, "step": {"grimmory_user"}}); code != http.StatusAccepted {
		t.Fatalf("Try again: %d", code)
	}
	joinSettle(h)
	if got := joinSteps(t, h, "new-reader")["grimmory_user"]; got != "choice found" {
		t.Fatalf("after Try again: %s", got)
	}
	view, _ = joinList(t, h)
	for _, step := range view.Readers[0].Steps {
		if step.Step == "grimmory_user" && (step.Target == nil || step.Target.ID != "12") {
			t.Errorf("the new choice names %+v", step.Target)
		}
	}
	if code := joinPost(h, "/readers/approve", url.Values{"reader": {"new-reader"}, "link_grimmory": {"1"}, "link_grimmory_account": {"12"}}); code != http.StatusAccepted {
		t.Fatalf("linking again: %d", code)
	}
	joinSettle(h)
	if record, _ := h.db.ReaderRecord(t.Context(), "new-reader"); record.State != store.ReaderReady || record.GrimmoryAccount != "12" {
		t.Errorf("record = %+v, steps %v", record, joinSteps(t, h, "new-reader"))
	}
}
