package app

import (
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"mygo-music/internal/music"
)

// Radios play on without end: a station of a source, whose StationNext goes on
// giving tracks. The player knows one by a name, which says all the app needs
// after a restart: the source, the station, and what it's called.

// radioName names a station for the player.
func radioName(src string, st *music.Station) string {
	return src + "\x00" + st.ID + "\x00" + st.Name
}

// radioParts takes a radio's name apart.
func radioParts(name string) (src, id, label string) {
	parts := strings.SplitN(name, "\x00", 3)
	if len(parts) != 3 {
		return "", "", ""
	}
	return parts[0], parts[1], parts[2]
}

// radioLabel names a radio as the listener knows it.
func radioLabel(name string) string {
	_, _, label := radioParts(name)
	return label
}

func playable(tracks []music.Track) []music.Track {
	var out []music.Track
	for _, t := range tracks {
		if !t.Unavailable {
			out = append(out, t)
		}
	}
	return out
}

// radioFeed returns what gives the radio name more tracks: it loads them
// on a goroutine, and gives them to got on the main thread, none if it
// cannot.
func (a *app) radioFeed(name string) func(got func([]music.Track)) {
	return func(got func([]music.Track)) {
		src, id, _ := radioParts(name)
		lib := a.libOf(src)
		if lib == nil {
			got(nil)
			return
		}
		go func() {
			// A batch may hold only what the listener can't play: ask again
			// for those.
			var tracks []music.Track
			var err error
			for tries := 0; tries < 3 && len(tracks) == 0; tries++ {
				var more []music.Track
				more, err = lib.src.StationNext(id)
				if err != nil {
					break
				}
				tracks = playable(more)
			}
			a.post(func() {
				if err != nil {
					a.problem(lib, err, T("The station didn't answer"))
				}
				got(tracks)
			})
		}()
	}
}

// playStation plays a station, or goes on playing it.
func (a *app) playStation(lib *library, st *music.Station) {
	if lib.signedOut() {
		a.promptSignIn(lib)
		return
	}
	name := radioName(lib.id, st)
	if a.pl.Radio() == name {
		if !a.pl.Playing() {
			a.pl.TogglePlay()
		}
		return
	}
	a.radioStarting.Set(name)
	feed := a.radioFeed(name)
	feed(func(tracks []music.Track) {
		if a.radioStarting.Peek() != name {
			return
		}
		a.radioStarting.Set("")
		if len(tracks) == 0 {
			a.toast.Set(T("This station can't play right now. Try again later."))
			return
		}
		a.pl.PlayRadio(name, tracks, feed)
	})
}

// exitRadio stops the radio playing, but not the song it plays.
func (a *app) exitRadio() {
	name := a.pl.Radio()
	if name == "" {
		return
	}
	a.pl.EndRadio()
	a.toast.Set(Tf("Left %s", radioLabel(name)))
}

// loadStations loads a source's stations, once.
func (a *app) loadStations(lib *library) {
	if lib.stationsBusy || lib.stationsOnce {
		return
	}
	lib.stationsBusy, lib.stationsErr = true, ""
	bump(lib.pageRev)
	go func() {
		stations, err := lib.src.Stations()
		a.post(func() {
			lib.stationsBusy = false
			if err != nil {
				lib.stationsErr = a.problem(lib, err, T("Couldn't load the stations"))
				bump(lib.pageRev)
				return
			}
			lib.stations, lib.stationsOnce = stations, true
			bump(lib.pageRev)
		})
	}()
}

// stationsPage is what a station of this source plays, large, over its cover's
// colors, with its controls, or how to start one, and the source's stations.
func (a *app) stationsPage() {
	lib := a.library
	ui.Dynamic(func() {
		lib.pageRev.Get()
		if !lib.stationsOnce && !lib.stationsBusy {
			a.centered(lib.stationsErr, func() { a.loadStations(lib) })
			return
		}
		top, bottom := a.insets()
		ui.ScrollView().Key(a.route.Peek()).TrackScroll(a.pageScroll).Style(
			s.Grow(1), s.Padding(top+pageGap, pagePad, bottom+48, pagePad),
		).ScrollbarInsets(s.Pad(top, 0, bottom, 0)).Children(func() {
			// A few stations are ways of one radio, chosen with a switch by the heading;
			// more are a grid of their own under the card.
			few := len(lib.stations) > 1 && len(lib.stations) <= maxSwitchedStations
			ui.Row().Style(s.Align(s.End)).Children(func() {
				ui.Box().Style(s.Grow(1), s.Shrink(1), s.MinWidth(0)).Children(func() { a.heading(a.builtinTitle("stations"), T("Music without end")) })
				if few {
					a.stationSwitch(lib)
				}
			})
			if !lib.stationsOnce {
				a.playlistCardsSkeleton(a.pageShimmer(), a.columnsPeek(156), 156, false)
				return
			}
			if len(lib.stations) == 0 {
				a.empty(T("No stations yet"))
				return
			}
			a.radioCard(lib)
			if len(lib.stations) <= maxSwitchedStations {
				return
			}
			a.section(T("Stations"))
			ui.Box().Style(
				s.Dynamic(func() s.Attr { return s.Columns(s.Repeat(a.columns(156), s.Fr(1))) }),
				s.GapX(20), s.GapY(28),
			).Children(func() {
				for i := range lib.stations {
					a.stationCard(&lib.stations[i])
				}
			})
		})
	})
}

// maxSwitchedStations is how many stations fit a switch.
const maxSwitchedStations = 4

// stationSwitch chooses among a few stations. It shows the one playing, and
// playing one, choosing another changes to it at once.
func (a *app) stationSwitch(lib *library) {
	labels := make([]string, len(lib.stations))
	for i, st := range lib.stations {
		labels[i] = st.Name
	}
	at := ui.NewSignal(min(a.stationAt.Peek(), len(labels)-1))
	ui.Watch(a.ps.radio.Get, func(radio, _ string) {
		src, playing, _ := radioParts(radio)
		if src == lib.id {
			for i, st := range lib.stations {
				if st.ID == playing {
					at.Set(i)
					a.stationAt.Set(i)
					break
				}
			}
		}
	})
	ui.Box().Style(s.Margin(0, 0, 22, 0)).Children(func() {
		segmented(at, func(v int) {
			a.stationAt.Set(v)
			src, _, _ := radioParts(a.pl.Radio())
			if src == lib.id {
				a.playStation(lib, &lib.stations[v])
			}
		}, labels...)
	})
}

// stationCard is a station's cover over its name: a click plays it.
func (a *app) stationCard(st *music.Station) {
	lib := a.library
	stCopy := *st
	play := func() { a.playStation(lib, &stCopy) }
	a.coverCardWith(st.Name, st.ImageURL, iconRadio, st.Description, play, play).Key(st.ID)
}

var (
	radioPlayAnim  = ui.Animate(&ui.Transition{Animation: ui.Snappy, Pose: true})
	radioBackAnim  = ui.Animate(&ui.Transition{Animation: ui.Animation{Spring: ui.SpringOptions{Duration: 500 * time.Millisecond, Bounce: 0.2}}, Pose: true})
	radioFrontAnim = ui.Animate(&ui.Transition{Animation: ui.Animation{Spring: ui.SpringOptions{Duration: 600 * time.Millisecond, Bounce: 0.25}}, Pose: true})
	radioCoverIn   = ui.Animate(&ui.Transition{Animation: ui.Snappy, Pose: true, Opacity: true})
)

// radioCard shows the song the station plays, or how to start the first.
func (a *app) radioCard(lib *library) {
	pl := a.pl
	radioTrack := ui.NewMemoFunc(func() *music.Track {
		src, _, _ := radioParts(a.ps.radio.Get())
		if src != lib.id {
			return nil
		}
		return a.ps.track.Get()
	}, func(x, y *music.Track) bool {
		return (x == nil && y == nil) || sameTrack(x, y)
	})
	art := ui.NewMemo(func() *artwork {
		tr := radioTrack.Get()
		if tr == nil || tr.Album.ImageURL == "" {
			return nil
		}
		return a.art.watch(sized(tr.Album.ImageURL, 600), true)
	})
	in := ui.AnimateTo(func() float32 {
		if backdrop(art.Get()) != nil {
			return 1
		}
		return 0
	}, artFade)
	card := ui.Box().Key("radio-card").Style(
		s.Height(320), s.Radius(24), s.Background(s.Hex("#232328")), s.TextColor(white),
		s.Shadow(s.BoxShadow{X: 0, Y: 18, Blur: 44, Spread: -16, Color: a.pal.cardShade}),
	)
	card.Children(func() {
		ui.Show(func() bool { return in.Get() < 1 }, func() {
			ui.Box().Style(s.Position(s.Absolute), s.Top(0), s.Left(0), s.Right(0), s.Bottom(0), s.Radius(24), ui.GradientFill(ui.LinearGradient{Angle: 135, Oklab: true, From: s.Oklch(0.42, 0.14, 20), To: s.Oklch(0.3, 0.1, 300)}))
		})
		ui.Show(func() bool { return backdrop(art.Get()) != nil }, func() {
			ui.Image(func() ui.ImageSource { return backdrop(art.Get()) }).Fit(ui.Cover).Style(
				s.Position(s.Absolute), s.Top(0), s.Left(0), s.Right(0), s.Bottom(0), s.Radius(24),
				ui.LiveOpacity(in),
			)
		})
		ui.Box().Style(s.Position(s.Absolute), s.Top(0), s.Left(0), s.Right(0), s.Bottom(0), s.Radius(24), ui.GradientFill(ui.LinearGradient{Angle: 90, Stops: []ui.GradientStop{
			{Color: s.RGBA(0, 0, 0, 0.35), At: 0},
			{Color: s.RGBA(0, 0, 0, 0.1), At: 1},
		}}))
		ui.Row().Style(s.Position(s.Absolute), s.Top(0), s.Left(0), s.Right(0), s.Bottom(0), s.Padding(36, 40), s.Gap(40), s.Align(s.Center)).Children(func() {
			a.radioCovers(radioTrack)
			ui.Column().Style(s.Grow(1), s.Shrink(1), s.MinWidth(0), s.Gap(8)).Children(func() {
				ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
					ui.Icon(iconRadio).Style(s.Width(14), s.Height(14), s.TextColor(white.Alpha(0.75)))
					ui.Text(func() string {
						radio := a.ps.radio.Get()
						src, _, label := radioParts(radio)
						if src == lib.id {
							return label
						}
						idx := min(a.stationAt.Get(), len(lib.stations)-1)
						return lib.stations[idx].Name
					}).Style(s.FontSize(12), s.FontWeight(600), s.TextColor(white.Alpha(0.75)))
				})
				ui.DynamicOn(radioTrack.Get, func(tr *music.Track) {
					if tr == nil {
						ui.Text(T("Hear something new")).Style(s.FontSize(30), s.FontWeight(800), s.LetterSpacing(-0.6))
						ui.Dynamic(func() {
							idx := min(a.stationAt.Get(), len(lib.stations)-1)
							first := &lib.stations[idx]
							if first.Description != "" {
								ui.Text(first.Description).Style(s.FontSize(13.5), s.TextColor(white.Alpha(0.75)), s.MaxLines(2))
							}
						})
						ui.Row().Style(s.Margin(18, 0, 0, 0)).Children(func() {
							pillButtonDyn(
								func() *ui.SVG { return iconPlay },
								func() string {
									if a.radioStarting.Get() != "" {
										return T("Tuning in…")
									}
									return T("Start Listening")
								},
								white, s.Hex("#1d1d1f"),
							).Key("start-radio").OnClick(func() {
								idx := min(a.stationAt.Peek(), len(lib.stations)-1)
								a.playStation(lib, &lib.stations[idx])
							})
						})
						return
					}
					ui.Text(tr.Name).Style(s.FontSize(30), s.FontWeight(800), s.LetterSpacing(-0.6), s.MaxLines(2), s.LineHeight(1.2))
					ui.Dynamic(func() {
						switch {
						case a.ps.loading.Get():
							ui.Text(T("Buffering…")).Style(s.FontSize(14), s.TextColor(white.Alpha(0.7)), s.SingleLine(true))
						case a.ps.err.Get() != "":
							ui.Text(a.ps.err.Get()).Style(s.FontSize(14), s.TextColor(white), s.SingleLine(true))
						default:
							a.artistLinks(tr, white.Alpha(0.7), white, true).Style(s.FontSize(14), s.SingleLine(true))
						}
					})
					ui.Row().Style(s.Gap(14), s.Align(s.Center), s.Margin(20, 0, 0, -8)).Children(func() {
						a.likeButton(tr, 20, white.Alpha(0.8)).Key("radio-like")
						play := ui.ButtonBase().Key("play").Style(
							s.Width(56), s.Height(56), s.Align(s.Center), s.Justify(s.Center),
							s.Radius(999), s.Background(white), s.TextColor(s.Hex("#1d1d1f")),
							s.Hover(s.Scale(1.05)),
							s.Pressed(s.Scale(0.92)),
							radioPlayAnim,
						).Label(T("Play/Pause"))
						play.Children(func() { playPause(a.ps.playing.Get, 22) })
						play.OnClick(func() {
							pl.TogglePlay()
						})
						iconButton(iconNext, 20, white.Alpha(0.8), T("Next")).Key("radio-next").OnClick(func() {
							pl.Next()
						})
					})
				})
			})
		})
	})
}

// radioCovers stacks the cover playing over the next one's, which peeks out
// behind it, tilted.
func (a *app) radioCovers(radioTrack *ui.Memo[*music.Track]) {
	const size = 232
	ui.Box().Style(s.Width(size+36), s.Height(size), s.NoShrink(true)).Children(func() {
		ui.Dynamic(func() {
			tr := radioTrack.Get()
			a.ps.queueRev.Get()
			var next *music.Track
			if tr != nil {
				if order, at := a.pl.PlayOrder(); at >= 0 && at+1 < len(order) {
					next = &a.pl.Queue()[order[at+1]]
				}
			}
			if next != nil {
				back := ui.Box().Key(next.ID).Style(
					s.Position(s.Absolute), s.Top(16), s.Left(36),
					s.Width(size-32), s.Height(size-32), s.Radius(14), s.Opacity(0.55),
					s.Background(white.Alpha(0.12)),
					s.Shadow(s.BoxShadow{X: 0, Y: 10, Blur: 24, Spread: -8, Color: s.RGBA(0, 0, 0, 0.4)}),
					s.Pose(s.Transform{Rotate: 6, X: 14}),
					radioBackAnim,
				)
				back.Children(func() { a.coverFill(next.Album.ImageURL, 400, 14) })
			}
		})
		front := ui.Box().Key("front").Style(
			s.Position(s.Absolute), s.Top(0), s.Left(0),
			s.Width(size), s.Height(size), s.Radius(16),
			s.Background(white.Alpha(0.12)),
			s.Shadow(s.BoxShadow{X: 0, Y: 20, Blur: 44, Spread: -10, Color: s.RGBA(0, 0, 0, 0.55)}),
			s.Dynamic(func() s.Attr {
				if radioTrack.Get() == nil || a.ps.playing.Get() {
					return s.Scale(1)
				}
				return s.Scale(0.94)
			}),
			radioFrontAnim,
		)
		front.Children(func() {
			ui.DynamicOn(radioTrack.Get, func(tr *music.Track) {
				if tr == nil {
					ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
						ui.Icon(iconRadio).Style(s.Width(64), s.Height(64), s.TextColor(white.Alpha(0.85)))
					})
					return
				}
				ui.Box().Key(tr.ID).Style(
					s.Width(s.Fill), s.Height(s.Fill),
					s.Enter(s.Scale(0.92), s.Opacity(0)),
					radioCoverIn,
				).Children(func() { a.coverFill(tr.Album.ImageURL, 600, 16) })
			})
		})
	})
}
