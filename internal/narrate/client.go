// Package narrate turns an evidence graph into a cited write-up with a model
// behind an OpenAI-compatible chat completions endpoint (a local Ollama server
// by default), and checks that every sentence of the answer cites evidence.
package narrate

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

// Defaults point at a local Ollama server, which needs no key.
const (
	DefaultBaseURL = "http://localhost:11434/v1"
	DefaultModel   = "llama3.1"
)

// ErrUnavailable means no model could be reached or it refused the request in
// a way that retrying the same request will not fix; callers fall back to the
// raw timeline.
var ErrUnavailable = errors.New("model unavailable")

// Config selects the endpoint. It is read from the environment so no vendor is baked in.
type Config struct {
	BaseURL string
	Model   string
	APIKey  string
}

// ConfigFromEnv reads GIT_WHY_BASE_URL, GIT_WHY_MODEL and GIT_WHY_API_KEY.
// getenv defaults to os.Getenv.
func ConfigFromEnv(getenv func(string) string) Config {
	if getenv == nil {
		getenv = os.Getenv
	}
	c := Config{
		BaseURL: strings.TrimSpace(getenv("GIT_WHY_BASE_URL")),
		Model:   strings.TrimSpace(getenv("GIT_WHY_MODEL")),
		APIKey:  strings.TrimSpace(getenv("GIT_WHY_API_KEY")),
	}
	if c.BaseURL == "" {
		c.BaseURL = DefaultBaseURL
	}
	if c.Model == "" {
		c.Model = DefaultModel
	}
	return c
}

// Message is one chat message.
type Message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// Client talks to a /chat/completions endpoint.
type Client struct {
	Config
	// HTTP is the client used for requests; nil means a client without an overall timeout
	// (streaming responses are long-lived; cancel through the context).
	HTTP *http.Client
}

// NewClient returns a client for cfg.
func NewClient(cfg Config) *Client { return &Client{Config: cfg} }

type chatRequest struct {
	Model       string    `json:"model"`
	Messages    []Message `json:"messages"`
	Stream      bool      `json:"stream"`
	Temperature float64   `json:"temperature"`
}

type chatChunk struct {
	Choices []struct {
		Delta   struct{ Content string } `json:"delta"`
		Message struct{ Content string } `json:"message"`
	} `json:"choices"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error"`
}

// Stream sends messages and calls onDelta with each piece of text as it
// arrives. It returns the complete answer. Servers that ignore `stream` and
// answer with one JSON document are handled too.
func (c *Client) Stream(ctx context.Context, messages []Message, onDelta func(string)) (string, error) {
	body, err := json.Marshal(chatRequest{Model: c.Model, Messages: messages, Stream: true})
	if err != nil {
		return "", err
	}
	url := strings.TrimRight(c.BaseURL, "/") + "/chat/completions"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	if c.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.APIKey)
	}
	hc := c.HTTP
	if hc == nil {
		hc = &http.Client{}
	}
	resp, err := hc.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return "", fmt.Errorf("%w: %s: %s", ErrUnavailable, resp.Status, errorMessage(data))
	}
	if strings.Contains(resp.Header.Get("Content-Type"), "application/json") {
		return readWhole(resp.Body, onDelta)
	}
	return readSSE(resp.Body, onDelta)
}

func errorMessage(data []byte) string {
	var env chatChunk
	if json.Unmarshal(data, &env) == nil && env.Error != nil && env.Error.Message != "" {
		return env.Error.Message
	}
	msg := strings.Join(strings.Fields(string(data)), " ")
	if msg == "" {
		return "no error message"
	}
	return msg
}

func readWhole(r io.Reader, onDelta func(string)) (string, error) {
	var doc chatChunk
	if err := json.NewDecoder(io.LimitReader(r, 4<<20)).Decode(&doc); err != nil {
		return "", fmt.Errorf("%w: unreadable response: %w", ErrUnavailable, err)
	}
	if doc.Error != nil {
		return "", fmt.Errorf("%w: %s", ErrUnavailable, doc.Error.Message)
	}
	if len(doc.Choices) == 0 || doc.Choices[0].Message.Content == "" {
		return "", fmt.Errorf("%w: the model returned no text", ErrUnavailable)
	}
	text := doc.Choices[0].Message.Content
	if onDelta != nil {
		onDelta(text)
	}
	return text, nil
}

func readSSE(r io.Reader, onDelta func(string)) (string, error) {
	var out strings.Builder
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 1<<20)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		payload, ok := strings.CutPrefix(line, "data:")
		if !ok {
			continue // comments, event names and blank separators
		}
		payload = strings.TrimSpace(payload)
		if payload == "[DONE]" {
			break
		}
		var chunk chatChunk
		if err := json.Unmarshal([]byte(payload), &chunk); err != nil {
			return out.String(), fmt.Errorf("%w: malformed stream chunk: %w", ErrUnavailable, err)
		}
		if chunk.Error != nil {
			return out.String(), fmt.Errorf("%w: %s", ErrUnavailable, chunk.Error.Message)
		}
		for _, ch := range chunk.Choices {
			if ch.Delta.Content == "" {
				continue
			}
			out.WriteString(ch.Delta.Content)
			if onDelta != nil {
				onDelta(ch.Delta.Content)
			}
		}
	}
	if err := sc.Err(); err != nil {
		return out.String(), fmt.Errorf("%w: stream interrupted: %w", ErrUnavailable, err)
	}
	if strings.TrimSpace(out.String()) == "" {
		return "", fmt.Errorf("%w: the model returned no text", ErrUnavailable)
	}
	return out.String(), nil
}

// Timeout is how long cmd waits for a model to start answering before giving up on narration.
const Timeout = 2 * time.Minute
