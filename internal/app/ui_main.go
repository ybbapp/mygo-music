package app

import (
	"runtime"
	"time"

	"github.com/egoist/mygo/plugins/glass"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"mygo-music/internal/music"
)

const sidebarWidth = 232

func (a *app) view() {
	c := ui.Current()
	c.SetThemes(appThemes())
	a.pal = appPalette
	p := a.pal

	a.shortcuts()
	a.watchPlaybackClock()

	// Back to the front, after the listener may have changed their
	// playlists elsewhere.
	active := c.WindowActive()
	ui.Watch(active.Get, func(on, _ bool) {
		if on && a.wasBehind {
			a.freshen()
		}
		a.wasBehind = !on
	})

	vib := c.Vibrancy()
	c.Root().Style(s.Dynamic(func() s.Attr {
		if vib.Get() {
			return s.Background(s.Transparent)
		}
		return s.Attr{}
	}))

	// Mirror scroll edges from pageScroll so both UI and tests read them.
	ui.Watch(func() [2]bool {
		y := a.pageScroll.Y()
		maxY := a.pageScroll.MaxY()
		extra := float32(32)
		switch a.route.Get().page {
		case pageHome, pageShows, pageStations, pagePlugins:
			extra = 48
		}
		return [2]bool{y > 0.5, maxY-y > extra+0.5}
	}, func(edges, _ [2]bool) {
		a.underTop.Set(edges[0])
		a.underBottom.Set(edges[1])
	})

	// Show toasts when they change.
	ui.Watch(a.toast.Get, func(msg, _ string) {
		if msg != "" {
			c.Toast(msg)
		}
	})

	// Keep the window buttons light over Now Playing's dark backdrop.
	npOpen := ui.NewMemo(func() bool {
		return a.nowPlaying.Get() && a.ps.track.Get() != nil
	})
	ui.Watch(npOpen.Get, func(open, _ bool) {
		a.syncNPButtons(open)
	})

	// Keep the notch and other windows in step with playback.
	ui.Watch(func() int { return a.ps.rev.Get() }, func(_, _ int) {
		a.syncWindows()
	})

	root := ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill))
	// Space plays and pauses wherever the focus is, as in Music, except while
	// typing in the search box.
	root.OnKey(func(ev ui.KeyEvent) bool {
		if ev.Mods == 0 && ev.Key == ui.KeySpace && !a.searchBox.Focused() {
			a.pl.TogglePlay()
			return true
		}
		return false
	})
	ui.Show(func() bool { return !a.searchBox.Focused() }, func() {
		ui.Shortcut(0, ui.KeySpace, a.pl.TogglePlay)
	})

	npCovered := ui.NewMemo(func() bool {
		return npOpen.Get() && a.npT.Get() >= 1 && a.npShift.Get() == 0 && !a.npHeld.Get()
	})

	root.Children(func() {
		page := ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Stretch))
		page.Children(func() {
			ui.Show(func() bool { return !npCovered.Get() }, func() {
				side := ui.Column().Style(
					s.Width(sidebarWidth),
					s.Dynamic(func() s.Attr {
						if !vib.Get() {
							return s.Background(p.sidebar)
						}
						return s.Attr{}
					}),
				)
				side.Children(func() { a.sidebar() })
				// Keyed, so that a popover of the sidebar opening or closing
				// keeps what the page and its bars hold, their edges' fades.
				ui.Box().Key("main").Style(s.Grow(1), s.Background(p.bg)).Children(func() {
					a.content()
					// The bars float over the page, which scrolls under them:
					// positioned, they paint over it.
					a.pageTop()
					a.playerBar()
				})
			})
		})
		a.nowPlayingLayer(npOpen)
	})
	a.signInDialog(a.pal)
	a.installDialog(a.pal)
	a.playlistNameDialog()
	a.deletePlaylistDialog()
	// Flush any likes queued during initial mount immediately.
	a.likesQueued = false
	a.askLikes()
}

// watchPlaybackClock ticks a.ps.pos at each second boundary while playing.
func (a *app) watchPlaybackClock() {
	c := ui.Current()
	ui.Watch(func() bool {
		return a.ps.playing.Get() && a.ps.ready.Get()
	}, func(live, _ bool) {
		if !live {
			return
		}
		var cancel func()
		var schedule func()
		schedule = func() {
			pos := a.pl.Position()
			a.ps.pos.Set(pos)
			if !a.pl.Playing() || !a.pl.Ready() {
				return
			}
			d := time.Second - pos%time.Second + 10*time.Millisecond
			cancel = c.After(d, schedule)
		}
		pos := a.pl.Position()
		cancel = c.After(time.Second-pos%time.Second+10*time.Millisecond, schedule)
		ui.OnCleanup(func() {
			if cancel != nil {
				cancel()
			}
		})
	})
}

func (a *app) shortcuts() {
	// The side buttons of a mouse, the keys of keyboards that have them
	// and swipes between pages, and the keys of Music.
	ui.Shortcut(0, ui.KeyBack, a.back)
	ui.Shortcut(0, ui.KeyForward, a.goForward)
	ui.Shortcut(ui.Cmd, ui.KeyBracketLeft, a.back)
	ui.Shortcut(ui.Cmd, ui.KeyBracketRight, a.goForward)
	ui.Shortcut(ui.Cmd, ui.KeyF, func() {
		a.nowPlaying.Set(false)
		ui.Flush()
		a.searchBox.Focus()
	})
	ui.Show(a.nowPlaying, func() {
		ui.Shortcut(0, ui.KeyEscape, func() { a.nowPlaying.Set(false) })
		// ⌘ and a number choose Now Playing's tab of that place.
		ui.Dynamic(func() {
			if a.ps.track.Get() == nil {
				return
			}
			a.settingsRev.Get()
			a.captions.rev.Get()
			for i, t := range a.npTabs() {
				pane := t.pane
				ui.Shortcut(ui.Cmd, ui.Key1+ui.Key(i), func() { a.choosePane(pane) })
			}
		})
	})
}

// open opens a page, remembering the one before for the back button, and
// closes Now Playing over it, though it is the page open. A page of another
// source makes that source the active one.
func (a *app) open(r route) {
	a.nowPlaying.Set(false)
	cur := a.route.Peek()
	if r.src == "" {
		r.src = cur.src
	}
	if r == cur {
		return
	}
	a.history, a.forward = append(a.history, cur), nil
	bump(a.historyRev)
	a.show(r)
}

// show shows the page of r.
func (a *app) show(r route) {
	if r.src == "" {
		r.src = a.route.Peek().src
	}
	a.installer.marked = "" // a plugin just installed is marked until the listener leaves
	bump(a.installer.rev)
	lib := a.libOf(r.src)
	if lib == nil {
		// Its source went away since: the active one's Home instead.
		r = route{page: pageHome, src: a.library.id}
		lib = a.library
	}
	a.activate(lib)
	if r != a.route.Peek() {
		a.clearTrackSelection()
	}
	a.route.Set(r)
	if r.page == pageSearch {
		a.query.Set(r.query)
		a.searched = r
		bump(lib.pageRev)
	}
	a.load(r)
}

// load loads what the page of r shows, unless it has.
func (a *app) load(r route) {
	lib := a.libOf(r.src)
	if lib == nil {
		return
	}
	switch r.page {
	case pageHome:
		a.freshenHome()
	case pagePlaylist:
		a.loadPlaylist(lib, r.id, false)
	case pageSearch:
		a.loadSearch(r, false)
	case pageArtist:
		a.loadArtist(lib, r.id)
	case pageAlbum:
		a.loadAlbum(lib, r.id)
	case pageShow:
		a.loadShow(lib, r.id)
	case pageShows:
		a.loadSubscribed(lib)
	case pageStations:
		a.loadStations(lib)
	case pageLiked:
		if !lib.likedPaged.loaded {
			a.loadLikedPage(lib)
		} else {
			a.freshenLiked(lib)
		}
	case pageSavedAlbums:
		if !lib.savedAlbumsPaged.loaded {
			a.loadSavedAlbums(lib)
		}
	case pageBrowse:
		a.loadBrowse(lib, r.id, false)
	case pageSection:
		if r.id != "" {
			a.loadBrowse(lib, r.id, false)
		}
	case pagePlugins:
		if r.id == communityTab {
			a.loadCommunity()
		}
	}
}

// back goes to the page before, as the back button of a mouse does, or
// closes Now Playing, which covers the pages.
func (a *app) back() {
	if a.nowPlaying.Peek() {
		a.nowPlaying.Set(false)
		return
	}
	if len(a.history) == 0 {
		return
	}
	a.forward = append(a.forward, a.route.Peek())
	r := a.history[len(a.history)-1]
	a.history = a.history[:len(a.history)-1]
	bump(a.historyRev)
	a.show(r)
}

// goForward goes to the page back left, as the forward button of a mouse
// does.
func (a *app) goForward() {
	if len(a.forward) == 0 {
		return
	}
	a.history = append(a.history, a.route.Peek())
	r := a.forward[len(a.forward)-1]
	a.forward = a.forward[:len(a.forward)-1]
	bump(a.historyRev)
	a.nowPlaying.Set(false)
	a.show(r)
}

func (a *app) sidebar() {
	// Under the window buttons where they sit over the sidebar, as the
	// traffic lights do; elsewhere, as close to the top as to the sides.
	tb := ui.Current().TitleBar()
	// Where nothing in it takes the press, the sidebar moves the window, as
	// the title bar it reaches up into would.
	ui.Column().Style(
		s.Width(s.Fill), s.Height(s.Fill), s.Gap(4),
		s.Dynamic(func() s.Attr {
			top := float32(14)
			if tb.Get().Left > 0 {
				top = topBar() + 4
			}
			return s.Padding(top, 14, 14, 14)
		}),
	).DragWindow().Children(func() {
		a.sourceSwitcher()
		ui.Show(func() bool {
			a.libsRev.Get()
			lib := a.libSig.Get()
			return lib != nil && lib.can("search")
		}, func() {
			a.searchField()
		})

		ui.ScrollView().Key("nav").TrackScroll(a.navScroll).Style(s.Grow(1), s.Margin(0, -6), s.Padding(0, 6), s.Gap(4)).Children(func() {
			ui.Dynamic(func() {
				a.libsRev.Get()
				a.settingsRev.Get()
				lib := a.libSig.Get()
				if lib == nil {
					return
				}
				for _, n := range a.sidebarItems() {
					a.navItem(n.icon, n.label, n.route)
				}
			})
			a.downloadNav()
			ui.Dynamic(func() {
				lib := a.libSig.Get()
				if lib == nil {
					return
				}
				lib.pageRev.Get()
				if lib.searched.query != "" && lib.searched.src == lib.id {
					a.navItem(iconSearch, T("Search Results"), lib.searched)
				}
			})
			ui.Show(func() bool {
				a.libsRev.Get()
				lib := a.libSig.Get()
				return lib != nil && lib.can("playlists")
			}, func() {
				a.myPlaylists(T("My Playlists"), true, a.mineCollapsed)
				a.myPlaylists(T("Saved Playlists"), false, a.savedCollapsed)
			})
		})

		// The plugins others made are the app's, whichever source is active.
		a.navItem(iconPlug, T("Plugins"), route{page: pagePlugins})
		a.accountRow()
	})
}

func (a *app) navItem(icon *ui.SVG, label string, r route) {
	p := a.pal
	selected := ui.NewMemo(func() bool {
		cur := a.route.Get()
		return cur.page == r.page && !a.nowPlaying.Get() && (r.page != pageBrowse || cur.id == r.id)
	})
	b := ui.ButtonBase().Key(label).Style(
		s.Height(34), s.Padding(0, 10, 0, 10), s.Gap(10), s.Radius(8),
		s.Align(s.Center), s.Justify(s.Start),
		s.Background(func() s.Color {
			if selected.Get() {
				return p.press
			}
			return s.Transparent
		}),
		s.Hover(s.Background(p.hover)),
		hoverColor120,
	).FocusRing(false)
	b.Children(func() {
		ui.Icon(icon).Style(
			s.Width(17), s.Height(17),
			s.TextColor(func() s.Color {
				if selected.Get() {
					return p.accent
				}
				return p.text
			}),
		)
		ui.Text(label).Style(s.FontSize(13.5), s.FontWeight(500), s.TextColor(p.text))
	})
	b.OnClick(func() {
		a.open(r)
	})
}

// clearSearch empties the field and forgets the search last shown, which
// the sidebar goes back to; on its page, it goes Home.
func (a *app) clearSearch() {
	a.searched = route{}
	a.query.Set("")
	bump(a.library.pageRev)
	a.dismissSuggestions()
	if a.route.Peek().page == pageSearch && !a.nowPlaying.Peek() {
		a.open(route{page: pageHome})
	}
}

// playerBarHeight is the height of the player along the foot of the pages.
const playerBarHeight = 84

// pageGap is the room between the bar over a page and its content.
const pageGap = 12

// insets returns the room the bars over a page take at its top and its
// bottom: pages pad their content by it, and scroll under the bars.
func (a *app) insets() (top, bottom float32) {
	top = topBar()
	if runtime.GOOS == "darwin" {
		// The edge reaches a little below the traffic lights' strip.
		top += topEdgePad
	}
	return top, playerBarHeight
}

// topEdgePad is the room the edge over a page leaves below the strip, on
// macOS.
const topEdgePad = 6

// buttonsHeight is the height of the window buttons off macOS, which fill
// the edge over a page.
const buttonsHeight = topBarHeight + topEdgePad

// topBar returns the height of the strip along the top of the window, as
// tall as the window buttons and the room above and below them, which
// what sits in it centers on.
func topBar() float32 {
	c := ui.Current()
	if runtime.GOOS != "darwin" {
		// The whole edge, which the buttons fill: what sits in the strip
		// centers on their glyphs.
		return buttonsHeight
	}
	return max(c.TitleBar().Peek().Height, topBarHeight)
}

// topBarHeight is the least height of the strip along the top.
const topBarHeight = 40

// edgeShown returns an animated opacity for a scroll edge: fully while
// content is under its bar or the pointer is over it, and none at rest, as
// AppKit shows its edges.
func edgeShown(under func() bool) *ui.Animated {
	return ui.AnimateTo(func() float32 {
		if under() {
			return 1
		}
		return 0
	}, ui.Animation{Duration: 180 * time.Millisecond})
}

// pageTop is the strip over the top of a page, frosting what scrolls under
// it as macOS 26's hard scroll edge does: it drags the window, and holds
// the back button once there is a page to go back to.
func (a *app) pageTop() {
	top, _ := a.insets()
	hovered := ui.NewSignal(false)
	shown := edgeShown(func() bool { return a.underTop.Get() || hovered.Get() })
	ui.Box().Key("top-edge").Style(
		s.Position(s.Absolute), s.Top(0), s.Left(0), s.Right(0), s.Height(top),
		ui.LiveOpacity(shown),
	).DragWindow().
		Material(glass.ScrollEdge{Hard: true, Background: a.pal.bg}).
		OnHover(func(in bool) { hovered.Set(in) })
	hasNav := ui.NewMemo(func() bool {
		a.historyRev.Get()
		return len(a.history) > 0 || len(a.forward) > 0
	})
	hasBack := ui.NewMemo(func() bool {
		a.historyRev.Get()
		return len(a.history) > 0
	})
	hasForward := ui.NewMemo(func() bool {
		a.historyRev.Get()
		return len(a.forward) > 0
	})
	ui.Show(hasNav, func() {
		ui.Row().Style(s.Position(s.Absolute), s.Top(0), s.Left(20), s.Height(topBar()), s.Align(s.Center)).Children(func() {
			back := iconButton(iconBack, 18, a.pal.muted, T("Back")).
				Key("back").
				Disabled(func() bool { return !hasBack.Get() }).
				Style(ui.LiveOpacity(func() float32 {
					if !hasBack.Get() {
						return 0.35
					}
					return 1
				}))
			back.OnClick(func() {
				a.back()
			})
			ui.Show(hasForward, func() {
				iconButton(iconForward, 18, a.pal.muted, T("Forward")).Key("forward").OnClick(func() {
					a.goForward()
				})
			})
		})
	})
	a.selectionControls()
}

func (a *app) content() {
	ui.DynamicOn(a.route.Get, func(r route) {
		// A new page starts at its top.
		if a.scrolled != r {
			a.pageScroll.ScrollTo(0, 0)
			a.scrolled = r
		}
		switch r.page {
		case pageHome:
			a.homePage()
		case pageDownloads:
			a.downloadPage()
		case pagePlaylist:
			a.playlistPage()
		case pageSearch:
			a.searchPage()
		case pageStations:
			a.stationsPage()
		case pageArtist:
			a.artistPage()
		case pageAlbum:
			a.albumPage()
		case pageShow:
			a.showPage()
		case pageShows:
			a.showsPage()
		case pageLiked:
			a.likedPage()
		case pageSavedAlbums:
			a.savedAlbumsPage()
		case pageBrowse:
			a.browsePage()
		case pageSection:
			a.sectionPage()
		case pagePlugins:
			a.pluginsPage()
		}
	})
}

// centered shows a message, with a retry button if retry is set: what a
// page shows in place of what failed to load. Where the source wants the
// listener to sign in or set it up, it offers that.
func (a *app) centered(err string, retry func()) {
	top, bottom := a.insets()
	ui.Column().Style(s.Grow(1), s.Padding(top, 0, bottom, 0), s.Align(s.Center), s.Justify(s.Center), s.Gap(12)).Children(func() {
		ui.Text(err).Style(s.TextColor(a.pal.muted), s.FontSize(13), s.TextAlign(s.Center), s.MaxWidth(520))
		ui.Row().Style(s.Gap(10)).Children(func() {
			a.remedy()
			if retry != nil {
				ui.Button(T("Retry")).Key("retry").OnClick(func() {
					retry()
				})
			}
		})
	})
}

// remedy is a button that takes the listener where the source's error can be
// fixed, if it said one.
func (a *app) remedy() {
	lib := a.library
	ui.Dynamic(func() {
		lib.accountRev.Get()
		switch {
		case lib.needsSignIn && lib.signedOut():
			ui.PrimaryButton(T("Sign In")).Key("sign-in").OnClick(func() {
				a.promptSignIn(lib)
			})
		case lib.needsSetup:
			ui.PrimaryButton(T("Open Plugins")).Key("setup").OnClick(func() {
				a.openPlugins()
			})
		}
	})
}

// Loading what the pages show.

// homeFresh is how long what Home shows stays good. A plugin's picks may change
// by the hour; the app may stay open overnight.
const homeFresh = time.Hour

// loadHome loads what the Home of a source shows: its own page if it makes one
// up, else what it played lately, the playlists being the sidebar's.
func (a *app) loadHome(lib *library) {
	lib.homeLoading, lib.homeErr = true, ""
	bump(lib.homeRev)
	at := time.Now()
	go func() {
		var home *music.Browse
		var recent []music.Track
		var homeErr, recentErr error
		if lib.can("home") {
			home, homeErr = lib.src.Home()
		}
		if home == nil || len(home.Sections) == 0 {
			home = nil
			if lib.can("recent") {
				recent, recentErr = lib.src.Recent()
			}
		}
		a.post(func() {
			lib.homeLoading = false
			lib.home, lib.recent = home, recent
			lib.homeAt = at
			switch {
			case homeErr != nil:
				lib.homeErr = a.problem(lib, homeErr, T("Couldn't load this page"))
			case recentErr != nil:
				lib.homeErr = a.problem(lib, recentErr, T("Couldn't load this page"))
			}
			bump(lib.homeRev)
		})
	}()
}

// freshenHome loads the home page again a while after it last did.
func (a *app) freshenHome() {
	lib := a.library
	if !lib.homeLoading && !lib.homeAt.IsZero() && time.Since(lib.homeAt) > homeFresh {
		a.loadHome(lib)
	}
}

// listsFresh is how long the listener's playlists and liked songs, as last
// loaded, are taken to be what the source has. They change elsewhere too, in
// its own apps and on its website: opened again after it, or as the window
// comes back to the front, they are asked for anew.
const listsFresh = 30 * time.Second

// loadPlaylist loads a playlist's page, and plays it once it has, if thenPlay.
// Loaded a while ago, it shows as it was while it's asked for anew.
func (a *app) loadPlaylist(lib *library, id string, thenPlay bool) {
	if pl := lib.playlists[id]; pl != nil {
		if thenPlay {
			a.pl.PlayQueue(pl.Tracks, firstPlayable(pl.Tracks))
		}
		if !lib.freshPl[id] && time.Since(lib.plAt[id]) > listsFresh {
			a.freshenPlaylist(lib, id)
		}
		return
	}
	if lib.loadingPl[id] {
		return
	}
	lib.loadingPl[id] = true
	delete(lib.plErr, id)
	bump(lib.plRev)
	at := time.Now()
	go func() {
		pl, err := answered(lib.src.Playlist(id))
		a.post(func() {
			delete(lib.loadingPl, id)
			if err != nil {
				lib.plErr[id] = a.problem(lib, err, T("Couldn't load this playlist"))
				bump(lib.plRev)
				return
			}
			lib.playlists[id], lib.plAt[id] = pl, at
			trimCache(lib.playlists, 24, id)
			for k := range lib.plAt {
				if _, ok := lib.playlists[k]; !ok {
					delete(lib.plAt, k)
				}
			}
			bump(lib.plRev)
			if thenPlay {
				a.pl.PlayQueue(pl.Tracks, firstPlayable(pl.Tracks))
			}
		})
	}()
}

// freshenPlaylist asks for a loaded playlist anew, which shows as it was until
// the answer takes its place. Failing, it stays as it was.
func (a *app) freshenPlaylist(lib *library, id string) {
	was := lib.playlists[id]
	before := *was
	lib.freshPl[id] = true
	at := time.Now()
	go func() {
		pl, err := answered(lib.src.Playlist(id))
		a.post(func() {
			delete(lib.freshPl, id)
			// Changed in the app meanwhile, its songs or name, or forgotten:
			// what's there is newer than what was asked for.
			if err != nil || lib.playlists[id] != was || !sameList(was.Tracks, before.Tracks) ||
				was.Name != before.Name || was.Saved != before.Saved {
				return
			}
			lib.playlists[id], lib.plAt[id] = pl, at
			trimCache(lib.playlists, 24, id)
			for k := range lib.plAt {
				if _, ok := lib.playlists[k]; !ok {
					delete(lib.plAt, k)
				}
			}
			bump(lib.plRev)
		})
	}()
}

// sameList reports whether x and y are one list, not two alike: the app's
// changes to a playlist's songs make a new one.
func sameList(x, y []music.Track) bool {
	return len(x) == len(y) && (len(x) == 0 || &x[0] == &y[0])
}

// freshen asks anew for what the listener keeps of the active source, as
// the window comes back to the front: their playlists, and the page showing
// if it's one of them.
func (a *app) freshen() {
	lib := a.library
	if lib == nil || !lib.started {
		return
	}
	if time.Since(lib.mineAt) > listsFresh {
		a.loadMine(lib)
	}
	if r := a.route.Peek(); r.src == lib.id && (r.page == pagePlaylist || r.page == pageLiked) {
		a.load(r)
	}
}

func firstPlayable(tracks []music.Track) int {
	for i := range tracks {
		if !tracks[i].Unavailable {
			return i
		}
	}
	return 0
}

// sidebarItem is an entry of the sidebar.
type sidebarItem struct {
	icon  *ui.SVG
	label string
	route route
}

// builtinPages are the app's pages a source's sidebar can have, each with what
// it needs the source to do, and how it's called and looks by default.
var builtinPages = map[string]struct {
	page  pageKind
	needs string
	label string
	icon  func() *ui.SVG
}{
	"home":        {pageHome, "", "Home", func() *ui.SVG { return iconHome }},
	"liked":       {pageLiked, "liked", "Liked Songs", func() *ui.SVG { return iconHeart }},
	"savedAlbums": {pageSavedAlbums, "savedAlbums", "Saved Albums", func() *ui.SVG { return iconAlbum }},
	"stations":    {pageStations, "stations", "Radio", func() *ui.SVG { return iconRadio }},
	"shows":       {pageShows, "shows", "Podcasts", func() *ui.SVG { return iconPodcast }},
}

// sidebarItems is what the source's Navigation says the sidebar has, or else an
// entry for each of the app's pages it can do.
func (a *app) sidebarItems() []sidebarItem {
	var items []sidebarItem
	nav := a.src.Info().Navigation
	if len(nav) == 0 {
		for _, name := range []string{"home", "liked", "savedAlbums", "stations", "shows"} {
			nav = append(nav, music.NavItem{Builtin: name})
		}
	}
	for _, n := range nav {
		if n.Builtin == "" {
			if a.can("browse") {
				items = append(items, sidebarItem{navIcon(n.Icon), n.Title, route{page: pageBrowse, id: n.Page}})
			}
			continue
		}
		b, ok := builtinPages[n.Builtin]
		if !ok || b.needs != "" && !a.can(b.needs) {
			continue
		}
		item := sidebarItem{b.icon(), n.Title, route{page: b.page}}
		if item.label == "" {
			item.label = T(b.label)
		}
		if n.Icon != "" {
			item.icon = navIcon(n.Icon)
		}
		items = append(items, item)
	}
	return items
}

// builtinTitle is what the source calls one of the app's pages, or else what the
// app does.
func (a *app) builtinTitle(name string) string {
	for _, n := range a.src.Info().Navigation {
		if n.Builtin == name && n.Title != "" {
			return n.Title
		}
	}
	return T(builtinPages[name].label)
}

// sourceSwitcher chooses the active source, once there is another. It takes no
// room of its own: beside the window buttons where they sit over the sidebar, in
// the strip they leave empty, and elsewhere just a line of text atop it. It
// drops down a list of the sources, in the colors of the account menu, with a
// check by the active one.
func (a *app) sourceSwitcher() {
	tb := ui.Current().TitleBar()
	hasMany := ui.NewMemo(func() bool {
		a.libsRev.Get()
		return len(a.libs) >= 2
	})
	ui.Show(hasMany, func() {
		p := a.pal
		const height = 24
		chosen := ui.NewSignal(a.library.id)
		open := ui.NewSignal(false)
		ui.Watch(a.libSig.Get, func(lib, _ *library) {
			if lib != nil {
				chosen.Set(lib.id)
			}
		})
		sel := ui.SelectBaseOpen(chosen, open)
		sel.Trigger.Key("source").Style(
			s.Height(height), s.Padding(0, 7, 0, 7), s.Gap(4), s.Radius(7), s.Align(s.Center),
			s.Dynamic(func() s.Attr {
				if left := tb.Get().Left; left > 0 {
					return s.Of(s.Position(s.Absolute), s.Top((topBar()-height)/2), s.Left(left+12), s.MaxWidth(sidebarWidth-left-22))
				}
				return s.Of(s.AlignSelf(s.Start), s.Margin(0, 0, 4, -7), s.MaxWidth(sidebarWidth-28))
			}),
			s.Background(func() s.Color {
				if open.Get() {
					return p.hover
				}
				return s.Transparent
			}),
			s.TextColor(func() s.Color {
				if open.Get() {
					return p.text
				}
				return p.muted
			}),
			s.Hover(s.Background(p.hover), s.TextColor(p.text)),
		).FocusRing(false).Label(T("Plugin")).Children(func() {
			ui.Text(func() string {
				if lib := a.libSig.Get(); lib != nil {
					return lib.name()
				}
				return ""
			}).Style(s.FontSize(12.5), s.FontWeight(600), s.SingleLine(true), s.Shrink(1), s.MinWidth(0))
			ui.Icon(iconUpDown).Style(s.Width(11), s.Height(11), s.TextColor(p.faint))
		})
		sel.Popup(func(panel ui.Element) {
			panel.Style(
				s.Margin(6, 0, 0, 0), s.Padding(5), s.Gap(1), s.MinWidth(180), s.MaxWidth(sidebarWidth+60),
				s.Radius(12), s.Background(popColors.fill), s.BorderWidth(0.5), s.BorderColor(popColors.edge),
				s.Shadow(s.BoxShadow{X: 0, Y: 8, Blur: 24, Spread: -4, Color: s.RGBA(0, 0, 0, 0.2)}),
			)
			ui.Dynamic(func() {
				a.libsRev.Get()
				for _, lib := range a.libs {
					lib := lib
					name := lib.name()
					sel.Item(lib.id).Label(name).Style(
						s.Height(30), s.Padding(0, 8, 0, 8), s.Gap(8), s.Radius(7), s.Align(s.Center),
						s.Focused(s.Background(p.press)),
					).Children(func() {
						ui.Icon(iconCheck).Style(
							s.Width(14), s.Height(14), s.TextColor(p.text), s.NoShrink(true),
							ui.LiveOpacity(func() float32 {
								if a.libSig.Get() == lib {
									return 1
								}
								return 0
							}),
						)
						ui.Text(name).Style(s.FontSize(13), s.TextColor(p.text), s.SingleLine(true), s.Shrink(1), s.MinWidth(0))
					})
				}
			})
		})
		sel.Trigger.OnChange(func() {
			a.switchSource(chosen.Peek())
		})
	})
}
