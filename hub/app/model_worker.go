package app

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/jshauns81/library/hub/adapters"
	"github.com/jshauns81/library/hub/poll"
	"github.com/jshauns81/library/hub/store"
)

const (
	ollamaID           = "ollama"
	modelOutageLimit   = 24 * time.Hour
	modelProbeInterval = 5 * time.Minute
)

type modelService struct {
	client            *adapters.Ollama
	configErr         error
	model, embedModel string
	configKey         string
	health            atomic.Pointer[store.ModelHealth]
	wake              chan struct{}
}

func newModelService(u Upstreams) *modelService {
	base := strings.TrimSpace(u.OllamaURL)
	if base == "" {
		return nil
	}
	model, embedModel := strings.TrimSpace(u.OllamaModel), strings.TrimSpace(u.OllamaEmbedModel)
	client, err := adapters.NewOllama(base, model, embedModel, u.Timeout)
	return &modelService{
		client: client, configErr: err, model: model, embedModel: embedModel,
		configKey: hashSource(strings.TrimRight(base, "/"), model, embedModel), wake: make(chan struct{}, 1),
	}
}

func (m *modelService) signal() {
	select {
	case m.wake <- struct{}{}:
	default:
	}
}

func (h *seriesHub) runModel(ctx context.Context) {
	m := h.model
	poll.Schedule(ctx, h.clock, modelProbeInterval, m.wake, func(ctx context.Context) error {
		err := h.processModel(ctx)
		if err != nil && ctx.Err() == nil {
			var failure adapters.Failure
			if !errors.As(err, &failure) {
				poll.LogFailure("save local model Proposals", err)
			}
		}
		return err
	})
}

func (h *seriesHub) processModel(ctx context.Context) error {
	m := h.model
	first, err := h.db.NextModelProposal(ctx, m.model, m.embedModel)
	if errors.Is(err, store.ErrNotFound) {
		if previous := m.health.Load(); previous != nil && poll.NowUTC(h.clock).Sub(previous.CheckedAt) < 30*time.Second {
			return nil
		}
		return h.probeModel(ctx)
	}
	if err != nil {
		return err
	}

	// Refresh saved Matches once per batch, even when a later Proposal has to wait.
	completed := false
	defer func() {
		if completed {
			h.signal()
		}
	}()
	job := first
	for range 4 {
		result, err := m.assess(ctx, h.db, job)
		if err != nil {
			var failure adapters.Failure
			if ctx.Err() != nil || !errors.As(err, &failure) {
				return err
			}
			return h.recordModelHealth(ctx, err)
		}
		if err := h.db.CompleteModelProposal(ctx, job.Key, result, poll.NowUTC(h.clock)); err != nil {
			return err
		}
		completed = true
		job, err = h.db.NextModelProposal(ctx, m.model, m.embedModel)
		if errors.Is(err, store.ErrNotFound) {
			break
		}
		if err != nil {
			return err
		}
	}
	more := job.Key != ""
	if health := m.health.Load(); health == nil || !health.UnavailableSince.IsZero() ||
		poll.NowUTC(h.clock).Sub(health.CheckedAt) >= modelProbeInterval {
		if err := h.probeModel(ctx); err != nil {
			return err
		}
	}
	// Wake only after a healthy probe, so a host that just went down gets the normal backoff.
	if more {
		m.signal()
	}
	return nil
}

func (h *seriesHub) probeModel(ctx context.Context) error {
	m := h.model
	err := m.configErr
	if err == nil {
		err = m.client.Health(ctx)
	}
	return h.recordModelHealth(ctx, err)
}

func (h *seriesHub) recordModelHealth(ctx context.Context, remoteErr error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	m := h.model
	now := poll.NowUTC(h.clock)
	health, err := h.db.RecordModelHealth(ctx, m.configKey, now, remoteErr == nil)
	if err != nil {
		return err
	}
	m.health.Store(&health)
	if !health.UnavailableSince.IsZero() && now.Sub(health.UnavailableSince) >= modelOutageLimit {
		released, err := h.db.ReleaseUnavailableProposals(ctx, m.model, m.embedModel, now)
		if err != nil {
			return err
		}
		if released {
			h.signal()
		}
	}
	return remoteErr
}

func (m *modelService) assess(ctx context.Context, db *store.Store, job store.ModelProposal) (store.ModelResult, error) {
	result := store.ModelResult{Status: "no_answer"}
	if m.configErr != nil {
		return result, m.configErr
	}
	var evidence modelEvidence
	if err := json.Unmarshal(job.Evidence, &evidence); err != nil {
		return result, err
	}
	texts := []string{embeddingText(evidence.Copy)}
	for _, candidate := range evidence.Candidates {
		texts = append(texts, embeddingText(candidate.Book))
	}
	vectors, err := m.embeddings(ctx, db, texts)
	if err != nil {
		if malformedModelResponse(err) {
			result.Status = "malformed_embeddings"
			return result, nil
		}
		return result, err
	}

	type scoredCandidate struct {
		modelCandidate
		similarity float64
	}
	scored := make([]scoredCandidate, len(evidence.Candidates))
	for i, candidate := range evidence.Candidates {
		// Ollama vectors are normalised when cached, so the dot product is cosine similarity.
		var similarity float64
		for j, val := range vectors[0] {
			similarity += val * vectors[i+1][j]
		}
		scored[i] = scoredCandidate{candidate, similarity}
	}
	slices.SortStableFunc(scored, func(a, b scoredCandidate) int {
		return cmp.Compare(b.similarity, a.similarity)
	})
	shortlist := scored[:min(len(scored), modelShortlistLimit)]
	books := make([]adapters.ProposalBook, len(shortlist))
	for i, candidate := range shortlist {
		books[i] = candidate.Book
		result.Shortlist = append(result.Shortlist, candidate.BookID)
	}
	ballot, err := json.Marshal(struct {
		Copy  adapters.ProposalBook
		Books []adapters.ProposalBook
		IDs   []int
	}{evidence.Copy, books, result.Shortlist})
	if err != nil {
		return result, err
	}
	key := hashSource("model-answer-v1", m.model, m.embedModel, string(ballot))
	answer, err := db.CachedModelAnswer(ctx, key)
	if errors.Is(err, store.ErrNotFound) {
		reply, err := m.client.Propose(ctx, evidence.Copy, books)
		switch {
		case err == nil:
			answer = &reply
		case !malformedModelResponse(err):
			return result, err
		}
		if err := db.SaveModelAnswer(ctx, key, answer); err != nil {
			return result, err
		}
	} else if err != nil {
		return result, err
	}
	if answer == nil {
		result.Status = "malformed_answer"
		return result, nil
	}
	result.Answer = answer
	if answer.Choice > 0 {
		picked := shortlist[answer.Choice-1].modelCandidate
		checks := checkModelEvidence(evidence, picked)
		result.Status, result.BookID, result.HardChecks = "proposed", picked.BookID, &checks
	}
	return result, nil
}

func malformedModelResponse(err error) bool {
	var failure adapters.Failure
	return errors.As(err, &failure) && (failure.Code == "invalid_response" || failure.Code == "response_too_large")
}

func (m *modelService) embeddings(ctx context.Context, db *store.Store, texts []string) ([][]float64, error) {
	hashes := make([]string, len(texts))
	cached := make(map[string][]float64)
	pending := make(map[string]string)
	for i, text := range texts {
		key := hashSource(text)
		hashes[i] = key
		if cached[key] != nil || pending[key] != "" {
			continue
		}
		vector, err := db.Embedding(ctx, m.embedModel, key)
		switch {
		case err == nil:
			cached[key] = vector
		case errors.Is(err, store.ErrNotFound):
			pending[key] = text
		default:
			return nil, err
		}
	}
	fetch := func(missing map[string]string) error {
		var keys, batch []string
		for key, text := range missing {
			keys, batch = append(keys, key), append(batch, text)
		}
		vectors, err := m.client.Embed(ctx, batch)
		if err != nil {
			return err
		}
		fresh := make(map[string][]float64, len(keys))
		for i, key := range keys {
			cached[key], fresh[key] = vectors[i], vectors[i]
		}
		return db.SaveEmbeddings(ctx, m.embedModel, fresh)
	}
	if len(pending) != 0 {
		if err := fetch(pending); err != nil {
			return nil, err
		}
	}
	for _, key := range hashes {
		if len(cached[key]) != len(cached[hashes[0]]) {
			// A model tag can be updated in place with a different vector size.
			for j, text := range texts {
				pending[hashes[j]] = text
			}
			if err := fetch(pending); err != nil {
				return nil, err
			}
			break
		}
	}
	vectors := make([][]float64, len(texts))
	for i, key := range hashes {
		vectors[i] = cached[key]
	}
	return vectors, nil
}
