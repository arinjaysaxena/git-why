// Package lsp is a minimal Language Server Protocol server over stdio that answers hover requests. The
// language-specific part is a HoverFunc, so the protocol layer knows nothing about git.
package lsp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

// HoverFunc returns the markdown to show for a 1-based line of a file, or "" when there is nothing to say.
type HoverFunc func(ctx context.Context, file string, line int) (string, error)

// Server serves one client over a pair of streams.
type Server struct {
	// Hover answers textDocument/hover.
	Hover HoverFunc
	// Name and Version are reported in the initialize result.
	Name, Version string
	// Log receives diagnostics (failed hovers); nil discards them.
	Log io.Writer
	// Timeout bounds one hover; zero means 30 seconds.
	Timeout time.Duration
	// MaxParallel bounds hovers computed at once; zero means 4.
	MaxParallel int
}

// JSON-RPC and LSP error codes used by the server.
const (
	codeParseError       = -32700
	codeInvalidRequest   = -32600
	codeMethodNotFound   = -32601
	codeInvalidParams    = -32602
	codeNotInitialized   = -32002
	codeRequestCancelled = -32800
)

const maxBody = 8 << 20

type message struct {
	ID     json.RawMessage `json:"id,omitempty"`
	Method string          `json:"method,omitempty"`
	Params json.RawMessage `json:"params,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type response struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

// nullResult is a successful response whose result is JSON null (no hover).
type nullResult struct{}

func (nullResult) MarshalJSON() ([]byte, error) { return []byte("null"), nil }

type session struct {
	s      *Server
	w      io.Writer
	wmu    sync.Mutex
	mu     sync.Mutex
	cancel map[string]context.CancelFunc
	wg     sync.WaitGroup
	sem    chan struct{}
	ready  bool
	down   bool
}

// Serve reads requests from r and writes responses to w until the client sends exit or closes the stream. It
// returns nil after an orderly shutdown (shutdown then exit, or end of input), and an error for an exit without
// shutdown, which clients expect to map to a non-zero status.
func (s *Server) Serve(ctx context.Context, r io.Reader, w io.Writer) error {
	par := s.MaxParallel
	if par < 1 {
		par = 4
	}
	ss := &session{s: s, w: w, cancel: map[string]context.CancelFunc{}, sem: make(chan struct{}, par)}
	defer ss.wg.Wait()
	br := bufio.NewReader(r)
	for {
		body, err := readFrame(br)
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			var fe *frameError
			if errors.As(err, &fe) {
				ss.reply(nil, nil, &rpcError{Code: codeParseError, Message: err.Error()})
				if fe.fatal {
					return err
				}
				continue
			}
			return err
		}
		var m message
		if err := json.Unmarshal(body, &m); err != nil {
			ss.reply(nil, nil, &rpcError{Code: codeParseError, Message: "invalid JSON: " + err.Error()})
			continue
		}
		if m.Method == "exit" {
			ss.mu.Lock()
			down := ss.down
			ss.mu.Unlock()
			if !down {
				return errors.New("lsp: exit before shutdown")
			}
			return nil
		}
		ss.handle(ctx, m)
	}
}

func (ss *session) handle(ctx context.Context, m message) {
	isRequest := len(m.ID) > 0 && string(m.ID) != "null"
	switch m.Method {
	case "":
		// A response to a request we never send, or garbage.
		if isRequest {
			ss.reply(m.ID, nil, &rpcError{Code: codeInvalidRequest, Message: "missing method"})
		}
	case "initialize":
		ss.mu.Lock()
		ss.ready = true
		ss.mu.Unlock()
		if isRequest {
			info := map[string]string{"name": ss.s.Name}
			if ss.s.Version != "" {
				info["version"] = ss.s.Version
			}
			ss.reply(m.ID, map[string]any{"capabilities": map[string]any{"hoverProvider": true}, "serverInfo": info}, nil)
		}
	case "initialized", "textDocument/didOpen", "textDocument/didChange", "textDocument/didClose", "textDocument/didSave", "workspace/didChangeConfiguration", "$/setTrace":
		// Hovers read the file from disk and the history from git, so there is no document state to keep.
	case "$/cancelRequest":
		var p struct {
			ID json.RawMessage `json:"id"`
		}
		if json.Unmarshal(m.Params, &p) == nil {
			ss.mu.Lock()
			cancel := ss.cancel[string(p.ID)]
			ss.mu.Unlock()
			if cancel != nil {
				cancel()
			}
		}
	case "shutdown":
		ss.mu.Lock()
		ss.down = true
		ss.mu.Unlock()
		if isRequest {
			ss.reply(m.ID, nullResult{}, nil)
		}
	case "textDocument/hover":
		ss.mu.Lock()
		ready, down := ss.ready, ss.down
		ss.mu.Unlock()
		switch {
		case !isRequest:
		case !ready:
			ss.reply(m.ID, nil, &rpcError{Code: codeNotInitialized, Message: "initialize has not been called"})
		case down:
			ss.reply(m.ID, nil, &rpcError{Code: codeInvalidRequest, Message: "the server is shutting down"})
		default:
			ss.startHover(ctx, m)
		}
	default:
		if isRequest {
			ss.reply(m.ID, nil, &rpcError{Code: codeMethodNotFound, Message: "method not supported: " + m.Method})
		}
	}
}

type hoverParams struct {
	TextDocument struct {
		URI string `json:"uri"`
	} `json:"textDocument"`
	Position struct {
		Line int `json:"line"`
	} `json:"position"`
}

func (ss *session) startHover(ctx context.Context, m message) {
	var p hoverParams
	if err := json.Unmarshal(m.Params, &p); err != nil || p.TextDocument.URI == "" || p.Position.Line < 0 {
		ss.reply(m.ID, nil, &rpcError{Code: codeInvalidParams, Message: "textDocument/hover needs textDocument.uri and a position"})
		return
	}
	file, err := PathFromURI(p.TextDocument.URI, runtime.GOOS)
	if err != nil {
		// Not a file we can read (untitled:, git:, vscode-notebook-cell:): nothing to explain, not a failure.
		ss.reply(m.ID, nullResult{}, nil)
		return
	}
	timeout := ss.s.Timeout
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	hctx, cancel := context.WithTimeout(ctx, timeout)
	key := string(m.ID)
	ss.mu.Lock()
	ss.cancel[key] = cancel
	ss.mu.Unlock()
	ss.wg.Add(1)
	go func() {
		defer ss.wg.Done()
		defer func() {
			cancel()
			ss.mu.Lock()
			delete(ss.cancel, key)
			ss.mu.Unlock()
		}()
		select {
		case ss.sem <- struct{}{}:
			defer func() { <-ss.sem }()
		case <-hctx.Done():
		}
		if hctx.Err() != nil {
			ss.hoverFailed(m.ID, hctx)
			return
		}
		text, err := ss.s.Hover(hctx, file, p.Position.Line+1)
		switch {
		case hctx.Err() != nil && errors.Is(hctx.Err(), context.Canceled):
			ss.hoverFailed(m.ID, hctx)
		case err != nil:
			ss.logf("hover %s:%d: %v", file, p.Position.Line+1, err)
			ss.reply(m.ID, nullResult{}, nil)
		case strings.TrimSpace(text) == "":
			ss.reply(m.ID, nullResult{}, nil)
		default:
			ss.reply(m.ID, map[string]any{"contents": map[string]string{"kind": "markdown", "value": text}}, nil)
		}
	}()
}

func (ss *session) hoverFailed(id json.RawMessage, ctx context.Context) {
	if errors.Is(ctx.Err(), context.Canceled) {
		ss.reply(id, nil, &rpcError{Code: codeRequestCancelled, Message: "request cancelled"})
		return
	}
	ss.logf("hover timed out")
	ss.reply(id, nullResult{}, nil)
}

func (ss *session) logf(format string, a ...any) {
	if ss.s.Log != nil {
		ss.wmu.Lock()
		_, _ = fmt.Fprintf(ss.s.Log, "git-why lsp: "+format+"\n", a...)
		ss.wmu.Unlock()
	}
}

func (ss *session) reply(id json.RawMessage, result any, e *rpcError) {
	if len(id) == 0 {
		id = json.RawMessage("null")
	}
	body, err := json.Marshal(response{JSONRPC: "2.0", ID: id, Result: result, Error: e})
	if err != nil {
		body, _ = json.Marshal(response{JSONRPC: "2.0", ID: id, Error: &rpcError{Code: codeInvalidRequest, Message: err.Error()}})
	}
	ss.wmu.Lock()
	defer ss.wmu.Unlock()
	_, _ = fmt.Fprintf(ss.w, "Content-Length: %d\r\n\r\n", len(body))
	_, _ = ss.w.Write(body)
}

// frameError describes a malformed frame. Fatal ones leave the stream in an unknown state.
type frameError struct {
	msg   string
	fatal bool
}

func (e *frameError) Error() string { return e.msg }

// readFrame reads one Content-Length framed message body.
func readFrame(r *bufio.Reader) ([]byte, error) {
	length := -1
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			if errors.Is(err, io.EOF) && line == "" && length < 0 {
				return nil, io.EOF
			}
			return nil, &frameError{msg: "truncated message header", fatal: true}
		}
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			break
		}
		name, value, ok := strings.Cut(line, ":")
		if !ok {
			return nil, &frameError{msg: "malformed header line", fatal: true}
		}
		if strings.EqualFold(strings.TrimSpace(name), "Content-Length") {
			n, err := strconv.Atoi(strings.TrimSpace(value))
			if err != nil || n < 0 {
				return nil, &frameError{msg: "invalid Content-Length", fatal: true}
			}
			length = n
		}
	}
	if length < 0 {
		return nil, &frameError{msg: "missing Content-Length header", fatal: true}
	}
	if length > maxBody {
		return nil, &frameError{msg: fmt.Sprintf("message of %d bytes exceeds the %d byte limit", length, maxBody), fatal: true}
	}
	body := make([]byte, length)
	if _, err := io.ReadFull(r, body); err != nil {
		return nil, &frameError{msg: "truncated message body", fatal: true}
	}
	return body, nil
}

// PathFromURI converts a file: URI to a local path. goos selects the path rules ("windows" turns /C:/x into C:\x
// and file://server/share/x into \\server\share\x), so both can be tested anywhere.
func PathFromURI(raw, goos string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("invalid URI %q: %w", raw, err)
	}
	if u.Scheme != "file" {
		return "", fmt.Errorf("not a file URI: %q", raw)
	}
	p := u.Path
	if goos == "windows" {
		if len(p) >= 3 && p[0] == '/' && p[2] == ':' {
			p = p[1:]
		}
		p = filepath.FromSlash(p)
		if u.Host != "" && u.Host != "localhost" {
			p = `\\` + u.Host + p
		}
		return strings.ReplaceAll(p, "/", `\`), nil
	}
	if u.Host != "" && u.Host != "localhost" {
		return "", fmt.Errorf("file URI with a remote host: %q", raw)
	}
	return p, nil
}
