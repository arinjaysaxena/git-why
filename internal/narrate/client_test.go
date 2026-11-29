package narrate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func sse(chunks ...string) string {
	var b strings.Builder
	for _, c := range chunks {
		payload, _ := json.Marshal(map[string]any{"choices": []map[string]any{{"delta": map[string]string{"content": c}}}})
		fmt.Fprintf(&b, "data: %s\n\n", payload)
	}
	b.WriteString("data: [DONE]\n\n")
	return b.String()
}

func server(t *testing.T, h http.HandlerFunc) *Client {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return NewClient(Config{BaseURL: srv.URL + "/v1", Model: "test-model", APIKey: "k"})
}

func TestStreamAssemblesDeltasAndSendsRequestShape(t *testing.T) {
	var got struct {
		Model    string    `json:"model"`
		Stream   bool      `json:"stream"`
		Messages []Message `json:"messages"`
	}
	var auth, path string
	c := server(t, func(w http.ResponseWriter, r *http.Request) {
		auth, path = r.Header.Get("Authorization"), r.URL.Path
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			t.Error(err)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, ": keep-alive\n\n"+sse("The cap ", "is 3 ", "[C1].")+"")
	})
	var pieces []string
	text, err := c.Stream(context.Background(), []Message{{Role: "user", Content: "hi"}}, func(s string) { pieces = append(pieces, s) })
	if err != nil {
		t.Fatal(err)
	}
	if text != "The cap is 3 [C1]." || strings.Join(pieces, "|") != "The cap |is 3 |[C1]." {
		t.Errorf("text=%q pieces=%q", text, pieces)
	}
	if path != "/v1/chat/completions" || auth != "Bearer k" || got.Model != "test-model" || !got.Stream || len(got.Messages) != 1 {
		t.Errorf("path=%q auth=%q request=%+v", path, auth, got)
	}
}

func TestStreamAcceptsANonStreamingJSONAnswer(t *testing.T) {
	c := server(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"whole answer [C1]."}}]}`)
	})
	var calls int
	text, err := c.Stream(context.Background(), nil, func(string) { calls++ })
	if err != nil || text != "whole answer [C1]." || calls != 1 {
		t.Errorf("text=%q err=%v calls=%d", text, err, calls)
	}
}

func TestStreamOmitsAuthorizationWithoutKey(t *testing.T) {
	var auth string
	c := server(t, func(w http.ResponseWriter, r *http.Request) {
		auth = r.Header.Get("Authorization")
		_, _ = fmt.Fprint(w, sse("ok"))
	})
	c.APIKey = ""
	if _, err := c.Stream(context.Background(), nil, nil); err != nil {
		t.Fatal(err)
	}
	if auth != "" {
		t.Errorf("Authorization = %q", auth)
	}
}

func TestStreamErrorsAreUnavailable(t *testing.T) {
	cases := map[string]http.HandlerFunc{
		"http error with message": func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusNotFound)
			_, _ = fmt.Fprint(w, `{"error":{"message":"model 'x' not found"}}`)
		},
		"unauthorised": func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusUnauthorized) },
		"error event": func(w http.ResponseWriter, _ *http.Request) {
			_, _ = fmt.Fprint(w, "data: {\"error\":{\"message\":\"overloaded\"}}\n\n")
		},
		"garbage chunk": func(w http.ResponseWriter, _ *http.Request) {
			_, _ = fmt.Fprint(w, "data: not json\n\n")
		},
		"empty answer": func(w http.ResponseWriter, _ *http.Request) { _, _ = fmt.Fprint(w, "data: [DONE]\n\n") },
		"json without choices": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprint(w, `{"choices":[]}`)
		},
	}
	for name, h := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := server(t, h).Stream(context.Background(), nil, nil)
			if !errors.Is(err, ErrUnavailable) {
				t.Errorf("err = %v, want ErrUnavailable", err)
			}
		})
	}
	_, err := server(t, cases["http error with message"]).Stream(context.Background(), nil, nil)
	if err == nil || !strings.Contains(err.Error(), "model 'x' not found") {
		t.Errorf("server message should surface: %v", err)
	}
}

func TestStreamConnectionRefusedIsUnavailable(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	url := srv.URL
	srv.Close()
	_, err := NewClient(Config{BaseURL: url}).Stream(context.Background(), nil, nil)
	if !errors.Is(err, ErrUnavailable) {
		t.Errorf("err = %v", err)
	}
}

func TestStreamHonoursContextCancellation(t *testing.T) {
	release := make(chan struct{})
	c := server(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, sse("partial")[:len("data: ")])
		w.(http.Flusher).Flush()
		select {
		case <-r.Context().Done():
		case <-release:
		}
	})
	t.Cleanup(func() { close(release) })
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	_, err := c.Stream(ctx, nil, nil)
	if err == nil {
		t.Fatal("expected an error")
	}
}

func TestConfigFromEnv(t *testing.T) {
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	if c := ConfigFromEnv(env(nil)); c.BaseURL != DefaultBaseURL || c.Model != DefaultModel || c.APIKey != "" {
		t.Errorf("defaults: %+v", c)
	}
	c := ConfigFromEnv(env(map[string]string{"GIT_WHY_BASE_URL": " https://llm.internal/v1 ", "GIT_WHY_MODEL": "m", "GIT_WHY_API_KEY": "secret"}))
	if c.BaseURL != "https://llm.internal/v1" || c.Model != "m" || c.APIKey != "secret" {
		t.Errorf("explicit: %+v", c)
	}
}
