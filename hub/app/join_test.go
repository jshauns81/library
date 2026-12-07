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
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jshauns81/library/hub/store"
)

// joinView is /api/readers as the Readers page reads it.
type joinView struct {
	CSRF     string `json:"csrf"`
	SignOn   string `json:"sign_on"`
	Requests []struct {
		Reader, Name, Email, Kind string
		Asked                     int64
		Found                     []joinFoundView
		Unchecked                 []string
	} `json:"requests"`
	Readers []struct {
		Reader, Name, State string
		Young               bool
		Steps               []struct {
			Step, Say, State, Detail, Why string
			Target                        *joinFoundView
		}
	} `json:"readers"`
	Libraries []struct{ Source, ID, Name, Kind string } `json:"libraries"`
}

func joinList(t *testing.T, h *Server) (joinView, string) {
	t.Helper()
	response := hubRequest(h, http.MethodGet, "/api/readers", "admin-reader", true, nil)
	var view joinView
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &view) != nil {
		t.Fatalf("/api/readers: %d %s", response.Code, response.Body)
	}
	return view, response.Body.String()
}

// joinSteps is each step of one Reader as "state" or "state detail", by step.
func joinSteps(t *testing.T, h *Server, name string) map[string]string {
	t.Helper()
	view, _ := joinList(t, h)
	for _, r := range view.Readers {
		if r.Reader == name {
			steps := map[string]string{}
			for _, step := range r.Steps {
				steps[step.Step] = strings.TrimSpace(step.State + " " + step.Detail)
			}
			return steps
		}
	}
	t.Fatalf("%s is not among the Readers", name)
	return nil
}

func joinPost(h *Server, target string, form url.Values) int {
	return hubRequest(h, http.MethodPost, target, "admin-reader", true, form).Code
}

// joinApprove looks at the sign-on, Approves new-reader and waits for the steps to end.
func joinApprove(t *testing.T, h *Server, form url.Values) {
	t.Helper()
	if err := h.joinLook(t.Context()); err != nil {
		t.Fatal(err)
	}
	if form == nil {
		form = url.Values{}
	}
	form.Set("reader", "new-reader")
	response := hubRequest(h, http.MethodPost, "/readers/approve", "admin-reader", true, form)
	if response.Code != http.StatusAccepted || strings.TrimSpace(response.Body.String()) != `{"state":"approving"}` {
		t.Fatalf("approve: %d %s", response.Code, response.Body)
	}
	joinSettle(h)
}

// The sign-in is switched on last, once nothing in a Service waits for an Admin.
var joinEveryStep = []string{"abs_user", "abs_library", "abs_key", "grimmory_user", "grimmory_library", "sync_login", "bridge", "sign_on", "ready"}

func TestJoinRequestAppears(t *testing.T) {
	s := newJoinStack(t)
	h := newJoinServer(t, s)
	ctx := t.Context()
	// A person whose name could not be a folder is never put in front of an Admin.
	s.locked(func() {
		s.people[9] = &joinPerson{9, "../household", "Odd Name", "odd@example.org", false, "book-hoard/join", true}
		s.people[10] = &joinPerson{10, "unconfirmed", "No Link", "unconfirmed@example.org", false, "book-hoard/join", false}
	})
	if view, _ := joinList(t, h); len(view.Requests) != 1 || view.SignOn != "ok" {
		t.Fatalf("the page did not look at the sign-on: %+v", view)
	}
	view, _ := joinList(t, h)
	if len(view.Requests) != 1 || view.Requests[0].Reader != "new-reader" || view.Requests[0].Name != "New Reader" ||
		view.Requests[0].Email != "new-reader@example.org" || view.Requests[0].Kind != "new" || view.Requests[0].Asked <= 0 || len(view.Readers) != 0 {
		t.Fatalf("requests = %+v", view)
	}
	if view.CSRF != h.csrfToken(reader{Username: "admin-reader"}) {
		t.Error("the list carries no token for the Admin")
	}
	record, err := h.db.ReaderRecord(ctx, "new-reader")
	if err != nil || record.State != store.ReaderAsked || record.SSOID != "8" || record.AskedAt.IsZero() {
		t.Fatalf("record = %+v, %v", record, err)
	}
	// Looking again tells the Admins nothing new and changes nothing.
	for range 2 {
		if err := h.joinLook(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if !joinNoticed(t, h, store.NoticeAdmins, "join_request", "new-reader:8") {
		t.Fatal("the Admins were not told")
	}
	if again, _ := h.db.ReaderRecord(ctx, "new-reader"); again != record {
		t.Errorf("looking again changed the record: %+v", again)
	}
	if changed := s.changes(); len(changed) != 0 {
		t.Errorf("reading Join requests changed something: %v", changed)
	}

	// A signed-in person nobody set up asks from the setup page, once.
	person := map[string]string{"X-authentik-name": "Signed In", "X-authentik-email": "signed-in@example.org"}
	if response := joinAsk(h, "Signed-In", person); response.Code != http.StatusNoContent {
		t.Fatalf("asking to join: %d %s", response.Code, response.Body)
	}
	if response := joinAsk(h, "Signed-In", person); response.Code != http.StatusConflict || !strings.Contains(response.Body.String(), `"already_asked"`) {
		t.Errorf("asking twice: %d %s", response.Code, response.Body)
	}
	// A form sent by a browser lands back on the page, which now says an Admin has been told.
	if response := joinAsk(h, "form-person", map[string]string{"Accept": "text/html,application/xhtml+xml"}); response.Code != http.StatusSeeOther ||
		response.Header().Get("Location") != "/" {
		t.Errorf("a form: %d %v", response.Code, response.Header())
	}
	view, _ = joinList(t, h)
	asked := map[string]string{}
	for _, request := range view.Requests {
		asked[request.Reader] = request.Kind + " " + request.Name + " " + request.Email
	}
	if len(asked) != 3 || asked["signed-in"] != "existing Signed In signed-in@example.org" || asked["form-person"] != "existing form-person " {
		t.Fatalf("requests = %+v", view.Requests)
	}
	if !joinNoticed(t, h, store.NoticeAdmins, "join_request", "signed-in") {
		t.Error("the Admins were not told of a person who asked from the setup page")
	}
	// Admins and people who are Readers already have nothing to ask for.
	if code := hubRequest(h, http.MethodPost, "/join", "admin-reader", true, nil).Code; code != http.StatusConflict {
		t.Errorf("an Admin asking to join: %d", code)
	}
	if code := hubRequest(h, http.MethodPost, "/join", "bad name", false, nil).Code; code != http.StatusUnprocessableEntity {
		t.Errorf("a name that cannot be a folder: %d", code)
	}

	// The sign-on not answering is said, and the requests the hub knows stay listed.
	s.setDown("sso", true)
	h.join.mutex.Lock()
	h.join.lookedAt = time.Time{}
	h.join.mutex.Unlock()
	if view, _ := joinList(t, h); view.SignOn != "failed" || len(view.Requests) != 3 {
		t.Errorf("with the sign-on down: %+v", view)
	}
}

func TestApproveRunsEveryStep(t *testing.T) {
	s := newJoinStack(t)
	h := newJoinServer(t, s)
	ctx := t.Context()
	var logged bytes.Buffer
	log.SetOutput(&logged)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	joinApprove(t, h, nil)
	log.SetOutput(os.Stderr)

	steps := joinSteps(t, h, "new-reader")
	for _, step := range joinEveryStep {
		if steps[step] != "done" {
			t.Errorf("%s: %s", step, steps[step])
		}
	}
	if len(steps) != len(joinEveryStep) {
		t.Errorf("steps = %v", steps)
	}
	record, err := h.db.ReaderRecord(ctx, "new-reader")
	if err != nil || record.State != store.ReaderReady || record.DecidedBy != "admin-reader" || record.DecidedAt.IsZero() ||
		record.ABSAccount == "" || record.GrimmoryAccount == "" || record.ABSLibrary == "" || record.GrimmoryLibrary == "" {
		t.Fatalf("record = %+v, %v", record, err)
	}

	var secrets []string
	s.locked(func() {
		// The sign-on: switched on, in the Reader group.
		if person := s.people[8]; !person.active || !slices.Contains(s.members, 8) {
			t.Errorf("the sign-on has %+v, members %v", person, s.members)
		}
		// Audiobookshelf: a user on the allow-list who opens their Personal library and no tag yet.
		user := s.absUser(record.ABSAccount)
		if user == nil || user.username != "new-reader" || user.email != "new-reader@example.org" || user.kind != "user" ||
			user.allLibraries || user.allTags || !user.explicit || len(user.tags) != 0 || !slices.Equal(user.libraries, []string{record.ABSLibrary}) {
			t.Errorf("the Audiobookshelf user is %+v", user)
		}
		if library := s.absLibraries[len(s.absLibraries)-1]; library.path != "/audiobooks/readers/new-reader" || len(s.absLibraries) != 3 {
			t.Errorf("Audiobookshelf libraries = %+v", s.absLibraries)
		}
		// Two keys act as the Reader: the hub's own and BookBridge's.
		names := map[string]string{}
		for _, key := range s.absKeys {
			names[key.name] = key.account
			secrets = append(secrets, key.token)
		}
		if len(names) != 2 || names["book-hoard:new-reader"] != record.ABSAccount || names["book-hoard-bridge:new-reader"] != record.ABSAccount {
			t.Errorf("Audiobookshelf keys = %v", names)
		}
		// Grimmory: the user, their library, and the same library for the hub's own account beside what it had.
		user2 := s.grimByName("new-reader")
		if user2 == nil || user2.name != "New Reader" || len(user2.libraries) != 1 || len(user2.password) < 32 {
			t.Fatalf("the Grimmory user is %+v", user2)
		}
		secrets = append(secrets, user2.password)
		library := s.grimLibraries[len(s.grimLibraries)-1]
		if library.path != "/books/readers/new-reader" || len(s.grimLibraries) != 3 || user2.libraries[0] != library.id {
			t.Errorf("Grimmory libraries = %+v, the Reader's %v", s.grimLibraries, user2.libraries)
		}
		if hub := s.grimByName("hub-reader"); !slices.Equal(hub.libraries, []int{3, 4, library.id}) {
			t.Errorf("the hub's Service account opens %v", hub.libraries)
		}
		if admin := s.grimByName("fixture-admin"); !slices.Equal(admin.libraries, []int{3, 4}) || admin.password != "fixture-admin-password" {
			t.Errorf("Grimmory's admin was changed: %+v", admin)
		}
		if login := s.syncLogin["new-reader"]; login[0] != "new-reader" || len(login[1]) < 32 || !s.syncOn["new-reader"] {
			t.Errorf("e-reader sync = %v, on %v", login, s.syncOn)
		} else {
			secrets = append(secrets, login[1])
		}
		// BookBridge: the reader, told how to reach both Services as them.
		fields := s.bridgeFields["new-reader"]
		if len(s.bridgeUsers["new-reader"]) < 32 || fields["ABS_ENABLED"] != true || fields["BOOKLORE_ENABLED"] != true ||
			fields["BOOKLORE_USER"] != "new-reader" || fields["BOOKLORE_PASSWORD"] != user2.password || len(fields) != 5 {
			t.Errorf("BookBridge holds %v", fields)
		}
		for _, key := range s.absKeys {
			if key.name == "book-hoard-bridge:new-reader" && fields["ABS_KEY"] != key.token {
				t.Error("BookBridge was not given its own Audiobookshelf key")
			}
		}
		secrets = append(secrets, s.bridgeUsers["new-reader"])
	})

	// The hub holds three sealed rows, and each opens to what the Service holds.
	account, key, err := h.openCredential(ctx, "new-reader", absID)
	if err != nil || account != record.ABSAccount || !slices.Contains(secrets, string(key)) {
		t.Errorf("the Audiobookshelf row: %q, %v", account, err)
	}
	var grimmoryLogin struct{ Username, Password string }
	account, plain, err := h.openCredential(ctx, "new-reader", grimmoryID)
	if err != nil || account != record.GrimmoryAccount || json.Unmarshal(plain, &grimmoryLogin) != nil ||
		grimmoryLogin.Username != "new-reader" || !slices.Contains(secrets, grimmoryLogin.Password) {
		t.Errorf("the Grimmory row: %q, %v", account, err)
	}
	var bridgeLogin struct {
		Password   string `json:"password"`
		ABSKeyID   string `json:"abs_key_id"`
		KosyncUser string `json:"kosync_user"`
		KosyncKey  string `json:"kosync_key"`
	}
	account, plain, err = h.openCredential(ctx, "new-reader", bookBridgeID)
	if err != nil || account != "new-reader" || json.Unmarshal(plain, &bridgeLogin) != nil || !slices.Contains(secrets, bridgeLogin.Password) ||
		bridgeLogin.ABSKeyID == "" || bridgeLogin.KosyncUser != "new-reader" || !slices.Contains(secrets, bridgeLogin.KosyncKey) {
		t.Errorf("the BookBridge row: %q %+v, %v", account, bridgeLogin, err)
	}
	for _, service := range []string{absID, grimmoryID, bookBridgeID} {
		row, err := h.db.ReaderCredential(ctx, "new-reader", service)
		for _, secret := range secrets {
			if err != nil || bytes.Contains(row.Sealed, []byte(secret)) {
				t.Errorf("the %s row holds a secret in the clear, or is not there: %v", service, err)
			}
		}
	}

	// One line of the record for each step that ran, in order, by the Admin who Approved.
	entries, err := h.db.ProvisioningLog(ctx, "new-reader")
	if err != nil || len(entries) != len(joinEveryStep) {
		t.Fatalf("the record has %d lines, %v", len(entries), err)
	}
	for i, entry := range entries {
		if entry.Step != joinEveryStep[i] || entry.Outcome != "done" || entry.Admin != "admin-reader" || entry.At.IsZero() {
			t.Errorf("line %d = %+v", i, entry)
		}
	}
	// The Reader is told, once, and no password, key or token is logged or sent to the page.
	if !joinNoticed(t, h, "new-reader", "ready", "new-reader") {
		t.Error("the Reader was not told")
	}
	_, page := joinList(t, h)
	for _, secret := range append(secrets, joinSSOToken, joinABSToken, joinBridgeToken, "fixture-admin-password", "fixture-hub-password") {
		if len(secret) < 12 {
			t.Fatalf("a secret of the stand-ins is too short to look for: %q", secret)
		}
		if strings.Contains(logged.String(), secret) || strings.Contains(page, secret) {
			t.Errorf("a secret was logged or sent to the page")
		}
	}
	if !strings.Contains(logged.String(), "join: ") || strings.Contains(logged.String(), "new-reader") {
		t.Errorf("the log says %q", logged.String())
	}
	// Ready: the Reader is through the gate.
	if state := joinSetupState(t, h, "new-reader"); state != "ready" {
		t.Errorf("the Reader's state = %s", state)
	}
}

// joinNoticed reports whether a Notice of this kind about this subject was kept for a Reader.
func joinNoticed(t *testing.T, h *Server, reader, kind, subject string) bool {
	t.Helper()
	added, err := h.db.AddNotice(t.Context(), store.Notice{Reader: reader, Kind: kind, Subject: subject, Title: "a test's own"})
	if err != nil {
		t.Fatal(err)
	}
	return !added
}

// joinAsk sends POST /join as a signed-in person, with what the sign-on says of them.
func joinAsk(h *Server, username string, headers map[string]string) *httptest.ResponseRecorder {
	request := testRequest(http.MethodPost, "/join", strings.NewReader(url.Values{"csrf": {h.csrfToken(reader{Username: username})}}.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.Header.Set("Origin", "http://example.com")
	request.Header.Set("X-authentik-username", username)
	for name, value := range headers {
		request.Header.Set(name, value)
	}
	response := httptest.NewRecorder()
	h.ServeHTTP(response, request)
	return response
}

func joinSetupState(t *testing.T, h *Server, username string) string {
	t.Helper()
	response := hubRequest(h, http.MethodGet, "/api/setup", username, false, nil)
	var answer struct{ State, CSRF string }
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &answer) != nil || answer.CSRF != h.csrfToken(reader{Username: username}) {
		t.Fatalf("/api/setup for %s: %d %s", username, response.Code, response.Body)
	}
	return answer.State
}

func TestApproveAgainChangesNothing(t *testing.T) {
	s := newJoinStack(t)
	h := newJoinServer(t, s)
	joinApprove(t, h, nil)
	before := s.changes()
	record, _ := h.db.ReaderRecord(t.Context(), "new-reader")
	var kept [3]store.ReaderCredential
	for i, service := range []string{absID, grimmoryID, bookBridgeID} {
		kept[i], _ = h.db.ReaderCredential(t.Context(), "new-reader", service)
	}

	// Approve for a Reader who is ready is refused and reaches no Service.
	response := hubRequest(h, http.MethodPost, "/readers/approve", "admin-reader", true, url.Values{"reader": {"new-reader"}})
	if response.Code != http.StatusConflict || !strings.Contains(response.Body.String(), `"not_asked"`) {
		t.Fatalf("a second Approve: %d %s", response.Code, response.Body)
	}
	joinSettle(h)
	if after := s.changes(); !slices.Equal(after, before) {
		t.Fatalf("a second Approve reached a Service: %v", after[len(before):])
	}
	if code := joinPost(h, "/readers/approve", url.Values{"reader": {"nobody"}}); code != http.StatusConflict {
		t.Errorf("Approve for nobody: %d", code)
	}

	// Every step run again, alone, makes no second user, library or reader and leaves the Reader ready.
	for _, step := range joinEveryStep {
		if code := joinPost(h, "/readers/retry", url.Values{"reader": {"new-reader"}, "step": {step}}); code != http.StatusAccepted {
			t.Fatalf("Try again for %s: %d", step, code)
		}
		joinSettle(h)
		if got := joinSteps(t, h, "new-reader")[step]; got != "done" {
			t.Errorf("%s run again: %s", step, got)
		}
	}
	for call, want := range map[string]int{"abs POST /api/users": 1, "abs POST /api/libraries": 1, "grimmory POST /api/v1/auth/register": 1,
		"grimmory POST /api/v1/libraries": 1, "grimmory PUT /api/v1/users/change-user-password": 0, "sso DELETE": 0} {
		if got := s.count(call); got != want {
			t.Errorf("%s was called %d times, want %d", call, got, want)
		}
	}
	s.locked(func() {
		if len(s.absUsers) != 3 || len(s.absLibraries) != 3 || len(s.grimUsers) != 4 || len(s.grimLibraries) != 3 || len(s.bridgeUsers) != 1 ||
			len(s.absKeys) != 2 || len(s.members) != 3 {
			t.Errorf("a step run again made something twice: %d users, %d keys, %d members", len(s.absUsers), len(s.absKeys), len(s.members))
		}
		if hub := s.grimByName("hub-reader"); len(hub.libraries) != 3 {
			t.Errorf("the hub's Service account opens %v", hub.libraries)
		}
	})
	if again, _ := h.db.ReaderRecord(t.Context(), "new-reader"); again != record {
		t.Errorf("the record changed: %+v", again)
	}
	// The Reader's own keys and login were found working and kept; only BookBridge's key is made again.
	for i, service := range []string{absID, grimmoryID} {
		if row, _ := h.db.ReaderCredential(t.Context(), "new-reader", service); !bytes.Equal(row.Sealed, kept[i].Sealed) {
			t.Errorf("the %s row was sealed again", service)
		}
	}
	entries, _ := h.db.ProvisioningLog(t.Context(), "new-reader")
	if len(entries) != 2*len(joinEveryStep) {
		t.Errorf("the record has %d lines", len(entries))
	}
	// A step the hub does not have, or a Reader it does not know, is not found.
	for _, form := range []url.Values{{"reader": {"new-reader"}, "step": {"option:link_abs"}}, {"reader": {"new-reader"}, "step": {""}},
		{"reader": {"nobody"}, "step": {"abs_user"}}} {
		if code := joinPost(h, "/readers/retry", form); code != http.StatusNotFound {
			t.Errorf("Try again with %v: %d", form, code)
		}
	}
}

func TestStepFailsWhileAServiceIsDownAndPassesOnTryAgain(t *testing.T) {
	s := newJoinStack(t)
	h := newJoinServer(t, s)
	s.setDown("grimmory", true)
	joinApprove(t, h, nil)

	steps := joinSteps(t, h, "new-reader")
	want := map[string]string{"abs_user": "done", "abs_library": "done", "abs_key": "done",
		"grimmory_user": "failed grimmory.no_answer", "grimmory_library": "waiting", "sync_login": "waiting", "bridge": "waiting",
		"sign_on": "waiting", "ready": "waiting"}
	for step, state := range want {
		if steps[step] != state {
			t.Errorf("%s: %s, want %s", step, steps[step], state)
		}
	}
	view, _ := joinList(t, h)
	if len(view.Readers) != 1 || view.Readers[0].State != store.ReaderApproving || view.Readers[0].Steps[3].Say != "Grimmory user" ||
		view.Readers[0].Steps[3].Why != "Grimmory did not answer." {
		t.Fatalf("the page is told %+v", view.Readers)
	}
	if state := joinSetupState(t, h, "new-reader"); state != store.ReaderApproving {
		t.Errorf("the Reader's state = %s", state)
	}
	if s.count("bridge ") != 0 {
		t.Error("a later step ran past a failed one")
	}

	// Try again while it is still down fails again; once it answers, everything after it runs.
	form := url.Values{"reader": {"new-reader"}, "step": {"grimmory_user"}}
	if code := joinPost(h, "/readers/retry", form); code != http.StatusAccepted {
		t.Fatalf("Try again: %d", code)
	}
	joinSettle(h)
	if got := joinSteps(t, h, "new-reader")["grimmory_user"]; got != "failed grimmory.no_answer" {
		t.Errorf("still down: %s", got)
	}
	s.setDown("grimmory", false)
	// The session Grimmory's admin held is gone too: the hub signs in again, once.
	s.locked(func() { s.grimEnded = true })
	if code := joinPost(h, "/readers/retry", form); code != http.StatusAccepted {
		t.Fatalf("Try again: %d", code)
	}
	joinSettle(h)
	for step, state := range joinSteps(t, h, "new-reader") {
		if state != "done" {
			t.Errorf("%s after Try again: %s", step, state)
		}
	}
	if state := joinSetupState(t, h, "new-reader"); state != store.ReaderReady {
		t.Errorf("the Reader's state = %s", state)
	}
	var outcomes []string
	entries, _ := h.db.ProvisioningLog(t.Context(), "new-reader")
	for _, entry := range entries {
		if entry.Step == "grimmory_user" {
			outcomes = append(outcomes, entry.Outcome)
		}
	}
	if !slices.Equal(outcomes, []string{"failed:grimmory.no_answer", "failed:grimmory.no_answer", "done"}) || len(entries) != len(joinEveryStep)+2 {
		t.Errorf("the record of the step = %v of %d lines", outcomes, len(entries))
	}
	if s.count("abs POST /api/users") != 1 || s.count("grimmory POST /api/v1/auth/register") != 1 {
		t.Error("Try again made a user twice")
	}
}

func TestEachServiceDownFailsItsOwnStep(t *testing.T) {
	for service, want := range map[string]string{"sso": "sign_on:sso.no_answer", "abs": "abs_user:abs.no_answer", "bridge": "bridge:bridge.no_answer"} {
		t.Run(service, func(t *testing.T) {
			s := newJoinStack(t)
			h := newJoinServer(t, s)
			if err := h.joinLook(t.Context()); err != nil {
				t.Fatal(err)
			}
			s.setDown(service, true)
			if code := joinPost(h, "/readers/approve", url.Values{"reader": {"new-reader"}}); code != http.StatusAccepted {
				t.Fatalf("approve: %d", code)
			}
			joinSettle(h)
			step, detail, _ := strings.Cut(want, ":")
			if got := joinSteps(t, h, "new-reader")[step]; got != "failed "+detail {
				t.Fatalf("%s: %s", step, got)
			}
			s.setDown(service, false)
			if code := joinPost(h, "/readers/retry", url.Values{"reader": {"new-reader"}, "step": {step}}); code != http.StatusAccepted {
				t.Fatalf("Try again: %d", code)
			}
			joinSettle(h)
			if record, _ := h.db.ReaderRecord(t.Context(), "new-reader"); record.State != store.ReaderReady {
				t.Errorf("after Try again the steps are %v", joinSteps(t, h, "new-reader"))
			}
			s.locked(func() {
				if len(s.absUsers) != 3 || len(s.grimUsers) != 4 || len(s.absKeys) != 2 || len(s.bridgeUsers) != 1 {
					t.Errorf("made %d Audiobookshelf users, %d Grimmory users, %d keys", len(s.absUsers), len(s.grimUsers), len(s.absKeys))
				}
			})
		})
	}
}

func TestPersonalEbookFolderMustBeThere(t *testing.T) {
	s := newJoinStack(t)
	h := newJoinServer(t, s)
	s.locked(func() { s.grimFolders = []string{"/books/readers/reader-one"} })
	joinApprove(t, h, nil)
	view, _ := joinList(t, h)
	step := view.Readers[0].Steps[4]
	if step.Step != "grimmory_library" || step.State != "failed" || step.Detail != "folder_missing" ||
		step.Why != "Grimmory does not make the folder. Make /books/readers/new-reader where Grimmory keeps its Books, then Try again." {
		t.Fatalf("the step says %+v", step)
	}
	// No library was made on a folder that is not there, and nothing after the step ran.
	if s.count("grimmory POST /api/v1/libraries") != 0 || s.count("bridge ") != 0 || view.Readers[0].State != store.ReaderApproving {
		t.Errorf("the hub went on without the folder")
	}
	// The Admin makes the folder, and Try again passes.
	s.locked(func() { s.grimFolders = append(s.grimFolders, "/books/readers/new-reader/") })
	if code := joinPost(h, "/readers/retry", url.Values{"reader": {"new-reader"}, "step": {"grimmory_library"}}); code != http.StatusAccepted {
		t.Fatalf("Try again: %d", code)
	}
	joinSettle(h)
	if record, _ := h.db.ReaderRecord(t.Context(), "new-reader"); record.State != store.ReaderReady || record.GrimmoryLibrary == "" {
		t.Errorf("after the folder was made: %+v, steps %v", record, joinSteps(t, h, "new-reader"))
	}
}

func TestFoundAccountWaitsForTheAdminsChoice(t *testing.T) {
	s := newJoinStack(t)
	h := newJoinServer(t, s)
	// Someone with this email address is in Audiobookshelf already, and someone with this name in Grimmory.
	s.locked(func() {
		s.absUsers = append(s.absUsers, &joinABSUser{id: "abs-old", username: "an-old-name", email: "New-Reader@example.org", kind: "user", allLibraries: true, allTags: true, explicit: true})
		s.grimUsers = append(s.grimUsers, &joinGrimUser{9, "New-Reader", "Someone", "someone@example.org", "a-password-somebody-typed", []int{3}})
	})
	joinApprove(t, h, nil)
	steps := joinSteps(t, h, "new-reader")
	if steps["sign_on"] != "waiting" || steps["abs_user"] != "choice found" || steps["abs_key"] != "waiting" || steps["grimmory_user"] != "waiting" {
		t.Fatalf("steps = %v", steps)
	}
	view, _ := joinList(t, h)
	if why := view.Readers[0].Steps[0].Why; !strings.Contains(why, "Link it only if it is this person's own") {
		t.Errorf("the choice says %q", why)
	}
	// Nothing was made or changed for the account that was found, and Try again alone does not take it.
	if code := joinPost(h, "/readers/retry", url.Values{"reader": {"new-reader"}, "step": {"abs_user"}}); code != http.StatusAccepted {
		t.Fatalf("Try again: %d", code)
	}
	joinSettle(h)
	if got := joinSteps(t, h, "new-reader")["abs_user"]; got != "choice found" {
		t.Errorf("Try again took the account: %s", got)
	}
	s.locked(func() {
		if len(s.absKeys) != 0 || len(s.absUsers) != 3 || s.tally("abs POST") != 0 || s.tally("abs PATCH") != 0 {
			t.Errorf("the hub acted on an account nobody chose")
		}
	})

	// The Admin links it. The account keeps what it could open, gains the Personal library, and the next choice waits.
	if code := joinPost(h, "/readers/approve", url.Values{"reader": {"new-reader"}, "link_abs": {"1"}, "link_abs_account": {"abs-old"}}); code != http.StatusAccepted {
		t.Fatalf("linking: %d", code)
	}
	joinSettle(h)
	steps = joinSteps(t, h, "new-reader")
	if steps["abs_user"] != "done" || steps["abs_library"] != "done" || steps["abs_key"] != "done" || steps["grimmory_user"] != "choice found" {
		t.Fatalf("steps = %v", steps)
	}
	record, _ := h.db.ReaderRecord(t.Context(), "new-reader")
	s.locked(func() {
		if user := s.absUser("abs-old"); record.ABSAccount != "abs-old" || !user.allLibraries || !user.explicit || len(s.absUsers) != 3 {
			t.Errorf("the linked account is %+v, record %+v", user, record)
		}
		if user := s.grimUser(func(u *joinGrimUser) bool { return u.id == 9 }); user.password != "a-password-somebody-typed" {
			t.Error("Grimmory's user was given a new password before the Admin chose")
		}
	})
	if code := joinPost(h, "/readers/approve", url.Values{"reader": {"new-reader"}, "link_grimmory": {"1"}, "link_grimmory_account": {"9"}}); code != http.StatusAccepted {
		t.Fatalf("linking: %d", code)
	}
	joinSettle(h)
	record, _ = h.db.ReaderRecord(t.Context(), "new-reader")
	if record.State != store.ReaderReady || record.GrimmoryAccount != "9" {
		t.Fatalf("record = %+v, steps %v", record, joinSteps(t, h, "new-reader"))
	}
	s.locked(func() {
		// The linked user has a password nobody typed, keeps the library it had and gains its own.
		user := s.grimUser(func(u *joinGrimUser) bool { return u.id == 9 })
		if user.password == "a-password-somebody-typed" || len(user.libraries) != 2 || user.libraries[0] != 3 || len(s.grimUsers) != 4 ||
			s.tally("grimmory POST /api/v1/auth/register") != 0 {
			t.Errorf("the linked Grimmory user is %+v", user)
		}
	})
	var login struct{ Username, Password string }
	if _, plain, err := h.openCredential(t.Context(), "new-reader", grimmoryID); err != nil || json.Unmarshal(plain, &login) != nil || login.Username != "New-Reader" {
		t.Errorf("the sealed login names %q, %v", login.Username, err)
	}
}

func TestAHubAccountIsNeverLinked(t *testing.T) {
	s := newJoinStack(t)
	h := newJoinServer(t, s)
	// Someone asks to join under the name of the hub's own Grimmory account, and an Admin presses every button.
	s.locked(func() {
		s.people[8].username = "Hub-Reader"
	})
	if err := h.joinLook(t.Context()); err != nil {
		t.Fatal(err)
	}
	if code := joinPost(h, "/readers/approve", url.Values{"reader": {"hub-reader"}, "link_abs": {"1"}, "link_abs_account": {"any"}, "link_grimmory": {"1"}, "link_grimmory_account": {"3"}}); code != http.StatusAccepted {
		t.Fatalf("approve: %d", code)
	}
	joinSettle(h)
	if got := joinSteps(t, h, "hub-reader")["grimmory_user"]; got != "failed reserved" {
		t.Fatalf("grimmory_user: %s", got)
	}
	s.locked(func() {
		if s.grimByName("hub-reader").password != "fixture-hub-password" || s.tally("grimmory PUT /api/v1/users/change-user-password") != 0 {
			t.Error("the hub's own account was given a new password")
		}
	})
	if _, _, err := h.openCredential(t.Context(), "hub-reader", grimmoryID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("a login for the hub's own account was sealed: %v", err)
	}
}

func TestApproveAYoungReaderWithoutAPersonalLibrary(t *testing.T) {
	s := newJoinStack(t)
	h := newJoinServer(t, s)
	joinApprove(t, h, url.Values{"young": {"1"}, "personal": {"0"}})
	steps := joinSteps(t, h, "new-reader")
	if steps["abs_library"] != "done skipped" || steps["grimmory_library"] != "done skipped" || steps["ready"] != "done" {
		t.Fatalf("steps = %v", steps)
	}
	record, _ := h.db.ReaderRecord(t.Context(), "new-reader")
	s.locked(func() {
		user := s.absUser(record.ABSAccount)
		if !record.Young || user.explicit || len(user.libraries) != 0 || len(s.absLibraries) != 2 || len(s.grimLibraries) != 2 ||
			len(s.grimByName("new-reader").libraries) != 0 || record.ABSLibrary != "" || record.GrimmoryLibrary != "" {
			t.Errorf("a young Reader with no Personal library got %+v, record %+v", user, record)
		}
	})
	view, _ := joinList(t, h)
	if !view.Readers[0].Young {
		t.Error("the page is not told the Reader is young")
	}

	// The Admin unmarks them: explicit Books are shown again. Marking again hides them.
	for _, young := range []string{"0", "1"} {
		if code := joinPost(h, "/readers/young", url.Values{"reader": {"new-reader"}, "young": {young}}); code != http.StatusNoContent {
			t.Fatalf("young=%s: %d", young, code)
		}
		record, _ = h.db.ReaderRecord(t.Context(), "new-reader")
		s.locked(func() {
			if user := s.absUser(record.ABSAccount); record.Young != (young == "1") || user.explicit != (young == "0") || user.allLibraries || user.allTags {
				t.Errorf("young=%s: record %v, Audiobookshelf %+v", young, record.Young, user)
			}
		})
	}
	for form, want := range map[string]int{"reader=nobody&young=1": http.StatusNotFound, "reader=new-reader&young=yes": http.StatusBadRequest,
		"reader=new-reader": http.StatusBadRequest} {
		values, _ := url.ParseQuery(form)
		if code := joinPost(h, "/readers/young", values); code != want {
			t.Errorf("%s: %d", form, code)
		}
	}
	// Audiobookshelf not answering is said, and the mark is not kept half made.
	s.setDown("abs", true)
	if code := joinPost(h, "/readers/young", url.Values{"reader": {"new-reader"}, "young": {"0"}}); code != http.StatusBadGateway {
		t.Errorf("with Audiobookshelf down: %d", code)
	}
	if record, _ = h.db.ReaderRecord(t.Context(), "new-reader"); !record.Young {
		t.Error("the mark changed though Audiobookshelf did not")
	}
}

func TestDeclineRemovesTheSignOnUser(t *testing.T) {
	s := newJoinStack(t)
	h := newJoinServer(t, s)
	ctx := t.Context()
	if err := h.joinLook(ctx); err != nil {
		t.Fatal(err)
	}
	decline := url.Values{"reader": {"new-reader"}}
	// The sign-on not answering leaves the request as it was.
	s.setDown("sso", true)
	if response := hubRequest(h, http.MethodPost, "/readers/decline", "admin-reader", true, decline); response.Code != http.StatusBadGateway ||
		!strings.Contains(response.Body.String(), `"service"`) {
		t.Fatalf("with the sign-on down: %d %s", response.Code, response.Body)
	}
	if record, _ := h.db.ReaderRecord(ctx, "new-reader"); record.State != store.ReaderAsked {
		t.Fatalf("record = %+v", record)
	}
	s.setDown("sso", false)

	if code := joinPost(h, "/readers/decline", decline); code != http.StatusNoContent {
		t.Fatalf("decline: %d", code)
	}
	record, _ := h.db.ReaderRecord(ctx, "new-reader")
	s.locked(func() {
		if s.people[8] != nil || s.tally("sso DELETE /api/v3/core/users/8/") != 1 || record.State != store.ReaderDeclined ||
			record.DecidedBy != "admin-reader" || record.DecidedAt.IsZero() {
			t.Errorf("after declining: person %+v, record %+v", s.people[8], record)
		}
	})
	// Nothing was made for them anywhere else, and the request is off the page.
	for _, call := range s.changes() {
		if !strings.HasPrefix(call, "sso DELETE") {
			t.Errorf("declining called %s", call)
		}
	}
	if view, _ := joinList(t, h); len(view.Requests) != 0 || len(view.Readers) != 0 {
		t.Errorf("the page still lists %+v", view)
	}
	entries, _ := h.db.ProvisioningLog(ctx, "new-reader")
	if len(entries) != 1 || entries[0].Step != "decline" || entries[0].Outcome != "done" || entries[0].Admin != "admin-reader" {
		t.Errorf("the record = %+v", entries)
	}
	// Declining again is not an error and removes nobody; Approve is no longer possible.
	if code := joinPost(h, "/readers/decline", decline); code != http.StatusNoContent || s.count("sso DELETE") != 1 {
		t.Errorf("declining twice: %d", code)
	}
	if code := joinPost(h, "/readers/approve", decline); code != http.StatusConflict {
		t.Errorf("Approve after declining: %d", code)
	}
	if state := joinSetupState(t, h, "new-reader"); state != store.ReaderDeclined {
		t.Errorf("the person's state = %s", state)
	}

	// The same person asks again on the sign-on's page: a new request, and the Admins are told again.
	s.locked(func() {
		s.people[11] = &joinPerson{11, "new-reader", "New Reader", "new-reader@example.org", false, "book-hoard/join", true}
	})
	if err := h.joinLook(ctx); err != nil {
		t.Fatal(err)
	}
	if again, _ := h.db.ReaderRecord(ctx, "new-reader"); again.State != store.ReaderAsked || again.SSOID != "11" || !again.DecidedAt.IsZero() {
		t.Errorf("asked again: %+v", again)
	}
	if !joinNoticed(t, h, store.NoticeAdmins, "join_request", "new-reader:8") || !joinNoticed(t, h, store.NoticeAdmins, "join_request", "new-reader:11") {
		t.Error("the Admins were not told of each request")
	}

	// A Reader who is ready cannot be declined, and nobody is not found.
	joinApprove(t, h, nil)
	if response := hubRequest(h, http.MethodPost, "/readers/decline", "admin-reader", true, decline); response.Code != http.StatusConflict ||
		!strings.Contains(response.Body.String(), `"already_ready"`) {
		t.Errorf("declining a Reader: %d %s", response.Code, response.Body)
	}
	if code := joinPost(h, "/readers/decline", url.Values{"reader": {"nobody"}}); code != http.StatusNotFound {
		t.Errorf("declining nobody: %d", code)
	}
	if s.count("sso DELETE") != 1 {
		t.Error("a refused Decline removed someone")
	}
}

func TestDeclineNeverRemovesSomeoneWhoCanSignIn(t *testing.T) {
	s := newJoinStack(t)
	h := newJoinServer(t, s)
	ctx := t.Context()
	// A person who is signed in asked from the setup page: they have a sign-in the hub did not make.
	if code := hubRequest(h, http.MethodPost, "/join", "signed-in", false, nil).Code; code != http.StatusNoContent {
		t.Fatalf("asking: %d", code)
	}
	if code := joinPost(h, "/readers/decline", url.Values{"reader": {"signed-in"}}); code != http.StatusNoContent {
		t.Fatalf("decline: %d", code)
	}
	// And a request whose sign-on user was switched on by other means since it was listed is left alone too.
	if err := h.joinLook(ctx); err != nil {
		t.Fatal(err)
	}
	s.locked(func() { s.people[8].active = true })
	if code := joinPost(h, "/readers/decline", url.Values{"reader": {"new-reader"}}); code != http.StatusNoContent {
		t.Fatalf("decline: %d", code)
	}
	if record, _ := h.db.ReaderRecord(ctx, "new-reader"); record.State != store.ReaderDeclined || s.count("sso DELETE") != 0 {
		t.Errorf("record = %+v, deletes = %d", record, s.count("sso DELETE"))
	}
}

func TestJoinNeedsItsSettings(t *testing.T) {
	s := newJoinStack(t)
	full := Upstreams{ABSURL: s.abs.URL, ABSToken: joinABSToken, GrimmoryURL: s.grimmory.URL, GrimmoryUsername: "hub-reader",
		GrimmoryPassword: "fixture-hub-password", GrimmoryAdminUsername: "fixture-admin", GrimmoryAdminPassword: "fixture-admin-password",
		BookBridgeURL: s.bridge.URL, BookBridgeAdminToken: joinBridgeToken, AuthentikURL: s.sso.URL, AuthentikToken: joinSSOToken}
	open := func(change func(*Options)) *Server {
		opts := Options{ConfigPath: writeConfig(t, config{Services: []service{}}), DBPath: filepath.Join(t.TempDir(), "hub.db"),
			AdminGroup: familyAdminGroup, SecretKey: testSecret(1), Upstreams: full, ReaderGroup: "readers", JoinPath: "book-hoard/join",
			PersonalEbookRoot: "/books/readers", PersonalAudioRoot: "/audiobooks/readers", AllowAnyPeer: true}
		opts.Upstreams.LibraryInterval, opts.Upstreams.DownloadInterval = time.Hour, time.Hour
		change(&opts)
		h, err := Open(t.Context(), opts)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { h.Close() })
		return h
	}
	for name, change := range map[string]func(*Options){
		"no secret":       func(o *Options) { o.SecretKey = "" },
		"no sign-on":      func(o *Options) { o.Upstreams.AuthentikToken = "" },
		"no Reader group": func(o *Options) { o.ReaderGroup = "" },
		"no join path":    func(o *Options) { o.JoinPath = "" },
	} {
		h := open(change)
		if h.join != nil || h.Parts()[0].On {
			t.Errorf("%s: Join requests are on", name)
		}
		// Today's hub: nobody is gated and the routes are not there.
		if response := hubRequest(h, http.MethodGet, "/", "stranger", false, nil); response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `id="case"`) {
			t.Errorf("%s: the bookcase answered %d", name, response.Code)
		}
		for _, target := range []string{"/readers", "/api/readers", "/api/setup"} {
			if code := hubRequest(h, http.MethodGet, target, "admin-reader", true, nil).Code; code != http.StatusNotFound {
				t.Errorf("%s: GET %s: %d", name, target, code)
			}
		}
		for _, target := range []string{"/readers/approve", "/readers/retry", "/readers/decline", "/readers/young", "/join"} {
			if code := hubRequest(h, http.MethodPost, target, "admin-reader", true, url.Values{"reader": {"new-reader"}}).Code; code != http.StatusNotFound {
				t.Errorf("%s: POST %s: %d", name, target, code)
			}
		}
	}

	// With its settings the part is on, looks at the sign-on by itself and tells the Admins.
	h := open(func(*Options) {})
	if !h.Parts()[0].On {
		t.Fatal("Join requests are off")
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		record, err := h.db.ReaderRecord(t.Context(), "new-reader")
		if err == nil && record.State == store.ReaderAsked {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the hub did not look at the sign-on: %v", err)
		}
		time.Sleep(20 * time.Millisecond)
	}
	// A Service the hub has no admin for has no steps: a household without BookBridge still Approves.
	h = open(func(o *Options) { o.Upstreams.BookBridgeAdminToken = ""; o.PersonalEbookRoot = "" })
	var steps []string
	for _, step := range h.join.steps {
		steps = append(steps, step.id)
	}
	if !slices.Equal(steps, []string{"abs_user", "abs_library", "abs_key", "grimmory_user", "sync_login", "sign_on", "ready"}) {
		t.Errorf("steps = %v", steps)
	}
}
