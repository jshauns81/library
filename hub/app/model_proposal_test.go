package app

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jshauns81/library/hub/adapters"
	"github.com/jshauns81/library/hub/match"
	"github.com/jshauns81/library/hub/poll"
	"github.com/jshauns81/library/hub/store"
)

const testProposalExport = "/api/proposals/export"

type modelFixture struct {
	server        *httptest.Server
	embeds, chats atomic.Int32
	unavailable   atomic.Bool
	malformed     atomic.Bool
	rejectedTitle atomic.Bool
}

func proposalHost(t *testing.T) *modelFixture {
	t.Helper()
	f := &modelFixture{}
	f.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if f.unavailable.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		switch r.URL.Path {
		case "/api/tags":
			w.Write([]byte(`{"models":[{"name":"chat-model:latest"},{"name":"embed-model:latest"}]}`))
		case "/api/embed":
			var request struct{ Input []string }
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
				t.Errorf("embedding request: %v", err)
				return
			}
			f.embeds.Add(1)
			var vectors [][]float64
			for _, text := range request.Input {
				if !strings.Contains(text, " — ") || strings.Contains(text, "reader-one") {
					t.Errorf("unexpected embedding text %q", text)
				}
				switch {
				case strings.HasPrefix(text, "spoken harbor"), strings.HasPrefix(text, "cipher tide"):
					vectors = append(vectors, []float64{1, 0})
				case strings.HasPrefix(text, "the moth gate"):
					vectors = append(vectors, []float64{1, 1})
				default:
					vectors = append(vectors, []float64{0, 1})
				}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"embeddings": vectors})
		case "/api/chat":
			var request struct {
				Messages []struct{ Content string }
			}
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil || len(request.Messages) != 2 {
				t.Errorf("chat request: %+v, %v", request, err)
				return
			}
			f.chats.Add(1)
			input := request.Messages[1].Content
			for _, forbidden := range []string{"reader-one", "reader-admin", "progress", "copy-one", "hardcover_id"} {
				if strings.Contains(input, forbidden) {
					t.Errorf("chat received %q", forbidden)
				}
			}
			var evidence struct{ Candidates []adapters.ProposalBook }
			if err := json.Unmarshal([]byte(input), &evidence); err != nil {
				t.Errorf("chat evidence: %v", err)
			}
			if f.rejectedTitle.Load() && slices.ContainsFunc(evidence.Candidates, func(book adapters.ProposalBook) bool {
				return book.Title == "Cipher Tide"
			}) {
				t.Error("a rejected pairing reached the model")
			}
			reply := `{"choice":"1","confidence":0.8,"reason":"The catalogue points to this work."}`
			if f.malformed.Load() {
				reply = "invalid model response"
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"message": map[string]string{"content": reply}})
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(f.server.Close)
	return f
}

func setupModelProposal(t *testing.T, position float64) (*Server, *store.Store, Upstreams, *modelFixture, *fakeClock, func()) {
	t.Helper()
	h, db := setupSeries(t)
	model := proposalHost(t)
	settings := Upstreams{OllamaURL: model.server.URL, OllamaModel: "chat-model", OllamaEmbedModel: "embed-model", Timeout: time.Second}
	h.series.model = newModelService(settings)
	clock := &fakeClock{now: time.Date(2026, 1, 10, 12, 30, 0, 0, time.UTC)}
	h.series.clock = clock
	h.poller = poll.New(clock)
	series := setReadingSeries(t, db, clock.now)
	for i := range series.Books {
		series.Books[i].Book.AudioSeconds = 3600
	}
	if err := db.SaveSeries(t.Context(), series, clock.now); err != nil {
		t.Fatal(err)
	}
	fraction := 0.42
	h.poller.Seed(absID, poll.Snapshot{UpdatedAt: clock.now, Data: adapters.Data{Readers: []adapters.Reader{
		{Username: "reader-one", Items: []adapters.Item{{ID: "copy-one", Title: "Spoken Harbor", Kind: "Audiobook", Time: clock.now, Progress: &fraction}}},
	}}})
	copy := adapters.CatalogBook{ID: "copy-one", Title: "Spoken Harbor", Authors: []string{"Example Writer"}, Audiobook: "owned",
		ISBNs: []string{"9780000000019"}, Duration: 3610, Series: []adapters.BookPosition{{Series: series.Name, Position: &position}}}
	followed := []store.CachedSeries{{Series: series}}
	index := indexSeries(followed)
	catalog := seriesCatalog{id: absID, fetch: func(_ context.Context, _ matchIndex, emit func(adapters.CatalogBook)) error {
		emit(copy)
		return nil
	}}
	candidates := proposalCatalogue(followed, nil, map[copyKey]bool{{absID, copy.ID}: true})
	refresh := func() {
		t.Helper()
		if err := h.series.refreshMatches(t.Context(), catalog, index, journeyTargets{}, candidates, clock.Now); err != nil {
			t.Fatal(err)
		}
	}
	return h, db, settings, model, clock, refresh
}

func TestModelProposalAcceptsAndAdminCanUndo(t *testing.T) {
	h, db, _, model, clock, refresh := setupModelProposal(t, 2)
	refresh()
	if pending, err := db.MatchProposals(t.Context()); err != nil || len(pending) != 0 {
		t.Fatalf("pending model work appeared as a question: %+v, %v", pending, err)
	}
	if err := h.series.processModel(t.Context()); err != nil {
		t.Fatal(err)
	}
	refresh()
	matches, err := db.Matches(t.Context())
	if err != nil || len(matches[32]) != 1 || matches[32][0].Provenance != match.ModelAccepted {
		t.Fatalf("expected automatic Match for Book 32: %+v, %v", matches, err)
	}
	const path = "/matches/abs/copy-one/32"
	book := readingRequest(t, h, "reader-admin", "/series/7/books/32", "", true, "", "")
	if book.Code != http.StatusOK || !strings.Contains(book.Body.String(), "Proposed by model, accepted automatically") ||
		!strings.Contains(book.Body.String(), path+"?confirm=undo-model") {
		t.Fatalf("model evidence missing: %d", book.Code)
	}
	form := readingRequest(t, h, "reader-admin", path+"?confirm=undo-model", "", true, "", "")
	if form.Code != http.StatusOK || !strings.Contains(form.Body.String(), "Undo this automatic Match?") {
		t.Fatalf("missing server-rendered Undo form: %d", form.Code)
	}
	origin := "https://hub.example.org"
	refused := readingRequest(t, h, "reader-one", path, "undo-model", false, origin, h.csrfToken(reader{Username: "reader-one"}))
	if refused.Code != http.StatusNotFound {
		t.Fatalf("Reader could undo model Match: %d", refused.Code)
	}
	clock.now = clock.now.Add(time.Minute)
	res := readingRequest(t, h, "reader-admin", path, "undo-model", true, origin, h.csrfToken(reader{Username: "reader-admin"}))
	if res.Code != http.StatusSeeOther {
		t.Fatalf("Admin Undo returned %d", res.Code)
	}
	refresh()
	if matches, err := db.Matches(t.Context()); err != nil || len(matches) != 0 {
		t.Fatalf("undone automatic Match came back: %+v, %v", matches, err)
	}
	if err := h.series.processModel(t.Context()); err != nil {
		t.Fatal(err)
	}
	if model.embeds.Load() != 1 || model.chats.Load() != 1 {
		t.Fatalf("duplicate model requests: embeddings=%d chat=%d", model.embeds.Load(), model.chats.Load())
	}
	log, err := db.ModelProposalLog(t.Context())
	if err != nil || len(log) != 1 || len(log[0].Events) != 3 ||
		log[0].Events[0].Outcome != "auto_accepted" || log[0].Events[1].Outcome != "undone" ||
		log[0].Events[2].Outcome != "asked" || !log[0].Events[1].At.Equal(clock.now) {
		t.Fatalf("unexpected log: %+v, %v", log, err)
	}
}

func TestModelProposalOrdersQuestionCachesAndRecordsAnswers(t *testing.T) {
	h, db, settings, model, clock, refresh := setupModelProposal(t, 1)
	refresh()
	if err := h.series.processModel(t.Context()); err != nil {
		t.Fatal(err)
	}
	refresh()
	page := readingRequest(t, h, "reader-one", workshopPath, "", false, "", "")
	if page.Code != http.StatusOK || !strings.Contains(page.Body.String(), "Is this Spoken Harbor the audiobook of Cipher Tide?") ||
		strings.Contains(page.Body.String(), "Export Proposals") {
		t.Fatalf("Reader did not get the model's pick first: %d", page.Code)
	}
	denied := readingRequest(t, h, "reader-one", testProposalExport, "", false, "", "")
	if denied.Code != http.StatusNotFound {
		t.Fatalf("Reader export returned %d", denied.Code)
	}
	const origin = "https://hub.example.org"
	token := h.csrfToken(reader{Username: "reader-one"})
	no := readingRequest(t, h, "reader-one", "/matches/abs/copy-one/32", "match-no", false, origin, token)
	if no.Code != http.StatusSeeOther {
		t.Fatalf("rejecting the pick returned %d", no.Code)
	}
	clock.now = clock.now.Add(time.Minute)
	model.rejectedTitle.Store(true)
	model.malformed.Store(true)
	refresh()
	if err := h.series.processModel(t.Context()); err != nil {
		t.Fatal(err)
	}
	refresh()
	page = readingRequest(t, h, "reader-one", workshopPath, "", false, "", "")
	if page.Code != http.StatusOK || !strings.Contains(page.Body.String(), "Is this Spoken Harbor the audiobook of The Moth Gate?") ||
		strings.Contains(page.Body.String(), "/matches/abs/copy-one/32") {
		t.Fatalf("malformed answer did not fall back to the remaining rule question: %d", page.Code)
	}
	if model.embeds.Load() != 1 || model.chats.Load() != 2 {
		t.Fatalf("expected the remaining candidates to reuse cached embeddings: embeddings=%d chat=%d", model.embeds.Load(), model.chats.Load())
	}
	yes := readingRequest(t, h, "reader-one", "/matches/abs/copy-one/31", "match-yes", false, origin, token)
	if yes.Code != http.StatusSeeOther {
		t.Fatalf("confirming the remaining pick returned %d", yes.Code)
	}
	refresh()
	res := readingRequest(t, h, "reader-admin", testProposalExport, "", true, "", "")
	var exported []store.ModelProposal
	if res.Code != http.StatusOK || res.Header().Get("Cache-Control") != "no-store" ||
		json.Unmarshal(res.Body.Bytes(), &exported) != nil || len(exported) != 2 {
		t.Fatalf("export returned %d: %s", res.Code, res.Body)
	}
	if exported[0].Events[1].Outcome != "answered_no" || exported[1].Events[1].Outcome != "answered_yes" ||
		exported[0].Events[1].Reader != "reader-one" || exported[1].Events[1].Reader != "reader-one" ||
		exported[0].Result.Answer.Reason == "" || exported[1].Result.Status != "malformed_answer" {
		t.Fatalf("answers and reasons absent from export: %+v", exported)
	}
	if strings.Count(res.Body.String(), "reader-one") != 2 || strings.Contains(res.Body.String(), settings.OllamaURL) ||
		strings.Contains(res.Body.String(), "reader-admin") {
		t.Fatal("export included private data outside the answer records")
	}
	matches, err := db.Matches(t.Context())
	if err != nil || len(matches[31]) != 1 || matches[31][0].Provenance != match.Confirmed {
		t.Fatalf("confirmed answer not retained: %+v, %v", matches, err)
	}
}

func TestModelOutageRestoresRuleQuestionAfterOneDay(t *testing.T) {
	h, db, settings, model, clock, refresh := setupModelProposal(t, 2)
	model.unavailable.Store(true)
	refresh()
	if err := h.series.processModel(t.Context()); err == nil {
		t.Fatal("expected host failure")
	}
	first := clock.now
	clock.now = first.Add(23 * time.Hour)
	// A new worker reads the same queue and outage start from SQLite.
	h.series.model = newModelService(settings)
	if err := h.series.processModel(t.Context()); err == nil {
		t.Fatal("expected retry failure")
	}
	refresh()
	if proposals, err := db.MatchProposals(t.Context()); err != nil || len(proposals) != 0 {
		t.Fatalf("outage produced a question too soon: %+v, %v", proposals, err)
	}
	admin := readingRequest(t, h, "reader-admin", workshopPath, "", true, "", "")
	body := admin.Body.String()
	if admin.Code != http.StatusOK || !strings.Contains(body, "service-ollama") ||
		!strings.Contains(body, "Unavailable") || !strings.Contains(body, testProposalExport) {
		t.Fatalf("missing Admin Service health: %d", admin.Code)
	}
	attention, err := func() ([]attentionItem, error) {
		_, items, err := h.journeyOverview(t.Context(), h.dashboardTiles(reader{Username: "reader-admin", Admin: true}, nil))
		return items, err
	}()
	if err != nil || slices.ContainsFunc(attention, func(item attentionItem) bool { return item.Title == "Ollama" }) {
		t.Fatalf("Ollama appeared in Needs attention: %+v, %v", attention, err)
	}
	readerPage := readingRequest(t, h, "reader-one", workshopPath, "", false, "", "")
	if readerPage.Code != http.StatusOK || strings.Contains(readerPage.Body.String(), "Ollama") ||
		strings.Contains(readerPage.Body.String(), "Is this Spoken Harbor") {
		t.Fatalf("Reader saw the outage or a premature question: %d", readerPage.Code)
	}
	clock.now = first.Add(24 * time.Hour)
	if err := h.series.processModel(t.Context()); err == nil {
		t.Fatal("expected host still unavailable")
	}
	refresh()
	proposals, err := db.MatchProposals(t.Context())
	if err != nil || len(proposals) != 2 || proposals[0].BookID != 31 || proposals[0].Preferred {
		t.Fatalf("rule order after outage: %+v, %v", proposals, err)
	}
	model.unavailable.Store(false)
	clock.now = clock.now.Add(time.Minute)
	if err := h.series.processModel(t.Context()); err != nil {
		t.Fatal(err)
	}
	if health := h.series.model.health.Load(); !health.UnavailableSince.IsZero() || model.chats.Load() != 0 {
		t.Fatalf("health or fallback changed after recovery: %+v", health)
	}
}

func TestModelHardEvidenceRequiresCompatiblePositionAuthorAndLength(t *testing.T) {
	position := 2.5
	copy := adapters.ProposalBook{Authors: []string{"Writer, Example"}, Duration: []float64{3700}, Pages: []int{301},
		Series: []adapters.BookPosition{{Series: "Harbor Cycle", Position: &position}}}
	book := adapters.ProposalBook{Authors: []string{"Example Writer"}, Duration: []float64{3600}, Pages: []int{300},
		Series: []adapters.BookPosition{{Series: "Harbor Cycle", Position: &position}}}
	check := func(copy adapters.ProposalBook, book adapters.ProposalBook) store.ModelChecks {
		return checkModelEvidence(modelEvidence{Copy: copy}, modelCandidate{BookID: 31, Book: book})
	}
	if got := check(copy, book); !got.Author || !got.Position || !got.Length {
		t.Fatalf("compatible metadata failed: %+v", got)
	}
	copy.Duration = []float64{1800}
	if check(copy, book).Length {
		t.Fatal("audio length mismatch was accepted")
	}
	copy.Duration = []float64{3700}
	copy.Pages = []int{100}
	if check(copy, book).Length {
		t.Fatal("page-count mismatch was accepted")
	}
	copy.Pages, copy.Duration = nil, nil
	if check(copy, book).Length {
		t.Fatal("unknown length was accepted")
	}
	copy.Authors = []string{"Writer"}
	copy.Series = nil
	if got := check(copy, book); got.Author || got.Position {
		t.Fatalf("missing author or position was accepted: %+v", got)
	}
}
