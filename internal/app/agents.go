package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"mygo-music/internal/mcp"
	"mygo-music/internal/music"
)

// Coding agents, as Claude Code, Codex or Cursor, use the app over MCP: each
// starts the app's executable as `<app> mcp`, which serves it on stdio
// (ServeMCP), and passes its tool calls on to the app over a socket of the
// listener's own, starting the app if it isn't running. The app serves each
// connection a session of its own (agentServer), and the settings show who's
// connected and what they did.

// agentState is what the app keeps of coding agents. Main thread only.
type agentState struct {
	ln       net.Listener
	sessions []*mcp.Session
	activity []agentActivity        // the latest first
	tracks   map[string]music.Track // the songs agents were told of, to play by ref
	rev      *ui.Signal[int]        // bumped as sessions and activity change
}

// agentActivity is something an agent did.
type agentActivity struct {
	who, what string
	at        time.Time
}

// agentActivityKept is how much of what agents did the settings show.
const agentActivityKept = 5

// agentServer is the app's MCP server, of the tools agents call.
func (a *app) agentServer() *mcp.Server {
	srv := agentServerDesc()
	srv.Call = a.agentCall
	srv.Opened = func(s *mcp.Session) {
		a.post(func() {
			a.agents.sessions = append(a.agents.sessions, s)
			bump(a.agents.rev)
		})
	}
	srv.Closed = func(s *mcp.Session) {
		a.post(func() {
			a.agents.sessions = slices.DeleteFunc(slices.Clone(a.agents.sessions), func(x *mcp.Session) bool { return x == s })
			bump(a.agents.rev)
		})
	}
	return &srv
}

// startAgents listens for agents' bridges, on a socket only the listener can
// reach. Off in the settings, it still listens, for an agent to hear why it
// can't do anything.
func (a *app) startAgents() {
	path := agentSocket()
	// Left over from a run that crashed: only one instance runs.
	os.Remove(path)
	ln, err := net.Listen("unix", path)
	if err != nil {
		log.Printf("agents: listening on %s: %v", path, err)
		return
	}
	os.Chmod(path, 0o600)
	a.agents.ln = ln
	srv := a.agentServer()
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				srv.Serve(context.Background(), conn)
			}()
		}
	}()
}

// stopAgents stops listening, as the app quits.
func (a *app) stopAgents() {
	if a.agents.ln != nil {
		a.agents.ln.Close()
		a.agents.ln = nil
	}
}

// agentDid tells the listener what an agent did: in a toast, and in the
// settings. Main thread.
func (a *app) agentDid(who, what string) {
	a.agents.activity = append([]agentActivity{{who, what, time.Now()}}, a.agents.activity...)
	if len(a.agents.activity) > agentActivityKept {
		a.agents.activity = a.agents.activity[:agentActivityKept]
	}
	bump(a.agents.rev)
	a.toast.Set(Tf("%s: %s", who, what))
}

// agentName is what the listener knows an agent as, by what its client says
// it is.
func agentName(c mcp.Implementation) string {
	n := strings.ToLower(c.Name + " " + c.Title)
	switch {
	case strings.Contains(n, "claude-code") || strings.Contains(n, "claude code"):
		return "Claude Code"
	case strings.Contains(n, "claude"):
		return "Claude"
	case strings.Contains(n, "codex"):
		return "Codex"
	case strings.Contains(n, "cursor"):
		return "Cursor"
	case strings.Contains(n, "visual studio code") || strings.Contains(n, "vscode"):
		return "VS Code"
	case strings.Contains(n, "gemini"):
		return "Gemini CLI"
	case strings.Contains(n, "windsurf"):
		return "Windsurf"
	case strings.Contains(n, "zed"):
		return "Zed"
	case strings.Contains(n, "opencode"):
		return "opencode"
	case strings.Contains(n, "goose"):
		return "Goose"
	case strings.Contains(n, "cline"):
		return "Cline"
	case strings.Contains(n, "amp"):
		return "Amp"
	}
	switch {
	case c.Title != "":
		return c.Title
	case c.Name != "":
		return c.Name
	}
	return T("An agent")
}

// agentSocket is where the app listens for agents: in its data, or for a path
// too long for a socket, the system's temporary folder, which is the
// listener's own on macOS and Windows.
func agentSocket() string {
	dir := userDataDir("")
	path := filepath.Join(dir, "agents.sock")
	if len(path) < 100 {
		return path
	}
	sum := sha256.Sum256([]byte(dir))
	return filepath.Join(os.TempDir(), "mygo-music-"+hex.EncodeToString(sum[:6])+".sock")
}

// agentCommand is how an agent starts the bridge: the app's executable, with
// mcp. An AppImage runs from a folder of its own each time, so it's the
// AppImage's own path.
func agentCommand() (string, []string) {
	exe := os.Getenv("APPIMAGE")
	if exe == "" {
		var err error
		if exe, err = os.Executable(); err == nil {
			if real, err := filepath.EvalSymlinks(exe); err == nil {
				exe = real
			}
		}
	}
	return exe, []string{"mcp"}
}

// ServeMCP serves a coding agent on stdin and stdout, as `<app> mcp`: the
// agent's tool calls go on to the app, which starts if it isn't running.
func ServeMCP() error {
	log.SetPrefix("mygo-music mcp: ")
	if fi, err := os.Stdin.Stat(); err == nil && fi.Mode()&os.ModeCharDevice != 0 {
		exe, args := agentCommand()
		fmt.Fprintf(os.Stderr, "This is MyGo Music's MCP server, for coding agents: it speaks MCP on stdin and stdout.\nAdd it to an agent rather than running it here, as with:\n\n  claude mcp add mygo-music -- %s\n\n", shellQuote(exe, args))
	}
	b := &mcp.Bridge{
		Dial: func() (io.ReadWriteCloser, error) {
			return net.DialTimeout("unix", agentSocket(), 2*time.Second)
		},
		Launch:      launchApp,
		Wait:        30 * time.Second,
		Unreachable: "Couldn't reach MyGo Music. Open it, and check that it's up to date.",
	}
	return b.Serve(context.Background(), agentServerDesc(), struct {
		io.Reader
		io.Writer
	}{os.Stdin, os.Stdout})
}

// launchApp starts the app for an agent, in the background: on macOS from its
// bundle, without taking the user away from what they're doing.
func launchApp() error {
	exe, _ := agentCommand()
	if runtime.GOOS == "darwin" {
		if bundle := appBundle(exe); bundle != "" {
			return startDetached("open", "-g", bundle)
		}
	}
	return startDetached(exe)
}

// appBundle is the .app an executable is in, or "".
func appBundle(exe string) string {
	for dir := filepath.Dir(exe); dir != filepath.Dir(dir); dir = filepath.Dir(dir) {
		if strings.HasSuffix(dir, ".app") {
			return dir
		}
	}
	return ""
}

// shellQuote writes a command for a shell to run: POSIX's quoting, or on
// Windows, the double quotes of its shells.
func shellQuote(exe string, args []string) string {
	parts := make([]string, 0, len(args)+1)
	for _, s := range append([]string{exe}, args...) {
		switch {
		case s != "" && !strings.ContainsAny(s, " \t\n'\"\\$`!*?&;|<>(){}[]#~"):
			parts = append(parts, s)
		case runtime.GOOS == "windows":
			parts = append(parts, `"`+s+`"`)
		default:
			parts = append(parts, "'"+strings.ReplaceAll(s, "'", `'\''`)+"'")
		}
	}
	return strings.Join(parts, " ")
}
