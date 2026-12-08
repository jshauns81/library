package app

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/jshauns81/library/hub/adapters"
	"github.com/jshauns81/library/hub/match"
	"github.com/jshauns81/library/hub/store"
)

// A library copy by a Followed series' author that the matching rules cannot
// place must reach an Admin as a question, never as a silent gap.
func TestUnmatchedCopyByAFollowedAuthorAsksAnAdmin(t *testing.T) {
	h, db := setupSeries(t)
	now := time.Date(2026, 1, 10, 12, 30, 0, 0, time.UTC)
	series := setReadingSeries(t, db, now)
	index := indexSeries([]store.CachedSeries{{Series: series}})
	copies := []adapters.CatalogBook{
		{ID: "copy-tide", Title: "Tide of Ciphers (Dramatized Retelling)", Authors: []string{"Example Writer"}, Audiobook: "owned"},
		{ID: "copy-stranger", Title: "Unrelated Voyage", Authors: []string{"Another Novelist"}, Audiobook: "owned"},
	}
	catalog := seriesCatalog{id: absID, fetch: func(_ context.Context, _ matchIndex, emit func(adapters.CatalogBook)) error {
		for _, copy := range copies {
			emit(copy)
		}
		return nil
	}}
	refresh := func() {
		t.Helper()
		if err := h.series.refreshMatches(t.Context(), catalog, index, journeyTargets{}, nil, func() time.Time { return now }); err != nil {
			t.Fatal(err)
		}
	}
	refresh()

	proposals, err := db.MatchProposals(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var books []int
	for _, proposal := range proposals {
		if proposal.ItemID != "copy-tide" || proposal.Provenance != match.AuthorOnly {
			t.Fatalf("unexpected Proposal %+v", proposal)
		}
		books = append(books, proposal.BookID)
	}
	if len(books) != 3 {
		t.Fatalf("every Book by the author should be a candidate, got %v", books)
	}
	if matches, err := db.Matches(t.Context()); err != nil || len(matches) != 0 {
		t.Fatalf("an author alone must never make a Match: %v, %v", matches, err)
	}

	const cipher = "/matches/abs/copy-tide/32"
	const origin = "https://hub.example.org"
	workshop := readingRequest(t, h, "reader-admin", workshopPath, "", true, "", "").Body.String()
	for _, want := range []string{"Needs attention", "Tide of Ciphers (Dramatized Retelling)",
		"Is this Tide of Ciphers (Dramatized Retelling) the audiobook of Cipher Tide?", cipher + "?confirm=match-yes", "Pick another"} {
		if !strings.Contains(workshop, want) {
			t.Errorf("Workshop missing %q", want)
		}
	}
	if strings.Contains(workshop, "Unrelated Voyage") {
		t.Error("a copy by an author outside the Followed series reached Needs attention")
	}
	if reader := readingRequest(t, h, "reader-one", workshopPath, "", false, "", "").Body.String(); strings.Contains(reader, "copy-tide") {
		t.Error("a Reader who is not reading the copy was asked about it")
	}

	if res := readingRequest(t, h, "reader-admin", cipher+"?confirm=match-yes", "", true, "", ""); res.Code != http.StatusOK ||
		!strings.Contains(res.Body.String(), "Confirm this Match?") {
		t.Fatalf("an Admin could not open the question: %d", res.Code)
	}
	token := h.csrfToken(reader{Username: "reader-admin"})
	if res := readingRequest(t, h, "reader-admin", cipher, "match-yes", true, origin, token); res.Code != http.StatusSeeOther {
		t.Fatalf("an Admin could not answer: %d %s", res.Code, res.Body)
	}
	refresh()

	matches, err := db.Matches(t.Context())
	if err != nil || len(matches[32]) != 1 || matches[32][0].ItemID != "copy-tide" || matches[32][0].Provenance != match.Confirmed {
		t.Fatalf("the answer did not make a Confirmed Match: %v, %v", matches, err)
	}
	if proposals, err := db.MatchProposals(t.Context()); err != nil || len(proposals) != 0 {
		t.Fatalf("an answered copy is still proposed: %+v, %v", proposals, err)
	}
	workshop = readingRequest(t, h, "reader-admin", workshopPath, "", true, "", "").Body.String()
	if strings.Contains(workshop, "Is this Tide of Ciphers") {
		t.Error("an answered copy is still in Needs attention")
	}
}

// Rejected pairings narrow the list, and a copy every candidate was rejected
// for leaves Needs attention: the Admin said it is none of these Books.
func TestRejectingEveryCandidateClearsAnUnmatchedCopy(t *testing.T) {
	h, db := setupSeries(t)
	now := time.Date(2026, 1, 10, 12, 30, 0, 0, time.UTC)
	series := setReadingSeries(t, db, now)
	index := indexSeries([]store.CachedSeries{{Series: series}})
	catalog := seriesCatalog{id: absID, fetch: func(_ context.Context, _ matchIndex, emit func(adapters.CatalogBook)) error {
		emit(adapters.CatalogBook{ID: "copy-tide", Title: "Tide of Ciphers", Authors: []string{"Example Writer"}, Audiobook: "owned"})
		return nil
	}}
	token := h.csrfToken(reader{Username: "reader-admin"})
	for _, book := range []string{"31", "32", "33"} {
		if err := h.series.refreshMatches(t.Context(), catalog, index, journeyTargets{}, nil, func() time.Time { return now }); err != nil {
			t.Fatal(err)
		}
		if res := readingRequest(t, h, "reader-admin", "/matches/abs/copy-tide/"+book, "match-no", true, "https://hub.example.org", token); res.Code != http.StatusSeeOther {
			t.Fatalf("rejecting Book %s returned %d", book, res.Code)
		}
	}
	if err := h.series.refreshMatches(t.Context(), catalog, index, journeyTargets{}, nil, func() time.Time { return now }); err != nil {
		t.Fatal(err)
	}
	if proposals, err := db.MatchProposals(t.Context()); err != nil || len(proposals) != 0 {
		t.Fatalf("rejected candidates came back: %+v, %v", proposals, err)
	}
}
