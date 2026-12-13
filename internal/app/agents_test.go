package app

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"mygo-music/internal/lyrics"
	"mygo-music/internal/mcp"
	"mygo-music/internal/music"
)

// agentApp is a test app for agents' calls, which answer without waiting for
// songs to load, and what it posts to the main thread.
func agentTestApp(t *testing.T) (*app, chan func()) {
	t.Helper()
	settle := agentSettle
	agentSettle = 0
	t.Cleanup(func() { agentSettle = settle })
	a := newTestApp()
	a.libs[0].account = &music.Account{ID: "me", Name: "Me"}
	return a, posts(a)
}

// agentTool calls a tool as Claude Code would, serving the main thread
// meanwhile, and returns what it answered, and whether as an error.
func agentTool(t *testing.T, a *app, ch chan func(), name, args string) (string, bool) {
	t.Helper()
	done := make(chan *mcp.ToolResult, 1)
	go func() {
		s := &mcp.Session{Client: mcp.Implementation{Name: "claude-code"}}
		r, err := a.agentCall(context.Background(), s, name, json.RawMessage(args))
		if err != nil {
			r = &mcp.ToolResult{Content: []mcp.Content{mcp.Text(err.Error())}, IsError: true}
		}
		done <- r
	}()
	for {
		select {
		case r := <-done:
			return r.Content[0].Text, r.IsError
		case fn := <-ch:
			fn()
		case <-time.After(5 * time.Second):
			t.Fatalf("%s never answered", name)
		}
	}
}

// refsIn finds the refs an answer gives, in order.
func refsIn(t *testing.T, answer string) []string {
	t.Helper()
	var refs []string
	var walk func(v any)
	walk = func(v any) {
		switch v := v.(type) {
		case map[string]any:
			if r, ok := v["ref"].(string); ok {
				refs = append(refs, r)
			}
			for _, k := range []string{"sources", "results", "songs", "items"} {
				walk(v[k])
			}
		case []any:
			for _, x := range v {
				walk(x)
			}
		}
	}
	var v any
	if err := json.Unmarshal([]byte(answer), &v); err != nil {
		t.Fatalf("not JSON: %s", answer)
	}
	walk(v)
	return refs
}

// queued returns the IDs of the queue, in play order.
func queued(a *app) []string {
	order, _ := a.pl.PlayOrder()
	var ids []string
	for _, i := range order {
		ids = append(ids, a.pl.Queue()[i].ID)
	}
	return ids
}

// searching makes the fake source find songs for any query.
func searching(a *app, tracks ...music.Track) {
	fake(a).search = func(q string, kind music.SearchKind, offset int) (*music.SearchResult, error) {
		if offset > 0 {
			return &music.SearchResult{}, nil
		}
		return &music.SearchResult{Tracks: slices.Clone(tracks)}, nil
	}
}

// Playing by a query plays the song the search finds first, and the toast says
// which agent did it.
func TestAgentPlaysQuery(t *testing.T) {
	a, ch := agentTestApp(t)
	searching(a, song("1", "Bohemian Rhapsody", "Queen"), song("2", "Under Pressure", "Queen"))
	out, isErr := agentTool(t, a, ch, "play", `{"query":"bohemian rhapsody"}`)
	if isErr {
		t.Fatal(out)
	}
	if cur := a.pl.Current(); cur == nil || cur.ID != "1" {
		t.Fatalf("playing %v", cur)
	}
	if got := queued(a); !slices.Equal(got, []string{"1"}) {
		t.Errorf("queued %v", got)
	}
	if toast := a.toast.Peek(); !strings.HasPrefix(toast, "Claude Code: ") || !strings.Contains(toast, "Bohemian Rhapsody") {
		t.Errorf("the toast said %q", toast)
	}
}

// Songs found by search play by their refs: next, after the song playing, or
// last, at the end of the queue.
func TestAgentQueuesByRef(t *testing.T) {
	a, ch := agentTestApp(t)
	searching(a, song("1", "One"), song("2", "Two"), song("3", "Three"))
	out, _ := agentTool(t, a, ch, "search", `{"query":"x"}`)
	refs := refsIn(t, out)
	if len(refs) != 3 || refs[0] != "track:fake:1" {
		t.Fatalf("search gave refs %v", refs)
	}
	agentTool(t, a, ch, "play", `{"refs":["`+refs[0]+`"]}`)
	agentTool(t, a, ch, "play", `{"refs":["`+refs[2]+`"],"mode":"last"}`)
	if out, isErr := agentTool(t, a, ch, "play", `{"refs":["`+refs[1]+`"],"mode":"next"}`); isErr {
		t.Fatal(out)
	}
	if got := queued(a); !slices.Equal(got, []string{"1", "2", "3"}) {
		t.Errorf("queue is %v", got)
	}
	if a.pl.Current().ID != "1" {
		t.Errorf("the song playing changed to %s", a.pl.Current().ID)
	}
	if out, isErr := agentTool(t, a, ch, "play", `{"refs":["track:fake:nope"]}`); !isErr {
		t.Errorf("a song nobody found played: %s", out)
	}
}

// A ref finds its source when the source's ID has colons of its own, as does
// the song's.
func TestAgentRefWithColons(t *testing.T) {
	a := newTestApp()
	addFake(a, newFakeSource("my:src"))
	r, lib, err := a.parseRef("track:my:src:a:1")
	if err != nil || lib.id != "my:src" || r.id != "a:1" {
		t.Fatalf("parsed %+v of %v: %v", r, lib, err)
	}
	if _, _, err := a.parseRef("track:gone:1"); err == nil {
		t.Error("a ref of no source parsed")
	}
}

// Liking without a ref likes the song playing, at its source, and its heart
// shows it.
func TestAgentLikesSongPlaying(t *testing.T) {
	a, ch := agentTestApp(t)
	var liked []string
	fake(a).like = func(id string, on bool) error {
		if on {
			liked = append(liked, id)
		}
		return nil
	}
	a.pl.Cue([]music.Track{{ID: "7", Source: "fake", Name: "Seven"}})
	if out, isErr := agentTool(t, a, ch, "like", `{}`); isErr {
		t.Fatal(out)
	}
	if !slices.Equal(liked, []string{"7"}) || !a.libs[0].liked["7"] {
		t.Errorf("liked %v, the heart shows %v", liked, a.libs[0].liked["7"])
	}
}

// The line being sung is one of the song's words, never who wrote them: at a
// song's start, Claude Code was told its lyric was "作词 : ryo".
func TestAgentHearsSungLine(t *testing.T) {
	a, ch := agentTestApp(t)
	a.pl.Cue([]music.Track{{ID: "1", Source: "fake", Name: "One"}})
	a.pl.SetLyrics([]lyrics.Line{{At: 0, Text: "作词 : ryo"}, {At: time.Second, Text: "作曲 : ryo"}, {At: 20 * time.Second, Text: "First words"}})
	a.pl.Hold(2 * time.Second)
	out, _ := agentTool(t, a, ch, "get_now_playing", `{}`)
	var now nowOut
	json.Unmarshal([]byte(out), &now)
	if now.Lyric != "" || now.NextLyric != "First words" {
		t.Errorf("sung %q, next %q", now.Lyric, now.NextLyric)
	}
}

// Volume, shuffle and repeat change as asked, and the answer says so.
func TestAgentControlsPlayback(t *testing.T) {
	a, ch := agentTestApp(t)
	a.pl.Cue([]music.Track{{ID: "1", Source: "fake"}, {ID: "2", Source: "fake"}})
	out, isErr := agentTool(t, a, ch, "control_playback", `{"volume":30,"repeat":"one","shuffle":true}`)
	if isErr {
		t.Fatal(out)
	}
	var now nowOut
	json.Unmarshal([]byte(out), &now)
	if a.volume.Peek() != 0.3 || now.Volume != 30 || now.Repeat != "one" || !now.Shuffle || !a.pl.Shuffle() {
		t.Errorf("volume %v, answered %+v", a.volume.Peek(), now)
	}
	if _, isErr := agentTool(t, a, ch, "control_playback", `{"repeat":"sometimes"}`); !isErr {
		t.Error("an unknown repeat was taken")
	}
}

// A playlist made of songs found is made at their source, with them in it; songs
// of two sources can't make one.
func TestAgentCreatesPlaylist(t *testing.T) {
	a, ch := agentTestApp(t)
	searching(a, song("1", "One"), song("2", "Two"))
	var made string
	var added []string
	fake(a).create = func(name string) (*music.Playlist, error) {
		made = name
		return &music.Playlist{ID: "p1", Name: name, Mine: true}, nil
	}
	fake(a).addTo = func(id string, tracks []string) error {
		added = append(added, tracks...)
		return nil
	}
	out, _ := agentTool(t, a, ch, "search", `{"query":"x"}`)
	refs := refsIn(t, out)
	args, _ := json.Marshal(map[string]any{"name": "Focus", "tracks": refs})
	out, isErr := agentTool(t, a, ch, "create_playlist", string(args))
	if isErr {
		t.Fatal(out)
	}
	if made != "Focus" || !slices.Equal(added, []string{"1", "2"}) {
		t.Errorf("made %q with %v", made, added)
	}
	if !strings.Contains(out, "playlist:fake:p1") {
		t.Errorf("the answer has no ref of the playlist: %s", out)
	}

	other := newFakeSource("other")
	other.search = fake(a).search
	addFake(a, other)
	out, _ = agentTool(t, a, ch, "search", `{"query":"x","source":"other"}`)
	mixed := append(refsIn(t, out)[:1], refs[0])
	args, _ = json.Marshal(map[string]any{"name": "Both", "tracks": mixed})
	if _, isErr := agentTool(t, a, ch, "create_playlist", string(args)); !isErr || made == "Both" {
		t.Error("made a playlist of two sources' songs")
	}
}

// Taken out of the queue, songs go, but the one playing stays.
func TestAgentEditsQueue(t *testing.T) {
	a, ch := agentTestApp(t)
	a.pl.Cue([]music.Track{{ID: "1", Source: "fake"}, {ID: "2", Source: "fake"}, {ID: "3", Source: "fake"}})
	out, isErr := agentTool(t, a, ch, "edit_queue", `{"action":"remove","positions":[1,2]}`)
	if isErr {
		t.Fatal(out)
	}
	if got := queued(a); !slices.Equal(got, []string{"1", "3"}) || a.pl.Current().ID != "1" {
		t.Errorf("queue is %v, playing %s", got, a.pl.Current().ID)
	}
}

// Turned off in the settings, agents can do nothing, and hear where to turn
// them on.
func TestAgentsTurnedOff(t *testing.T) {
	a, ch := agentTestApp(t)
	a.settingsPage.Set("agents")
	tt := ui.NewTester(a.settingsView, 760, 1600)
	tt.Frame()
	// The row's title is labelled as its switch is: click the switch, at the
	// row's end.
	top, ok1 := tt.Find("Let Coding Agents Play Music")
	bottom, ok2 := tt.Find("Agents such as Claude Code, Codex and Cursor can see what's playing, play and queue songs, like them and make playlists, through MCP on this computer")
	if !ok1 || !ok2 {
		t.Fatal("no switch for agents")
	}
	tt.ClickAt(ui.Point{X: 760 - 28 - 16 - 12, Y: (top.Y + bottom.Y + bottom.H) / 2})
	tt.Frame()
	if a.settings.Agents {
		t.Fatal("the switch left agents on")
	}
	out, isErr := agentTool(t, a, ch, "get_now_playing", `{}`)
	if !isErr || !strings.Contains(out, "Settings") {
		t.Errorf("turned off, an agent heard %q", out)
	}
}

// Add to Claude Code runs its command, adding the server for every project;
// without the command here, it copies it to run in a terminal.
func TestAddToClaudeCode(t *testing.T) {
	home := t.TempDir()
	realHome, realRun, realCopy := configHome, runCLI, copyText
	defer func() { configHome, runCLI, copyText = realHome, realRun, realCopy }()
	configHome = func() (string, error) { return home, nil }
	var ran [][]string
	runCLI = func(name string, args ...string) (string, error) {
		ran = append(ran, append([]string{name}, args...))
		return "", nil
	}
	var copied string
	copyText = func(s string) error { copied = s; return nil }

	a, ch := agentTestApp(t)
	a.settingsPage.Set("agents")
	tt := ui.NewTester(a.settingsView, 760, 1600)
	tt.Frame()
	until(t, ch, func() bool { return a.agentSetups.byID["claude-code"].known })
	if err := tt.Click("Add to Claude Code"); err != nil {
		t.Fatal(err)
	}
	until(t, ch, func() bool { return len(ran) > 0 && !a.agentSetups.byID["claude-code"].working })
	exe, _ := agentCommand()
	want := []string{"claude", "mcp", "add", "--scope", "user", "mygo-music", "--", exe, "mcp"}
	if !slices.Equal(ran[0], want) {
		t.Errorf("ran %q, want %q", ran[0], want)
	}

	runCLI = func(string, ...string) (string, error) { return "", errNoCLI }
	tt.Frame()
	if err := tt.Click("Add to Codex"); err != nil {
		t.Fatal(err)
	}
	until(t, ch, func() bool { return copied != "" })
	if !strings.HasPrefix(copied, "codex mcp add mygo-music -- ") {
		t.Errorf("copied %q", copied)
	}
}

// The settings know an agent has MyGo Music by its configuration, and that it
// needs adding again when it starts the server from elsewhere.
func TestAgentSetupsRead(t *testing.T) {
	home := t.TempDir()
	real := configHome
	defer func() { configHome = real }()
	configHome = func() (string, error) { return home, nil }
	os.WriteFile(filepath.Join(home, ".claude.json"), []byte(`{"projects":{},"mcpServers":{"mygo-music":{"type":"stdio","command":"/Apps/MyGo Music","args":["mcp"]}}}`), 0o600)
	os.MkdirAll(filepath.Join(home, ".codex"), 0o700)
	os.WriteFile(filepath.Join(home, ".codex", "config.toml"), []byte("model = \"o3\"\n\n[mcp_servers.other]\ncommand = \"x\"\n\n[mcp_servers.\"mygo-music\"]\nargs = [\"mcp\"]\ncommand = \"/old/MyGo Music\"\n"), 0o600)
	t.Setenv("CODEX_HOME", "")
	got := readAgentSetups("/Apps/MyGo Music")
	if s := got["claude-code"]; !s.added || s.stale {
		t.Errorf("Claude Code: %+v", s)
	}
	if s := got["codex"]; !s.added || !s.stale {
		t.Errorf("Codex: %+v", s)
	}
	if s := got["cursor"]; s.added || !s.known {
		t.Errorf("Cursor: %+v", s)
	}
}

// An agent's bridge reaches the app on its socket: the app knows who's
// connected, and answers its calls.
func TestAgentConnectsOverSocket(t *testing.T) {
	a, ch := agentTestApp(t)
	a.startAgents()
	defer a.stopAgents()
	conn, err := net.Dial("unix", agentSocket())
	if err != nil {
		t.Fatal(err)
	}
	connected := make(chan *mcp.Client, 1)
	go func() {
		c, err := mcp.Connect(context.Background(), conn, mcp.Implementation{Name: "codex-mcp-client"})
		if err != nil {
			t.Error(err)
		}
		connected <- c
	}()
	c := wait(t, connected, "a session")
	defer c.Close()
	until(t, ch, func() bool { return len(a.agents.sessions) == 1 })
	if names := connectedAgents(a.agents.sessions); !slices.Equal(names, []string{"Codex"}) {
		t.Errorf("connected: %v", names)
	}
	answered := make(chan *mcp.ToolResult, 1)
	go func() {
		r, _ := c.CallTool(context.Background(), "get_now_playing", json.RawMessage(`{}`))
		answered <- r
	}()
	for r := (*mcp.ToolResult)(nil); r == nil; {
		select {
		case r = <-answered:
			if r == nil || r.IsError || !strings.Contains(r.Content[0].Text, `"stopped"`) {
				t.Errorf("answered %+v", r)
			}
		case fn := <-ch:
			fn()
		case <-time.After(5 * time.Second):
			t.Fatal("no answer")
		}
	}
	c.Close()
	until(t, ch, func() bool { return len(a.agents.sessions) == 0 })
}

// With MM_FRAMES set, saves the Coding Agents page of the settings, with an
// agent connected and what it did.
func TestAgentsSettingsFrame(t *testing.T) {
	dir := framesDir(t)
	a := newTestApp()
	a.agents.sessions = []*mcp.Session{{Client: mcp.Implementation{Name: "claude-code"}}}
	a.agentDid("Claude Code", T("Played “Bohemian Rhapsody”"))
	a.agentDid("Claude Code", T("Turned shuffle on"))
	a.agentSetups.byID = map[string]agentSetup{
		"claude-code": {known: true, added: true},
		"codex":       {known: true},
		"cursor":      {known: true},
		"vscode":      {known: true, added: true, stale: true},
	}
	a.settingsPage.Set("agents")
	tt := ui.NewTester(a.settingsView, 780, 640)
	settled(tt)
	saveFrame(t, dir, "settings-agents.png", tt.Image())
}

// Without a source named, the library is the open source's if it has the
// section asked for, else another's; and an empty one says where else to look.
func TestAgentLibraryFindsSource(t *testing.T) {
	a, ch := agentTestApp(t)
	without(a, "stations")
	other := newFakeSource("other")
	other.stations = func() ([]music.Station, error) { return []music.Station{{ID: "s1", Name: "Daily"}}, nil }
	addFake(a, other).account = &music.Account{ID: "me", Name: "Me"}
	out, isErr := agentTool(t, a, ch, "get_library", `{"section":"stations"}`)
	if isErr || !strings.Contains(out, "station:other:s1") {
		t.Errorf("stations: %s", out)
	}
	out, _ = agentTool(t, a, ch, "get_library", `{"section":"playlists"}`)
	if !strings.Contains(out, "other sources have playlists: other") {
		t.Errorf("an empty library said %s", out)
	}
}

// With MM_AGENT_CLIS set, adds MyGo Music to the real Claude Code and Codex,
// each with a configuration of the test's own, and reads that they have it,
// then that a server added from another place is put right.
func TestAddToRealAgents(t *testing.T) {
	if os.Getenv("MM_AGENT_CLIS") == "" {
		t.Skip()
	}
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	t.Setenv("CODEX_HOME", t.TempDir())
	real := configHome
	defer func() { configHome = real }()
	configHome = func() (string, error) { return t.TempDir(), nil }
	exe, _ := agentCommand()
	for _, ag := range agentApps[:2] {
		if err := addToAgent(ag, false); err != nil {
			t.Fatalf("%s: %v", ag.name, err)
		}
		if s := readAgentSetups(exe)[ag.id]; !s.added || s.stale {
			t.Errorf("%s added: %+v", ag.name, s)
		}
		// As if the app had moved since.
		if out, err := runCLI(ag.cli, ag.removeArgs...); err != nil {
			t.Fatalf("%s: %v: %s", ag.name, err, out)
		}
		if out, err := runCLI(ag.cli, ag.addArgs("/elsewhere/MyGo Music", []string{"mcp"})...); err != nil {
			t.Fatalf("%s: %v: %s", ag.name, err, out)
		}
		if s := readAgentSetups(exe)[ag.id]; !s.stale {
			t.Errorf("%s from elsewhere: %+v", ag.name, s)
		}
		if err := addToAgent(ag, true); err != nil {
			t.Fatalf("%s again: %v", ag.name, err)
		}
		if s := readAgentSetups(exe)[ag.id]; !s.added || s.stale {
			t.Errorf("%s added again: %+v", ag.name, s)
		}
	}
}

// Liked songs page by offset and limit, also from a source that answers them
// all at once and nothing after: NetEase's did, so an agent told there was
// more, asking from 2 on, got nothing.
func TestAgentLibraryPages(t *testing.T) {
	a, ch := agentTestApp(t)
	all := []music.Track{song("1", "One"), song("2", "Two"), song("3", "Three")}
	fake(a).liked = func(offset int) (*music.Page, error) {
		if offset > 0 {
			return &music.Page{}, nil
		}
		return &music.Page{Tracks: slices.Clone(all)}, nil
	}
	read := func(args string) ([]string, bool) {
		out, isErr := agentTool(t, a, ch, "get_library", args)
		if isErr {
			t.Fatal(out)
		}
		var got struct{ More bool }
		json.Unmarshal([]byte(out), &got)
		return refsIn(t, out), got.More
	}
	refs, more := read(`{"section":"liked","limit":2}`)
	if !slices.Equal(refs, []string{"track:fake:1", "track:fake:2"}) || !more {
		t.Errorf("first page %v, more %v", refs, more)
	}
	refs, more = read(`{"section":"liked","limit":2,"offset":2}`)
	if !slices.Equal(refs, []string{"track:fake:3"}) || more {
		t.Errorf("second page %v, more %v", refs, more)
	}

	// A source that pages, two at a time.
	fake(a).liked = func(offset int) (*music.Page, error) {
		end := min(offset+2, len(all))
		return &music.Page{Tracks: slices.Clone(all[min(offset, end):end]), More: end < len(all)}, nil
	}
	refs, more = read(`{"section":"liked","limit":2,"offset":1}`)
	if !slices.Equal(refs, []string{"track:fake:2", "track:fake:3"}) || more {
		t.Errorf("paged source: %v, more %v", refs, more)
	}
}
