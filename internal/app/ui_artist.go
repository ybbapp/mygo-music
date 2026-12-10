package app

import (
	"strings"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"mygo-music/internal/i18n"
	"mygo-music/internal/music"
)

// artistLinks shows a track's artists as its credits read, each a link to
// their page in color, brightening to hover under the pointer, and then,
// with album, a link to its album, as far as the source has these pages. An
// artist credited by name alone is plain text. An episode's host and show, in
// its artists' and album's place, link to the show's page.
func (a *app) artistLinks(tr *music.Track, color, hover style.Color, album ...bool) ui.Element {
	lib := a.trackLib(tr)
	show := route{page: pageShow, src: lib.id, id: tr.ShowID}
	links := tr.ShowID != "" && lib.can("show")
	return ui.RichText(func() {
		for i, ar := range tr.Artists {
			if i > 0 {
				ui.Text(", ")
			}
			switch {
			case links:
				a.link(ar.Name, color, hover, show)
			case ar.ID != "" && lib.can("artist"):
				a.link(ar.Name, color, hover, route{page: pageArtist, src: lib.id, id: ar.ID})
			default:
				ui.Text(ar.Name)
			}
		}
		if len(album) > 0 && album[0] && tr.Album.Name != "" {
			if len(tr.Artists) > 0 {
				ui.Text(" — ")
			}
			switch {
			case links:
				a.link(tr.Album.Name, color, hover, show)
			case tr.Album.ID != "" && lib.can("album"):
				a.link(tr.Album.Name, color, hover, route{page: pageAlbum, src: lib.id, id: tr.Album.ID})
			default:
				ui.Text(tr.Album.Name)
			}
		}
	}).Style(style.TextColor(color))
}

// link is text in a RichText that opens a page.
func (a *app) link(text string, color, hover style.Color, r route) {
	ui.Link(text, "").Style(
		style.TextColor(color),
		style.Hover(style.TextColor(hover)),
	).OnClick(func() { a.openPage(r) })
}

// openPage opens a page in the main window, from wherever a link to it
// shows: over Now Playing, which closes, or the notch.
func (a *app) openPage(r route) {
	a.open(r)
	a.showMain()
}

// openArtist opens an artist's page in the main window.
func (a *app) openArtist(src, id string) { a.openPage(route{page: pageArtist, src: src, id: id}) }

// artistData is what the app has of an artist: who they are, with their songs
// and albums.
type artistData struct {
	page      *music.ArtistPage
	loading   bool
	err       string
	following bool // a follow or unfollow is on its way
	tab       int  // what their page lists: artistSongs or artistAlbums
}

// What an artist's page lists.
const (
	artistSongs = iota
	artistAlbums
)

func (a *app) loadArtist(lib *library, id string) {
	d := lib.artists[id]
	if d == nil {
		d = &artistData{}
		lib.artists[id] = d
		trimCache(lib.artists, 24, id)
	}
	if d.page != nil || d.loading {
		return
	}
	d.loading, d.err = true, ""
	bump(lib.pageRev)
	go func() {
		ar, err := answered(lib.src.Artist(id))
		a.post(func() {
			d.loading = false
			if err != nil {
				d.err = a.problem(lib, err, T("Couldn't load this artist"))
				bump(lib.pageRev)
				return
			}
			d.page = ar
			bump(lib.pageRev)
		})
	}()
}

// toggleFollow follows an artist, or unfollows them, at once, going back if
// the source refuses. Signed out, it asks the listener to sign in.
func (a *app) toggleFollow(lib *library, d *artistData) {
	if d.page == nil || d.following {
		return
	}
	if lib.signedOut() {
		a.promptSignIn(lib)
		return
	}
	ar := &d.page.Artist
	follow := !ar.Following
	ar.Following, d.following = follow, true
	bump(lib.pageRev)
	id := ar.ID
	go func() {
		err := lib.src.FollowArtist(id, follow)
		a.post(func() {
			d.following = false
			switch {
			case err != nil:
				ar.Following = !follow
				bump(lib.pageRev)
				a.actionFailed(lib, err, T("That didn't work. Try again later."))
			case follow:
				a.toast.Set(T("Following"))
			default:
				a.toast.Set(T("Unfollowed"))
			}
		})
	}()
}

// artistPage shows who an artist is over their songs or their albums.
func (a *app) artistPage() {
	id := a.route.Peek().id
	lib := a.library
	if lib.artists[id] == nil {
		a.loadArtist(lib, id)
	}
	ui.Dynamic(func() {
		lib.pageRev.Get()
		d := lib.artists[id]
		if d == nil || d.page == nil {
			if d != nil && !d.loading {
				a.centered(d.err, func() { a.loadArtist(lib, id) })
				return
			}
			s := a.pageShimmer()
			a.trackSkeleton(s, true, func() { a.artistHeaderSkeleton(s) })
			return
		}
		header := func() { a.artistHeader(d) }
		tab := d.tab
		switch {
		case len(d.page.Tracks) == 0:
			tab = artistAlbums
		case len(d.page.Albums) == 0:
			tab = artistSongs
		}
		if tab == artistAlbums {
			a.scrollPage(func() {
				header()
				a.albumGrid(d.page.Albums)
				if len(d.page.Albums) == 0 {
					a.empty(T("No albums"))
				}
			})
			return
		}
		a.trackRows(d.page.Tracks, true, header)
	})
}

// scrollPage scrolls a page of cards and rows, inset as one of tracks is:
// a tab of a page that lists tracks puts its header in the same place.
func (a *app) scrollPage(content func()) {
	top, bottom := a.insets()
	ui.ScrollView().Key(a.route.Peek()).TrackScroll(a.pageScroll).Style(
		style.Grow(1),
		style.Padding(top+pageGap, pagePad-12, bottom+32, pagePad-12),
	).ScrollbarInsets(style.Pad(top, 0, bottom, 0)).Children(content)
}

// empty says a list has nothing in it.
func (a *app) empty(msg string) {
	ui.Text(msg).Style(style.FontSize(13), style.TextColor(a.pal.muted), style.Padding(40, 0), style.AlignSelf(style.Center))
}

// artistPhotoSize is the width of an artist's round photo on their page.
const artistPhotoSize = 212

func (a *app) artistHeader(d *artistData) {
	p := a.pal
	ar := &d.page.Artist
	songs := d.page.Tracks
	lib := a.library
	ui.Row().Style(style.Gap(28), style.Align(style.End), style.Padding(0, 0, 8, 0)).Children(func() {
		ui.Box().Style(style.Width(artistPhotoSize), style.Height(artistPhotoSize), style.Radius(artistPhotoSize/2), style.Shadow(style.BoxShadow{X: 0, Y: 18, Blur: 40, Spread: -10, Color: p.cardShade})).Children(func() {
			a.coverFill(ar.ImageURL, 600, artistPhotoSize/2)
		})
		ui.Column().Style(style.Grow(1), style.Shrink(1), style.MinWidth(0), style.Gap(8)).Children(func() {
			ui.Text(T("Artist")).Style(style.FontSize(12), style.FontWeight(600), style.TextColor(p.accent))
			ui.Text(ar.Name).Style(style.FontSize(30), style.FontWeight(800), style.LetterSpacing(-0.6), style.MaxLines(2), style.LineHeight(1.2))
			var meta []string
			if len(songs) > 0 {
				meta = append(meta, i18n.Songs(len(songs)))
			}
			if n := len(d.page.Albums); n == 1 {
				meta = append(meta, T("1 album"))
			} else if n > 1 {
				meta = append(meta, Tf("%d albums", n))
			}
			ui.Text(strings.Join(meta, " · ")).Style(style.FontSize(13), style.TextColor(p.muted))
			ui.Row().Style(style.Gap(10), style.Margin(10, 0, 0, 0)).Children(func() {
				if len(songs) > 0 {
					a.playButtons(songs)
				}
				if a.can("followArtist") {
					pillButtonDyn(
						func() *ui.SVG {
							lib.pageRev.Get()
							if ar.Following {
								return iconCheck
							}
							return iconPlus
						},
						func() string {
							lib.pageRev.Get()
							if ar.Following {
								return T("Following")
							}
							return T("Follow")
						},
						p.subtle, p.text,
					).Key("follow-artist").OnClick(func() {
						a.toggleFollow(lib, d)
					})
				}
			})
		})
	})
	title := T("Songs")
	if d.tab == artistAlbums || len(songs) == 0 {
		title = T("Albums")
	}
	ui.Row().Style(style.Align(style.Center), style.Margin(34, 0, 14, 0)).Children(func() {
		ui.Text(title).Style(style.FontSize(19), style.FontWeight(700), style.LetterSpacing(-0.3))
		ui.Spacer()
		if len(songs) > 0 && len(d.page.Albums) > 0 {
			tabSig := ui.NewSignal(d.tab)
			segmented(tabSig, func(v int) {
				if d.tab != v {
					d.tab = v
					bump(lib.pageRev)
				}
			}, T("Songs"), T("Albums"))
		}
	})
}

func (a *app) artistHeaderSkeleton(s shimmer) {
	ui.Row().Style(style.Gap(28), style.Align(style.End), style.Padding(0, 0, 8, 0)).Children(func() {
		s.bone(artistPhotoSize/2).Style(style.Width(artistPhotoSize), style.Height(artistPhotoSize))
		ui.Column().Style(style.Grow(1), style.Shrink(1), style.MinWidth(0), style.Gap(8)).Children(func() {
			s.text(12, 1.3).Style(style.Width(24))
			s.text(30, 1.2).Style(style.Width(style.Percent(32)))
			s.text(13, 1.3).Style(style.Width(160))
			ui.Column().Style(style.Margin(2, 0, 0, 0)).Children(func() {
				s.text(12.5, 1.45).Style(style.Width(style.Percent(78)))
				s.text(12.5, 1.45).Style(style.Width(style.Percent(52)))
			})
			ui.Row().Style(style.Gap(10), style.Margin(10, 0, 0, 0)).Children(func() {
				s.bone(18).Style(style.Width(92), style.Height(36))
				s.bone(18).Style(style.Width(120), style.Height(36))
			})
		})
	})
	a.section(T("Songs"))
}
