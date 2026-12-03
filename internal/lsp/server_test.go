package lsp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func frame(v any) string {
	b, _ := json.Marshal(v)
	return fmt.Sprintf("Content-Length: %d\r\n\r\n%s", len(b), b)
}

func req(id int, method string, params any) string {
	return frame(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params})
}

func note(method string, params any) string {
	return frame(map[string]any{"jsonrpc": "2.0", "method": method, "params": params})
}

type reply struct {
	ID     json.RawMessage `json:"id"`
	Result json.RawMessage `json:"result"`
	Error  *rpcError       `json:"error"`
}

func parseReplies(t *testing.T, out []byte) []reply {
	t.Helper()
	var rs []reply
	br := bufio.NewReader(bytes.NewReader(out))
	for {
		body, err := readFrame(br)
		if errors.Is(err, io.EOF) {
			return rs
		}
		if err != nil {
			t.Fatalf("server wrote a bad frame: %v", err)
		}
		var r reply
		if err := json.Unmarshal(body, &r); err != nil {
			t.Fatal(err)
		}
		rs = append(rs, r)
	}
}

func byID(rs []reply, id int) reply {
	for _, r := range rs {
		if string(r.ID) == fmt.Sprint(id) {
			return r
		}
	}
	return reply{}
}

func hoverReq(id int, uri string, line int) string {
	return req(id, "textDocument/hover", map[string]any{"textDocument": map[string]any{"uri": uri}, "position": map[string]any{"line": line, "character": 2}})
}

func serve(t *testing.T, s *Server, input ...string) ([]reply, error) {
	t.Helper()
	var out bytes.Buffer
	err := s.Serve(context.Background(), strings.NewReader(strings.Join(input, "")), &out)
	return parseReplies(t, out.Bytes()), err
}

func TestInitializeAdvertisesHover(t *testing.T) {
	rs, err := serve(t, &Server{Name: "git-why", Version: "1.2.3", Hover: nil},
		req(1, "initialize", map[string]any{"capabilities": map[string]any{}}), note("initialized", map[string]any{}),
		req(2, "shutdown", nil), note("exit", nil))
	if err != nil {
		t.Fatal(err)
	}
	var init struct {
		Capabilities struct {
			HoverProvider bool `json:"hoverProvider"`
		}
		ServerInfo struct{ Name, Version string }
	}
	if err := json.Unmarshal(byID(rs, 1).Result, &init); err != nil || !init.Capabilities.HoverProvider || init.ServerInfo.Name != "git-why" || init.ServerInfo.Version != "1.2.3" {
		t.Errorf("initialize = %s (%v)", byID(rs, 1).Result, err)
	}
	if got := string(byID(rs, 2).Result); got != "null" || byID(rs, 2).Error != nil {
		t.Errorf("shutdown result = %q", got)
	}
}

func TestHoverReturnsMarkdownForTheRequestedLine(t *testing.T) {
	var gotFile string
	var gotLine int
	s := &Server{Hover: func(_ context.Context, file string, line int) (string, error) {
		gotFile, gotLine = file, line
		return "**Why** `x.go:8`", nil
	}}
	rs, err := serve(t, s, req(1, "initialize", map[string]any{}), hoverReq(2, "file:///repo/dir%20name/x.go", 7), req(3, "shutdown", nil), note("exit", nil))
	if err != nil {
		t.Fatal(err)
	}
	if gotLine != 8 || !strings.HasSuffix(filepath.ToSlash(gotFile), "/repo/dir name/x.go") {
		t.Errorf("hover asked for %q line %d, want the decoded path and a 1-based line", gotFile, gotLine)
	}
	var h struct {
		Contents struct{ Kind, Value string }
	}
	if err := json.Unmarshal(byID(rs, 2).Result, &h); err != nil || h.Contents.Kind != "markdown" || h.Contents.Value != "**Why** `x.go:8`" {
		t.Errorf("hover = %s (%v)", byID(rs, 2).Result, err)
	}
}

func TestHoverWithNothingToSayIsNullNotAnError(t *testing.T) {
	var logs bytes.Buffer
	s := &Server{Log: &logs, Hover: func(_ context.Context, file string, _ int) (string, error) {
		switch {
		case strings.HasSuffix(file, "blank.go"):
			return " \n", nil
		default:
			return "", errors.New("untracked file")
		}
	}}
	rs, err := serve(t, s, req(1, "initialize", map[string]any{}),
		hoverReq(2, "file:///r/blank.go", 0), hoverReq(3, "file:///r/new.go", 0), hoverReq(4, "untitled:Untitled-1", 0),
		req(5, "shutdown", nil), note("exit", nil))
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []int{2, 3, 4} {
		if r := byID(rs, id); string(r.Result) != "null" || r.Error != nil {
			t.Errorf("request %d: result %q error %v, want null", id, r.Result, r.Error)
		}
	}
	if !strings.Contains(logs.String(), "untracked file") {
		t.Errorf("failure should be logged, got %q", logs.String())
	}
}

func TestProtocolErrors(t *testing.T) {
	s := &Server{Hover: func(context.Context, string, int) (string, error) { return "x", nil }}
	rs, err := serve(t, s,
		hoverReq(1, "file:///a.go", 0), // before initialize
		req(2, "initialize", map[string]any{}),
		req(3, "workspace/symbol", map[string]any{}),
		note("workspace/unknown", nil), // notifications of unknown methods are ignored
		req(4, "textDocument/hover", map[string]any{"position": map[string]any{"line": 1}}),
		req(5, "textDocument/hover", "not an object"),
		req(6, "shutdown", nil),
		hoverReq(7, "file:///a.go", 0), // after shutdown
		note("exit", nil))
	if err != nil {
		t.Fatal(err)
	}
	want := map[int]int{1: codeNotInitialized, 3: codeMethodNotFound, 4: codeInvalidParams, 5: codeInvalidParams, 7: codeInvalidRequest}
	for id, code := range want {
		if e := byID(rs, id).Error; e == nil || e.Code != code {
			t.Errorf("request %d: error = %+v, want code %d", id, e, code)
		}
	}
	if len(rs) != 7 {
		t.Errorf("got %d replies, want one per request (7)", len(rs))
	}
}

func TestExitWithoutShutdownIsAnError(t *testing.T) {
	_, err := serve(t, &Server{}, req(1, "initialize", map[string]any{}), note("exit", nil))
	if err == nil {
		t.Error("exit before shutdown should fail")
	}
	if _, err := serve(t, &Server{}, req(1, "initialize", map[string]any{})); err != nil {
		t.Errorf("end of input is a clean stop, got %v", err)
	}
}

func TestMalformedFrames(t *testing.T) {
	rs, err := serve(t, &Server{}, "Content-Length: 5\r\n\r\n{bad}", req(1, "initialize", map[string]any{}))
	if err != nil {
		t.Fatal(err)
	}
	if e := rs[0].Error; e == nil || e.Code != codeParseError || string(rs[0].ID) != "null" {
		t.Errorf("bad JSON reply = %+v", rs[0])
	}
	if byID(rs, 1).Error != nil {
		t.Error("the server should keep going after a bad JSON body")
	}
	for name, in := range map[string]string{
		"no length":        "Content-Type: x\r\n\r\n{}",
		"huge":             fmt.Sprintf("Content-Length: %d\r\n\r\n", maxBody+1),
		"negative":         "Content-Length: -4\r\n\r\n",
		"short body":       "Content-Length: 50\r\n\r\n{}",
		"header not colon": "garbage\r\n\r\n",
	} {
		rs, err := serve(t, &Server{}, in)
		if err == nil {
			t.Errorf("%s: want a fatal error", name)
		}
		if len(rs) != 1 || rs[0].Error == nil || rs[0].Error.Code != codeParseError {
			t.Errorf("%s: replies = %+v", name, rs)
		}
	}
}

func TestCancelRequestStopsARunningHover(t *testing.T) {
	started := make(chan struct{})
	s := &Server{Hover: func(ctx context.Context, _ string, _ int) (string, error) {
		close(started)
		<-ctx.Done()
		return "", ctx.Err()
	}}
	pr, pw := io.Pipe()
	var out bytes.Buffer
	var mu sync.Mutex
	done := make(chan error, 1)
	go func() { done <- s.Serve(context.Background(), pr, &lockedWriter{w: &out, mu: &mu}) }()
	write := func(m string) {
		if _, err := io.WriteString(pw, m); err != nil {
			t.Error(err)
		}
	}
	write(req(1, "initialize", map[string]any{}))
	write(hoverReq(2, "file:///a.go", 0))
	<-started
	write(note("$/cancelRequest", map[string]any{"id": 2}))
	write(req(3, "shutdown", nil))
	write(note("exit", nil))
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("server did not stop")
	}
	mu.Lock()
	rs := parseReplies(t, out.Bytes())
	mu.Unlock()
	if e := byID(rs, 2).Error; e == nil || e.Code != codeRequestCancelled {
		t.Errorf("cancelled hover reply = %+v", byID(rs, 2))
	}
}

type lockedWriter struct {
	w  io.Writer
	mu *sync.Mutex
}

func (l *lockedWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(p)
}

func TestSlowHoverTimesOutToNull(t *testing.T) {
	s := &Server{Timeout: 20 * time.Millisecond, Hover: func(ctx context.Context, _ string, _ int) (string, error) {
		<-ctx.Done()
		return "", ctx.Err()
	}}
	rs, err := serve(t, s, req(1, "initialize", map[string]any{}), hoverReq(2, "file:///a.go", 0), req(3, "shutdown", nil))
	if err != nil {
		t.Fatal(err)
	}
	if r := byID(rs, 2); string(r.Result) != "null" || r.Error != nil {
		t.Errorf("timed out hover = %+v", r)
	}
}

func TestPathFromURI(t *testing.T) {
	cases := []struct{ uri, goos, want string }{
		{"file:///home/me/a%20b.go", "linux", "/home/me/a b.go"},
		{"file://localhost/home/me/a.go", "darwin", "/home/me/a.go"},
		{"file:///c%3A/Users/me/a.go", "windows", `c:\Users\me\a.go`},
		{"file:///C:/Users/me/a.go", "windows", `C:\Users\me\a.go`},
		{"file://server/share/dir/a.go", "windows", `\\server\share\dir\a.go`},
	}
	for _, c := range cases {
		got, err := PathFromURI(c.uri, c.goos)
		if err != nil || got != c.want {
			t.Errorf("PathFromURI(%q, %s) = %q, %v; want %q", c.uri, c.goos, got, err, c.want)
		}
	}
	for _, bad := range []string{"untitled:Untitled-1", "https://example.test/a.go", "file://server/share/a.go", "::bad::"} {
		if p, err := PathFromURI(bad, "linux"); err == nil {
			t.Errorf("PathFromURI(%q) = %q, want an error", bad, p)
		}
	}
}
