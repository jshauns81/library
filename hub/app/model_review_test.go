package app

import (
	"context"
	"errors"
	"testing"

	"github.com/jshauns81/library/hub/match"
)

func TestMisconfiguredModelLeavesRuleDecision(t *testing.T) {
	rule := match.Decision[int]{Issue: match.Ambiguous, Candidates: map[int]bool{1: true, 2: true}}
	evidence := modelEvidence{Candidates: []modelCandidate{{}}}
	for name, m := range map[string]*modelService{
		"invalid URL":   {configErr: errors.New("invalid"), model: "chat", embedModel: "embed"},
		"missing model": {embedModel: "embed"},
		"missing embed": {model: "chat"},
	} {
		got, evaluated, preferred, err := m.decision(context.Background(), nil, copyKey{"abs", "item"}, evidence, rule, nil)
		if err != nil || evaluated.Pending || evaluated.Proposal.Key != "" || preferred != 0 || got.Issue != match.Ambiguous || len(got.Candidates) != 2 {
			t.Fatalf("%s: decision = %+v, %+v, %d, %v; want the rule question unchanged", name, got, evaluated, preferred, err)
		}
	}
}
