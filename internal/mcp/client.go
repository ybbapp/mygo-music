package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"sync"
)

// ErrClosed says the server went before it answered.
var ErrClosed = errors.New("mcp: the server closed the connection")

// errUnsent says the server went before it was asked anything, which is safe
// to ask again.
var errUnsent = fmt.Errorf("%w before the request was sent", ErrClosed)

// Client is a session with a server over a stream, to call its tools.
type Client struct {
	// Server is who the server said it is.
	Server Implementation

	conn    io.ReadWriteCloser
	writeMu sync.Mutex

	mu      sync.Mutex
	next    int
	pending map[string]chan *message
	done    chan struct{}
	once    sync.Once
}

// Connect opens a session over conn, introducing the client as who.
func Connect(ctx context.Context, conn io.ReadWriteCloser, who Implementation) (*Client, error) {
	c := &Client{conn: conn, pending: map[string]chan *message{}, done: make(chan struct{})}
	go c.read()
	var r initializeResult
	err := c.request(ctx, "initialize", initializeParams{ProtocolVersion: Versions[0], ClientInfo: who, Capabilities: map[string]any{}}, &r)
	if err != nil {
		c.Close()
		return nil, err
	}
	c.Server = r.ServerInfo
	c.notify("notifications/initialized", nil)
	return c, nil
}

// CallTool calls the server's tool name with args, an object of JSON.
func (c *Client) CallTool(ctx context.Context, name string, args json.RawMessage) (*ToolResult, error) {
	var r ToolResult
	if err := c.request(ctx, "tools/call", callParams{Name: name, Arguments: args}, &r); err != nil {
		return nil, err
	}
	return &r, nil
}

// Done is closed once the session ends.
func (c *Client) Done() <-chan struct{} { return c.done }

// Close ends the session.
func (c *Client) Close() error {
	c.end()
	return c.conn.Close()
}

func (c *Client) end() { c.once.Do(func() { close(c.done) }) }

// request asks the server something, and waits for its answer into result.
func (c *Client) request(ctx context.Context, method string, params, result any) error {
	b, err := json.Marshal(params)
	if err != nil {
		return err
	}
	ch := make(chan *message, 1)
	c.mu.Lock()
	c.next++
	id := json.RawMessage(strconv.Itoa(c.next))
	c.pending[string(id)] = ch
	c.mu.Unlock()
	forget := func() {
		c.mu.Lock()
		delete(c.pending, string(id))
		c.mu.Unlock()
	}
	if err := c.write(&message{JSONRPC: "2.0", ID: id, Method: method, Params: b}); err != nil {
		forget()
		c.end()
		return errUnsent
	}
	select {
	case m := <-ch:
		if m.Error != nil {
			return m.Error
		}
		return json.Unmarshal(orEmpty(m.Result), result)
	case <-ctx.Done():
		forget()
		c.notify("notifications/cancelled", cancelledParams{RequestID: id, Reason: context.Cause(ctx).Error()})
		return ctx.Err()
	case <-c.done:
		forget()
		return ErrClosed
	}
}

func (c *Client) notify(method string, params any) {
	var b json.RawMessage
	if params != nil {
		b, _ = json.Marshal(params)
	}
	c.write(&message{JSONRPC: "2.0", Method: method, Params: b})
}

func (c *Client) write(m *message) error {
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	_, err = c.conn.Write(append(b, '\n'))
	return err
}

// read hands each answer to the request it's of, until the stream ends.
func (c *Client) read() {
	defer c.end()
	in := bufio.NewReaderSize(c.conn, 64<<10)
	for {
		line, err := in.ReadBytes('\n')
		if line = bytes.TrimSpace(line); len(line) > 0 {
			var m message
			if json.Unmarshal(line, &m) == nil && m.Method == "" && len(m.ID) > 0 {
				c.mu.Lock()
				ch := c.pending[string(m.ID)]
				delete(c.pending, string(m.ID))
				c.mu.Unlock()
				if ch != nil {
					ch <- &m
				}
			}
		}
		if err != nil {
			return
		}
	}
}
