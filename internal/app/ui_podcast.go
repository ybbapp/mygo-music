package app

import (
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"mygo-music/internal/music"
)

// showData is what the app has of a show: what it is, and its episodes, as far
// as they have loaded. An episode is a track, which plays like any other.
type showData struct {
	show        *music.Show
	episodes    []music.Track
	page        paged
	subscribing bool // a subscription or its end is on its way
	thenPlay    bool // its card's play button waits for it to load
}

// loadShow loads a show's page, unless it has.
func (a *app) loadShow(lib *library, id string) {
	d := lib.shows[id]
	if d == nil {
		d = &showData{}
		lib.shows[id] = d
		trimCache(lib.shows, 24, id)
	}
	if !d.page.loaded {
		a.loadEpisodes(lib, id)
	}
}

// loadEpisodes loads the next page of a show's episodes.
func (a *app) loadEpisodes(lib *library, id string) {
	d := lib.shows[id]
	if d.page.loading {
		return
	}
	d.page.loading, d.page.err = true, ""
	bump(lib.pageRev)
	offset := len(d.episodes)
	go func() {
		page, err := answered(lib.src.Show(id, offset))
		a.post(func() {
			d.page.loading = false
			if err != nil {
				d.page.err, d.thenPlay = a.problem(lib, err, T("Couldn't load this podcast")), false
				bump(lib.pageRev)
				return
			}
			show := page.Show
			d.show = &show
			d.episodes = append(d.episodes, page.Episodes...)
			d.page.loaded, d.page.more = true, page.More && len(page.Episodes) > 0
			bump(lib.pageRev)
			a.playLoaded(d)
		})
	}()
}

// playEpisodes plays the episodes loaded, from the first that can play.
func (a *app) playEpisodes(d *showData) {
	if len(d.episodes) > 0 {
		a.pl.PlayQueue(d.episodes, 0)
	}
}

// playShow plays a show's episodes from its first, from its card, once it and
// they have loaded.
func (a *app) playShow(lib *library, id string) {
	a.loadShow(lib, id)
	d := lib.shows[id]
	d.thenPlay = true
	a.playLoaded(d)
}

// playLoaded plays a show its card asked to play, once it can.
func (a *app) playLoaded(d *showData) {
	if d.thenPlay && d.show != nil && d.page.loaded {
		d.thenPlay = false
		a.playEpisodes(d)
	}
}

// toggleSubscribe subscribes the listener to a show, or unsubscribes them, at
// once, going back if the source refuses. Signed out, it asks the listener to
// sign in.
func (a *app) toggleSubscribe(lib *library, d *showData) {
	if d.show == nil || d.subscribing {
		return
	}
	if lib.signedOut() {
		a.promptSignIn(lib)
		return
	}
	show := d.show
	sub := !show.Subscribed
	show.Subscribed, d.subscribing = sub, true
	bump(lib.pageRev)
	id := show.ID
	go func() {
		err := lib.src.SubscribeShow(id, sub)
		a.post(func() {
			d.subscribing = false
			switch {
			case err != nil:
				show.Subscribed = !sub
				bump(lib.pageRev)
				a.actionFailed(lib, err, T("That didn't work. Try again later."))
			case sub:
				lib.subscribed = append([]music.Show{*show}, slices.DeleteFunc(lib.subscribed, func(s music.Show) bool { return s.ID == id })...)
				bump(lib.pageRev)
				a.toast.Set(T("Subscribed"))
			default:
				lib.subscribed = slices.DeleteFunc(lib.subscribed, func(s music.Show) bool { return s.ID == id })
				bump(lib.pageRev)
				a.toast.Set(T("Unsubscribed"))
			}
		})
	}()
}

func (a *app) showPage() {
	p := a.pal
	id := a.route.Peek().id
	lib := a.library
	if lib.shows[id] == nil {
		a.loadShow(lib, id)
	}
	ui.Dynamic(func() {
		lib.pageRev.Get()
		d := lib.shows[id]
		if d == nil || d.show == nil {
			if d != nil && !d.page.loading {
				a.centered(d.page.err, func() { a.loadShow(lib, id) })
				return
			}
			s := a.pageShimmer()
			a.trackSkeleton(s, true, func() { a.playlistHeaderSkeleton(s) })
			return
		}
		show := d.show
		a.scrollPage(func() {
			ui.Row().Style(style.Gap(28), style.Align(style.End), style.Padding(0, 0, 8, 0)).Children(func() {
				ui.Box().Style(style.Width(212), style.Height(212), style.Radius(14), style.Shadow(style.BoxShadow{X: 0, Y: 18, Blur: 40, Spread: -10, Color: p.cardShade})).Children(func() {
					a.coverFill(show.ImageURL, 600, 14)
				})
				ui.Column().Style(style.Grow(1), style.Shrink(1), style.MinWidth(0), style.Gap(8)).Children(func() {
					ui.Text(T("Podcast")).Style(style.FontSize(12), style.FontWeight(600), style.TextColor(p.accent))
					ui.Text(show.Name).Style(style.FontSize(30), style.FontWeight(800), style.LetterSpacing(-0.6), style.MaxLines(2), style.LineHeight(1.2))
					// Who publishes it opens their page, if the source has one.
					ui.RichText(func() {
						if show.Publisher != "" {
							if show.PublisherPage != "" {
								a.link(show.Publisher, p.muted, p.text, route{page: pageBrowse, id: show.PublisherPage})
							} else {
								ui.Text(show.Publisher)
							}
							if show.EpisodeCount > 0 {
								ui.Text(" · ")
							}
						}
						if n := show.EpisodeCount; n > 0 {
							ui.Text(episodeCount(n))
						}
					}).Style(style.FontSize(13), style.TextColor(p.muted))
					if desc := strings.TrimSpace(show.Description); desc != "" {
						ui.Text(strings.ReplaceAll(desc, "\n", " ")).Style(style.FontSize(12.5), style.TextColor(p.muted), style.MaxLines(2), style.LineHeight(1.45), style.Margin(2, 0, 0, 0))
					}
					ui.Row().Style(style.Gap(10), style.Margin(10, 0, 0, 0)).Children(func() {
						pillButton(iconPlay, T("Play"), p.accent, p.onAccent).Key("play").OnClick(func() {
							a.playEpisodes(d)
						})
						if a.can("subscribeShow") {
							pillButtonDyn(
								func() *ui.SVG {
									lib.pageRev.Get()
									if show.Subscribed {
										return iconCheck
									}
									return iconPlus
								},
								func() string {
									lib.pageRev.Get()
									if show.Subscribed {
										return T("Subscribed")
									}
									return T("Subscribe")
								},
								p.subtle, p.text,
							).Key("subscribe").OnClick(func() {
								a.toggleSubscribe(lib, d)
							})
						}
					})
				})
			})
			a.section(T("Episodes"))
			for i := range d.episodes {
				a.episodeRow(d, i)
			}
			a.pageFoot(func() paged { lib.pageRev.Get(); return d.page }, func() { a.loadEpisodes(lib, id) })
			if d.page.loaded && len(d.episodes) == 0 {
				a.empty(T("No episodes yet"))
			}
		})
	})
}

// episodeCount says how many episodes there are.
func episodeCount(n int) string {
	if n == 1 {
		return T("1 episode")
	}
	return Tf("%d episodes", n)
}

// episodeRow is an episode in its show's list, which a click plays.
func (a *app) episodeRow(d *showData, i int) {
	p := a.pal
	tr := &d.episodes[i]
	lib := a.trackLib(tr)
	hovered := ui.NewSignal(false)
	playing := ui.NewMemo(func() bool { return sameTrack(a.ps.track.Get(), tr) })
	liked := ui.NewMemo(func() bool {
		lib.likedRev.Get()
		return a.isLiked(tr)
	})
	row := ui.ButtonBase().Key(tr.ID).Style(
		style.Height(60), style.Padding(0, 12, 0, 12), style.Gap(14), style.Radius(8), style.Align(style.Center),
		style.Background(func() style.Color {
			if playing.Get() {
				return p.accent.Alpha(0.08)
			}
			return style.Transparent
		}),
		style.Hover(style.Background(p.hover)),
	).FocusRing(false).Label(tr.Name).Disabled(tr.Unavailable).ContextMenu(a.songItems(tr, ""))
	row.OnHover(func(in bool) { hovered.Set(in) })
	a.wantLike(tr)
	a.queueLikes(ui.Current())
	row.Children(func() {
		cover := tr.Album.ImageURL
		if cover == "" {
			cover = d.show.ImageURL
		}
		a.cover(cover, 96, 40, 6)
		ui.Column().Style(style.Grow(1), style.Shrink(1), style.MinWidth(0), style.Gap(3)).Children(func() {
			ui.Text(tr.Name).Style(
				style.FontSize(13.5), style.FontWeight(500), style.SingleLine(true),
				style.TextColor(func() style.Color {
					if playing.Get() {
						return p.accent
					}
					return p.text
				}),
			)
			if tr.Published != "" {
				ui.Text(tr.Published).Style(style.FontSize(12), style.TextColor(p.muted))
			}
		})
		ui.Show(playing, func() {
			a.nowPlayingBars()
		})
		// A liked episode's heart shows; the others' as the pointer is on them.
		ui.Box().Style(style.Width(32), style.Height(32), style.Align(style.Center), style.Justify(style.Center)).Children(func() {
			ui.Show(func() bool { return liked.Get() || hovered.Get() }, func() {
				a.likeButton(tr, 15, p.muted).Key("like")
			})
		})
		ui.Text(clock(time.Duration(tr.Duration)*time.Millisecond)).Style(style.FontSize(12), style.FontFeatures("tnum"), style.TextColor(p.muted))
	})
	row.OnClick(func() {
		a.pl.PlayTrack(d.episodes, i)
	})
}

// showRow is a show in a list, opening its page.
func (a *app) showRow(show *music.Show) {
	p := a.pal
	id := show.ID
	row := ui.ButtonBase().Key(id).Style(
		style.Padding(10, 12), style.Gap(14), style.Radius(10), style.Align(style.Center),
		style.Hover(style.Background(p.hover)),
	).FocusRing(false).Label(show.Name)
	row.Children(func() {
		a.cover(show.ImageURL, 160, 64, 8)
		ui.Column().Style(style.Grow(1), style.Shrink(1), style.MinWidth(0), style.Gap(4)).Children(func() {
			ui.Text(show.Name).Style(style.FontSize(14), style.FontWeight(600), style.SingleLine(true))
			var meta []string
			if show.Publisher != "" {
				meta = append(meta, show.Publisher)
			}
			if show.EpisodeCount > 0 {
				meta = append(meta, episodeCount(show.EpisodeCount))
			}
			ui.Text(strings.Join(meta, " · ")).Style(style.FontSize(12.5), style.TextColor(p.muted), style.SingleLine(true))
			if show.Description != "" {
				ui.Text(show.Description).Style(style.FontSize(12.5), style.TextColor(p.muted), style.SingleLine(true))
			}
		})
	})
	row.OnClick(func() {
		a.open(route{page: pageShow, id: id})
	})
}

// showPane is what the episode playing is about, in Now Playing, in place of a
// song's lyrics.
func (a *app) showPane(tr *music.Track) {
	ui.ScrollView().Key(tr.ID).Style(style.Grow(1), style.Padding(4, 12, 48, 0)).Children(func() {
		desc := strings.TrimSpace(tr.Description)
		if desc == "" {
			desc = T("This episode has no description")
		}
		ui.Text(desc).Style(style.FontSize(15), style.LineHeight(1.7), style.TextColor(white.Alpha(0.75)))
	})
}

// loadSubscribed loads the shows the listener subscribes to, once.
func (a *app) loadSubscribed(lib *library) {
	if lib.subscribedOnce || lib.subscribedBusy {
		return
	}
	lib.subscribedBusy, lib.subscribedErr = true, ""
	bump(lib.pageRev)
	go func() {
		shows, err := lib.src.Shows()
		a.post(func() {
			lib.subscribedBusy = false
			if err != nil {
				lib.subscribedErr = a.problem(lib, err, T("Couldn't load your podcasts"))
				bump(lib.pageRev)
				return
			}
			lib.subscribed, lib.subscribedOnce = shows, true
			bump(lib.pageRev)
		})
	}()
}

// showsPage lists the shows the listener subscribes to.
func (a *app) showsPage() {
	lib := a.library
	ui.Dynamic(func() {
		lib.pageRev.Get()
		if !lib.subscribedOnce && !lib.subscribedBusy {
			a.centered(lib.subscribedErr, func() { a.loadSubscribed(lib) })
			return
		}
		top, bottom := a.insets()
		ui.ScrollView().Key(a.route.Peek()).TrackScroll(a.pageScroll).Style(
			style.Grow(1), style.Padding(top+pageGap, pagePad, bottom+48, pagePad),
		).ScrollbarInsets(style.Pad(top, 0, bottom, 0)).Children(func() {
			a.heading(a.builtinTitle("shows"), "")
			if !lib.subscribedOnce {
				a.playlistCardsSkeleton(a.pageShimmer(), a.columnsPeek(150)*2, 150, true)
				return
			}
			if len(lib.subscribed) == 0 {
				a.empty(T("Podcasts you subscribe to will show here"))
				return
			}
			ui.Box().Style(
				style.Dynamic(func() style.Attr { return style.Columns(style.Repeat(a.columns(150), style.Fr(1))) }),
				style.GapX(20), style.GapY(28),
			).Children(func() {
				for i := range lib.subscribed {
					a.showCard(&lib.subscribed[i])
				}
			})
		})
	})
}

// showCard is a show's cover over its name and who publishes it.
func (a *app) showCard(show *music.Show) {
	id := show.ID
	lib := a.library
	a.coverCardWith(show.Name, show.ImageURL, iconPodcast, show.Publisher, func() { a.playShow(lib, id) }, func() {
		a.open(route{page: pageShow, id: id})
	}).Key(id)
}
