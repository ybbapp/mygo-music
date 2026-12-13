package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"
)

// Bridge serves a client, as a coding agent on stdio, with the tools and
// prompts of a server it describes itself, and calls the tools on the server
// Dial reaches: an app that may not be running, which Launch starts once a
// tool is called. Starting a session, listing tools and filling in prompts
// start nothing.
type Bridge struct {
	// Dial connects to the server, or fails at once if nothing listens.
	Dial func() (io.ReadWriteCloser, error)
	// Launch starts the server, which may take a while to listen.
	Launch func() error
	// Wait is how long a call waits for a server launched to listen.
	Wait time.Duration
	// Unreachable says why a call failed, when the server launched never
	// listened.
	Unreachable string

	connMu sync.Mutex // held while connecting

	mu     sync.Mutex
	up     *Client
	client Implementation // who the bridge's client said it is
}

// Serve serves the client of rw until it ends: srv says what the server has,
// and the bridge calls its tools.
func (b *Bridge) Serve(ctx context.Context, srv Server, rw io.ReadWriter) error {
	srv.Call = b.call
	opened := srv.Opened
	srv.Opened = func(s *Session) {
		b.mu.Lock()
		b.client = s.Client
		b.mu.Unlock()
		// Already running, the server hears of the client at once.
		go b.upstream(ctx, false)
		if opened != nil {
			opened(s)
		}
	}
	defer b.close()
	return srv.Serve(ctx, rw)
}

func (b *Bridge) call(ctx context.Context, _ *Session, name string, args json.RawMessage) (*ToolResult, error) {
	c, err := b.upstream(ctx, true)
	if err != nil {
		return nil, err
	}
	r, err := c.CallTool(ctx, name, args)
	if errors.Is(err, errUnsent) {
		// The app quit since the last call, before the bridge heard: this
		// one never reached it, and goes to the app as it is now.
		if c, err = b.upstream(ctx, true); err != nil {
			return nil, err
		}
		r, err = c.CallTool(ctx, name, args)
	}
	if errors.Is(err, ErrClosed) {
		return nil, errors.New("the app closed before it answered")
	}
	return r, err
}

// upstream is the session with the server, connected anew if there's none,
// and launching the server if nothing listens, when launch says to.
func (b *Bridge) upstream(ctx context.Context, launch bool) (*Client, error) {
	b.connMu.Lock()
	defer b.connMu.Unlock()
	if c := b.current(); c != nil {
		return c, nil
	}
	conn, err := b.Dial()
	if err != nil {
		if !launch || b.Launch == nil {
			return nil, err
		}
		if err := b.Launch(); err != nil {
			return nil, fmt.Errorf("couldn't start the app: %w", err)
		}
		deadline := time.Now().Add(b.Wait)
		for delay := 50 * time.Millisecond; ; delay = min(2*delay, 500*time.Millisecond) {
			if conn, err = b.Dial(); err == nil {
				break
			}
			if time.Now().After(deadline) {
				if b.Unreachable != "" {
					return nil, errors.New(b.Unreachable)
				}
				return nil, err
			}
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(delay):
			}
		}
	}
	b.mu.Lock()
	who := b.client
	b.mu.Unlock()
	c, err := Connect(ctx, conn, who)
	if err != nil {
		conn.Close()
		return nil, err
	}
	b.mu.Lock()
	b.up = c
	b.mu.Unlock()
	return c, nil
}

// current is the session with the server, if it's still on.
func (b *Bridge) current() *Client {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.up == nil {
		return nil
	}
	select {
	case <-b.up.Done():
		b.up.Close()
		b.up = nil
		return nil
	default:
		return b.up
	}
}

func (b *Bridge) close() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.up != nil {
		b.up.Close()
		b.up = nil
	}
}
