package app

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
)

// Adding MyGo Music to coding agents, from the settings: through the agent's
// own command for those that have one, Claude Code's and Codex's, and its
// install link for editors, Cursor's and VS Code's, which ask the user there.
// Whether an agent has it already, the settings read from its configuration.

// agentServerName is what agents call the server.
const agentServerName = "mygo-music"

// agentApp is a coding agent the settings add MyGo Music to.
type agentApp struct {
	id, name string
	// cli is the agent's command that adds servers, if it has one.
	cli string
	// configured reads the agent's configuration in home: the command it
	// starts MyGo Music's server with, if it has it.
	configured func(home string) (string, bool)
	// addArgs are the arguments of cli that add the server of command.
	addArgs func(exe string, args []string) []string
	// removeArgs are those that remove it, to add it anew.
	removeArgs []string
	// link is the agent's link that installs the server, for one without cli.
	link func(exe string, args []string) string
}

var agentApps = []agentApp{
	{
		id: "claude-code", name: "Claude Code", cli: "claude",
		configured: func(home string) (string, bool) {
			dir := os.Getenv("CLAUDE_CONFIG_DIR")
			if dir == "" {
				dir = home
			}
			return jsonServer(filepath.Join(dir, ".claude.json"), "mcpServers")
		},
		addArgs: func(exe string, args []string) []string {
			return append([]string{"mcp", "add", "--scope", "user", agentServerName, "--", exe}, args...)
		},
		removeArgs: []string{"mcp", "remove", "--scope", "user", agentServerName},
	},
	{
		id: "codex", name: "Codex", cli: "codex",
		configured: func(home string) (string, bool) {
			dir := os.Getenv("CODEX_HOME")
			if dir == "" {
				dir = filepath.Join(home, ".codex")
			}
			return tomlServer(filepath.Join(dir, "config.toml"))
		},
		addArgs: func(exe string, args []string) []string {
			return append([]string{"mcp", "add", agentServerName, "--", exe}, args...)
		},
		removeArgs: []string{"mcp", "remove", agentServerName},
	},
	{
		id: "cursor", name: "Cursor",
		configured: func(home string) (string, bool) {
			return jsonServer(filepath.Join(home, ".cursor", "mcp.json"), "mcpServers")
		},
		link: func(exe string, args []string) string {
			config, _ := json.Marshal(map[string]any{"command": exe, "args": args})
			return "cursor://anysphere.cursor-deeplink/mcp/install?name=" + agentServerName + "&config=" + url.QueryEscape(base64.StdEncoding.EncodeToString(config))
		},
	},
	{
		id: "vscode", name: "VS Code",
		configured: func(home string) (string, bool) {
			return jsonServer(vscodeUserDir(home, "mcp.json"), "servers")
		},
		link: func(exe string, args []string) string {
			config, _ := json.Marshal(map[string]any{"name": agentServerName, "command": exe, "args": args})
			return "vscode:mcp/install?" + url.PathEscape(string(config))
		},
	},
}

// vscodeUserDir is a file of VS Code's user settings.
func vscodeUserDir(home, file string) string {
	switch runtime.GOOS {
	case "darwin":
		return filepath.Join(home, "Library", "Application Support", "Code", "User", file)
	case "windows":
		if dir := os.Getenv("APPDATA"); dir != "" {
			return filepath.Join(dir, "Code", "User", file)
		}
	}
	return filepath.Join(home, ".config", "Code", "User", file)
}

// jsonServer finds the server in a JSON configuration's table of servers, and
// the command it runs.
func jsonServer(path, table string) (string, bool) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", false
	}
	var config map[string]json.RawMessage
	if json.Unmarshal(b, &config) != nil {
		return "", false
	}
	var servers map[string]struct {
		Command string `json:"command"`
	}
	if json.Unmarshal(config[table], &servers) != nil {
		return "", false
	}
	s, ok := servers[agentServerName]
	return s.Command, ok
}

var (
	tomlTable   = regexp.MustCompile(`^\s*\[\s*mcp_servers\.(?:"mygo-music"|'mygo-music'|mygo-music)\s*\]\s*(?:#.*)?$`)
	tomlCommand = regexp.MustCompile(`^\s*command\s*=\s*(?:"((?:[^"\\]|\\.)*)"|'([^']*)')`)
)

// tomlServer finds the server in Codex's configuration, and the command it
// runs: its table of the server, read as far as its command.
func tomlServer(path string) (string, bool) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", false
	}
	in := false
	for _, line := range strings.Split(string(b), "\n") {
		line = strings.TrimRight(line, "\r")
		if strings.HasPrefix(strings.TrimSpace(line), "[") {
			if in {
				return "", true
			}
			in = tomlTable.MatchString(line)
			continue
		}
		if m := tomlCommand.FindStringSubmatch(line); in && m != nil {
			if m[2] != "" || m[1] == "" {
				return m[2], true
			}
			var cmd string
			if json.Unmarshal([]byte(`"`+m[1]+`"`), &cmd) != nil {
				return m[1], true
			}
			return cmd, true
		}
	}
	return "", in
}

// agentSetup is how an agent stands with MyGo Music, as the settings show it.
type agentSetup struct {
	known   bool // its configuration was read
	added   bool
	stale   bool // it starts the server from another place, as before the app moved
	working bool // being added
}

// configHome is where agents keep their configuration: tests change it.
var configHome = os.UserHomeDir

// readAgentSetups reads which agents have MyGo Music, off the main thread.
func readAgentSetups(exe string) map[string]agentSetup {
	home, err := configHome()
	out := map[string]agentSetup{}
	for _, ag := range agentApps {
		s := agentSetup{known: true}
		if err == nil {
			var cmd string
			cmd, s.added = ag.configured(home)
			s.stale = s.added && cmd != "" && filepath.Clean(cmd) != filepath.Clean(exe)
		}
		out[ag.id] = s
	}
	return out
}

// errNoCLI says an agent's command isn't on this computer.
var errNoCLI = errors.New("the agent's command wasn't found")

// runCLI runs an agent's command, found as the user's shell finds it: tests
// change it.
var runCLI = func(name string, args ...string) (string, error) {
	path, env := findCLI(name)
	if path == "" {
		return "", errNoCLI
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

// openLink opens an agent's install link: tests change it.
var openLink = func(link string) error { return mygo.Shell.OpenExternal(link) }

// addToAgent adds MyGo Music to ag, anew if it had it from elsewhere. Off the
// main thread.
func addToAgent(ag agentApp, had bool) error {
	exe, args := agentCommand()
	if ag.link != nil {
		return openLink(ag.link(exe, args))
	}
	if had {
		runCLI(ag.cli, ag.removeArgs...)
	}
	out, err := runCLI(ag.cli, ag.addArgs(exe, args)...)
	if err != nil && !errors.Is(err, errNoCLI) && out != "" {
		return fmt.Errorf("%w: %s", err, out)
	}
	return err
}

// agentAddCommand is what to run in a terminal to add MyGo Music to ag.
func agentAddCommand(ag agentApp) string {
	exe, args := agentCommand()
	return shellQuote(ag.cli, ag.addArgs(exe, args))
}

// shellPath is the PATH of the user's login shell: an app opened from the
// Dock or the Finder has the system's alone, without where the user installed
// their tools.
var shellPath = sync.OnceValue(func() string {
	if runtime.GOOS == "windows" {
		return ""
	}
	shell := os.Getenv("SHELL")
	if shell == "" {
		shell = "/bin/zsh"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	// Interactive, it reads the files where PATH is often set; around it,
	// markers keep it apart from anything else the shell prints.
	const mark = "__mygo_music_path__"
	out, err := exec.CommandContext(ctx, shell, "-i", "-l", "-c", "echo "+mark+"; printenv PATH; echo "+mark).Output()
	if err != nil && len(out) == 0 {
		return ""
	}
	parts := bytes.Split(out, []byte(mark))
	if len(parts) < 3 {
		return ""
	}
	return strings.TrimSpace(string(parts[1]))
})

// findCLI finds a command where the user's shell would, and well-known places
// tools install to, and the environment to run it in.
func findCLI(name string) (string, []string) {
	home, _ := os.UserHomeDir()
	dirs := filepath.SplitList(os.Getenv("PATH"))
	dirs = append(dirs, filepath.SplitList(shellPath())...)
	// Where installers and version managers put commands: a version
	// manager's own folders join PATH as the shell prompts, which a shell
	// run for a command never does, but its shims are there.
	for _, d := range []string{
		".local/bin", ".claude/local", ".npm-global/bin", ".bun/bin", ".volta/bin", ".cargo/bin", "bin",
		".local/share/mise/shims", ".asdf/shims", "Library/pnpm", ".local/share/pnpm", ".yarn/bin",
	} {
		dirs = append(dirs, filepath.Join(home, d))
	}
	if nvm, _ := filepath.Glob(filepath.Join(home, ".nvm", "versions", "node", "*", "bin")); len(nvm) > 0 {
		slices.Reverse(nvm) // the latest first, as versions sort
		dirs = append(dirs, nvm...)
	}
	dirs = append(dirs, "/opt/homebrew/bin", "/usr/local/bin", "/usr/bin")
	names := []string{name}
	if runtime.GOOS == "windows" {
		names = []string{name + ".exe", name + ".cmd", name + ".bat"}
	}
	var found string
	for _, d := range dirs {
		for _, n := range names {
			p := filepath.Join(d, n)
			if fi, err := os.Stat(p); err == nil && !fi.IsDir() && (runtime.GOOS == "windows" || fi.Mode()&0o111 != 0) {
				found = p
				break
			}
		}
		if found != "" {
			break
		}
	}
	if found == "" {
		return "", nil
	}
	// A script of node's finds node by PATH: where it was found goes first.
	path := strings.Join(append([]string{filepath.Dir(found)}, dirs...), string(os.PathListSeparator))
	env := []string{"PATH=" + path}
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "PATH=") {
			env = append(env, kv)
		}
	}
	return found, env
}
