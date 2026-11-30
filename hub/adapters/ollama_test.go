package adapters

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
	"time"
)

func TestOllamaNativeAPI(t *testing.T) {
	copy := ProposalBook{Title: "A Harbor Tale", Authors: []string{"Example Writer"}}
	candidates := []ProposalBook{{Title: "The Moth Gate"}, {Title: "Cipher Tide"}}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/tags":
			if r.Method != http.MethodGet {
				t.Error("expected GET tags")
			}
			w.Write([]byte(`{"models":[{"name":"chat-model:latest"},{"name":"embed-model:latest"}]}`))
		case "/api/embed":
			var req struct {
				Model string
				Input []string
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil || r.Method != http.MethodPost ||
				req.Model != "embed-model" || !reflect.DeepEqual(req.Input, []string{"harbor", "tide"}) {
				t.Errorf("embed request = %+v, %v", req, err)
			}
			w.Write([]byte(`{"embeddings":[[3,4],[0,2]]}`))
		case "/api/chat":
			var req struct {
				Model     string
				Stream    *bool
				Think     *bool
				Format    json.RawMessage
				Options   map[string]int
				KeepAlive string `json:"keep_alive"`
				Messages  []struct {
					Role, Content string
				}
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil || r.Method != http.MethodPost ||
				req.Model != "chat-model" || req.Stream == nil || *req.Stream || req.Think == nil || *req.Think ||
				req.KeepAlive != "5m" || !reflect.DeepEqual(req.Options, map[string]int{"temperature": 0}) ||
				len(req.Messages) != 2 {
				t.Errorf("chat request = %+v, %v", req, err)
				w.WriteHeader(400)
				return
			}
			var schema struct {
				Type                 string
				AdditionalProperties *bool
				Required             []string
				Properties           map[string]struct{ Enum []string }
			}
			if err := json.Unmarshal(req.Format, &schema); err != nil || schema.Type != "object" ||
				schema.AdditionalProperties == nil || *schema.AdditionalProperties ||
				!reflect.DeepEqual(schema.Required, []string{"choice", "confidence", "reason"}) ||
				!reflect.DeepEqual(schema.Properties["choice"].Enum, []string{"none", "1", "2"}) {
				t.Errorf("schema = %+v, %v", schema, err)
			}
			var data struct {
				Copy       ProposalBook
				Candidates []ProposalBook
			}
			if err := json.Unmarshal([]byte(req.Messages[1].Content), &data); err != nil ||
				!reflect.DeepEqual(data.Copy, copy) || !reflect.DeepEqual(data.Candidates, candidates) {
				t.Errorf("chat evidence = %+v, %v", data, err)
			}
			w.Write([]byte(`{"message":{"role":"assistant","content":"{\"choice\":\"2\",\"confidence\":0.9,\"reason\":\"Same series.\"}"}}`))
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	client, err := NewOllama(server.URL, "chat-model", "embed-model", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if err := client.Health(t.Context()); err != nil {
		t.Fatal(err)
	}
	vectors, err := client.Embed(t.Context(), []string{"harbor", "tide"})
	if err != nil || !reflect.DeepEqual(vectors, [][]float64{{0.6, 0.8}, {0, 1}}) {
		t.Fatalf("embeddings = %v, %v", vectors, err)
	}
	answer, err := client.Propose(t.Context(), copy, candidates)
	if err != nil || answer != (OllamaAnswer{Choice: 2, Confidence: 0.9, Reason: "Same series."}) {
		t.Fatalf("answer = %+v, %v", answer, err)
	}
}

func TestOllamaRejectsMalformedResponses(t *testing.T) {
	for _, raw := range []string{
		"not JSON",
		`{"choice":"8","confidence":1,"reason":"Other work."}`,
		`{"choice":"1","confidence":1.1,"reason":"Other work."}`,
		`{"choice":"1","confidence":null,"reason":"Other work."}`,
		`{"choice":"1","confidence":1}`,
		`{"choice":"1","confidence":1,"reason":" "}`,
		`{"choice":"1","choice":"none","confidence":1,"reason":"Other work."}`,
		`{"choice":"1","CONFIDENCE":1,"reason":"Other work."}`,
		`{"choice":"1","confidence":1,"reason":"Other work.","reader":"example"}`,
		`{"choice":"1","confidence":1,"reason":"Other work."} {}`,
	} {
		if answer, err := parseOllamaAnswer(raw, []string{"none", "1"}); !errors.Is(err, invalidResponse()) || answer != (OllamaAnswer{}) {
			t.Errorf("accepted %q as %+v, %v", raw, answer, err)
		}
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/embed" {
			w.Write([]byte(`{"embeddings":[[0,0]]}`))
			return
		}
		w.Write([]byte(`{"message":{"content":"malformed"}}`))
	}))
	defer server.Close()
	client, err := NewOllama(server.URL, "chat-model", "embed-model", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.Embed(t.Context(), []string{"a"}); !errors.Is(err, invalidResponse()) {
		t.Fatalf("zero embedding: %v", err)
	}
	if _, err := client.Propose(t.Context(), ProposalBook{}, []ProposalBook{{Title: "A Book"}}); !errors.Is(err, invalidResponse()) {
		t.Fatalf("malformed response: %v", err)
	}
}

func TestOllamaTimeoutAndHostDown(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	client, err := NewOllama(server.URL, "chat-model", "embed-model", 50*time.Millisecond)
	if err != nil {
		server.Close()
		t.Fatal(err)
	}
	if err := client.Health(t.Context()); !errors.Is(err, Failure{Code: "timeout"}) {
		t.Errorf("slow host = %v", err)
	}
	server.Close()
	if err := client.Health(t.Context()); !errors.Is(err, Failure{Code: "connection_error"}) {
		t.Errorf("stopped host = %v", err)
	}
}
