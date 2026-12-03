package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
)

func lspFrame(v any) string {
	b, _ := json.Marshal(v)
	return fmt.Sprintf("Content-Length: %d\r\n\r\n%s", len(b), b)
}

func fileURI(p string) string {
	u := url.URL{Scheme: "file", Path: "/" + strings.TrimPrefix(filepath.ToSlash(p), "/")}
	return u.String()
}

func lspSession(t *testing.T, o *options, msgs ...any) map[int]json.RawMessage {
	t.Helper()
	var in strings.Builder
	for _, m := range msgs {
		in.WriteString(lspFrame(m))
	}
	var out bytes.Buffer
	o.Err = io.Discard
	if err := serveLSP(context.Background(), strings.NewReader(in.String()), &out, o); err != nil {
		t.Fatal(err)
	}
	replies := map[int]json.RawMessage{}
	br := bufio.NewReader(&out)
	for {
		var length int
		for {
			line, err := br.ReadString('\n')
			if err != nil {
				return replies
			}
			line = strings.TrimSpace(line)
			if line == "" {
				break
			}
			_, _ = fmt.Sscanf(line, "Content-Length: %d", &length)
		}
		body := make([]byte, length)
		if _, err := io.ReadFull(br, body); err != nil {
			t.Fatal(err)
		}
		var r struct {
			ID     int             `json:"id"`
			Result json.RawMessage `json:"result"`
		}
		if err := json.Unmarshal(body, &r); err != nil {
			t.Fatal(err)
		}
		replies[r.ID] = r.Result
	}
}

func hoverMsg(id int, file string, line int) map[string]any {
	return map[string]any{"jsonrpc": "2.0", "id": id, "method": "textDocument/hover", "params": map[string]any{
		"textDocument": map[string]any{"uri": fileURI(file)}, "position": map[string]any{"line": line, "character": 0},
	}}
}

func TestLSPHoverExplainsTheLineUnderTheCursor(t *testing.T) {
	r := diffRepo(t)
	file := r.Path("w.go")
	o := &options{Depth: defaultDepth, NoCache: true, NoNetwork: true}
	replies := lspSession(t, o,
		map[string]any{"jsonrpc": "2.0", "id": 1, "method": "initialize", "params": map[string]any{}},
		hoverMsg(2, file, 2), // 0-based line 2 is `const limit = 2`
		hoverMsg(3, file, 400),
		hoverMsg(4, filepath.Join(filepath.Dir(file), "missing.go"), 0),
		map[string]any{"jsonrpc": "2.0", "id": 5, "method": "shutdown"},
		map[string]any{"jsonrpc": "2.0", "method": "exit"})
	var h struct {
		Contents struct{ Kind, Value string }
	}
	if err := json.Unmarshal(replies[2], &h); err != nil {
		t.Fatalf("hover reply %s: %v", replies[2], err)
	}
	if h.Contents.Kind != "markdown" || !strings.Contains(h.Contents.Value, "**Why** `w.go:3`") || !strings.Contains(h.Contents.Value, "raise limit to 2 for the batch job") {
		t.Errorf("hover card = %q", h.Contents.Value)
	}
	for _, id := range []int{3, 4} {
		if string(replies[id]) != "null" {
			t.Errorf("request %d should hover nothing, got %s", id, replies[id])
		}
	}
}

func TestLSPCommandIsRegisteredAndValidatesDepth(t *testing.T) {
	var out, errOut bytes.Buffer
	cmd := newRootCmd(&out, &errOut, func(io.Writer, *options) error { t.Fatal("root analysis must not run"); return nil })
	cmd.SetIn(strings.NewReader(lspFrame(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "initialize", "params": map[string]any{}}) +
		lspFrame(map[string]any{"jsonrpc": "2.0", "id": 2, "method": "shutdown"}) + lspFrame(map[string]any{"jsonrpc": "2.0", "method": "exit"})))
	cmd.SetArgs([]string{"lsp", "--no-network"})
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), `"hoverProvider":true`) {
		t.Errorf("initialize reply missing: %q", out.String())
	}
	cmd = newRootCmd(&out, &errOut, nil)
	cmd.SetArgs([]string{"lsp", "--depth", "0"})
	if err := cmd.Execute(); err == nil || !strings.Contains(err.Error(), "--depth") {
		t.Errorf("err = %v", err)
	}
}
