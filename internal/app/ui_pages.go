package app

import (
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"mygo-music/internal/i18n"
	"mygo-music/internal/local"
	"mygo-music/internal/music"
	"mygo-music/internal/player"
)

const pagePad = 40

// columns returns how many cards of at least min DIPs fit across the page
// (tracked on window size).
func (a *app) columns(min float32) int {
	w := ui.Current().Size().Get().Width
	inner := w - sidebarWidth - 2*pagePad
	return max(2, int((inner+20)/(min+20)))
}

// columnsPeek is columns without subscribing to window size.
func (a *app) columnsPeek(min float32) int {
	w := ui.Current().Size().Peek().Width
	inner := w - sidebarWidth - 2*pagePad
	return max(2, int((inner+20)/(min+20)))
}

func (a *app) heading(title, sub string) {
	ui.Column().Style(style.Gap(4), style.Margin(0, 0, 18, 0)).Children(func() {
		if sub != "" {
			ui.Text(sub).Style(style.FontSize(12), style.FontWeight(600), style.TextColor(a.pal.muted), style.LetterSpacing(0.4))
		}
		ui.Text(title).Style(style.FontSize(30), style.FontWeight(700), style.LetterSpacing(-0.6))
	})
}

func (a *app) section(title string) ui.Element {
	return ui.Text(title).Style(style.FontSize(19), style.FontWeight(700), style.LetterSpacing(-0.3), style.Margin(34, 0, 14, 0))
}

// homeHello is the heading of Home: a greeting, to whoever is signed in, and
// the day.
func (a *app) homeHello(now time.Time) {
	ui.Column().Style(style.Gap(4), style.Margin(0, 0, 18, 0)).Children(func() {
		ui.Text(i18n.Today(now)).Style(style.FontSize(12), style.FontWeight(600), style.TextColor(a.pal.muted), style.LetterSpacing(0.4))
		ui.Text(func() string {
			lib := a.libSig.Get()
			if lib != nil {
				lib.accountRev.Get()
			}
			hello := greeting(now)
			if lib != nil && lib.account != nil && lib.account.Name != "" {
				hello = Tf("%s, %s", hello, lib.account.Name)
			}
			return hello
		}).Style(style.FontSize(30), style.FontWeight(700), style.LetterSpacing(-0.6))
	})
}

// homePage is what the source makes up itself, if it does; else what it played
// lately and its playlists; else, with nothing yet, a way to get started.
func (a *app) homePage() {
	c := ui.Current()
	now := c.Now()
	lib := a.library
	ui.Dynamic(func() {
		lib.homeRev.Get()
		lib.mineRev.Get()
		lib.accountRev.Get()
		a.localRev.Get()
		if lib.home != nil && len(lib.home.Sections) > 0 {
			a.browseRows(lib.home, "", func() { a.homeHello(now) })
			return
		}
		loading := lib.homeLoading || !lib.started || lib.accountUnknown()
		// A source that makes up its own Home shows none of this one until it said
		// it has none: its playlists, loaded first, would show here, then make way.
		nothing := len(lib.recent) == 0 && len(lib.mine) == 0 && len(lib.saved) == 0 || lib.can("home") && loading
		if nothing && !loading {
			if lib.homeErr != "" {
				a.centered(lib.homeErr, func() { a.loadHome(lib) })
				return
			}
			a.emptyHome()
			return
		}
		top, bottom := a.insets()
		ui.ScrollView().Key(a.route.Peek()).TrackScroll(a.pageScroll).Style(
			style.Grow(1),
			style.Padding(top+pageGap, pagePad-12, bottom+48, pagePad-12),
		).ScrollbarInsets(style.Pad(top, 0, bottom, 0)).Children(func() {
			ui.Box().Style(style.Padding(0, 12, 0, 12)).Children(func() { a.homeHello(now) })
			if nothing {
				a.homeSkeleton(a.pageShimmer(), lib.can("home"))
				return
			}
			if len(lib.recent) > 0 {
				ui.Box().Style(style.Padding(0, 12, 0, 12)).Children(func() { a.section(T("Recently Played")).Style(style.Margin(0, 0, 8, 0)) })
				recent := lib.recent[:min(len(lib.recent), 8)]
				for i := range recent {
					a.trackRow(recent, i, true, "", false)
				}
			}
			lists := append(append([]music.Playlist(nil), lib.mine...), lib.saved...)
			if len(lists) > 0 {
				ui.Column().Style(style.Padding(0, 12, 0, 12)).Children(func() {
					a.section(T("Playlists"))
					ui.Box().Style(
						style.Dynamic(func() style.Attr { return style.Columns(style.Repeat(a.columns(168), style.Fr(1))) }),
						style.GapX(20), style.GapY(28),
					).Children(func() {
						for i := range lists {
							a.playlistCard(&lists[i])
						}
					})
				})
			}
		})
	})
}

// pickFolders asks the listener for folders with a native dialog, on a
// goroutine, for it blocks; tests replace it.
var pickFolders = func(a *app, got func([]string)) {
	go func() {
		paths, err := mygoOpenFolders(a)
		if err == nil && len(paths) > 0 {
			a.post(func() { got(paths) })
		}
	}()
}

// addMusicFolder asks for folders of music and starts looking through them.
func (a *app) addMusicFolder() {
	pickFolders(a, func(paths []string) {
		if a.local != nil {
			a.local.AddFolders(paths...)
			bump(a.localRev)
		}
	})
}

// emptyHome invites the listener to do what gets the source going.
func (a *app) emptyHome() {
	p := a.pal
	lib := a.library
	top, bottom := a.insets()
	ui.Column().Key("empty-home").Style(style.Grow(1), style.Padding(top, 40, bottom, 40), style.Align(style.Center), style.Justify(style.Center), style.Gap(10)).Children(func() {
		ui.Box().Style(style.Width(72), style.Height(72), style.Radius(20), style.Align(style.Center), style.Justify(style.Center), style.Background(p.hover), style.Margin(0, 0, 8, 0)).Children(func() {
			icon := iconNote
			if lib.id == local.ID {
				icon = iconFolder
			}
			ui.Icon(icon).Style(style.Width(32), style.Height(32), style.TextColor(p.muted))
		})
		switch {
		case lib.id == local.ID && a.local != nil && a.local.Scanning():
			ui.Text(T("Looking for music…")).Style(style.FontSize(22), style.FontWeight(700), style.LetterSpacing(-0.3))
			ui.Text(T("Songs will show here as they're found.")).Style(style.FontSize(13.5), style.TextColor(p.muted), style.TextAlign(style.Center))
		case lib.id == local.ID:
			title, sub := T("Add a music folder"), T("Choose where your music lives, and it will all be here: MP3, FLAC, Ogg, WAV and M4A files, with their tags, covers and lyrics.")
			if a.local != nil && len(a.local.Folders()) > 0 {
				title, sub = T("No music found"), T("There are no music files in the folders you chose. Try another.")
			}
			ui.Text(title).Style(style.FontSize(22), style.FontWeight(700), style.LetterSpacing(-0.3))
			ui.Text(sub).Style(style.FontSize(13.5), style.TextColor(p.muted), style.TextAlign(style.Center), style.MaxWidth(420), style.LineHeight(1.45))
			pillButton(iconPlus, T("Add a Music Folder"), p.accent, p.onAccent).Key("add-folder").Style(style.Margin(10, 0, 0, 0)).OnClick(func() {
				a.addMusicFolder()
			})
		case lib.signedOut():
			ui.Text(Tf("Sign in to %s", lib.name())).Style(style.FontSize(22), style.FontWeight(700), style.LetterSpacing(-0.3))
			pillButton(iconUser, T("Sign In"), p.accent, p.onAccent).Key("sign-in").Style(style.Margin(10, 0, 0, 0)).OnClick(func() {
				a.promptSignIn(lib)
			})
		default:
			ui.Text(T("Nothing here yet")).Style(style.FontSize(22), style.FontWeight(700), style.LetterSpacing(-0.3))
			if a.can("search") {
				ui.Text(T("Search for something to play.")).Style(style.FontSize(13.5), style.TextColor(p.muted))
			}
		}
	})
}

// playlistCard is a square cover with the playlist's name below: it lifts
// under the pointer, where a play button shows on it.
func (a *app) playlistCard(pl *music.Playlist) {
	lib := a.library
	id := pl.ID
	a.coverCard(pl.Name, pl.ImageURL, playlistLine(pl), func() { a.loadPlaylist(lib, id, true) }, func() {
		a.open(route{page: pagePlaylist, id: id})
	}).Key(id)
}

// playlistLine is what a playlist's card says under its name: how many songs
// it has and who made it, as strangers' playlists are told apart by their
// makers.
func playlistLine(pl *music.Playlist) string {
	var meta []string
	if pl.TrackCount > 0 {
		meta = append(meta, i18n.Songs(pl.TrackCount))
	}
	if pl.Owner != "" {
		meta = append(meta, pl.Owner)
	}
	return strings.Join(meta, " · ")
}

// coverCard is a playlist's card, or a show's or a station's: its cover over
// its name and a line under that. The button on the cover, if there's something
// for it to call, calls play; clicking the card calls open.
func (a *app) coverCard(name, cover, sub string, play, open func()) ui.Element {
	return a.coverCardWith(name, cover, iconNote, sub, play, open)
}

var cardLiftAnim = ui.Animate(&ui.Transition{Animation: ui.Snappy, Pose: true, Shadow: true})

// coverCardWith is a card that shows icon if there's no cover to show, as a
// source needn't have one.
func (a *app) coverCardWith(name, cover string, icon *ui.SVG, sub string, play, open func()) ui.Element {
	p := a.pal
	hovered := ui.NewSignal(false)
	// From the top: a grid stretches the cards of a row as tall as the
	// tallest, whose name or line under it takes two lines.
	card := ui.ButtonBase().Style(
		style.Direction(style.Vertical), style.Gap(10), style.Align(style.Stretch), style.Justify(style.Start),
	).FocusRing(false).Label(name)
	card.OnHover(func(in bool) { hovered.Set(in) })
	card.Children(func() {
		art := ui.Box().Style(
			style.AspectRatio(1), style.Radius(10),
			style.Dynamic(func() style.Attr {
				if hovered.Get() {
					return style.Of(
						style.Y(-3),
						style.Shadow(style.BoxShadow{X: 0, Y: 12, Blur: 28, Spread: -6, Color: p.cardShade}),
					)
				}
				return style.Of(
					style.Y(0),
					style.Shadow(style.BoxShadow{X: 0, Y: 2, Blur: 8, Spread: -2, Color: p.cardShade}),
				)
			}),
			cardLiftAnim,
		)
		art.Children(func() {
			a.coverFill(cover, 400, 10)
			if cover == "" {
				ui.Row().Style(style.Position(style.Absolute), style.Top(0), style.Left(0), style.Right(0), style.Bottom(0), style.Justify(style.Center), style.Align(style.Center)).Children(func() {
					ui.Icon(icon).Style(style.Width(40), style.Height(40), style.TextColor(p.faint))
				})
			}
			if play != nil {
				a.coverPlayButton(hovered, play)
			}
		})
		ui.Text(name).Style(style.FontSize(13), style.FontWeight(500), style.MaxLines(2), style.LineHeight(1.35))
		if sub != "" {
			ui.Text(sub).Style(style.FontSize(12), style.TextColor(p.muted), style.SingleLine(true), style.Margin(-6, 0, 0, 0))
		}
	})
	if open != nil {
		card.OnClick(open)
	}
	return card
}

// coverFill fills its parent with a cover, its corners rounded by radius.
// The cover rounds itself rather than its parent clipping it: a clip moved
// by a transform, as a card lifting under the pointer, is drawn on the CPU.
func (a *app) coverFill(url string, px int, radius float32) {
	box := ui.Box().Style(style.Position(style.Absolute), style.Top(0), style.Left(0), style.Right(0), style.Bottom(0), style.Radius(radius))
	key := sized(url, px)
	if url == "" {
		box.Style(style.Background(a.pal.hover))
		return
	}
	if art := a.art.get(key, false); art != nil {
		if art.bmp != nil {
			box.Children(func() { artImage(art.bmp, radius) })
			return
		}
		box.Style(style.Background(a.pal.hover))
		return
	}
	bmp := ui.NewMemo(func() *ui.Bitmap { return bitmap(a.art.watch(key, false)) })
	in := ui.AnimateTo(func() float32 {
		if bmp.Get() != nil {
			return 1
		}
		return 0
	}, artFade)
	box.Style(style.Background(func() style.Color {
		if in.Get() < 1 {
			return a.pal.hover
		}
		return style.Transparent
	})).Children(func() {
		ui.Show(func() bool { return bmp.Get() != nil }, func() {
			ui.Image(func() ui.ImageSource { return bmp.Get() }).Fit(ui.Cover).Style(
				style.Position(style.Absolute), style.Top(0), style.Left(0), style.Right(0), style.Bottom(0),
				style.Radius(radius),
				ui.LiveOpacity(in),
			)
		})
	})
}

var coverPlayAnim = ui.Animate(&ui.Transition{Animation: ui.Snappy, Pose: true, Opacity: true})

// coverPlayButton plays a playlist or a show from its card, without
// opening it.
func (a *app) coverPlayButton(cardHovered *ui.Signal[bool], play func()) {
	btnHovered := ui.NewSignal(false)
	b := ui.ButtonBase().Key("play").Style(
		style.Position(style.Absolute), style.Bottom(10), style.Right(10),
		style.Width(38), style.Height(38), style.Radius(999),
		style.Align(style.Center), style.Justify(style.Center),
		style.Background(a.pal.accent), style.TextColor(style.RGB(255, 255, 255)),
		style.Shadow(style.BoxShadow{X: 0, Y: 4, Blur: 12, Spread: 0, Color: style.RGBA(0, 0, 0, 0.3)}),
		style.Dynamic(func() style.Attr {
			bh := btnHovered.Get()
			if cardHovered.Get() || bh {
				sc := float32(1)
				if bh {
					sc = 1.05
				}
				return style.Of(style.Opacity(1), style.Scale(sc), style.Y(0))
			}
			return style.Of(style.Opacity(0), style.Scale(0.8), style.Y(6))
		}),
		coverPlayAnim,
	).Label(T("Play")).FocusRing(false)
	b.OnHover(func(in bool) { btnHovered.Set(in) })
	b.Children(func() { ui.Icon(iconPlay).Style(style.Width(15), style.Height(15), style.Margin(0, 0, 0, 2)) })
	b.OnClick(func() {
		play()
	})
}

func (a *app) playlistPage() {
	id := a.route.Peek().id
	lib := a.library
	ui.Dynamic(func() {
		lib.plRev.Get()
		pl := lib.playlists[id]
		if pl == nil {
			if !lib.loadingPl[id] {
				a.centered(lib.plErr[id], func() { a.loadPlaylist(lib, id, false) })
				return
			}
			s := a.pageShimmer()
			a.trackSkeleton(s, true, func() { a.playlistHeaderSkeleton(s) })
			return
		}
		a.trackRows(pl.Tracks, true, func() { a.playlistHeader(pl) })
	})
}

func (a *app) playlistHeader(pl *music.Playlist) {
	p := a.pal
	lib := a.library
	ui.Row().Style(style.Gap(28), style.Align(style.End), style.Padding(0, 0, 26, 0)).Children(func() {
		ui.Box().Style(style.Width(212), style.Height(212), style.Radius(14), style.Shadow(style.BoxShadow{X: 0, Y: 18, Blur: 40, Spread: -10, Color: p.cardShade})).Children(func() {
			a.coverFill(pl.ImageURL, 600, 14)
		})
		ui.Column().Style(style.Grow(1), style.Shrink(1), style.MinWidth(0), style.Gap(8)).Children(func() {
			ui.Text(T("Playlist")).Style(style.FontSize(12), style.FontWeight(600), style.TextColor(p.accent))
			ui.Text(pl.Name).Style(style.FontSize(30), style.FontWeight(800), style.LetterSpacing(-0.6), style.MaxLines(2), style.LineHeight(1.2))
			var meta []string
			if pl.Owner != "" {
				meta = append(meta, pl.Owner)
			}
			meta = append(meta, i18n.Songs(len(pl.Tracks)))
			ui.Text(strings.Join(meta, " · ")).Style(style.FontSize(13), style.TextColor(p.muted))
			if d := strings.TrimSpace(pl.Description); d != "" {
				ui.Text(strings.ReplaceAll(d, "\n", " ")).Style(style.FontSize(12.5), style.TextColor(p.muted), style.MaxLines(2), style.LineHeight(1.45), style.Margin(2, 0, 0, 0))
			}
			ui.Row().Style(style.Gap(10), style.Margin(10, 0, 0, 0)).Children(func() {
				a.playButtons(pl.Tracks)
				a.playlistDownload(pl, lib)
				ui.Dynamic(func() {
					lib.mineRev.Get()
					lib.plRev.Get()
					if a.savable(pl) {
						icon, label := iconPlus, TC("Save", "library")
						if a.isSaved(pl) {
							icon, label = iconCheck, T("Saved")
						}
						pillButton(icon, label, p.subtle, p.text).Key("save-playlist").OnClick(func() {
							a.toggleSaved(*pl)
						})
					}
					if mine := a.editable(pl.ID); mine != nil && (a.can("renamePlaylist") || a.can("deletePlaylist")) {
						more := iconButton(iconMore, 18, p.muted, T("More")).Key("playlist-more")
						more.Menu(func(m *ui.Menu) { a.playlistMenu(m, mine) })
					}
				})
			})
		})
	})
}

// playButtons are the buttons of a page that play what it lists, in order or
// shuffled.
func (a *app) playButtons(tracks []music.Track) {
	p := a.pal
	pillButton(iconPlay, T("Play"), p.accent, p.onAccent).Key("play").OnClick(func() {
		if a.pl.Shuffle() {
			a.pl.ToggleShuffle()
		}
		a.pl.PlayQueue(tracks, firstPlayable(tracks))
	})
	pillButton(iconShuffle, T("Shuffle"), p.subtle, p.text).Key("shuffle").OnClick(func() {
		a.pl.PlayShuffled(tracks)
	})
}

// likedPage lists the songs the listener likes, loaded a page at a time.
func (a *app) likedPage() {
	lib := a.library
	header := func() {
		p := a.pal
		ui.Row().Style(style.Gap(28), style.Align(style.End), style.Padding(0, 0, 26, 0)).Children(func() {
			ui.Box().Style(
				style.Width(212), style.Height(212), style.Radius(14),
				style.Align(style.Center), style.Justify(style.Center),
				style.Shadow(style.BoxShadow{X: 0, Y: 18, Blur: 40, Spread: -10, Color: p.cardShade}),
				style.TextColor(white),
				ui.GradientFill(ui.LinearGradient{Angle: 135, Oklab: true, From: style.Oklch(0.72, 0.17, 10), To: style.Oklch(0.58, 0.22, 350)}),
			).Children(func() { ui.Icon(iconHeartFill).Style(style.Width(84), style.Height(84)) })
			ui.Column().Style(style.Grow(1), style.Shrink(1), style.MinWidth(0), style.Gap(8)).Children(func() {
				ui.Text(T("Playlist")).Style(style.FontSize(12), style.FontWeight(600), style.TextColor(p.accent))
				ui.Text(a.builtinTitle("liked")).Style(style.FontSize(30), style.FontWeight(800), style.LetterSpacing(-0.6))
				if lib.likedPaged.loaded {
					ui.Text(i18n.Songs(len(lib.likedList))).Style(style.FontSize(13), style.TextColor(p.muted))
				}
				if len(lib.likedList) > 0 {
					ui.Row().Style(style.Gap(10), style.Margin(10, 0, 0, 0)).Children(func() { a.playButtons(lib.likedList) })
				}
			})
		})
	}
	ui.Dynamic(func() {
		lib.likedRev.Get()
		if !lib.likedPaged.loaded {
			if lib.likedPaged.err != "" {
				a.centered(lib.likedPaged.err, func() { a.loadLikedPage(lib) })
				return
			}
			a.trackSkeleton(a.pageShimmer(), true, header)
			return
		}
		a.trackRows(lib.likedList, true, header, func() {
			a.pageFoot(func() paged { lib.likedRev.Get(); return lib.likedPaged }, func() { a.loadLikedPage(lib) })
			if len(lib.likedList) == 0 {
				a.empty(T("Songs you like will show here"))
			}
		})
	})
}

// loadLikedPage loads the next page of the songs the listener likes.
func (a *app) loadLikedPage(lib *library) {
	if lib.likedPaged.loading {
		return
	}
	lib.likedPaged.loading, lib.likedPaged.err = true, ""
	bump(lib.likedRev)
	offset := len(lib.likedList)
	if offset == 0 {
		lib.likedAt = time.Now()
	}
	go func() {
		page, err := answered(lib.src.Liked(offset))
		a.post(func() {
			lib.likedPaged.loading = false
			if err != nil {
				lib.likedPaged.err = a.problem(lib, err, T("Couldn't load your liked songs"))
				bump(lib.likedRev)
				return
			}
			lib.likedList = append(lib.likedList, page.Tracks...)
			lib.likedPaged.loaded, lib.likedPaged.more = true, page.More && len(page.Tracks) > 0
			if lib.liked == nil {
				lib.liked = map[string]bool{}
			}
			for i := range page.Tracks {
				lib.liked[page.Tracks[i].ID] = true
			}
			bump(lib.likedRev)
		})
	}()
}

// freshenLiked asks for the first page of the liked songs anew, a while after
// it was: it takes the place of what's listed, which shows until it comes.
// Songs listed before and not now are asked about again as their hearts show.
func (a *app) freshenLiked(lib *library) {
	if lib.likedFresh || lib.likedPaged.loading || time.Since(lib.likedAt) <= listsFresh {
		return
	}
	lib.likedFresh, lib.likedAt = true, time.Now()
	was := lib.likedList
	who := lib.listener()
	go func() {
		page, err := answered(lib.src.Liked(0))
		a.post(func() {
			lib.likedFresh = false
			// Liked or not in the app meanwhile, or more of it loaded, or
			// forgotten: what's there is newer than what was asked for.
			if err != nil || !sameList(lib.likedList, was) || lib.likedPaged.loading || lib.listener() != who {
				return
			}
			lib.likedList = page.Tracks
			lib.likedPaged.more = page.More && len(page.Tracks) > 0
			if lib.liked == nil {
				lib.liked = map[string]bool{}
			}
			now := make(map[string]bool, len(page.Tracks))
			for i := range page.Tracks {
				now[page.Tracks[i].ID] = true
				lib.liked[page.Tracks[i].ID] = true
			}
			for i := range was {
				if !now[was[i].ID] {
					delete(lib.liked, was[i].ID)
				}
			}
			bump(lib.likedRev)
		})
	}()
}

type trackListItem struct {
	kind int // 0 header, 1 track, 2 footer
	idx  int
	id   string
}

// trackRows lists tracks under a header, which scrolls with them; a click
// plays the list from the track clicked.
func (a *app) trackRows(tracks []music.Track, covers bool, header func(), footer ...func()) {
	if a.selection.active && !a.selectionMatches(tracks) {
		a.clearTrackSelection()
	}
	// A song's menu can take it out of the playlist it is listed in.
	var pid string
	if r := a.route.Peek(); r.page == pagePlaylist {
		pid = r.id
	}
	top, bottom := a.insets()
	items := make([]trackListItem, 0, len(tracks)+1+len(footer))
	items = append(items, trackListItem{kind: 0})
	for i := range tracks {
		items = append(items, trackListItem{kind: 1, idx: i, id: tracks[i].ID})
	}
	for i := range footer {
		items = append(items, trackListItem{kind: 2, idx: i})
	}
	l := ui.List(items, func(it trackListItem) trackListItem { return it }, func(it trackListItem, _ ui.ListRow) {
		switch it.kind {
		case 0:
			ui.Column().Children(header)
		case 1:
			a.trackRow(tracks, it.idx, covers, pid, true)
		case 2:
			footer[it.idx]()
		}
	}).Style(
		style.Grow(1),
		style.Padding(top+pageGap, pagePad-12, bottom+32, pagePad-12),
	)
	l.Key(a.route.Peek()).TrackScroll(a.pageScroll).ScrollbarInsets(style.Pad(top, 0, bottom, 0))
}

// sameTrack reports whether two tracks are one: IDs are their source's.
func sameTrack(x, y *music.Track) bool {
	return x != nil && y != nil && x.ID == y.ID && x.Source == y.Source
}

// trackRow is a row of the list tracks, its track i, which plays the list from
// there as it's clicked.
func (a *app) trackRow(tracks []music.Track, i int, covers bool, pid string, selectable bool) {
	sz := ui.Current().Size()
	p := a.pal
	tr := &tracks[i]
	lib := a.trackLib(tr)
	hovered := ui.NewSignal(false)
	playing := ui.NewMemo(func() bool {
		return sameTrack(a.ps.track.Get(), tr)
	})
	liked := ui.NewMemo(func() bool {
		lib.likedRev.Get()
		return a.isLiked(tr)
	})
	// An album's page has no column of the album its songs are on.
	isAlbumPage := a.route.Peek().page == pageAlbum
	wide := ui.NewMemo(func() bool {
		return !isAlbumPage && sz.Get().Width-sidebarWidth > 820
	})

	selected := func() bool {
		a.selectionRev.Get()
		return selectable && a.selectionMatches(tracks) && a.selection.chosen[i]
	}
	row := ui.ButtonBase().Key(tr.ID).Style(
		style.Height(54), style.Padding(0, 12, 0, 12), style.Gap(14), style.Radius(10), style.Align(style.Center),
		style.Background(func() style.Color {
			if selected() {
				return p.accent.Alpha(0.16)
			}
			if playing.Get() {
				return p.accent.Alpha(0.09)
			}
			return style.Transparent
		}),
		style.Hover(style.Background(p.hover)),
		hoverColor100,
	).FocusRing(false).Label(tr.Name).AccessSelected(selected).ContextMenu(a.songItems(tr, pid))
	row.OnHover(func(in bool) { hovered.Set(in) })
	if tr.Unavailable {
		row.Style(style.Opacity(0.42))
	}
	a.wantLike(tr)
	a.queueLikes(ui.Current())
	row.Children(func() {
		if selectable {
			a.selectionCheckbox(tracks, i, hovered, selected)
		}
		ui.Box().Style(style.Width(26), style.Align(style.Center), style.Justify(style.Center)).Children(func() {
			ui.Dynamic(func() {
				switch {
				case playing.Get():
					a.nowPlayingBars()
				case hovered.Get() && !tr.Unavailable:
					ui.Icon(iconPlay).Style(style.Width(13), style.Height(13), style.TextColor(p.text))
				default:
					ui.Textf("%d", i+1).Style(style.FontSize(13), style.FontFeatures("tnum"), style.TextColor(p.faint))
				}
			})
		})
		if covers {
			a.cover(tr.Album.ImageURL, 96, 38, 6)
		}
		ui.Column().Style(style.Grow(3), style.Basis(0), style.MinWidth(0), style.Gap(3)).Children(func() {
			ui.Text(tr.Name).Style(
				style.FontSize(14), style.FontWeight(500), style.SingleLine(true),
				style.TextColor(func() style.Color {
					if playing.Get() {
						return p.accent
					}
					return p.text
				}),
			)
			a.artistLinks(tr, p.muted, p.text).Style(style.FontSize(12.5), style.SingleLine(true), style.Shrink(1), style.MinWidth(0))
		})
		ui.Show(wide, func() {
			ui.RichText(func() {
				if tr.Album.ID == "" || !lib.can("album") {
					ui.Text(tr.Album.Name)
				} else {
					a.link(tr.Album.Name, p.muted, p.text, route{page: pageAlbum, src: tr.Source, id: tr.Album.ID})
				}
			}).Style(style.Grow(2), style.Basis(0), style.MinWidth(0), style.FontSize(12.5), style.TextColor(p.muted), style.SingleLine(true))
		})
		// A liked song's heart shows; the others' as the pointer is on them.
		ui.Box().Style(style.Width(32), style.Height(32), style.Align(style.Center), style.Justify(style.Center)).Children(func() {
			ui.Show(func() bool { return liked.Get() || hovered.Get() }, func() {
				a.likeButton(tr, 15, p.muted).Key("like")
			})
		})
		ui.Text(clock(tr.Length())).Style(style.FontSize(12.5), style.FontFeatures("tnum"), style.TextColor(p.faint), style.Width(44), style.TextAlign(style.End))
	})
	row.OnClick(func() {
		if !tr.Unavailable {
			a.pl.PlayTrack(tracks, i)
		}
	})
}

// nowPlayingBars dance in the row of the track playing.
func (a *app) nowPlayingBars() {
	color := a.pal.accent
	el := ui.Box().Style(style.Width(16), style.Height(14)).Draw(func(p *ui.Painter, r ui.Rect) {
		lv, live := a.pl.Levels()
		a.rowBars.step(p.Now(), lv, live)
		drawBars(p, r, &a.rowBars, 4, p.Theme().Resolve(color), 2.5)
		if live || a.rowBars.group(0, player.Bands) > 0.01 {
			p.AnimationFrameRate(24)
		}
	})
	ui.Effect(func() {
		a.ps.playing.Get()
		el.Repaint()
	})
}

// sized names a cover by the size it shows at: the cache keeps it no bigger.
func sized(url string, px int) string {
	if url == "" {
		return ""
	}
	return fmt.Sprintf("%s#%d", url, px)
}
