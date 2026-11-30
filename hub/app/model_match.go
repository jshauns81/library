package app

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/jshauns81/library/hub/adapters"
	"github.com/jshauns81/library/hub/match"
	"github.com/jshauns81/library/hub/store"
)

const (
	modelPoolLimit      = 48
	modelShortlistLimit = 4
)

type modelCandidate struct {
	BookID int                   `json:"book_id"`
	Book   adapters.ProposalBook `json:"book"`
}

type modelEvidence struct {
	Copy           adapters.ProposalBook `json:"copy"`
	HardcoverID    int                   `json:"copy_hardcover_id,omitempty"`
	RuleEvidence   string                `json:"rule_evidence,omitempty"`
	RuleCandidates []int                 `json:"rule_candidates,omitempty"`
	Candidates     []modelCandidate      `json:"candidates"`
}

type modelCatalogue struct {
	followed map[int]adapters.ProposalBook
	nearby   map[copyKey][]adapters.Book
	active   map[copyKey]bool
}

func proposalCatalogue(followed []store.CachedSeries, nearby map[copyKey][]adapters.Book, active map[copyKey]bool) *modelCatalogue {
	catalogue := &modelCatalogue{followed: make(map[int]adapters.ProposalBook), nearby: nearby, active: active}
	for _, series := range followed {
		for _, member := range series.Books {
			if member.Book.ID <= 0 {
				continue
			}
			book, found := catalogue.followed[member.Book.ID]
			if !found {
				book = hardcoverEvidence(member.Book)
				book.Authors = sortedUnique(memberAuthors(member, series.SeriesInfo))
			}
			book.Series = append(book.Series, adapters.BookPosition{Series: series.Name, Position: member.Position})
			catalogue.followed[member.Book.ID] = book
		}
	}
	for id, book := range catalogue.followed {
		book.Series = sortedPositions(book.Series)
		catalogue.followed[id] = book
	}
	return catalogue
}

func hardcoverEvidence(book adapters.Book) adapters.ProposalBook {
	metadata := identityEvidence(book.Identity())
	for _, member := range book.Series {
		metadata.Series = append(metadata.Series, adapters.BookPosition{Series: member.Series.Name, Position: member.Position})
	}
	metadata.Pages = []int{book.Pages}
	metadata.Duration = []float64{float64(book.AudioSeconds)}
	for _, edition := range book.Editions {
		metadata.Pages = append(metadata.Pages, edition.Pages)
		metadata.Duration = append(metadata.Duration, float64(edition.AudioSeconds))
	}
	metadata.Pages = sortedUnique(slices.DeleteFunc(metadata.Pages, func(p int) bool { return p <= 0 }))
	metadata.Duration = sortedUnique(slices.DeleteFunc(metadata.Duration, func(d float64) bool { return d <= 0 }))
	metadata.Series = sortedPositions(metadata.Series)
	return metadata
}

func sortedUnique[T cmp.Ordered](values []T) []T {
	values = slices.Clone(values)
	slices.Sort(values)
	return slices.Compact(values)
}

func sortedPositions(series []adapters.BookPosition) []adapters.BookPosition {
	series = slices.Clone(series)
	slices.SortFunc(series, func(a, b adapters.BookPosition) int {
		if order := cmp.Compare(a.Series, b.Series); order != 0 {
			return order
		}
		switch {
		case a.Position != nil && b.Position != nil:
			return cmp.Compare(*a.Position, *b.Position)
		case a.Position != nil:
			return -1
		case b.Position != nil:
			return 1
		default:
			return 0
		}
	})
	return series
}

func identityEvidence(identity match.Identity) adapters.ProposalBook {
	_, isbns, asins := match.EditionIdentifiers(identity)
	return adapters.ProposalBook{
		Title: identity.Title, Authors: sortedUnique(identity.Authors),
		ISBNs: sortedUnique(isbns), ASINs: sortedUnique(asins),
	}
}

func copyEvidence(copy adapters.CatalogBook) adapters.ProposalBook {
	book := identityEvidence(copy.Identity())
	book.Series = sortedPositions(copy.Series)
	if copy.Ebook == "owned" {
		book.Formats = append(book.Formats, "ebook")
		if copy.Pages > 0 {
			book.Pages = []int{copy.Pages}
		}
	}
	if copy.Audiobook == "owned" {
		book.Formats = append(book.Formats, "audiobook")
		if copy.Duration > 0 {
			book.Duration = []float64{copy.Duration}
		}
	}
	return book
}

func (c *modelCatalogue) evidence(key copyKey, entry adapters.CatalogBook, rule copyRules, decision match.Decision[int]) modelEvidence {
	evidence := modelEvidence{Copy: copyEvidence(entry), HardcoverID: entry.HardcoverID, RuleEvidence: decision.Evidence}
	for id := range decision.Candidates {
		evidence.RuleCandidates = append(evidence.RuleCandidates, id)
	}
	slices.Sort(evidence.RuleCandidates)
	if decision.ID != 0 || (len(decision.Candidates) == 0 && (!c.active[key] || strings.TrimSpace(entry.Title) == "")) {
		return evidence
	}
	type rankedCandidate struct {
		modelCandidate
		score int
	}
	var ranked []rankedCandidate
	consider := func(id int, book adapters.ProposalBook, nearby bool) {
		if rule.rejected[id] || book.Title == "" {
			return
		}
		score := 0
		switch {
		case decision.Candidates[id]:
			score = 4
		case sharesSeries(evidence.Copy, book):
			score = 3
		case nearby || embeddingTitle(evidence.Copy) == embeddingTitle(book):
			score = 2
		case match.FullAuthorAgreement(evidence.Copy.Authors, book.Authors):
			score = 1
		}
		if score > 0 {
			book.Formats = evidence.Copy.Formats
			ranked = append(ranked, rankedCandidate{modelCandidate{id, book}, score})
		}
	}
	for id, book := range c.followed {
		consider(id, book, false)
	}
	for _, book := range c.nearby[key] {
		if _, followed := c.followed[book.ID]; !followed && book.ID > 0 {
			consider(book.ID, hardcoverEvidence(book), true)
		}
	}
	slices.SortFunc(ranked, func(a, b rankedCandidate) int {
		if order := cmp.Compare(b.score, a.score); order != 0 {
			return order
		}
		return cmp.Compare(a.BookID, b.BookID)
	})
	for _, candidate := range ranked[:min(len(ranked), modelPoolLimit)] {
		evidence.Candidates = append(evidence.Candidates, candidate.modelCandidate)
	}
	slices.SortFunc(evidence.Candidates, func(a, b modelCandidate) int { return cmp.Compare(a.BookID, b.BookID) })
	return evidence
}

func sharesSeries(copy, candidate adapters.ProposalBook) bool {
	for _, member := range candidate.Series {
		for _, current := range copy.Series {
			if strings.EqualFold(strings.TrimSpace(current.Series), strings.TrimSpace(member.Series)) {
				return true
			}
		}
		if strings.EqualFold(match.TitleSeriesPrefix(copy.Title), member.Series) {
			return true
		}
	}
	return false
}

func embeddingTitle(book adapters.ProposalBook) string {
	prefix := match.TitleSeriesPrefix(book.Title)
	for _, member := range book.Series {
		if strings.EqualFold(prefix, member.Series) {
			return match.NormalizedTitle(book.Title, member.Series)
		}
	}
	return match.NormalizedTitle(book.Title, "")
}

func embeddingText(book adapters.ProposalBook) string {
	var series []string
	for _, member := range book.Series {
		text := strings.ToLower(strings.Join(strings.Fields(member.Series), " "))
		if member.Position != nil {
			text += " " + strconv.FormatFloat(*member.Position, 'f', -1, 64)
		}
		series = append(series, text)
	}
	authors := make([]string, len(book.Authors))
	for i, author := range book.Authors {
		authors[i] = strings.ToLower(strings.Join(strings.Fields(author), " "))
	}
	return strings.Join([]string{embeddingTitle(book), strings.Join(authors, ", "), strings.Join(series, ", "), strings.Join(book.Formats, ", ")}, " — ")
}

func checkModelEvidence(evidence modelEvidence, candidate modelCandidate) store.ModelChecks {
	copy, book := evidence.Copy, candidate.Book
	checks := store.ModelChecks{
		Author: match.FullAuthorAgreement(copy.Authors, book.Authors),
		Identifiers: (evidence.HardcoverID == 0 || evidence.HardcoverID == candidate.BookID) &&
			(evidence.RuleEvidence != match.Edition || slices.Contains(evidence.RuleCandidates, candidate.BookID)),
	}
	for _, source := range copy.Series {
		var sameSeries, compatible bool
		for _, known := range book.Series {
			if source.Position == nil || known.Position == nil ||
				!strings.EqualFold(strings.TrimSpace(source.Series), strings.TrimSpace(known.Series)) {
				continue
			}
			sameSeries = true
			compatible = compatible || *source.Position == *known.Position
		}
		if sameSeries && !compatible {
			checks.Position = false
			break
		}
		checks.Position = checks.Position || compatible
	}
	audioKnown := len(copy.Duration) > 0 && len(book.Duration) > 0
	pagesKnown := len(copy.Pages) > 0 && len(book.Pages) > 0
	checks.Length = audioKnown || pagesKnown
	if audioKnown {
		checks.Length = withinLength(copy.Duration[0], book.Duration, 0.15)
	}
	if pagesKnown {
		checks.Length = checks.Length && withinLength(copy.Pages[0], book.Pages, 0.25)
	}
	return checks
}

func withinLength[T int | float64](got T, lengths []T, tolerance float64) bool {
	return slices.ContainsFunc(lengths, func(want T) bool {
		return math.Abs(float64(got)-float64(want)) <= float64(want)*tolerance
	})
}

func (m *modelService) decision(ctx context.Context, db *store.Store, key copyKey, evidence modelEvidence,
	ruleDecision match.Decision[int], undone map[int]bool) (match.Decision[int], store.ModelEvaluation, int, error) {
	// A configuration that can never succeed must not hold rule questions for the outage limit.
	if len(evidence.Candidates) == 0 || m.configErr != nil || m.model == "" || m.embedModel == "" {
		return ruleDecision, store.ModelEvaluation{}, 0, nil
	}
	payload, err := json.Marshal(evidence)
	if err != nil {
		return ruleDecision, store.ModelEvaluation{}, 0, err
	}
	proposal := store.ModelProposal{
		Key: hashSource("model-proposal-v1", key.source, key.id, m.model, m.embedModel, string(payload)), Source: key.source,
		ItemID: key.id, Model: m.model, EmbedModel: m.embedModel, Evidence: payload,
	}
	evaluation := store.ModelEvaluation{Proposal: proposal}
	saved, err := db.ModelProposal(ctx, proposal.Key)
	if errors.Is(err, store.ErrNotFound) || (err == nil && saved.Result == nil) {
		evaluation.Pending = true
		return match.Decision[int]{}, evaluation, 0, nil
	}
	if err != nil {
		return ruleDecision, evaluation, 0, err
	}
	pick := saved.Result.BookID
	if checks := saved.Result.HardChecks; pick != 0 && !undone[pick] && ruleDecision.Issue != match.Conflict &&
		checks != nil && checks.Author && checks.Position && checks.Length && checks.Identifiers {
		evaluation.Outcome, evaluation.BookID = "auto_accepted", pick
		return match.Decision[int]{ID: pick, Provenance: match.ModelAccepted}, evaluation, 0, nil
	}
	if pick != 0 {
		if ruleDecision.Candidates == nil {
			ruleDecision.Candidates = make(map[int]bool)
		}
		ruleDecision.Candidates[pick] = true
	}
	if len(ruleDecision.Candidates) > 0 {
		evaluation.Outcome, evaluation.BookID = "asked", pick
	}
	return ruleDecision, evaluation, pick, nil
}
