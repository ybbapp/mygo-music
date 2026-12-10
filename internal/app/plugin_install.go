package app

import (
	"errors"
	"log"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"mygo-music/internal/plugin"
)

// Plugins install from GitHub repositories, and update from where they came, or
// from a folder or zip on this machine. A link on the web installs one too:
//
//	mygo-music://install-plugin?repo=owner/repo
//
// which opens the Plugins page and asks about it there, as one chosen from the
// + menu by its heading, or the community's list on it, is asked about. Nothing installs without the
// listener allowing it.

// linkScheme is the scheme of the app's links, declared in mygo.config.ts: the
// development app's is its own, which leaves the installed app's links to it.
var linkScheme = func() string {
	if mygo.IsDev() {
		return "mygo-music-dev"
	}
	return "mygo-music"
}()

// These reach GitHub, and the disk; tests replace them.
var (
	fetchPlugin  = plugin.Fetch
	fetchRelease = plugin.FetchRelease
	latestPlugin = plugin.Latest
	openPlugin   = plugin.Open
)

// pickPlugin asks the listener for a plugin's folder, or a zip of one, with a
// native dialog, on a goroutine, for it blocks; tests replace it.
var pickPlugin = func(a *app, folder bool, got func(string)) {
	go func() {
		opts := mygo.OpenDialogOptions{Title: T("Install a Plugin"), ButtonLabel: T("Install"), Directory: folder}
		if !folder {
			opts.Filters = []mygo.FileFilter{{Name: T("Zip Archive"), Extensions: []string{"zip"}}}
		}
		paths, err := mygo.Dialog.Open(opts)
		if err == nil && len(paths) > 0 {
			a.post(func() { got(paths[0]) })
		}
	}()
}

// confirmRemovePlugin asks the listener with a native dialog whether to remove a
// plugin, on a goroutine, for it blocks, calling yes if they say so; tests
// replace it, and trashItem.
var confirmRemovePlugin = func(a *app, name string, yes func()) {
	parent := a.win
	go func() {
		res, err := mygo.Dialog.Message(mygo.MessageOptions{
			Parent:             parent,
			Type:               mygo.MessageWarning,
			Message:            Tf("Remove %s?", name),
			Detail:             T("Its folder moves to the Trash. Its settings stay, in case you install it again."),
			Buttons:            []string{T("Cancel"), T("Remove")},
			DefaultButton:      1,
			DestructiveButtons: []int{1},
		})
		if err == nil && res.Button == 1 {
			a.post(yes)
		}
	}()
}

var trashItem = mygo.Shell.TrashItem

// pluginCheckEvery is how often plugins are checked for new versions: once a day,
// as the app is. GitHub's API allows few requests without an account.
const pluginCheckEvery = 24 * time.Hour

// pluginInstaller is what's going on with installing plugins.
type pluginInstaller struct {
	// open is whether the dialog shows: asking for a repository, with github,
	// or about a plugin on its way, or what went wrong with one.
	open   *ui.Signal[bool]
	github bool
	repo   *ui.Signal[string] // what's written in the field
	busy   bool               // one's downloading
	err    string             // what went wrong last
	pending *plugin.Pending   // one downloaded, for the listener to allow
	updating  map[string]bool
	updateErr map[string]string // what went wrong updating a plugin, by ID
	// checked is what checking a plugin for a new version came to, when the
	// listener asked, by ID.
	checked map[string]checkResult
	// found is the new version checking found of a plugin, by ID, for updating
	// to install without asking GitHub again; after the app opens again, it asks.
	found map[string]*plugin.Release
	// marked is the plugin just installed, which the Installed tab marks until
	// the listener leaves it, and reveal whether its card is still to scroll
	// into view.
	marked string
	reveal bool
	rev    *ui.Signal[int]
}

func (in *pluginInstaller) init() {
	if in.open == nil {
		in.open = ui.NewSignal(false)
	}
	if in.repo == nil {
		in.repo = ui.NewSignal("")
	}
	if in.rev == nil {
		in.rev = ui.NewSignal(0)
	}
}

// checkResult is what checking a plugin for a new version came to.
type checkResult int

const (
	checking checkResult = iota + 1
	upToDate
	checkFailed
)

// askForRepo opens the dialog that asks for a repository to install from.
func (a *app) askForRepo() {
	in := &a.installer
	in.init()
	a.cancelInstall()
	in.github, in.err = true, ""
	in.open.Set(true)
	bump(in.rev)
}

// installFromRepo downloads what's written in the field, to ask about it.
func (a *app) installFromRepo() {
	in := &a.installer
	in.init()
	repo, err := plugin.ParseRepo(in.repo.Peek())
	if err != nil {
		in.err = T("Write a repository as owner/repo, or its address on GitHub")
		bump(in.rev)
		return
	}
	in.busy, in.err = true, ""
	a.cancelInstall()
	bump(in.rev)
	go func() {
		pending, err := fetchPlugin(repo, pluginsDir())
		a.post(func() {
			in.busy = false
			if err != nil {
				in.err = installError(err)
				bump(in.rev)
				return
			}
			in.pending = pending
			bump(in.rev)
		})
	}()
}

// openLink acts on a link of the app's scheme. One to install a plugin shows the
// Plugins page with its repository in the field, and downloads it to ask
// about it, unless another is downloading, when Install takes it after.
func (a *app) openLink(raw string) {
	u, err := url.Parse(raw)
	if err != nil || !strings.EqualFold(u.Scheme, linkScheme) {
		return
	}
	// mygo-music://install-plugin, or mygo-music:install-plugin.
	action := u.Host
	if action == "" {
		action = u.Opaque + u.Path
	}
	if strings.Trim(action, "/") != "install-plugin" {
		log.Printf("unknown link: %s", raw)
		return
	}
	a.installRepo(strings.TrimSpace(u.Query().Get("repo")))
}

// installRepo shows the Plugins page with repo in the field, and downloads it to
// ask about it there, unless another is downloading, when Install takes it after:
// what a link to install one does, and Install on a plugin from the community.
func (a *app) installRepo(repo string) {
	if repo == "" {
		return
	}
	in := &a.installer
	in.init()
	in.repo.Set(repo)
	in.github = true
	in.open.Set(true)
	bump(in.rev)
	// A link opened in the browser leaves it in front: showMain brings the app.
	// On the Plugins page, its tab stays.
	if a.route.Peek().page == pagePlugins && !a.nowPlaying.Peek() {
		a.showMain()
	} else {
		a.openPlugins()
	}
	if !in.busy {
		a.installFromRepo()
	}
}

// installFromDisk asks for a plugin's folder, or a zip of one, and copies it in
// to ask about it, as one from GitHub is asked about.
func (a *app) installFromDisk(folder bool) {
	in := &a.installer
	in.init()
	pickPlugin(a, folder, func(path string) {
		a.cancelInstall()
		in.github, in.busy, in.err = false, true, ""
		in.open.Set(true)
		bump(in.rev)
		go func() {
			pending, err := openPlugin(path, pluginsDir())
			a.post(func() {
				in.busy = false
				if err != nil {
					in.err = installError(err)
					bump(in.rev)
					return
				}
				in.pending = pending
				bump(in.rev)
			})
		}()
	})
}

// installError says what went wrong, in the listener's language if it can.
func installError(err error) string {
	if errors.Is(err, plugin.ErrNoRepo) {
		return T("There's no such public repository on GitHub")
	}
	if needs, ok := errors.AsType[*plugin.NeedsNewerApp](err); ok {
		return Tf("%s needs MyGo Music %s or later. Update MyGo Music first.", needs.Plugin, needs.Version)
	}
	return err.Error()
}

// confirmInstall installs the plugin the listener allowed.
func (a *app) confirmInstall() {
	in := &a.installer
	in.init()
	pending := in.pending
	if pending == nil {
		return
	}
	in.pending, in.busy = nil, true
	bump(in.rev)
	go func() {
		err := pending.Install(pluginsDir())
		a.post(func() {
			in.busy = false
			if err != nil {
				in.err = installError(err)
				bump(in.rev)
				return
			}
			in.repo.Set("")
			if err := a.pluginInstalled(pending.Manifest.ID); err != nil {
				in.err = err.Error()
				bump(in.rev)
				return
			}
			in.open.Set(false)
			a.showInstalled(pending.Manifest.ID)
			bump(in.rev)
		})
	}()
}

// showInstalled shows a plugin just installed on the Plugins page's Installed
// tab, from wherever it was installed, its card scrolled to and marked.
func (a *app) showInstalled(id string) {
	if a.route.Peek().page == pagePlugins && !a.nowPlaying.Peek() {
		a.choosePluginsTab(false)
	} else {
		a.open(route{page: pagePlugins})
	}
	a.installer.marked, a.installer.reveal = id, true
	bump(a.installer.rev)
}

// cancelInstall forgets the plugin the listener didn't want.
func (a *app) cancelInstall() {
	in := &a.installer
	if in.pending != nil {
		go in.pending.Discard()
		in.pending = nil
		bump(in.rev)
	}
}

// pluginOf is a library's plugin, if it's one that's installed.
func pluginOf(lib *library) *plugin.Plugin {
	p, _ := lib.src.(*plugin.Plugin)
	return p
}

// pluginInstalled takes in what was just installed: a new plugin, or a new
// version of one, which takes its place without opening the app again.
func (a *app) pluginInstalled(id string) error {
	in := &a.installer
	delete(a.settings.PluginUpdates, id)
	a.settings.save()
	delete(in.updating, id)
	delete(in.found, id)
	p, err := plugin.Load(filepath.Join(pluginsDir(), id), userDataDir("plugin-data"))
	if err != nil {
		return err
	}
	lib := newLibrary(p)
	at := slices.IndexFunc(a.allLibs, func(l *library) bool { return l.id == id })
	if at < 0 {
		a.allLibs = append(a.allLibs, lib)
		a.plugins = append(a.plugins, p)
		a.enabledChanged()
		bump(in.rev)
		bump(a.settingsRev)
		return nil
	}
	old := a.allLibs[at]
	a.allLibs[at] = lib
	if was := pluginOf(old); was != nil {
		a.plugins = slices.DeleteFunc(a.plugins, func(q *plugin.Plugin) bool { return q == was })
		// Its code is gone from under it: it stops, and the new one starts.
		go was.Close()
	}
	a.plugins = append(a.plugins, p)
	a.enabledChanged()
	if a.library == old {
		a.library = lib
		a.libSig.Set(lib)
		a.startLibrary(lib)
		a.load(a.route.Peek())
	}
	bump(in.rev)
	bump(a.settingsRev)
	return nil
}

// removePlugin takes a plugin out, what it keeps of its own staying for if it
// comes back. The last one on stays, as there would be nothing to show.
func (a *app) removePlugin(lib *library) {
	p := pluginOf(lib)
	if p == nil || (len(a.libs) == 1 && a.libs[0] == lib) {
		return
	}
	a.allLibs = slices.DeleteFunc(slices.Clone(a.allLibs), func(l *library) bool { return l == lib })
	a.plugins = slices.DeleteFunc(a.plugins, func(q *plugin.Plugin) bool { return q == p })
	a.enabledChanged()
	if a.library == lib {
		a.leaveSource()
	}
	delete(a.settings.PluginUpdates, lib.id)
	delete(a.installer.found, lib.id)
	a.settings.save()
	go func() {
		if err := p.Remove(trashItem); err != nil {
			log.Printf("removing plugin %s: %v", lib.id, err)
		}
	}()
	bump(a.installer.rev)
	bump(a.settingsRev)
}

// keepCheckingPlugins checks for new versions now if it's time, and from then on
// as the day comes round, for as long as the app runs.
func (a *app) keepCheckingPlugins() {
	a.checkPluginUpdates()
	time.AfterFunc(pluginCheckEvery, func() { a.post(a.keepCheckingPlugins) })
}

// checkPluginUpdates asks where the plugins came from what versions are there now,
// unless it's been done in the last day, what it found then being kept. What can't
// be reached just shows nothing new.
func (a *app) checkPluginUpdates() {
	if !a.settings.PluginsChecked.IsZero() && time.Since(a.settings.PluginsChecked) < pluginCheckEvery {
		return
	}
	origins := map[string]plugin.Origin{}
	for _, lib := range a.allLibs {
		if p := pluginOf(lib); p != nil {
			if o := p.Origin(); o != nil {
				origins[lib.id] = *o
			}
		}
	}
	if len(origins) == 0 {
		return
	}
	a.settings.PluginsChecked = time.Now()
	a.settings.save()
	go func() {
		found, releases := map[string]string{}, map[string]*plugin.Release{}
		for id, o := range origins {
			rel, err := latestPlugin(o.Repo)
			if err != nil {
				log.Printf("checking plugin %s: %v", id, err)
				continue
			}
			if plugin.IsNewer(rel.Version, o.Version) {
				found[id], releases[id] = rel.Version, rel
			}
		}
		a.post(func() {
			a.settings.PluginUpdates = found
			a.installer.found = releases
			a.settings.save()
			bump(a.installer.rev)
			bump(a.settingsRev)
		})
	}()
}

// checkPluginUpdate checks one plugin for a new version now, as the listener
// asks from its menu, whenever the daily check was. A new one shows its Update
// button; none, or none to be had, is said in its row.
func (a *app) checkPluginUpdate(lib *library) {
	p := pluginOf(lib)
	if p == nil || p.Origin() == nil {
		return
	}
	in := &a.installer
	in.init()
	if in.checked == nil {
		in.checked = map[string]checkResult{}
	}
	id, o := lib.id, *p.Origin()
	if in.checked[id] == checking {
		return
	}
	in.checked[id] = checking
	delete(in.updateErr, id)
	bump(in.rev)
	go func() {
		rel, err := latestPlugin(o.Repo)
		a.post(func() {
			switch {
			case err != nil:
				log.Printf("checking plugin %s: %v", id, err)
				in.checked[id] = checkFailed
			case plugin.IsNewer(rel.Version, o.Version):
				delete(in.checked, id)
				if a.settings.PluginUpdates == nil {
					a.settings.PluginUpdates = map[string]string{}
				}
				a.settings.PluginUpdates[id] = rel.Version
				if in.found == nil {
					in.found = map[string]*plugin.Release{}
				}
				in.found[id] = rel
				a.settings.save()
			default:
				in.checked[id] = upToDate
				delete(a.settings.PluginUpdates, id)
				delete(in.found, id)
				a.settings.save()
			}
			bump(in.rev)
			bump(a.settingsRev)
		})
	}()
}

// updatePlugin installs the new version of a plugin. One that asks for more than
// the listener allowed asks them again, first.
func (a *app) updatePlugin(lib *library) {
	p := pluginOf(lib)
	if p == nil {
		return
	}
	o := p.Origin()
	if o == nil {
		return
	}
	in := &a.installer
	in.init()
	if in.updating == nil {
		in.updating = map[string]bool{}
	}
	if in.updateErr == nil {
		in.updateErr = map[string]string{}
	}
	in.updating[lib.id] = true
	delete(in.updateErr, lib.id)
	bump(in.rev)
	id := lib.id
	had := p.Permissions()
	// The version the check found, which the Update button names, rather than
	// asking GitHub again for what's there.
	rel := in.found[id]
	if rel != nil && rel.Version != a.settings.PluginUpdates[id] {
		rel = nil
	}
	go func() {
		var pending *plugin.Pending
		var err error
		if rel != nil {
			pending, err = fetchRelease(rel, pluginsDir())
		} else {
			pending, err = fetchPlugin(o.Repo, pluginsDir())
		}
		if err == nil && asksForMore(had, pending.Manifest.Permissions) {
			a.post(func() {
				delete(in.updating, id)
				a.cancelInstall()
				in.github, in.err, in.pending = false, "", pending
				in.open.Set(true)
				bump(in.rev)
			})
			return
		}
		if err == nil {
			err = pending.Install(pluginsDir())
		}
		a.post(func() {
			delete(in.updating, id)
			if err == nil {
				err = a.pluginInstalled(id)
			}
			if err != nil {
				in.updateErr[id] = installError(err)
			}
			bump(in.rev)
		})
	}()
}

// asksForMore reports whether a new version asks for anything the old didn't.
func asksForMore(had, wants plugin.Permissions) bool {
	return more(had.Process, wants.Process) || more(had.Network, wants.Network)
}

// more reports whether wants has something had doesn't, which * has all of.
func more(had, wants []string) bool {
	if slices.Contains(had, "*") {
		return false
	}
	for _, w := range wants {
		if !slices.Contains(had, w) {
			return true
		}
	}
	return false
}

// installMenu is the + by the Plugins page's heading: the ways to install one.
func (a *app) installMenu(p palette) {
	in := &a.installer
	add := iconButton(iconPlus, 16, p.muted, T("Install a Plugin")).Key("install-menu")
	add.Menu(func(m *ui.Menu) {
		m.Item(T("From GitHub…")).Disabled(in.busy).OnClick(func() {
			a.askForRepo()
		})
		m.Item(T("From a Folder…")).Disabled(in.busy).OnClick(func() {
			a.installFromDisk(true)
		})
		m.Item(T("From a Zip…")).Disabled(in.busy).OnClick(func() {
			a.installFromDisk(false)
		})
		m.Separator()
		m.Item(T("Show Plugins Folder")).OnClick(func() {
			revealFolder(pluginsDir())
		})
	})
}

// installDialog asks for a repository to install from, and what's asked about a
// plugin on its way, before it's in. Put away, it forgets the plugin.
func (a *app) installDialog(p palette) {
	in := &a.installer
	in.init()

	ui.Watch(in.open.Get, func(open, _ bool) {
		if !open {
			if in.pending != nil {
				a.cancelInstall()
			}
			if !in.busy {
				in.err = ""
				bump(in.rev)
			}
		}
	})

	ui.DialogBase(in.open, func(backdrop, panel ui.Element) {
		backdrop.Style(s.Background(s.RGBA(0, 0, 0, 0.35)))
		panel.Style(
			s.Width(380), s.Padding(24), s.Radius(18), s.Gap(10),
			s.Background(p.bg), s.BorderWidth(1), s.BorderColor(p.hairline),
			s.Shadow(s.BoxShadow{Y: 24, Blur: 60, Spread: -12, Color: s.RGBA(0, 0, 0, 0.4)}),
			s.Enter(s.Scale(0.94), s.Opacity(0)),
			s.Exit(s.Scale(0.96), s.Opacity(0)),
			ui.Animate(&ui.Transition{Animation: ui.Snappy, Pose: true, Opacity: true}),
		)

		buttons := func(action func() string, disabled func() bool, label func() string, do func()) {
			ui.Row().Style(s.Gap(10), s.Justify(s.End), s.Margin(8, 0, 0, 0)).Children(func() {
				pillButton(nil, T("Cancel"), p.hover.Over(p.bg), p.text).Key("cancel").OnClick(func() {
					in.open.Set(false)
				})
				if action == nil {
					return
				}
				ok := pillButtonDyn(nil, action, p.accent, p.onAccent).Key("confirm").Label(label).
					Disabled(disabled).
					Style(s.Opacity(func() float32 {
						if disabled() {
							return 0.5
						}
						return 1
					}))
				ok.OnClick(func() {
					if !disabled() {
						do()
					}
				})
			})
		}
		problem := func() {
			ui.Show(func() bool { in.rev.Get(); return in.err != "" }, func() {
				ui.Text(func() string { in.rev.Get(); return in.err }).Style(s.FontSize(12.5), s.TextColor(p.accent), s.LineHeight(1.4))
			})
		}

		mode := ui.NewMemo(func() struct {
			kind    int
			pending *plugin.Pending
		} {
			in.rev.Get()
			if in.pending != nil {
				return struct {
					kind    int
					pending *plugin.Pending
				}{kind: 1, pending: in.pending}
			}
			if in.github {
				return struct {
					kind    int
					pending *plugin.Pending
				}{kind: 2}
			}
			return struct {
				kind    int
				pending *plugin.Pending
			}{kind: 3}
		})

		ui.DynamicOn(mode.Get, func(m struct {
			kind    int
			pending *plugin.Pending
		}) {
			switch m.kind {
			case 1:
				pending := m.pending
				ui.Text(Tf("Install %s?", strings.TrimSpace(pending.Manifest.Name+" "+pending.Version))).Style(s.FontSize(17), s.FontWeight(700))
				from := pending.Repo
				if from == "" {
					from = pending.Path
				}
				ui.Text(Tf("From %s", from)).Style(s.FontSize(13), s.TextColor(p.muted), s.LineHeight(1.45))
				perms := pending.Manifest.Permissions
				switch {
				case slices.Contains(perms.Network, "*"):
					ui.Text(T("Can reach any website")).Style(s.FontSize(13), s.TextColor(p.muted))
				case len(perms.Network) > 0:
					ui.Text(Tf("Can reach %s", strings.Join(perms.Network, ", "))).Style(s.FontSize(13), s.TextColor(p.muted), s.LineHeight(1.45))
				default:
					ui.Text(T("Asks for no network")).Style(s.FontSize(13), s.TextColor(p.muted))
				}
				if len(perms.Process) > 0 {
					ui.Text(programsWarning(perms.Process)).Style(s.FontSize(13), s.TextColor(p.muted), s.LineHeight(1.45))
				}
				problem()
				buttons(
					func() string { return T("Install") },
					func() bool { in.rev.Get(); return in.busy },
					func() string { return Tf("Install %s", pending.Manifest.Name) },
					a.confirmInstall,
				)
			case 2:
				ui.Text(T("Install from GitHub")).Style(s.FontSize(17), s.FontWeight(700))
				ui.Text(T("A repository with a plugin, as owner/repo or its address on GitHub")).Style(s.FontSize(13), s.TextColor(p.muted), s.LineHeight(1.45))
				field := ui.TextInput(in.repo).Placeholder(T("owner/repo or URL")).OnSubmit(func() {
					if !in.busy && strings.TrimSpace(in.repo.Peek()) != "" {
						a.installFromRepo()
					}
				})
				field.Key("repo").Label(T("Install from GitHub")).Style(s.FontSize(14)).AutoFocus()
				problem()
				actionFn := func() string {
					in.rev.Get()
					if in.busy {
						return T("Downloading…")
					}
					return T("Install")
				}
				disabledFn := func() bool {
					in.rev.Get()
					return in.busy || strings.TrimSpace(in.repo.Get()) == ""
				}
				buttons(actionFn, disabledFn, actionFn, a.installFromRepo)
			default:
				// One from this computer on its way in, or what went wrong with it.
				ui.Text(T("Install a Plugin")).Style(s.FontSize(17), s.FontWeight(700))
				ui.Show(func() bool { in.rev.Get(); return in.busy }, func() {
					ui.Text(T("Opening the plugin…")).Style(s.FontSize(13), s.TextColor(p.muted))
				})
				problem()
				buttons(nil, nil, nil, nil)
			}
		})
	})
}

// pluginFrom says where a plugin came from: its repository, with its address
// on GitHub, or this computer, as one installed from a folder or dropped in,
// with none.
func pluginFrom(lib *library) (from, url string) {
	plug := pluginOf(lib)
	if plug == nil {
		return "", ""
	}
	if o := plug.Origin(); o != nil {
		return o.Repo, "https://github.com/" + o.Repo
	}
	return T("From this computer"), ""
}

// pluginUpdateButton installs the new version of a plugin from GitHub, when
// there's one.
func (a *app) pluginUpdateButton(lib *library) {
	plug := pluginOf(lib)
	if plug == nil {
		return
	}
	o := plug.Origin()
	if o == nil {
		return
	}
	in := &a.installer
	in.init()
	versionMemo := ui.NewMemo(func() string {
		a.settingsRev.Get()
		in.rev.Get()
		if v, ok := a.settings.PluginUpdates[lib.id]; ok && plugin.IsNewer(v, o.Version) {
			return v
		}
		return ""
	})
	ui.Show(func() bool { return versionMemo.Get() != "" }, func() {
		updating := func() bool {
			in.rev.Get()
			return in.updating[lib.id]
		}
		ui.Button(func() string {
			if updating() {
				return T("Updating…")
			}
			return Tf("Update to %s", versionMemo.Get())
		}).Key("update").Disabled(updating).OnClick(func() {
			a.updatePlugin(lib)
		})
	})
}

// pluginUpdateError says what went wrong updating a plugin, if anything did,
// or what checking it for a new version came to.
func (a *app) pluginUpdateError(lib *library, p palette) {
	in := &a.installer
	in.init()
	type msgState struct {
		err     string
		checked checkResult
	}
	st := ui.NewMemo(func() msgState {
		in.rev.Get()
		return msgState{
			err:     in.updateErr[lib.id],
			checked: in.checked[lib.id],
		}
	})
	ui.DynamicOn(st.Get, func(m msgState) {
		if m.err != "" {
			ui.Text(m.err).Style(s.FontSize(12), s.TextColor(p.accent), s.LineHeight(1.4))
			return
		}
		switch m.checked {
		case checking:
			ui.Text(T("Checking for updates…")).Style(s.FontSize(12), s.TextColor(p.muted))
		case upToDate:
			ui.Text(T("Up to date")).Style(s.FontSize(12), s.TextColor(p.muted))
		case checkFailed:
			ui.Text(T("Couldn't check for updates")).Style(s.FontSize(12), s.TextColor(p.accent))
		}
	})
}

// pluginMenu is what else can be done with a plugin: showing its folder, and
// removing it, but the last one on, as there would be nothing to show.
func (a *app) pluginMenu(lib *library, p palette) {
	plug := pluginOf(lib)
	if plug == nil {
		return
	}
	more := iconButton(iconMore, 16, p.muted, Tf("More for %s", lib.name())).Key("more")
	more.Menu(func(m *ui.Menu) {
		if plug.Origin() != nil {
			busy := a.installer.checked[lib.id] == checking || a.installer.updating[lib.id]
			m.Item(T("Check for Updates")).Disabled(busy).OnClick(func() {
				a.checkPluginUpdate(lib)
			})
		}
		m.Item(T("Show Folder")).OnClick(func() {
			revealFolder(plug.Dir())
		})
		m.Separator()
		last := len(a.libs) == 1 && a.libs[0] == lib
		m.Item(T("Remove…")).Disabled(last || a.installer.updating[lib.id]).OnClick(func() {
			confirmRemovePlugin(a, lib.name(), func() { a.removePlugin(lib) })
		})
	})
}
