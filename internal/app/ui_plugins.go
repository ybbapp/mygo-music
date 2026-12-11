package app

import (
	"hash/fnv"
	"log"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"mygo-music/internal/local"
	"mygo-music/internal/music"
	"mygo-music/internal/plugin"
)

// The Plugins page has two tabs, and a + to install a plugin by hand: the plugins
// installed, each with what it asks of the listener; and those others made, as
// the website's plugins page lists them: public repositories on GitHub with the
// plugins' topic. Install on one asks about it, as a link to install it does.

// communityTab is the id of the Plugins page's route on its Community tab; on
// Installed, it has none. In the route, back goes to the tab it was on.
const communityTab = "community"

// fetchCommunity lists a page of the plugins on GitHub; tests replace it.
var fetchCommunity = plugin.Community

// communityFresh is how long a list stays good. GitHub's search allows few
// requests a minute without the listener's token.
const communityFresh = time.Hour

// communityState is what the Plugins page has of the plugins on GitHub: those a
// search found, or all of them, a page at a time.
type communityState struct {
	query    *ui.Signal[string] // what's written in the search field
	searched string             // what the list is of: "" for all
	at       time.Time          // when its first page came, zero until it has
	list     []plugin.Listing
	pages    int // how many pages of it came
	paged    paged
	gen      int        // counts the lists asked for, for an answer about one before to be dropped
	box      ui.Element // the search field's input
	rev      *ui.Signal[int]
}

func (d *communityState) init() {
	if d.query == nil {
		d.query = ui.NewSignal("")
	}
	if d.rev == nil {
		d.rev = ui.NewSignal(0)
	}
}

// loadCommunity shows the list of the Community tab, asking GitHub for it anew
// unless it did a while ago.
func (a *app) loadCommunity() {
	d := &a.community
	d.init()
	if d.paged.loading || !d.at.IsZero() && time.Since(d.at) < communityFresh {
		return
	}
	a.searchCommunity(d.searched)
}

// searchCommunity lists the plugins query finds, all of them for "", from their
// first page.
func (a *app) searchCommunity(query string) {
	d := &a.community
	d.init()
	d.searched, d.list, d.pages, d.paged, d.at = strings.TrimSpace(query), nil, 0, paged{}, time.Time{}
	d.gen++
	bump(d.rev)
	a.moreCommunity()
}

// moreCommunity asks GitHub for the next page of the list.
func (a *app) moreCommunity() {
	d := &a.community
	d.init()
	if d.paged.loading {
		return
	}
	d.paged.loading, d.paged.err = true, ""
	bump(d.rev)
	query, gen := d.searched, d.gen
	page := d.pages + 1
	fetch := fetchCommunity // here, for a test may change it as one before it waits
	go func() {
		got, err := fetch(query, page)
		a.post(func() {
			if d.gen != gen {
				return // the list asked for since takes its place
			}
			d.paged.loading = false
			if err != nil {
				log.Printf("listing plugins: %v", err)
				d.paged.err = T("Couldn't load the plugins")
				bump(d.rev)
				return
			}
			if page == 1 {
				d.at = time.Now()
			}
			// The stars, which order the list, may have moved one already listed
			// onto this page.
			for _, l := range got.Listings {
				if !slices.ContainsFunc(d.list, func(m plugin.Listing) bool { return strings.EqualFold(m.Repo, l.Repo) }) {
					d.list = append(d.list, l)
				}
			}
			d.pages = page
			d.paged.loaded, d.paged.more = true, got.More && len(got.Listings) > 0
			bump(d.rev)
		})
	}()
}

// installedRepos are the repositories the plugins installed came from, in lower
// case, as GitHub takes owner/repo in any.
func (a *app) installedRepos() map[string]bool {
	repos := map[string]bool{}
	for _, lib := range a.allLibs {
		if p := pluginOf(lib); p != nil {
			if o := p.Origin(); o != nil {
				repos[strings.ToLower(o.Repo)] = true
			}
		}
	}
	return repos
}

// pluginsPage is the plugins installed, or those on GitHub, by its tab.
func (a *app) pluginsPage() {
	p := a.pal
	top, bottom := a.insets()
	isCommunity := ui.NewMemo(func() bool {
		return a.route.Get().id == communityTab
	})

	// Keyed by the page, not its tab, for the tabs' capsule to slide over.
	ui.ScrollView().Key("plugins").TrackScroll(a.pageScroll).Style(
		style.Grow(1),
		style.Padding(top+pageGap, pagePad, bottom+48, pagePad),
	).ScrollbarInsets(style.Pad(top, 0, bottom, 0)).Children(func() {
		ui.Row().Style(style.Align(style.Center), style.Gap(12), style.Margin(0, 0, 18, 0)).Children(func() {
			ui.Text(T("Plugins")).Style(style.FontSize(30), style.FontWeight(700), style.LetterSpacing(-0.6), style.Grow(1), style.Shrink(1), style.MinWidth(0), style.SingleLine(true))
			initTab := 0
			if isCommunity.Peek() {
				initTab = 1
			}
			tabSig := ui.NewSignal(initTab)
			ui.Watch(isCommunity.Get, func(comm, _ bool) {
				if comm {
					tabSig.Set(1)
				} else {
					tabSig.Set(0)
				}
			})
			segmented(tabSig, func(i int) {
				a.choosePluginsTab(i == 1)
			}, T("Installed"), T("Community"))
			ui.Box().Style(style.Margin(0, -8, 0, 0)).Children(func() { a.installMenu(p) })
		})
		ui.DynamicOn(isCommunity.Get, func(comm bool) {
			if comm {
				a.communityPlugins(p)
			} else {
				a.installedPlugins(p)
			}
		})
	})
}

// choosePluginsTab shows the Plugins page's Community tab, or else Installed, in
// place of the one showing: back goes to the page before, not the other tab.
func (a *app) choosePluginsTab(community bool) {
	r := a.route.Peek()
	r.id = ""
	if community {
		r.id = communityTab
	}
	a.route.Set(r)
	a.installer.marked = ""
	bump(a.installer.rev)
	a.load(r)
}

// communityPlugins is the plugins on GitHub, or those a search found, as cards
// with a button to install each, more loading as the page nears its end.
func (a *app) communityPlugins(p palette) {
	d := &a.community
	d.init()
	ui.Row().Style(style.Gap(16), style.Align(style.Center), style.Margin(0, 0, 18, 0)).Children(func() {
		ui.Text(T("Plugins made by others bring music from more places. Install only those you trust.")).
			Style(style.FontSize(13), style.TextColor(p.muted), style.LineHeight(1.45), style.Grow(1), style.Shrink(1), style.MinWidth(0))
		a.communitySearch(p)
	})

	colsFn := func() style.TrackList { return style.Repeat(a.columns(260), style.Fr(1)) }

	type viewState struct {
		mode     int
		gen      int
		searched string
	}
	stateMemo := ui.NewMemo(func() viewState {
		d.rev.Get()
		switch {
		case !d.paged.loaded && d.paged.loading:
			return viewState{mode: 0, gen: d.gen}
		case !d.paged.loaded && d.paged.err != "":
			return viewState{mode: 1, gen: d.gen}
		case !d.paged.loaded:
			return viewState{mode: 2, gen: d.gen}
		case len(d.list) == 0 && d.searched != "":
			return viewState{mode: 3, gen: d.gen, searched: d.searched}
		case len(d.list) == 0:
			return viewState{mode: 4, gen: d.gen}
		default:
			return viewState{mode: 5, gen: d.gen}
		}
	})

	ui.DynamicOn(stateMemo.Get, func(st viewState) {
		switch st.mode {
		case 0:
			s := a.pageShimmer()
			ui.Box().Style(style.Columns(colsFn), style.GapX(16), style.GapY(16)).Children(func() {
				for i := range 6 {
					s.bone(14).Key(i).Style(style.Height(150))
				}
			})
		case 1:
			ui.Column().Style(style.Padding(40, 0), style.Gap(12), style.Align(style.Center)).Children(func() {
				ui.Text(func() string { d.rev.Get(); return d.paged.err }).Style(style.FontSize(13), style.TextColor(p.muted))
				ui.Button(T("Retry")).Key("retry").OnClick(func() {
					a.moreCommunity()
				})
			})
		case 2:
		case 3:
			a.empty(Tf("No plugins found for “%s”", st.searched))
		case 4:
			a.empty(T("No plugins yet"))
		case 5:
			installedMemo := ui.NewMemoFunc(func() map[string]bool {
				a.libsRev.Get()
				return a.installedRepos()
			}, func(x, y map[string]bool) bool {
				if len(x) != len(y) {
					return false
				}
				for k, v := range x {
					if y[k] != v {
						return false
					}
				}
				return true
			})
			reposMemo := ui.NewMemoFunc(func() []string {
				d.rev.Get()
				out := make([]string, len(d.list))
				for i := range d.list {
					out[i] = d.list[i].Repo
				}
				return out
			}, slices.Equal)
			ui.Box().Key(st.gen).Style(style.Columns(colsFn), style.GapX(16), style.GapY(16)).Children(func() {
				ui.For(reposMemo, func(repo string) string { return repo }, func(repo string) {
					idx := slices.IndexFunc(d.list, func(m plugin.Listing) bool { return m.Repo == repo })
					if idx < 0 {
						return
					}
					l := d.list[idx]
					a.listingCard(&l, func() bool { return installedMemo.Get()[strings.ToLower(l.Repo)] })
				})
			})
			a.pageFoot(func() paged {
				d.rev.Get()
				return d.paged
			}, a.moreCommunity)
		}
	})
}

// communitySearch is the field that searches the plugins on GitHub, as Enter
// is pressed, its few searches a minute not going on each letter. Emptied, by
// its button or by hand, the list is of them all again.
func (a *app) communitySearch(p palette) {
	d := &a.community
	d.init()
	focused := ui.NewSignal(false)
	clearable := ui.NewMemo(func() bool { return d.query.Get() != "" })

	// Emptied, by its button or by hand, the list is of them all again.
	ui.Watch(d.query.Get, func(raw, _ string) {
		if strings.TrimSpace(raw) == "" && d.searched != "" {
			a.searchCommunity("")
		}
	})

	// The input fills the field, under its icon, so a click anywhere on the field
	// focuses it.
	field := ui.Row().Style(
		style.Width(240), style.Height(30), style.Radius(8), style.Align(style.Stretch), style.NoShrink(true),
		style.BorderWidth(1),
		style.Dynamic(func() style.Attr {
			if focused.Get() {
				return style.Of(
					style.Background(p.bg),
					style.Shadow(style.BoxShadow{Spread: 3, Color: p.accent.Alpha(0.25)}),
					style.BorderColor(p.accent.Alpha(0.6)),
				)
			}
			return style.Of(style.Background(p.hover), style.BorderColor(p.hairline))
		}),
	)
	field.Children(func() {
		in := ui.TextInputBase(d.query).Placeholder(T("Search Plugins")).OnSubmit(func() {
			if q := strings.TrimSpace(d.query.Peek()); q != d.searched {
				a.searchCommunity(q)
			}
		})
		in.Key("search-plugins").Ref(&d.box).
			Label(T("Search Plugins")).
			Style(
				style.Grow(1), style.MinWidth(0), style.PaddingStart(29), style.FontSize(13),
				style.PaddingEnd(func() float32 {
					if clearable.Get() {
						return 28
					}
					return 10
				}),
			).
			OnFocus(func(f bool) { focused.Set(f) })
		_ = in
		ui.Icon(iconSearch).Style(style.Width(13), style.Height(13), style.TextColor(p.muted), style.Position(style.Absolute), style.Left(9), style.Top(8.5)).IgnoreInput(true)
		ui.Show(clearable.Get, func() {
			x := ui.ButtonBase().Key("clear").Style(
				style.Width(22), style.Height(22),
				style.Align(style.Center), style.Justify(style.Center),
				style.Position(style.Absolute), style.Right(4), style.Top(4),
			).KeepFocus().FocusRing(false).Label(T("Clear Search"))
			hovered := ui.NewSignal(false)
			x.OnHover(func(in bool) { hovered.Set(in) })
			x.Children(func() {
				ui.Box().Style(
					style.Width(14), style.Height(14), style.Radius(7),
					style.Align(style.Center), style.Justify(style.Center),
					style.Background(func() style.Color {
						if hovered.Get() {
							return p.muted
						}
						return p.faint
					}),
				).Children(func() {
					ui.Icon(iconX).Style(style.Width(8), style.Height(8), style.TextColor(p.bg))
				})
			})
			x.OnClick(func() {
				d.query.Set("")
			})
		})
	})
}

// installedPlugins are the plugins installed, a card each, in the order the
// source switcher has them: the built-in source's first.
func (a *app) installedPlugins(p palette) {
	libs := ui.NewMemoFunc(func() []*library {
		a.libsRev.Get()
		return slices.Clone(a.allLibs)
	}, slices.Equal)
	ui.Column().Key("installed").Style(style.Gap(12)).Children(func() {
		ui.For(libs, func(lib *library) *library { return lib }, func(lib *library) {
			if lib.id == local.ID {
				if a.local != nil {
					a.localCard(lib, p)
				}
				return
			}
			a.pluginCard(lib, p)
		})
	})
}

// pluginTileSize is the size of the square at the start of a plugin's card.
const pluginTileSize = 40

// pluginCard is a plugin: what it is, where it came from and who's signed in, and
// its controls, in its head; and under it, while it's on, what it can reach and
// what it asks of the listener.
func (a *app) pluginCard(lib *library, p palette) {
	info := lib.src.Info()
	enabled := ui.NewMemo(func() bool {
		a.libsRev.Get()
		return a.pluginEnabled(lib)
	})
	g, guards := lib.src.(guarded)
	asks := guards && (len(g.Permissions().Network) > 0 || len(g.Permissions().Process) > 0)

	// A source not yet used hasn't said who's signed in: asked now, its
	// card offers no sign-in to someone who already is.
	ui.Watch(func() bool {
		lib.accountRev.Get()
		return enabled.Get() && lib.account == nil && lib.accountUnknown()
	}, func(want, _ bool) {
		if want {
			a.loadAccount(lib)
		}
	})

	showBody := ui.NewMemo(func() bool {
		return enabled.Get() && (asks || len(info.Settings) > 0)
	})

	a.pluginFrame(p, lib, enabled.Get, func() {
		a.pluginTile(lib)
	}, func() {
		ui.Row().Style(style.Gap(6), style.Align(style.Baseline), style.MinWidth(0)).Children(func() {
			ui.Text(lib.name()).Style(style.FontSize(14.5), style.FontWeight(600), style.SingleLine(true), style.Shrink(1), style.MinWidth(0))
			if info.Version != "" {
				ui.Text(info.Version).Style(style.FontSize(12), style.TextColor(p.faint), style.SingleLine(true), style.NoShrink(true))
			}
		})
		// Where it came from, a link to its repository, and who's signed in.
		from, repoURL := pluginFrom(lib)
		signedIn := ui.NewMemo(func() string {
			lib.accountRev.Get()
			a.libsRev.Get()
			if enabled.Get() && !lib.needsSetup && lib.account != nil {
				return Tf("Signed in as %s", lib.account.Name)
			}
			return ""
		})
		ui.Show(func() bool { return from != "" || signedIn.Get() != "" }, func() {
			ui.Row().Style(style.MinWidth(0)).Children(func() {
				if repoURL != "" {
					ui.Link(from, repoURL).Style(style.FontSize(12), style.TextColor(p.muted), style.SingleLine(true), style.NoShrink(true)).Tooltip(T("Open on GitHub"))
				} else if from != "" {
					ui.Text(from).Style(style.FontSize(12), style.TextColor(p.muted), style.SingleLine(true), style.NoShrink(true))
				}
				ui.Show(func() bool { return signedIn.Get() != "" }, func() {
					ui.Text(func() string {
						s := signedIn.Get()
						if from != "" && s != "" {
							return " · " + s
						}
						return s
					}).Style(style.FontSize(12), style.TextColor(p.muted), style.SingleLine(true), style.Shrink(1), style.MinWidth(0))
				})
			})
		})
		ui.Show(func() bool {
			a.libsRev.Get()
			lib.accountRev.Get()
			return enabled.Get() && lib.needsSetup
		}, func() {
			notice(p, func() string {
				a.libsRev.Get()
				lib.accountRev.Get()
				return setupNotice(lib, lib.src.Info())
			})
		})
		a.pluginUpdateError(lib, p)
	}, func() {
		a.pluginUpdateButton(lib)
		authMode := ui.NewMemo(func() int {
			lib.accountRev.Get()
			if !enabled.Get() {
				return 0
			}
			if lib.account == nil && lib.accountUnknown() {
				return 0
			}
			if lib.account != nil && lib.can("signOut") {
				return 1
			}
			if lib.account == nil && lib.can("signIn") {
				return 2
			}
			return 0
		})
		ui.DynamicOn(authMode.Get, func(m int) {
			switch m {
			case 1:
				ui.Button(T("Sign Out")).Key("sign-out").OnClick(func() {
					a.signOut(lib)
				})
			case 2:
				ui.PrimaryButton(T("Sign In")).Key("sign-in").OnClick(func() {
					a.promptSignIn(lib)
				})
			}
		})
		a.pluginMenu(lib, p)
		a.pluginSwitch(lib)
	}, showBody.Get, func() {
		if asks {
			a.pluginPermissions(lib, g, p)
		}
		if len(info.Settings) > 0 {
			a.pluginSettings(lib, info.Settings, p)
		}
	})
}

// pluginSettings lays out a plugin's settings cleanly: consecutive items sharing
// a Section are grouped with a subtle divider and title, boolean switches span
// full width instead of colliding with text inputs, and field controls line up
// in a balanced grid.
func (a *app) pluginSettings(lib *library, settings []music.Setting, p palette) {
	ui.Column().Key("settings").Style(style.Gap(16)).Children(func() {
		for i := 0; i < len(settings); {
			section := settings[i].Section
			end := i + 1
			for end < len(settings) && settings[end].Section == section {
				end++
			}
			group := settings[i:end]
			if i > 0 {
				ui.Box().Style(style.Height(1), style.Background(p.hairline))
			}
			ui.Column().Key(i).Style(style.Gap(12)).Children(func() {
				if section != "" {
					ui.Text(section).Style(style.FontSize(12), style.FontWeight(600), style.TextColor(p.muted))
				}
				for j := 0; j < len(group); {
					if group[j].Type == "boolean" {
						a.sourceSetting(lib, group[j], p)
						j++
						continue
					}
					runEnd := j + 1
					for runEnd < len(group) && group[runEnd].Type != "boolean" {
						runEnd++
					}
					ui.Box().Key(j).Style(
						style.Columns(func() style.TrackList { return style.Repeat(a.settingColumns(), style.Fr(1)) }),
						style.GapX(24), style.GapY(14),
					).Children(func() {
						for _, st := range group[j:runEnd] {
							a.sourceSetting(lib, st, p)
						}
					})
					j = runEnd
				}
			})
			i = end
		}
	})
}

// localCard is the built-in source: how much music it found, and the folders it
// looks in, each to take away.
func (a *app) localCard(lib *library, p palette) {
	enabled := ui.NewMemo(func() bool {
		a.libsRev.Get()
		return a.pluginEnabled(lib)
	})
	folders := ui.NewMemoFunc(func() []string {
		a.localRev.Get()
		return a.local.Folders()
	}, slices.Equal)
	showBody := ui.NewMemo(func() bool {
		return enabled.Get() && len(folders.Get()) > 0
	})

	a.pluginFrame(p, lib, enabled.Get, func() {
		ui.Box().Style(style.Width(pluginTileSize), style.Height(pluginTileSize), style.Radius(10), style.Background(p.accent), style.Align(style.Center), style.Justify(style.Center), style.NoShrink(true)).Children(func() {
			ui.Icon(iconNote).Style(style.Width(20), style.Height(20), style.TextColor(p.onAccent))
		})
	}, func() {
		ui.Text(T("Local Files")).Style(style.FontSize(14.5), style.FontWeight(600), style.SingleLine(true))
		ui.Text(func() string {
			a.localRev.Get()
			f := folders.Get()
			status := T("Add the folders where your music lives")
			if a.local.Scanning() {
				status = T("Looking for music…")
			} else if len(f) > 0 {
				status = Tf("%d songs found", a.local.TrackCount())
			}
			return T("Built-in") + " · " + status
		}).Style(style.FontSize(12), style.TextColor(p.muted), style.SingleLine(true))
	}, func() {
		ui.Show(showBody.Get, func() {
			ui.Button(T("Rescan")).Key("rescan").Disabled(func() bool {
				a.localRev.Get()
				return a.local.Scanning()
			}).OnClick(func() {
				a.local.Rescan()
			})
		})
		ui.Show(enabled.Get, func() {
			ui.Button(T("Add Folder…")).Key("add-folder").OnClick(func() {
				a.addMusicFolder()
			})
		})
		a.pluginSwitch(lib)
	}, showBody.Get, func() {
		ui.Column().Style(style.Gap(2), style.Margin(-6, -8)).Children(func() {
			ui.For(folders, func(dir string) string { return dir }, func(dir string) {
				ui.Row().Key(dir).Style(
					style.Height(36), style.Padding(0, 8, 0, 8), style.Gap(10), style.Radius(8), style.Align(style.Center),
					style.Hover(style.Background(p.hover)),
				).Children(func() {
					ui.Icon(iconFolder).Style(style.Width(15), style.Height(15), style.TextColor(p.muted), style.NoShrink(true))
					ui.Text(dir).Style(style.FontSize(12.5), style.SingleLine(true), style.Grow(1), style.Shrink(1), style.MinWidth(0))
					iconButton(iconX, 13, p.muted, Tf("Remove %s", dir)).Key("remove").Tooltip(T("Remove")).OnClick(func() {
						a.local.RemoveFolder(dir)
					})
				})
			})
		})
	})
}

// pluginFrame is a plugin's card: in its head, its tile, what's said of it, and
// its controls at the end; and under a hairline, body, if there's one, lined up
// with what's said. One that's off fades, but for its controls. One just
// installed is ringed in the accent, and scrolled to as it first shows.
func (a *app) pluginFrame(p palette, lib *library, enabledFn func() bool, tile, about, controls func(), showBody func() bool, body func()) {
	in := &a.installer
	in.init()
	marked := ui.AnimateTo(func() float32 {
		in.rev.Get()
		return boolTo(in.marked == lib.id)
	}, ui.Animation{Duration: 240 * time.Millisecond})

	fadeFn := func() float32 {
		if !enabledFn() {
			return 0.5
		}
		return 1
	}

	card := ui.Column().Key(lib.id).Style(
		style.Radius(14),
		style.Background(p.bg),
		style.BorderWidth(1),
		style.BorderColor(func() style.Color {
			m := marked.Get()
			if m <= 0.001 {
				return p.hairline
			}
			return p.hairline.Mix(p.accent, m)
		}),
		style.Dynamic(func() style.Attr {
			m := marked.Get()
			if m <= 0.001 {
				return style.Shadow(style.BoxShadow{Y: 1, Blur: 2, Color: style.RGBA(0, 0, 0, 0.03)})
			}
			return style.Shadow(
				style.BoxShadow{Y: 1, Blur: 2, Color: style.RGBA(0, 0, 0, 0.03)},
				style.BoxShadow{Spread: 3 * m, Color: p.accent.Alpha(0.18 * m)},
			)
		}),
	)

	ui.Watch(func() bool {
		in.rev.Get()
		return in.marked == lib.id && in.reveal
	}, func(reveal, _ bool) {
		if reveal {
			in.reveal = false
			card.ScrollIntoView(ui.ScrollIntoViewOptions{Align: style.Center, Animation: &ui.Smooth})
		}
	})

	card.Children(func() {
		ui.Row().Style(style.Padding(14, 16), style.Gap(12), style.Align(style.Center), style.MinHeight(pluginTileSize+28)).Children(func() {
			ui.Box().Style(style.NoShrink(true), ui.LiveOpacity(fadeFn)).Children(tile)
			ui.Column().Style(style.Grow(1), style.Shrink(1), style.MinWidth(0), style.Gap(3), ui.LiveOpacity(fadeFn)).Children(about)
			ui.Row().Style(style.Gap(8), style.Align(style.Center), style.NoShrink(true)).Children(controls)
		})
		ui.Show(showBody, func() {
			ui.Box().Style(style.Height(1), style.Background(p.hairline))
			ui.Column().Style(style.Padding(14, 16, 16, 16+pluginTileSize+12), style.Gap(14)).Children(body)
		})
	})
}

// pluginPermissions says what a plugin can reach, and asks before it may start
// programs, which can do anything the listener can. It may not until they say.
func (a *app) pluginPermissions(lib *library, g guarded, p palette) {
	perms := g.Permissions()
	ui.Column().Key("perms").Style(style.Gap(10)).Children(func() {
		if len(perms.Network) > 0 {
			reach := Tf("Can reach %s", strings.Join(perms.Network, ", "))
			if slices.Contains(perms.Network, "*") {
				reach = T("Can reach any website")
			}
			ui.Row().Style(style.Gap(8), style.Align(style.Center)).Children(func() {
				ui.Icon(iconGlobe).Style(style.Width(14), style.Height(14), style.TextColor(p.muted), style.NoShrink(true))
				ui.Text(reach).Style(style.FontSize(12.5), style.TextColor(p.muted), style.LineHeight(1.4), style.Shrink(1), style.MinWidth(0))
			})
		}
		if len(perms.Process) == 0 {
			return
		}
		// Allowed, it's a line as the network's is; not yet, it asks, in the
		// accent's tint, for it may be what the plugin needs to work.
		granted := ui.NewMemo(func() bool {
			a.libsRev.Get()
			return g.Granted()
		})
		colorFn := func() style.Color {
			if granted.Get() {
				return p.muted
			}
			return p.text
		}
		box := ui.Row().Style(
			style.Gap(10), style.Align(style.Center),
			style.Dynamic(func() style.Attr {
				if !granted.Get() {
					return style.Of(
						style.Padding(10, 12), style.Radius(10),
						style.Background(p.accent.Alpha(0.08)),
						style.BorderWidth(1), style.BorderColor(p.accent.Alpha(0.18)),
						style.Margin(2, 0, 0, 0),
					)
				}
				return style.Of()
			}),
		)
		box.Children(func() {
			ui.Icon(iconTerminal).Style(style.Width(14), style.Height(14), style.TextColor(colorFn), style.NoShrink(true))
			ui.Text(func() string {
				if granted.Get() {
					return T("Allowed to start programs")
				}
				return programsWarning(perms.Process)
			}).Style(style.FontSize(12.5), style.TextColor(colorFn), style.LineHeight(1.4), style.Grow(1), style.Shrink(1), style.MinWidth(0))
			ui.Button(func() string {
				if granted.Get() {
					return T("Stop Allowing")
				}
				return T("Allow Programs")
			}).Key("grant").OnClick(func() {
				a.grantPrograms(lib, g, !granted.Peek())
			})
		})
	})
}

// boolTo is 1 for true and 0 for false, as an animation's target.
func boolTo(on bool) float32 {
	if on {
		return 1
	}
	return 0
}

// settingColumns is how many of a plugin's settings fit side by side in its card.
func (a *app) settingColumns() int {
	w := ui.Current().Size().Get().Width
	inner := w - sidebarWidth - 2*pagePad - (16 + pluginTileSize + 12) - 16
	if inner >= 2*320+24 {
		return 2
	}
	return 1
}

// ownerAvatar is the picture of an account on GitHub, at the size of a plugin's
// tile; tests replace it, to reach no network.
var ownerAvatar = func(owner string) string {
	return "https://github.com/" + url.PathEscape(owner) + ".png?size=120"
}

// pluginIcon is the picture on a plugin's tile: the icon it names, or else, for
// one installed from GitHub, its owner's picture; or "" for none.
func pluginIcon(lib *library) string {
	plug := pluginOf(lib)
	if plug == nil {
		return ""
	}
	if icon := plug.Icon(); icon != "" {
		return icon
	}
	if o := plug.Origin(); o != nil {
		owner, _, _ := strings.Cut(o.Repo, "/")
		return ownerAvatar(owner)
	}
	return ""
}

// pluginTile is the square at the start of a plugin's card: its icon, fading in
// over its monogram, which stays where there's none, or it doesn't load.
func (a *app) pluginTile(lib *library) {
	icon := pluginIcon(lib)
	key := sized(icon, pluginTileSize*3)
	if icon == "" {
		monogram(lib.name(), lib.id)
		return
	}
	if bmp := bitmap(a.art.get(key, false)); bmp != nil {
		ui.Box().Style(style.Width(pluginTileSize), style.Height(pluginTileSize), style.Radius(10), style.NoShrink(true)).Children(func() {
			artImage(bmp, 10)
		})
		return
	}
	bmpMemo := ui.NewMemo(func() *ui.Bitmap { return bitmap(a.art.watch(key, false)) })
	op := ui.NewAnimated(0, artFade)
	ui.Watch(bmpMemo.Get, func(bmp, _ *ui.Bitmap) {
		if bmp != nil {
			op.Set(1)
		}
	})
	ui.Box().Style(style.Width(pluginTileSize), style.Height(pluginTileSize), style.Radius(10), style.NoShrink(true)).Children(func() {
		ui.Show(func() bool { return op.Get() < 1 }, func() {
			monogram(lib.name(), lib.id)
		})
		ui.Show(func() bool { return bmpMemo.Get() != nil }, func() {
			ui.Image(func() ui.ImageSource { return bmpMemo.Get() }).Fit(ui.Cover).Style(
				style.Position(style.Absolute), style.Top(0), style.Left(0), style.Right(0), style.Bottom(0),
				style.Radius(10), ui.LiveOpacity(op),
			)
		})
	})
}

// monogram is a plugin's tile: the first letter of its name, on a color of its
// own, which its ID chooses, to stay the same as it's renamed.
func monogram(name, id string) {
	letter := "?"
	for _, r := range strings.TrimSpace(name) {
		letter = strings.ToUpper(string(r))
		break
	}
	h := fnv.New32a()
	h.Write([]byte(id))
	hue := float32(h.Sum32() % 360)
	top, bottom := style.Oklch(0.7, 0.14, hue), style.Oklch(0.56, 0.16, hue+20)
	ui.Box().Style(
		style.Width(pluginTileSize), style.Height(pluginTileSize), style.Radius(10), style.NoShrink(true),
		style.Align(style.Center), style.Justify(style.Center),
		ui.GradientFill(ui.LinearGradient{From: top, To: bottom, Angle: 180}),
	).Children(func() {
		ui.Text(letter).Style(style.FontSize(18), style.FontWeight(700), style.TextColor(style.RGB(255, 255, 255)))
	})
}

// notice says what a plugin wants before it works, in the accent's color, by a
// dot of it.
func notice(p palette, text func() string) {
	ui.Row().Style(style.Gap(6), style.Align(style.Start), style.Margin(2, 0, 0, 0)).Children(func() {
		ui.Box().Style(style.Width(6), style.Height(6), style.Radius(3), style.Background(p.accent), style.Margin(5, 0, 0, 0), style.NoShrink(true))
		ui.Text(text).Style(style.FontSize(12), style.TextColor(p.accent), style.LineHeight(1.4), style.Shrink(1), style.MinWidth(0))
	})
}

// listingCard is a plugin on GitHub: who made it and what it does, a link to its
// repository, and Install, or that it is.
func (a *app) listingCard(l *plugin.Listing, installedFn func() bool) {
	p := a.pal
	in := &a.installer
	in.init()
	repo := l.Repo
	name := l.Name
	ui.Column().Key(repo).Style(style.Padding(16), style.Gap(10), style.Radius(14), style.Background(p.hover), style.BorderWidth(0.5), style.BorderColor(p.hairline)).Children(func() {
		ui.Row().Style(style.Gap(10), style.Align(style.Center)).Children(func() {
			a.avatar(l.Avatar, 36, p.press)
			ui.Column().Style(style.Grow(1), style.Shrink(1), style.MinWidth(0), style.Gap(2)).Children(func() {
				ui.Link(l.Name, l.URL).Style(style.FontSize(14), style.FontWeight(600), style.TextColor(p.text), style.SingleLine(true)).Tooltip(T("Open on GitHub"))
				ui.Text(l.Owner).Style(style.FontSize(12), style.TextColor(p.muted), style.SingleLine(true))
			})
		})
		desc := l.Description
		if desc == "" {
			desc = l.Repo
		}
		ui.Text(desc).Style(style.FontSize(12.5), style.TextColor(p.muted), style.LineHeight(1.4), style.Grow(1), style.MaxLines(2), style.MinHeight(35))
		ui.Row().Style(style.Gap(8), style.Align(style.Center)).Children(func() {
			ui.Icon(iconStar).Style(style.Width(13), style.Height(13), style.TextColor(p.faint))
			ui.Text(count(l.Stars)).Style(style.FontSize(12), style.TextColor(p.muted), style.Grow(1))
			ui.Show(installedFn, func() {
				ui.Row().Style(style.Gap(4), style.Align(style.Center), style.Height(28)).Children(func() {
					ui.Icon(iconCheck).Style(style.Width(13), style.Height(13), style.TextColor(p.muted))
					ui.Text(T("Installed")).Style(style.FontSize(12.5), style.FontWeight(500), style.TextColor(p.muted))
				})
			}, func() {
				busy := ui.NewMemo(func() bool {
					in.rev.Get()
					return in.busy && strings.EqualFold(in.repo.Get(), repo)
				})
				ui.Button(func() string {
					if busy.Get() {
						return T("Downloading…")
					}
					return T("Install")
				}).Key("install").Label(Tf("Install %s", name)).Disabled(busy.Get).OnClick(func() {
					if !busy.Peek() {
						a.installRepo(repo)
					}
				})
			})
		})
	})
}
