package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"runtime/debug"
	"sync"
)

// Server serves tools and prompts to the clients of its streams, a session
// for each. Its fields are set before serving, and not changed after.
type Server struct {
	Info Implementation
	// Instructions tell a client's model how to use the server.
	Instructions string
	Tools        []Tool
	Prompts      []Prompt

	// Call runs a tool the server has, on a goroutine of its own. An error
	// is the tool's, which the model sees; ctx ends as the client cancels
	// the call or goes.
	Call func(ctx context.Context, s *Session, name string, args json.RawMessage) (*ToolResult, error)
	// GetPrompt fills in a prompt the server has.
	GetPrompt func(name string, args map[string]string) (*PromptResult, error)

	// Opened, if set, hears that a client said who it is, and Closed that a
	// session it opened ended.
	Opened, Closed func(s *Session)
}

// Session is a client's, from its stream's start to its end.
type Session struct {
	// Client and Protocol are who the client said it is and the version
	// agreed on, set once it does, before Opened.
	Client   Implementation
	Protocol string
	// Value is the server's, to keep what it wants with the session.
	Value any

	out     io.Writer
	writeMu sync.Mutex

	mu       sync.Mutex
	inflight map[string]context.CancelFunc // the calls running, by request ID
}

// Serve serves the client of a stream until it ends, or ctx does.
func (srv *Server) Serve(ctx context.Context, rw io.ReadWriter) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	s := &Session{out: rw, inflight: map[string]context.CancelFunc{}}
	var calls sync.WaitGroup
	defer func() {
		cancel()
		calls.Wait()
		if s.Protocol != "" && srv.Closed != nil {
			srv.Closed(s)
		}
	}()
	in := bufio.NewReaderSize(rw, 64<<10)
	for {
		line, err := in.ReadBytes('\n')
		if line = bytes.TrimSpace(line); len(line) > 0 {
			srv.handle(ctx, s, line, &calls)
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}
}

func (srv *Server) handle(ctx context.Context, s *Session, line []byte, calls *sync.WaitGroup) {
	var m message
	if err := json.Unmarshal(line, &m); err != nil {
		s.reply(json.RawMessage("null"), nil, &Error{Code: codeParse, Message: "Parse error: " + err.Error()})
		return
	}
	switch {
	case m.isNotification():
		srv.notified(s, &m)
	case m.isRequest():
		if m.Method == "tools/call" {
			calls.Add(1)
			go func() {
				defer calls.Done()
				srv.call(ctx, s, &m)
			}()
			return
		}
		result, rpcErr := srv.answer(s, &m)
		s.reply(m.ID, result, rpcErr)
	case len(m.ID) > 0 && m.Method == "" && m.Result == nil && m.Error == nil:
		s.reply(m.ID, nil, &Error{Code: codeInvalidRequest, Message: "Invalid request"})
	}
	// Responses: the server asks nothing of its clients.
}

// answer answers a request other than a tool's call, at once.
func (srv *Server) answer(s *Session, m *message) (any, *Error) {
	switch m.Method {
	case "initialize":
		var p initializeParams
		if err := json.Unmarshal(orEmpty(m.Params), &p); err != nil {
			return nil, invalidParams(err)
		}
		opening := s.Protocol == ""
		s.Client, s.Protocol = p.ClientInfo, negotiate(p.ProtocolVersion)
		if opening && srv.Opened != nil {
			srv.Opened(s)
		}
		caps := map[string]any{"tools": map[string]any{}}
		if len(srv.Prompts) > 0 {
			caps["prompts"] = map[string]any{}
		}
		return initializeResult{ProtocolVersion: s.Protocol, Capabilities: caps, ServerInfo: srv.Info, Instructions: srv.Instructions}, nil
	case "ping":
		return struct{}{}, nil
	case "tools/list":
		tools := srv.Tools
		if tools == nil {
			tools = []Tool{}
		}
		return map[string]any{"tools": tools}, nil
	case "prompts/list":
		prompts := srv.Prompts
		if prompts == nil {
			prompts = []Prompt{}
		}
		return map[string]any{"prompts": prompts}, nil
	case "prompts/get":
		var p getPromptParams
		if err := json.Unmarshal(orEmpty(m.Params), &p); err != nil {
			return nil, invalidParams(err)
		}
		if !srv.hasPrompt(p.Name) || srv.GetPrompt == nil {
			return nil, &Error{Code: codeInvalidParams, Message: "Unknown prompt: " + p.Name}
		}
		r, err := srv.GetPrompt(p.Name, p.Arguments)
		if err != nil {
			return nil, &Error{Code: codeInvalidParams, Message: err.Error()}
		}
		return r, nil
	}
	return nil, &Error{Code: codeMethodNotFound, Message: "Method not found: " + m.Method}
}

// call runs a tool, and answers what it said.
func (srv *Server) call(ctx context.Context, s *Session, m *message) {
	var p callParams
	if err := json.Unmarshal(orEmpty(m.Params), &p); err != nil {
		s.reply(m.ID, nil, invalidParams(err))
		return
	}
	if !srv.hasTool(p.Name) || srv.Call == nil {
		s.reply(m.ID, nil, &Error{Code: codeInvalidParams, Message: "Unknown tool: " + p.Name})
		return
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	key := string(m.ID)
	s.mu.Lock()
	s.inflight[key] = cancel
	s.mu.Unlock()

	args := p.Arguments
	if len(args) == 0 || string(args) == "null" {
		args = json.RawMessage("{}")
	}
	r, err := srv.safeCall(ctx, s, p.Name, args)
	s.mu.Lock()
	_, still := s.inflight[key]
	delete(s.inflight, key)
	s.mu.Unlock()
	if !still {
		return // the client cancelled it, and wants no answer
	}
	if err != nil {
		r = &ToolResult{Content: []Content{Text(err.Error())}, IsError: true}
	}
	if r == nil {
		r = &ToolResult{}
	}
	if r.Content == nil {
		r.Content = []Content{}
	}
	s.reply(m.ID, r, nil)
}

// safeCall runs a tool, saying a panic of it as its error rather than going
// down with it.
func (srv *Server) safeCall(ctx context.Context, s *Session, name string, args json.RawMessage) (r *ToolResult, err error) {
	defer func() {
		if v := recover(); v != nil {
			log.Printf("mcp: tool %s panicked: %v\n%s", name, v, debug.Stack())
			r, err = nil, fmt.Errorf("%s failed unexpectedly: %v", name, v)
		}
	}()
	return srv.Call(ctx, s, name, args)
}

// notified hears a notification.
func (srv *Server) notified(s *Session, m *message) {
	if m.Method != "notifications/cancelled" {
		return
	}
	var p cancelledParams
	if json.Unmarshal(orEmpty(m.Params), &p) != nil {
		return
	}
	s.mu.Lock()
	cancel := s.inflight[string(p.RequestID)]
	delete(s.inflight, string(p.RequestID))
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (srv *Server) hasTool(name string) bool {
	for _, t := range srv.Tools {
		if t.Name == name {
			return true
		}
	}
	return false
}

func (srv *Server) hasPrompt(name string) bool {
	for _, p := range srv.Prompts {
		if p.Name == name {
			return true
		}
	}
	return false
}

// reply writes the response to the request id.
func (s *Session) reply(id json.RawMessage, result any, rpcErr *Error) {
	m := message{JSONRPC: "2.0", ID: id, Error: rpcErr}
	if rpcErr == nil {
		b, err := json.Marshal(result)
		if err != nil {
			m.Error = &Error{Code: codeInternal, Message: err.Error()}
		} else {
			m.Result = b
		}
	}
	s.write(&m)
}

// write sends a message, whole, on its line.
func (s *Session) write(m *message) {
	b, err := json.Marshal(m)
	if err != nil {
		log.Printf("mcp: %v", err)
		return
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	s.out.Write(append(b, '\n'))
}

func invalidParams(err error) *Error {
	return &Error{Code: codeInvalidParams, Message: "Invalid params: " + err.Error()}
}

func orEmpty(params json.RawMessage) json.RawMessage {
	if len(params) == 0 || string(params) == "null" {
		return json.RawMessage("{}")
	}
	return params
}
