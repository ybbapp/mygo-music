package app

import (
	"errors"
	"fmt"
	"slices"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"mygo-music/internal/local"
	"mygo-music/internal/music"
)

// downloadProgress counts finished attempts, including failures, in this session.
func (a *app) downloadProgress() (finished, total int) {
	for _, job := range a.downloads.history {
		total++
		if job.state == "done" || job.state == "failed" || job.state == "timeout" {
			finished++
		}
	}
	return
}

// downloadNav opens the download page and shows how much of its list finished.
func (a *app) downloadNav() {
	p := a.pal
	selected := ui.NewMemo(func() bool { return a.route.Get().page == pageDownloads && !a.nowPlaying.Get() })
	b := ui.ButtonBase().Key("downloads").Label(T("Downloads")).FocusRing(false).Style(
		s.Height(34), s.Padding(0, 10), s.Gap(10), s.Radius(8), s.Align(s.Center), s.Justify(s.Start),
		s.Background(func() s.Color {
			if selected.Get() {
				return p.press
			}
			return s.Transparent
		}),
		s.Hover(s.Background(p.hover)),
	)
	b.Children(func() {
		ui.Icon(iconDownload).Style(s.Width(17), s.Height(17), s.TextColor(func() s.Color {
			if selected.Get() {
				return p.accent
			}
			return p.text
		}))
		ui.Text(T("Downloads")).Style(s.FontSize(13.5), s.FontWeight(500), s.TextColor(p.text))
		ui.Box().Style(s.Grow(1))
		ui.Text(func() string {
			a.downloadRev.Get()
			done, total := a.downloadProgress()
			if total == 0 {
				return ""
			}
			return fmt.Sprintf("%d/%d", done, total)
		}).Style(s.FontSize(11.5), s.FontWeight(600), s.FontFeatures("tnum"), s.TextColor(p.muted))
	})
	b.OnClick(func() { a.open(route{page: pageDownloads}) })
}

// downloadPage lists the session's songs like the other song pages.
func (a *app) downloadPage() {
	top, bottom := a.insets()
	l := ui.List(func() []*downloadJob {
		a.downloadRev.Get()
		// The first row is the header, above any jobs.
		return append([]*downloadJob{nil}, a.downloads.history...)
	}, func(job *downloadJob) *downloadJob { return job }, func(job *downloadJob, row ui.ListRow) {
		if job == nil {
			a.downloadHeader()
			return
		}
		a.downloadRow(job, row)
	}).Style(s.Grow(1), s.Padding(top+pageGap, pagePad-12, bottom+32, pagePad-12))
	l.Key("download-list").TrackScroll(a.pageScroll).ScrollbarInsets(s.Pad(top, 0, bottom, 0))
}

func (a *app) downloadHeader() {
	p := a.pal
	hasJobs := ui.NewMemo(func() bool {
		a.downloadRev.Get()
		return len(a.downloads.history) > 0
	})
	ui.Column().Children(func() {
		ui.Row().Style(s.Padding(0, 12, 22, 12), s.Gap(12), s.Align(s.End)).Children(func() {
			ui.Column().Style(s.Grow(1), s.Gap(4)).Children(func() {
				ui.Text(T("Downloads")).Style(s.FontSize(30), s.FontWeight(700), s.LetterSpacing(-0.6))
				ui.Show(hasJobs, func() {
					ui.Text(func() string {
						a.downloadRev.Get()
						done, total := a.downloadProgress()
						return Tf("%d of %d finished", done, total)
					}).Style(s.FontSize(13), s.TextColor(p.muted))
				})
			})
			ui.Show(hasJobs, func() {
				pillButton(nil, T("Clear Completed"), p.subtle, p.text).Key("clear-completed").OnClick(func() {
					a.downloads.history = slices.DeleteFunc(slices.Clone(a.downloads.history), func(job *downloadJob) bool {
						return job.state == "done"
					})
					a.saveDownloads()
				})
			})
		})
		ui.Show(func() bool { return !hasJobs.Get() }, func() {
			ui.Text(T("No downloads yet")).Style(s.FontSize(13.5), s.TextColor(p.muted), s.Margin(20, 12, 0, 12))
		})
	})
}

func (a *app) downloadRow(job *downloadJob, row ui.ListRow) {
	p := a.pal
	ui.Row().Style(s.Height(60), s.Padding(0, 12), s.Gap(14), s.Radius(10), s.Align(s.Center)).Children(func() {
		ui.Text(func() string { return fmt.Sprint(row.Index()) }).Style(
			s.FontSize(13), s.FontFeatures("tnum"), s.TextColor(p.faint), s.Width(26), s.TextAlign(s.Center),
		)
		a.cover(job.track.Album.ImageURL, 96, 38, 6)
		ui.Column().Style(s.Grow(1), s.Shrink(1), s.MinWidth(0), s.Gap(3)).Children(func() {
			ui.Text(job.track.Name).Style(s.FontSize(14), s.FontWeight(500), s.SingleLine(true))
			ui.Text(job.track.ArtistNames()).Style(s.FontSize(12.5), s.TextColor(p.muted), s.SingleLine(true))
		})
		ui.Text(func() string {
			a.downloadRev.Get()
			return T(downloadStatus(job))
		}).Style(s.FontSize(12.5), s.TextColor(p.muted), s.SingleLine(true))
		ui.Dynamic(func() {
			a.downloadRev.Get()
			if job.state != "failed" && job.state != "timeout" {
				ui.Box().Style(s.Width(56))
				return
			}
			if errors.Is(job.err, music.ErrSignIn) && job.lib != nil {
				ui.Button(T("Sign In")).Key("sign-in").OnClick(func() { a.promptSignIn(job.lib) })
			} else if errors.Is(job.err, music.ErrSetup) && job.lib != nil {
				ui.Button(T("Settings")).Key("setup").OnClick(a.openPlugins)
			}
			ui.Button(T("Retry")).Key("retry").Label(Tf("Retry %s", job.track.Name)).OnClick(func() {
				a.retryDownload(job)
			})
		})
	})
}

func downloadStatus(job *downloadJob) string {
	switch job.state {
	case "downloading":
		return "Downloading…"
	case "done":
		return "Downloaded"
	case "timeout":
		return "Timed out"
	case "failed":
		switch {
		case errors.Is(job.err, music.ErrUnavailable), errors.Is(job.err, music.ErrUnsupported):
			return "Unavailable"
		case errors.Is(job.err, music.ErrSignIn):
			return "Sign in required"
		case errors.Is(job.err, music.ErrSetup):
			return "Setup required"
		case errors.Is(job.err, errDownloadNeedsLocation):
			return "Choose a save location"
		case errors.Is(job.err, errDownloadQueueFull):
			return "Download queue is full"
		}
		return "Failed"
	}
	return "Waiting"
}

// trackSelection is a temporary selection of positions in one unchanged list.
type trackSelection struct {
	active bool
	route  route
	tracks []music.Track
	chosen map[int]bool
}

func (a *app) selectionMatches(tracks []music.Track) bool {
	return a.selection.active && a.selection.route == a.route.Peek() && sameList(a.selection.tracks, tracks)
}

func (a *app) clearTrackSelection() {
	if a.selection.active {
		a.selection = trackSelection{}
		bump(a.selectionRev)
	}
}

func (a *app) selectionCheckbox(tracks []music.Track, i int, hovered *ui.Signal[bool], selected func() bool) {
	p := a.pal
	checked := ui.NewSignal(false)
	ui.Watch(selected, func(on, _ bool) { checked.Set(on) })
	check := ui.CheckboxBase(checked).Key("select-track").Label(Tf("Select %s", tracks[i].Name))
	check.Style(
		s.Width(20), s.Height(20), s.Align(s.Center), s.Justify(s.Center),
		ui.LiveOpacity(func() float32 {
			if hovered.Get() || checked.Get() || check.Focused() {
				return 1
			}
			return 0
		}),
	)
	check.Children(func() {
		ui.Box().Style(
			s.Width(15), s.Height(15), s.Radius(4), s.BorderWidth(1), s.BorderColor(p.faint),
			s.Align(s.Center), s.Justify(s.Center),
			s.Dynamic(func() s.Attr {
				if checked.Get() {
					return s.Of(s.Background(p.accent), s.BorderColor(p.accent))
				}
				return s.Attr{}
			}),
		).Children(func() {
			ui.Show(checked, func() {
				ui.Icon(iconCheck).Style(s.Width(11), s.Height(11), s.TextColor(p.onAccent))
			})
		})
	})
	check.OnChange(func() {
		if !a.selectionMatches(tracks) {
			a.selection = trackSelection{active: true, route: a.route.Peek(), tracks: tracks, chosen: map[int]bool{}}
		}
		if checked.Peek() {
			a.selection.chosen[i] = true
		} else {
			delete(a.selection.chosen, i)
		}
		if len(a.selection.chosen) == 0 {
			a.selection = trackSelection{}
		}
		bump(a.selectionRev)
	})
}

// selectionControls floats in the top bar, so choosing songs does not move the list.
func (a *app) selectionControls() {
	p := a.pal
	ui.Show(func() bool { a.selectionRev.Get(); return a.selection.active }, func() {
		ui.Row().Key("selection-controls").Style(
			s.Position(s.Absolute), s.Top(0), s.Right(20), s.Height(topBar()), s.Gap(6), s.Align(s.Center),
		).Children(func() {
			selectionAction(func() string { return T("Select All") }, p).Key("select-all").OnClick(func() {
				for i := range a.selection.tracks {
					a.selection.chosen[i] = true
				}
				bump(a.selectionRev)
			})
			if a.selection.route.page != pagePlaylist {
				selectionAction(func() string {
					a.selectionRev.Get()
					return Tf("Download Selected (%d)", len(a.selection.chosen))
				}, p).Key("download-selected").OnClick(func() {
					a.downloadTracks(a.selectedTracks(a.selection.tracks))
				})
			}
			selectionAction(func() string { return T("Cancel") }, p).Key("cancel-select").OnClick(a.clearTrackSelection)
		})
	})
}

// selectionAction is a quiet, compact action in the page's top bar.
func selectionAction(label func() string, p palette) ui.Element {
	return ui.ButtonBase().Style(
		s.Height(26), s.Padding(0, 10), s.Radius(999), s.Align(s.Center), s.Hover(s.Background(p.hover)),
	).Label(label).Children(func() {
		ui.Text(label).Style(s.FontSize(12.5), s.FontWeight(500), s.TextColor(p.muted), s.SingleLine(true))
	})
}

func (a *app) playlistDownload(pl *music.Playlist, lib *library) {
	p := a.pal
	whole := lib.id != local.ID && lib.can("stream")
	selecting := ui.NewMemo(func() bool {
		a.selectionRev.Get()
		return a.selectionMatches(pl.Tracks)
	})
	ui.Show(func() bool { return whole || selecting.Get() }, func() {
		pillButtonDyn(func() *ui.SVG { return iconPlus }, func() string {
			if selecting.Get() {
				a.selectionRev.Get()
				return Tf("Download Selected (%d)", len(a.selection.chosen))
			}
			return T("Download Playlist")
		}, p.subtle, p.text).Key("download-playlist").OnClick(func() {
			if a.selectionMatches(pl.Tracks) {
				a.downloadTracks(a.selectedTracks(pl.Tracks))
			} else {
				a.downloadPlaylist(*pl)
			}
		})
	})
}

// selectedTracks keeps playlist order, including unavailable songs for the queue to report.
func (a *app) selectedTracks(tracks []music.Track) []music.Track {
	selected := make([]music.Track, 0, len(a.selection.chosen))
	for i := range tracks {
		if a.selection.chosen[i] {
			selected = append(selected, tracks[i])
		}
	}
	return selected
}
