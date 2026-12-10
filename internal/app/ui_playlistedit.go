package app

import (
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"mygo-music/internal/music"
)

// The listener's own playlists: making them, renaming them, deleting them,
// and adding songs to them, taking songs out or moving them; and saving
// others'. What a source can't do isn't offered.

// nameDialog asks for a playlist's name: a new one's, or one's new name.
type nameDialog struct {
	open   *ui.Signal[bool]
	name   *ui.Signal[string]
	rev    *ui.Signal[int]
	rename string       // the playlist renamed, or "" to make one
	add    *music.Track // the song to add to the playlist made, if any
	busy   bool         // the source is making the playlist
}

// deleteDialog asks whether to delete one of the listener's playlists.
type deleteDialog struct {
	open *ui.Signal[bool]
	rev  *ui.Signal[int]
	id   string
	name string
}

// editable returns the listener's playlist id if they may edit its songs
// and name, or nil: not one the source keeps itself.
func (a *app) editable(id string) *music.Playlist {
	for i := range a.mine {
		if a.mine[i].ID == id && !a.mine[i].Fixed {
			return &a.mine[i]
		}
	}
	return nil
}

// isSaved reports whether the listener saved playlist pl, as its page or
// the sidebar says.
func (a *app) isSaved(pl *music.Playlist) bool {
	return pl.Saved || slices.ContainsFunc(a.saved, func(s music.Playlist) bool { return s.ID == pl.ID })
}

// savable reports whether the listener may save playlist pl: anyone's but
// their own, with a source that keeps saved playlists.
func (a *app) savable(pl *music.Playlist) bool {
	return a.can("savePlaylist") && !pl.Mine && !slices.ContainsFunc(a.mine, func(m music.Playlist) bool { return m.ID == pl.ID })
}

// toggleSaved saves playlist pl for the listener, or unsaves it, at once
// in the app and then with the source, going back if it refuses. Signed
// out, it asks the listener to sign in.
func (a *app) toggleSaved(pl music.Playlist) {
	lib := a.library
	if lib.signedOut() {
		a.promptSignIn(lib)
		return
	}
	id := pl.ID
	if lib.savingPl[id] {
		return
	}
	if lib.savingPl == nil {
		lib.savingPl = map[string]bool{}
	}
	lib.savingPl[id] = true
	save := !a.isSaved(&pl)
	at := lib.setSaved(pl, save, 0)
	go func() {
		err := lib.src.SavePlaylist(id, save)
		a.post(func() {
			delete(lib.savingPl, id)
			switch {
			case err != nil:
				lib.setSaved(pl, !save, max(at, 0))
				a.actionFailed(lib, err, T("That didn't work. Try again later."))
			case save:
				a.toast.Set(T("Saved"))
			default:
				a.toast.Set(T("Removed from Saved"))
			}
		})
	}()
}

// setSaved marks playlist pl saved or not, on its page and in the sidebar,
// where a saved one goes at index at, and returns where it was there, or
// -1.
func (l *library) setSaved(pl music.Playlist, save bool, at int) int {
	if loaded := l.playlists[pl.ID]; loaded != nil {
		loaded.Saved = save
		bump(l.plRev)
	}
	// A new slice, not shifting the one the sidebar may be listing.
	saved := slices.Clone(l.saved)
	was := slices.IndexFunc(saved, func(s music.Playlist) bool { return s.ID == pl.ID })
	if was >= 0 {
		saved = slices.Delete(saved, was, was+1)
	}
	if save {
		pl.Saved = true
		pl.Tracks = nil
		saved = slices.Insert(saved, min(at, len(saved)), pl)
	}
	l.saved = saved
	bump(l.mineRev)
	return was
}

// loadMine loads the playlists the listener made and saved.
func (a *app) loadMine(lib *library) {
	if !lib.can("playlists") {
		return
	}
	lib.mineAt = time.Now()
	go func() {
		lists, err := lib.src.Playlists()
		a.post(func() {
			if err != nil {
				a.problem(lib, err, T("Couldn't load your playlists"))
				return
			}
			lib.mine, lib.saved = nil, nil
			for _, pl := range lists {
				if pl.Mine {
					lib.mine = append(lib.mine, pl)
				} else {
					lib.saved = append(lib.saved, pl)
				}
			}
			bump(lib.mineRev)
		})
	}()
}

// playlistChanged forgets what was loaded of playlist id, which its source
// changed: loaded anew if shown, and the sidebar's covers with it.
func (a *app) playlistChanged(lib *library, id string) {
	delete(lib.playlists, id)
	bump(lib.plRev)
	if r := a.route.Peek(); r.page == pagePlaylist && r.src == lib.id && r.id == id {
		a.loadPlaylist(lib, id, false)
	}
	a.loadMine(lib)
}

// newPlaylist asks for the name of a playlist to make, then adds tr to it
// if set. Signed out, it asks the listener to sign in.
func (a *app) newPlaylist(tr *music.Track) {
	if a.library.signedOut() {
		a.promptSignIn(a.library)
		return
	}
	if !a.can("createPlaylist") {
		return
	}
	d := &a.naming
	d.name.Set("")
	d.rename = ""
	d.add = tr
	d.busy = false
	d.open.Set(true)
	bump(d.rev)
}

// startRename asks for a new name for the listener's playlist pl.
func (a *app) startRename(pl *music.Playlist) {
	d := &a.naming
	d.name.Set(pl.Name)
	d.rename = pl.ID
	d.add = nil
	d.busy = false
	d.open.Set(true)
	bump(d.rev)
}

// submitName makes the playlist named, or renames one: at once in the app,
// as its source may refuse, when renaming.
func (a *app) submitName() {
	d := &a.naming
	name := strings.TrimSpace(d.name.Peek())
	lib := a.library
	if name == "" || d.busy {
		return
	}
	if d.rename != "" {
		id := d.rename
		d.open.Set(false)
		pl := a.editable(id)
		if pl == nil || pl.Name == name {
			return
		}
		old := pl.Name
		lib.setPlaylistName(id, name)
		go func() {
			err := lib.src.RenamePlaylist(id, name)
			a.post(func() {
				if err != nil {
					lib.setPlaylistName(id, old)
					a.actionFailed(lib, err, T("Couldn't rename the playlist. Try again later."))
				}
			})
		}()
		return
	}
	d.busy = true
	bump(d.rev)
	add := d.add
	go func() {
		pl, err := answered(lib.src.CreatePlaylist(name))
		a.post(func() {
			a.naming.busy = false
			bump(a.naming.rev)
			if err != nil {
				a.actionFailed(lib, err, T("Couldn't create the playlist. Try again later."))
				return
			}
			a.naming.open.Set(false)
			pl.Mine = true
			lib.mine = slices.Insert(slices.Clone(lib.mine), 0, *pl)
			pl.Tracks = nil
			lib.playlists[pl.ID] = pl
			bump(lib.mineRev)
			bump(lib.plRev)
			a.open(route{page: pagePlaylist, src: lib.id, id: pl.ID})
			if add != nil {
				a.addTo(lib, pl.ID, add)
			}
		})
	}()
}

// confirmDelete asks whether to delete the listener's playlist pl.
func (a *app) confirmDelete(pl *music.Playlist) {
	d := &a.deleting
	d.id = pl.ID
	d.name = pl.Name
	d.open.Set(true)
	bump(d.rev)
}

// deleteChosen deletes the playlist the dialog asked about: at once from
// the sidebar, leaving its page, and then with its source, which may refuse:
// it comes back then.
func (a *app) deleteChosen() {
	id := a.deleting.id
	lib := a.library
	a.deleting.open.Set(false)
	i := slices.IndexFunc(lib.mine, func(pl music.Playlist) bool { return pl.ID == id })
	if i < 0 {
		return
	}
	pl := lib.mine[i]
	lib.mine = slices.Delete(slices.Clone(lib.mine), i, i+1)
	bump(lib.mineRev)
	// Leave no way back to its page, and leave it for the page before.
	gone := func(r route) bool { return r.page == pagePlaylist && r.src == lib.id && r.id == id }
	a.history = slices.DeleteFunc(a.history, gone)
	a.forward = slices.DeleteFunc(a.forward, gone)
	bump(a.historyRev)
	if gone(a.route.Peek()) {
		r := route{page: pageHome, src: lib.id}
		if n := len(a.history); n > 0 {
			r, a.history = a.history[n-1], a.history[:n-1]
			bump(a.historyRev)
		}
		a.show(r)
	}
	go func() {
		err := lib.src.DeletePlaylist(id)
		a.post(func() {
			if err != nil {
				lib.mine = slices.Insert(slices.Clone(lib.mine), min(i, len(lib.mine)), pl)
				bump(lib.mineRev)
				a.actionFailed(lib, err, T("Couldn't delete the playlist. Try again later."))
				return
			}
			delete(lib.playlists, id)
			bump(lib.plRev)
			a.toast.Set(T("Playlist deleted"))
		})
	}()
}

func (l *library) setPlaylistName(id, name string) {
	for i := range l.mine {
		if l.mine[i].ID == id {
			l.mine[i].Name = name
		}
	}
	if pl := l.playlists[id]; pl != nil {
		pl.Name = name
	}
	bump(l.mineRev)
	bump(l.plRev)
}

// addTo adds tr to the listener's playlist pid; a toast says how it went.
func (a *app) addTo(lib *library, pid string, tr *music.Track) {
	id := tr.ID
	go func() {
		err := lib.src.AddToPlaylist(pid, []string{id})
		a.post(func() {
			if err != nil {
				a.actionFailed(lib, err, T("Couldn't add it to the playlist. Try again later."))
				return
			}
			a.toast.Set(T("Added to the playlist"))
			a.playlistChanged(lib, pid)
		})
	}()
}

// removeFrom takes tr out of the listener's playlist pid, at once in the
// app and then with its source, which may refuse: the song comes back then.
func (a *app) removeFrom(lib *library, pid string, tr *music.Track) {
	id := tr.ID
	pl := lib.playlists[pid]
	var before []music.Track
	if pl != nil {
		// A new list: the player may be playing the old one.
		before = pl.Tracks
		pl.Tracks = slices.DeleteFunc(slices.Clone(before), func(t music.Track) bool { return t.ID == id })
		bump(lib.plRev)
	}
	go func() {
		err := lib.src.RemoveFromPlaylist(pid, []string{id})
		a.post(func() {
			if err != nil {
				if pl != nil && lib.playlists[pid] == pl {
					pl.Tracks = before
					bump(lib.plRev)
				}
				a.actionFailed(lib, err, T("Couldn't remove it from the playlist. Try again later."))
				return
			}
			// The songs listed are right: only the sidebar's covers may
			// have changed.
			a.loadMine(lib)
		})
	}()
}

// moveTrack moves tr up or down the listener's playlist pid, at once in the
// app and then with its source, which may refuse: it goes back then.
func (a *app) moveTrack(lib *library, pid string, tr *music.Track, by int) {
	pl := lib.playlists[pid]
	if pl == nil {
		return
	}
	from := slices.IndexFunc(pl.Tracks, func(t music.Track) bool { return t.ID == tr.ID })
	to := from + by
	if from < 0 || to < 0 || to >= len(pl.Tracks) {
		return
	}
	before := pl.Tracks
	moved := slices.Clone(before)
	moved[from], moved[to] = moved[to], moved[from]
	pl.Tracks = moved
	bump(lib.plRev)
	go func() {
		err := lib.src.MovePlaylistTrack(pid, from, to)
		a.post(func() {
			if err != nil {
				if lib.playlists[pid] == pl {
					pl.Tracks = before
					bump(lib.plRev)
				}
				a.actionFailed(lib, err, T("Couldn't move the song. Try again later."))
			}
		})
	}()
}

// playlistItems are the items of a song's menu that put it in the
// listener's playlists, or take it out of pid or move it there, the one it is
// listed in, if set.
func (a *app) playlistItems(m *ui.Menu, tr *music.Track, pid string) {
	lib := a.trackLib(tr)
	if lib.signedOut() || !lib.can("addToPlaylist") && pid == "" {
		return
	}
	mine := lib.playlists[pid]
	editing := pid != "" && lib == a.library && a.editable(pid) != nil
	if lib.can("addToPlaylist") {
		m.Separator()
		m.Submenu(T("Add to Playlist"), func(m *ui.Menu) {
			if lib.can("createPlaylist") && lib == a.library {
				m.Item(T("New Playlist…")).OnClick(func() {
					a.newPlaylist(tr)
				})
			}
			var to []*music.Playlist
			for i := range lib.mine {
				if pl := &lib.mine[i]; pl.ID != pid && !pl.Fixed {
					to = append(to, pl)
				}
			}
			if len(to) > 0 {
				m.Separator()
			}
			for _, pl := range to {
				pl := pl
				m.Item(pl.Name).OnClick(func() {
					a.addTo(lib, pl.ID, tr)
				})
			}
		})
	}
	if !editing {
		return
	}
	if lib.can("removeFromPlaylist") {
		m.Item(T("Remove from Playlist")).OnClick(func() {
			a.removeFrom(lib, pid, tr)
		})
	}
	if lib.can("movePlaylistTrack") && mine != nil {
		at := slices.IndexFunc(mine.Tracks, func(t music.Track) bool { return t.ID == tr.ID })
		if at > 0 {
			m.Item(T("Move Up")).OnClick(func() {
				a.moveTrack(lib, pid, tr, -1)
			})
		}
		if at >= 0 && at+1 < len(mine.Tracks) {
			m.Item(T("Move Down")).OnClick(func() {
				a.moveTrack(lib, pid, tr, 1)
			})
		}
	}
}

// playlistNameDialog asks for the name of a playlist to make, or a new
// name for one.
func (a *app) playlistNameDialog() {
	p := a.pal
	d := &a.naming
	ui.DialogBase(d.open, func(backdrop, panel ui.Element) {
		backdrop.Style(style.Background(style.RGBA(0, 0, 0, 0.35)))
		panel.Key("playlist-name").Style(
			style.Width(360), style.Padding(24), style.Radius(18), style.Gap(16),
			style.Background(p.bg), style.BorderWidth(1), style.BorderColor(p.hairline),
			style.Shadow(style.BoxShadow{X: 0, Y: 24, Blur: 60, Spread: -12, Color: style.RGBA(0, 0, 0, 0.4)}),
			dialogAnim,
			style.Enter(style.Opacity(0), style.Scale(0.94)),
			style.Exit(style.Opacity(0), style.Scale(0.96)),
		)
		ui.Text(func() string {
			d.rev.Get()
			if d.rename != "" {
				return T("Rename Playlist")
			}
			return T("New Playlist")
		}).Style(style.FontSize(17), style.FontWeight(700))
		ui.TextInput(d.name).Placeholder(T("Playlist Name")).OnSubmit(func() {
			a.submitName()
		}).Key("name").Label(T("Playlist Name")).Style(style.FontSize(14)).AutoFocus()
		ui.Row().Style(style.Gap(10), style.Justify(style.End)).Children(func() {
			pillButton(nil, T("Cancel"), p.subtle, p.text).Key("cancel").OnClick(func() {
				d.open.Set(false)
			})
			blank := ui.NewMemo(func() bool { return strings.TrimSpace(d.name.Get()) == "" })
			ok := pillButtonDyn(nil, func() string {
				d.rev.Get()
				if d.busy {
					return T("Creating…")
				}
				if d.rename != "" {
					return T("Save")
				}
				return T("Create")
			}, p.accent, p.onAccent).Key("submit").Disabled(blank).Style(
				ui.LiveOpacity(func() float32 {
					if blank.Get() {
						return 0.5
					}
					return 1
				}),
			)
			ok.OnClick(func() {
				a.submitName()
			})
		})
	})
}

// deletePlaylistDialog asks whether to delete a playlist, which can't be
// undone.
func (a *app) deletePlaylistDialog() {
	p := a.pal
	d := &a.deleting
	ui.DialogBase(d.open, func(backdrop, panel ui.Element) {
		backdrop.Style(style.Background(style.RGBA(0, 0, 0, 0.35)))
		panel.Key("playlist-delete").Style(
			style.Width(360), style.Padding(24), style.Radius(18), style.Gap(8),
			style.Background(p.bg), style.BorderWidth(1), style.BorderColor(p.hairline),
			style.Shadow(style.BoxShadow{X: 0, Y: 24, Blur: 60, Spread: -12, Color: style.RGBA(0, 0, 0, 0.4)}),
			dialogAnim,
			style.Enter(style.Opacity(0), style.Scale(0.94)),
			style.Exit(style.Opacity(0), style.Scale(0.96)),
		)
		ui.Text(T("Delete Playlist")).Style(style.FontSize(17), style.FontWeight(700))
		ui.Text(func() string {
			d.rev.Get()
			return Tf("Delete the playlist “%s”? This can't be undone.", d.name)
		}).Style(style.FontSize(13), style.TextColor(p.muted), style.LineHeight(1.45))
		ui.Row().Style(style.Gap(10), style.Justify(style.End), style.Margin(8, 0, 0, 0)).Children(func() {
			pillButton(nil, T("Cancel"), p.subtle, p.text).Key("cancel").OnClick(func() {
				d.open.Set(false)
			})
			pillButton(nil, T("Delete"), p.accent, p.onAccent).Key("delete").OnClick(func() {
				a.deleteChosen()
			})
		})
	})
}
