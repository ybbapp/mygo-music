package app

import (
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"mygo-music/internal/i18n"
	"mygo-music/internal/mcp"
)

// The Coding Agents page of the settings: whether agents may use the app, who's
// connected and what they did lately, and adding MyGo Music to each agent.

// agentSetups is how each agent stands with MyGo Music, read as the page opens.
// Main thread.
type agentSetups struct {
	byID    map[string]agentSetup
	reading bool
	rev     *ui.Signal[int]
}

// refreshAgentSetups reads anew which agents have MyGo Music.
func (a *app) refreshAgentSetups() {
	st := &a.agentSetups
	if st.reading {
		return
	}
	st.reading = true
	exe, _ := agentCommand()
	go func() {
		got := readAgentSetups(exe)
		a.post(func() {
			st.reading = false
			for id, s := range st.byID {
				if s.working {
					got[id] = s
				}
			}
			st.byID = got
			bump(st.rev)
		})
	}()
}

// addAgent adds MyGo Music to an agent. Without its command on this
// computer, it copies the command, to run where the agent is.
func (a *app) addAgent(ag agentApp) {
	st := &a.agentSetups
	s := st.byID[ag.id]
	if s.working {
		return
	}
	had := s.added
	s.working = true
	st.byID[ag.id] = s
	bump(st.rev)
	go func() {
		err := addToAgent(ag, had)
		a.post(func() {
			s := st.byID[ag.id]
			s.working = false
			st.byID[ag.id] = s
			bump(st.rev)
			switch {
			case errors.Is(err, errNoCLI):
				copyText(agentAddCommand(ag))
				a.toast.Set(Tf("%s isn't installed here: its command is copied, to run in a terminal", ag.name))
			case err != nil:
				a.toast.Set(Tf("Couldn't add MyGo Music to %s: %s", ag.name, firstLine(err.Error())))
			case ag.link != nil:
				a.toast.Set(Tf("Confirm in %s to finish", ag.name))
			default:
				a.toast.Set(Tf("Added to %s: start a new session to use it", ag.name))
			}
			a.refreshAgentSetups()
		})
	}()
}

func firstLine(s string) string {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
	return s
}

// agentServerConfig is MyGo Music's server as JSON configurations have it.
func agentServerConfig() string {
	exe, args := agentCommand()
	b, _ := json.MarshalIndent(map[string]any{"mcpServers": map[string]any{agentServerName: map[string]any{"command": exe, "args": args}}}, "", "  ")
	return string(b)
}

// agentSettings builds the page.
func (a *app) agentSettings(p palette, row settingsRow, block settingsBlock) {
	s := &a.settings
	if a.agentSetups.byID == nil {
		a.agentSetups.byID = map[string]agentSetup{}
	}
	a.refreshAgentSetups()
	row(T("Let Coding Agents Play Music"), T("Agents such as Claude Code, Codex and Cursor can see what's playing, play and queue songs, like them and make playlists, through MCP on this computer"), func() {
		settingsSwitch("agents", T("Let Coding Agents Play Music"),
			func() bool { a.settingsRev.Get(); return s.Agents },
			nil,
			func(v bool) { s.Agents = v; a.changed() })
	})
	block(T("Connected")+" "+T("Agents"), func() { a.agentsConnected(p) })
	for _, ag := range agentApps {
		block(ag.name, func() { a.agentRow(p, ag) })
	}
	block(T("Other Agents")+" MCP JSON", func() { a.otherAgents(p) })
}

// agentGreen is the color of an agent connected, and of one added.
var agentGreen = style.Oklch(0.66, 0.17, 150)

// agentsConnected says which agents are connected, and what they did lately.
func (a *app) agentsConnected(p palette) {
	ui.Column().Key("agents-connected").Style(style.Padding(12, 16), style.Gap(8)).Children(func() {
		ui.DynamicOn(a.agents.rev.Get, func(int) {
			names := connectedAgents(a.agents.sessions)
			ui.Row().Style(style.Gap(8), style.Align(style.Center)).Children(func() {
				dot := p.faint
				if len(names) > 0 {
					dot = agentGreen
				}
				ui.Box().Style(style.Width(8), style.Height(8), style.Radius(4), style.Background(dot), style.NoShrink(true))
				text := T("No agent is connected. Agents connect as they start, once MyGo Music is added to them.")
				if len(names) > 0 {
					text = Tf("Connected: %s", strings.Join(names, T(", ")))
				}
				ui.Text(text).Key("agents-status").Style(style.FontSize(13), style.FontWeight(500), style.LineHeight(1.4), style.Shrink(1), style.MinWidth(0))
			})
			if len(a.agents.activity) == 0 {
				ui.Text(T("Try asking an agent to “play something calm while I refactor”, “tell me about this song” or “make a playlist of 90s Britpop”.")).Style(
					style.FontSize(12), style.TextColor(p.muted), style.LineHeight(1.4), style.PaddingLeft(16))
				return
			}
			ui.Column().Style(style.Gap(4), style.PaddingLeft(16)).Children(func() {
				now := time.Now()
				for _, act := range a.agents.activity {
					ui.Row().Style(style.Gap(6)).Children(func() {
						ui.Text(act.who).Style(style.FontSize(12), style.FontWeight(600), style.TextColor(p.muted), style.NoShrink(true))
						ui.Text(act.what).Style(style.FontSize(12), style.TextColor(p.muted), style.SingleLine(true), style.Shrink(1), style.MinWidth(0))
						ui.Text(i18n.Ago(act.at, now)).Style(style.FontSize(12), style.TextColor(p.faint), style.NoShrink(true))
					})
				}
			})
		})
	})
}

// connectedAgents names the agents of sessions, each once, in the order they
// connected.
func connectedAgents(sessions []*mcp.Session) []string {
	var names []string
	seen := map[string]bool{}
	for _, s := range sessions {
		if n := agentName(s.Client); !seen[n] {
			seen[n] = true
			names = append(names, n)
		}
	}
	return names
}

// agentRow is an agent: how it stands with MyGo Music, and a button to add it.
func (a *app) agentRow(p palette, ag agentApp) {
	st := &a.agentSetups
	setup := ui.NewMemo(func() agentSetup {
		st.rev.Get()
		return st.byID[ag.id]
	})
	connected := ui.NewMemo(func() bool {
		a.agents.rev.Get()
		for _, n := range connectedAgents(a.agents.sessions) {
			if n == ag.name {
				return true
			}
		}
		return false
	})
	ui.Row().Key("agent-"+ag.id).Style(style.Padding(12, 16), style.Gap(16), style.Align(style.Center), style.MinHeight(48)).Children(func() {
		ui.Column().Style(style.Grow(1), style.Shrink(1), style.MinWidth(0), style.Gap(3)).Children(func() {
			ui.Text(ag.name).Style(style.FontSize(13.5), style.FontWeight(500))
			ui.Text(func() string {
				s := setup.Get()
				switch {
				case connected.Get():
					return T("Connected")
				case s.working && ag.link != nil:
					return Tf("Opening %s…", ag.name)
				case s.working:
					return T("Adding…")
				case !s.known:
					return T("Checking…")
				case s.stale:
					return T("Added from another place: add it again to use this app")
				case s.added:
					return T("Start a new session of it to use MyGo Music")
				case ag.link != nil:
					return Tf("Opens %s to add MyGo Music", ag.name)
				}
				return T("Not added yet")
			}).Style(style.FontSize(12), style.TextColor(p.muted), style.LineHeight(1.4))
		})
		// Added, it says so in place of the button, unless from another place.
		ui.DynamicOn(func() bool { s := setup.Get(); return s.added && !s.stale && !s.working }, func(added bool) {
			if added {
				ui.Row().Key("added-"+ag.id).Style(style.Gap(5), style.Align(style.Center), style.Padding(0, 4)).Children(func() {
					ui.Icon(iconCheck).Style(style.Width(14), style.Height(14), style.TextColor(agentGreen))
					ui.Text(T("Added")).Style(style.FontSize(13), style.FontWeight(500), style.TextColor(agentGreen))
				})
				return
			}
			ui.Button(func() string {
				if setup.Get().stale {
					return T("Update")
				}
				return T("Add")
			}).Key("add-" + ag.id).Label(Tf("Add to %s", ag.name)).Disabled(func() bool {
				return setup.Get().working
			}).OnClick(func() { a.addAgent(ag) })
		})
	})
}

// otherAgents is the command and the JSON for any other agent.
func (a *app) otherAgents(p palette) {
	exe, args := agentCommand()
	ui.Column().Key("agent-other").Style(style.Padding(12, 16), style.Gap(10)).Children(func() {
		ui.Row().Style(style.Gap(16), style.Align(style.Center)).Children(func() {
			ui.Column().Style(style.Grow(1), style.Shrink(1), style.MinWidth(0), style.Gap(3)).Children(func() {
				ui.Text(T("Other Agents")).Style(style.FontSize(13.5), style.FontWeight(500))
				ui.Text(T("Add a server over stdio that runs this command, or paste the JSON into the agent's MCP settings")).Style(style.FontSize(12), style.TextColor(p.muted), style.LineHeight(1.4))
			})
			ui.Button(T("Copy JSON")).Key("copy-json").OnClick(func() {
				copyText(agentServerConfig())
				a.toast.Set(T("Copied"))
			})
		})
		ui.Text(shellQuote(exe, args)).Key("agent-command").Selectable().Style(
			style.Font("monospace"), style.FontSize(11.5), style.TextColor(p.muted), style.LineHeight(1.5),
			style.Padding(8, 10), style.Radius(8), style.Background(p.hover),
		)
	})
}
