package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// peer is the client's end of a stream a server serves, speaking raw lines.
type peer struct {
	t   *testing.T
	w   io.WriteCloser
	in  *bufio.Reader
	end chan error
}

// serve runs serve on a stream, and returns its client's end.
func serve(t *testing.T, serve func(rw io.ReadWriter) error) *peer {
	t.Helper()
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	p := &peer{t: t, w: inW, in: bufio.NewReader(outR), end: make(chan error, 1)}
	go func() {
		p.end <- serve(struct {
			io.Reader
			io.Writer
		}{inR, outW})
		outW.Close()
	}()
	t.Cleanup(func() { inW.Close() })
	return p
}

func (p *peer) send(line string) {
	p.t.Helper()
	if _, err := io.WriteString(p.w, line+"\n"); err != nil {
		p.t.Fatal(err)
	}
}

// recv returns the next message the server sends.
func (p *peer) recv() map[string]any {
	p.t.Helper()
	got := make(chan string, 1)
	go func() {
		line, _ := p.in.ReadString('\n')
		got <- line
	}()
	select {
	case line := <-got:
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			p.t.Fatalf("not JSON: %q", line)
		}
		return m
	case <-time.After(5 * time.Second):
		p.t.Fatal("the server said nothing")
		return nil
	}
}

// ask sends a request and returns its response.
func (p *peer) ask(line string) map[string]any {
	p.t.Helper()
	p.send(line)
	return p.recv()
}

func (p *peer) initialize(name string) map[string]any {
	p.t.Helper()
	return p.ask(`{"jsonrpc":"2.0","id":0,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"` + name + `","version":"1.0"}}}`)
}

func text(t *testing.T, m map[string]any) string {
	t.Helper()
	r, ok := m["result"].(map[string]any)
	if !ok {
		t.Fatalf("no result in %v", m)
	}
	var out []string
	for _, c := range r["content"].([]any) {
		out = append(out, c.(map[string]any)["text"].(string))
	}
	return strings.Join(out, "\n")
}

var echoTool = Tool{Name: "echo", Description: "Says its text back", InputSchema: json.RawMessage(`{"type":"object"}`)}

// echoServer echoes the text it's given, and who asked.
func echoServer() *Server {
	return &Server{
		Info:  Implementation{Name: "test", Version: "1"},
		Tools: []Tool{echoTool},
		Call: func(ctx context.Context, s *Session, name string, args json.RawMessage) (*ToolResult, error) {
			var a struct{ Text string }
			json.Unmarshal(args, &a)
			if a.Text == "fail" {
				return nil, errors.New("it failed")
			}
			return &ToolResult{Content: []Content{Text(s.Client.Name + ": " + a.Text)}}, nil
		},
	}
}

// A client agrees on the version it asks for if the server speaks it, and on
// the latest if not; requests the server doesn't know get an error, and
// notifications nothing.
func TestInitializeNegotiates(t *testing.T) {
	srv := echoServer()
	p := serve(t, func(rw io.ReadWriter) error { return srv.Serve(context.Background(), rw) })
	r := p.initialize("agent")["result"].(map[string]any)
	if r["protocolVersion"] != "2025-06-18" {
		t.Errorf("agreed on %v", r["protocolVersion"])
	}
	p.send(`{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	m := p.ask(`{"jsonrpc":"2.0","id":"x","method":"resources/list"}`)
	if m["id"] != "x" || m["error"].(map[string]any)["code"].(float64) != codeMethodNotFound {
		t.Errorf("unknown method answered %v", m)
	}
	r = p.ask(`{"jsonrpc":"2.0","id":2,"method":"initialize","params":{"protocolVersion":"2099-01-01","clientInfo":{"name":"future"}}}`)["result"].(map[string]any)
	if r["protocolVersion"] != Versions[0] {
		t.Errorf("a version from the future agreed on %v", r["protocolVersion"])
	}
}

// A tool's error is the tool's result, for the model to read; an unknown
// tool is the request's error; garbage gets a parse error.
func TestToolErrors(t *testing.T) {
	srv := echoServer()
	p := serve(t, func(rw io.ReadWriter) error { return srv.Serve(context.Background(), rw) })
	p.initialize("agent")
	m := p.ask(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"echo","arguments":{"text":"fail"}}}`)
	if text(t, m) != "it failed" || m["result"].(map[string]any)["isError"] != true {
		t.Errorf("a failing tool answered %v", m)
	}
	m = p.ask(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"nope"}}`)
	if m["error"] == nil {
		t.Errorf("an unknown tool answered %v", m)
	}
	m = p.ask(`{"jsonrpc":"2.0",`)
	if m["error"].(map[string]any)["code"].(float64) != codeParse {
		t.Errorf("garbage answered %v", m)
	}
}

// A call the client cancels stops, and isn't answered.
func TestCancelCall(t *testing.T) {
	started := make(chan struct{})
	srv := echoServer()
	srv.Call = func(ctx context.Context, s *Session, name string, args json.RawMessage) (*ToolResult, error) {
		close(started)
		<-ctx.Done()
		return nil, ctx.Err()
	}
	p := serve(t, func(rw io.ReadWriter) error { return srv.Serve(context.Background(), rw) })
	p.initialize("agent")
	p.send(`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"echo"}}`)
	<-started
	p.send(`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":7}}`)
	if m := p.ask(`{"jsonrpc":"2.0","id":8,"method":"ping"}`); m["id"].(float64) != 8 {
		t.Errorf("after cancelling, the next answer was %v", m)
	}
}

// app is a server the bridge can launch: Dial fails until it's launched,
// and each launch is a new run of it, until it quits.
type app struct {
	srv      *Server
	launches atomic.Int32
	mu       sync.Mutex
	running  bool
	conns    []net.Conn
	clients  []string // who connected to it
}

func (a *app) dial() (io.ReadWriteCloser, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.running {
		return nil, errors.New("connection refused")
	}
	near, far := net.Pipe()
	a.conns = append(a.conns, far)
	srv := *a.srv
	srv.Opened = func(s *Session) {
		a.mu.Lock()
		a.clients = append(a.clients, s.Client.Name)
		a.mu.Unlock()
	}
	go srv.Serve(context.Background(), far)
	return near, nil
}

func (a *app) launch() error {
	a.launches.Add(1)
	a.mu.Lock()
	a.running = true
	a.mu.Unlock()
	return nil
}

func (a *app) quit() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.running = false
	for _, c := range a.conns {
		c.Close()
	}
	a.conns = nil
}

func bridged(t *testing.T, a *app) *peer {
	b := &Bridge{Dial: a.dial, Launch: a.launch, Wait: 5 * time.Second}
	desc := *a.srv
	desc.Call = nil
	return serve(t, func(rw io.ReadWriter) error { return b.Serve(context.Background(), desc, rw) })
}

// An agent starts a session and lists the tools without the app starting;
// its first call starts the app, which hears who the agent is; once the app
// quits, the next call starts it again. That call used to fail, saying the app
// closed before it answered, when the bridge hadn't yet heard it quit.
func TestBridgeLaunchesOnCall(t *testing.T) {
	a := &app{srv: echoServer()}
	p := bridged(t, a)
	p.initialize("claude-code")
	tools := p.ask(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)["result"].(map[string]any)["tools"].([]any)
	if len(tools) != 1 || a.launches.Load() != 0 {
		t.Fatalf("listed %d tools, launching the app %d times", len(tools), a.launches.Load())
	}
	m := p.ask(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"echo","arguments":{"text":"hi"}}}`)
	if got := text(t, m); got != "claude-code: hi" {
		t.Errorf("the call answered %q", got)
	}
	if m["id"].(float64) != 2 {
		t.Errorf("answered with id %v", m["id"])
	}
	m = p.ask(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"echo","arguments":{"text":"again"}}}`)
	if text(t, m) != "claude-code: again" || a.launches.Load() != 1 {
		t.Errorf("a second call answered %v, after %d launches", m, a.launches.Load())
	}
	a.quit()
	m = p.ask(`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"echo","arguments":{"text":"back"}}}`)
	if text(t, m) != "claude-code: back" || a.launches.Load() != 2 {
		t.Errorf("after the app quit, a call answered %v, after %d launches", m, a.launches.Load())
	}
}

// With the app running already, the bridge connects as the agent starts its
// session, for the app to show it, launching nothing.
func TestBridgeConnectsToRunningApp(t *testing.T) {
	a := &app{srv: echoServer(), running: true}
	p := bridged(t, a)
	p.initialize("codex")
	m := p.ask(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"echo","arguments":{"text":"hi"}}}`)
	if text(t, m) != "codex: hi" || a.launches.Load() != 0 {
		t.Fatalf("answered %v after %d launches", m, a.launches.Load())
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.clients) != 1 {
		t.Errorf("the app had sessions from %v", a.clients)
	}
}

// A call that can't reach the app says why, as the tool's error.
func TestBridgeUnreachable(t *testing.T) {
	b := &Bridge{
		Dial:        func() (io.ReadWriteCloser, error) { return nil, errors.New("refused") },
		Launch:      func() error { return nil },
		Unreachable: "Couldn't reach the app",
	}
	srv := echoServer()
	p := serve(t, func(rw io.ReadWriter) error { return b.Serve(context.Background(), *srv, rw) })
	p.initialize("agent")
	m := p.ask(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"echo"}}`)
	if text(t, m) != "Couldn't reach the app" {
		t.Errorf("answered %v", m)
	}
}
