package app

import (
	"strings"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"mygo-music/internal/i18n"
	"mygo-music/internal/music"
)

// searchKinds are the kinds of search, as their tabs show them, and what the
// source has to have for the kind's results to go anywhere.
var searchKinds = []struct {
	kind  music.SearchKind
	label string
	needs string
}{
	{music.SearchTracks, N("Songs"), ""},
	{music.SearchArtists, N("Artists"), "artist"},
	{music.SearchAlbums, N("Albums"), "album"},
	{music.SearchPlaylists, N("Playlists"), "playlist"},
	{music.SearchShows, N("Podcasts"), "show"},
}

// searchData is what a search found, as far as its pages have loaded.
type searchData struct {
	res  music.SearchResult
	page paged
}

// search searches for q, of the kind last searched for.
func (a *app) search(q string) {
	q = strings.TrimSpace(q)
	if q == "" {
		return
	}
	kind := a.searched.kind
	if kind == "" {
		kind = music.SearchTracks
	}
	a.searchFor(route{page: pageSearch, src: a.id, query: q, kind: kind})
}

// searchFor opens the page of a search, remembering its query. Searched
// for again, it loads anew.
func (a *app) searchFor(r route) {
	a.rememberSearch(r.query)
	a.dismissSuggestions()
	if r == a.route.Peek() {
		a.nowPlaying.Set(false)
		a.loadSearch(r, true)
		return
	}
	a.open(r)
}

// loadSearch loads the first page of a search, unless it has, or again.
func (a *app) loadSearch(r route, again bool) {
	lib := a.libOf(r.src)
	if lib == nil || lib.searches[r] != nil && !again {
		return
	}
	d := &searchData{}
	lib.searches[r] = d
	trimCache(lib.searches, 12, r)
	bump(lib.pageRev)
	a.moreResults(lib, r, d)
}

// moreResults loads the next page of a search. A search done again has
// new data, so the last one's pages land where nothing shows them.
func (a *app) moreResults(lib *library, r route, d *searchData) {
	if d.page.loading {
		return
	}
	d.page.loading, d.page.err = true, ""
	bump(lib.pageRev)
	offset := d.res.Len()
	go func() {
		res, err := answered(lib.src.Search(r.query, r.kind, offset))
		a.post(func() {
			d.page.loading = false
			if err != nil {
				d.page.err = a.problem(lib, err, T("The search failed"))
				bump(lib.pageRev)
				return
			}
			d.res.Tracks = append(d.res.Tracks, res.Tracks...)
			d.res.Albums = append(d.res.Albums, res.Albums...)
			d.res.Artists = append(d.res.Artists, res.Artists...)
			d.res.Playlists = append(d.res.Playlists, res.Playlists...)
			d.res.Shows = append(d.res.Shows, res.Shows...)
			// A server can claim more while sending none.
			d.page.loaded, d.page.more = true, res.More && res.Len() > 0
			bump(lib.pageRev)
		})
	}()
}

// searchHistoryLimit is how many searches the history keeps.
const searchHistoryLimit = 20

// rememberSearch puts q first in the history of searches, once.
func (a *app) rememberSearch(q string) {
	history := []string{q}
	for _, s := range a.settings.SearchHistory {
		if s != q && len(history) < searchHistoryLimit {
			history = append(history, s)
		}
	}
	a.settings.SearchHistory = history
	a.settings.save()
	bump(a.settingsRev)
}

func (a *app) clearSearchHistory() {
	a.settings.SearchHistory = nil
	a.settings.save()
	bump(a.settingsRev)
}

func (a *app) searchPage() {
	r := a.route.Peek()
	lib := a.library
	if lib.searches[r] == nil {
		a.loadSearch(r, false)
	}
	ui.Dynamic(func() {
		lib.pageRev.Get()
		d := lib.searches[r]
		if d == nil {
			return
		}
		header := func() { a.searchHeader(r, d) }
		more := func() { a.moreResults(lib, r, d) }
		if r.kind == music.SearchTracks {
			if !d.page.loaded && d.page.loading {
				a.trackSkeleton(a.pageShimmer(), true, header)
				return
			}
			a.trackRows(d.res.Tracks, true, header, func() {
				a.pageFoot(func() paged { lib.pageRev.Get(); return d.page }, more)
				a.searchEmpty(d)
			})
			return
		}
		a.scrollPage(func() {
			header()
			res := &d.res
			switch r.kind {
			case music.SearchArtists:
				ui.Box().Style(
					style.Dynamic(func() style.Attr { return style.Columns(style.Repeat(a.columns(132), style.Fr(1))) }),
					style.GapX(20), style.GapY(28),
				).Children(func() {
					for i := range res.Artists {
						a.artistCard(&res.Artists[i])
					}
				})
			case music.SearchAlbums:
				a.albumGrid(res.Albums)
			case music.SearchPlaylists:
				ui.Box().Style(
					style.Dynamic(func() style.Attr { return style.Columns(style.Repeat(a.columns(156), style.Fr(1))) }),
					style.GapX(20), style.GapY(28),
				).Children(func() {
					for i := range res.Playlists {
						a.playlistCard(&res.Playlists[i])
					}
				})
			case music.SearchShows:
				for i := range res.Shows {
					a.showRow(&res.Shows[i])
				}
			}
			if !d.page.loaded && d.page.loading {
				a.playlistCardsSkeleton(a.pageShimmer(), a.columnsPeek(156), 156, false)
				return
			}
			a.pageFoot(func() paged { lib.pageRev.Get(); return d.page }, more)
			a.searchEmpty(d)
		})
	})
}

func (a *app) searchEmpty(d *searchData) {
	if d.page.loaded && d.res.Len() == 0 {
		a.empty(T("Nothing found"))
	}
}

// searchHeader is what was searched for, and the tabs of what it may look for
// instead, as far as the source has their pages.
func (a *app) searchHeader(r route, d *searchData) {
	sub := T("Search")
	if d.page.loaded && r.kind == music.SearchTracks {
		sub = Tf("Search · %s", i18n.Songs(len(d.res.Tracks)))
	}
	a.heading("“"+r.query+"”", sub)
	var kinds []music.SearchKind
	var labels []string
	at := 0
	for _, k := range searchKinds {
		if k.needs == "" || a.can(k.needs) {
			if k.kind == r.kind {
				at = len(kinds)
			}
			kinds = append(kinds, k.kind)
			labels = append(labels, T(k.label))
		}
	}
	if len(kinds) < 2 {
		return
	}
	ui.Row().Style(style.Margin(0, 0, 18, 0)).Children(func() {
		sel := ui.NewSignal(at)
		segmented(sel, func(v int) {
			next := r
			next.kind = kinds[v]
			a.show(next)
		}, labels...)
	})
}

// artistCard is an artist's round photo over their name, opening their page.
func (a *app) artistCard(ar *music.Artist) {
	p := a.pal
	id := ar.ID
	hovered := ui.NewSignal(false)
	card := ui.ButtonBase().Key(id).Style(style.Direction(style.Vertical), style.Gap(10), style.Align(style.Stretch)).FocusRing(false).Label(ar.Name)
	card.OnHover(func(in bool) { hovered.Set(in) })
	card.Children(func() {
		art := ui.Box().Style(
			style.AspectRatio(1), style.Radius(999),
			style.Dynamic(func() style.Attr {
				if hovered.Get() {
					return style.Shadow(style.BoxShadow{X: 0, Y: 12, Blur: 28, Spread: -6, Color: p.cardShade})
				}
				return style.Shadow(style.BoxShadow{X: 0, Y: 2, Blur: 8, Spread: -2, Color: p.cardShade})
			}),
		)
		art.Children(func() { a.coverFill(ar.ImageURL, 400, 999) })
		ui.Text(ar.Name).Style(style.FontSize(13), style.FontWeight(500), style.SingleLine(true), style.AlignSelf(style.Center))
	})
	card.OnClick(func() {
		if a.can("artist") {
			a.open(route{page: pageArtist, id: id})
		}
	})
}
