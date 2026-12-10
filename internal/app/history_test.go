package app

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"mygo-music/internal/music"
)

// The side buttons of a mouse go back and forward between pages.
func TestBackAndForward(t *testing.T) {
	a := newTestApp()
	a.playlists["42"] = &music.Playlist{ID: "42", Name: "飙升榜", Tracks: []music.Track{{ID: "1", Name: "一张相片"}}}
	a.stationsOnce = true
	tt := ui.NewTester(a.view, 1200, 800)
	stations, list := route{page: pageStations, src: "fake"}, route{page: pagePlaylist, src: "fake", id: "42"}
	a.open(stations)
	a.open(list)
	tt.Frame()

	tt.Key(0, ui.KeyBack)
	tt.Frame()
	if a.route.Peek() != stations {
		t.Fatalf("back went to %+v", a.route.Peek())
	}
	tt.Key(0, ui.KeyForward)
	tt.Frame()
	if a.route.Peek() != list {
		t.Fatalf("forward went to %+v", a.route.Peek())
	}

	// Back closes Now Playing before it leaves the page under it.
	a.pl.Cue([]music.Track{{ID: "1", Name: "一张相片"}})
	a.nowPlaying.Set(true)
	tt.Frame()
	tt.Key(0, ui.KeyBack)
	tt.Frame()
	if a.nowPlaying.Peek() || a.route.Peek() != list {
		t.Fatalf("back with Now Playing open: open %v, page %+v", a.nowPlaying.Peek(), a.route.Peek())
	}

	// A new page leaves nothing to go forward to.
	tt.Key(0, ui.KeyBack)
	tt.Frame()
	home := route{page: pageHome, src: "fake"}
	a.open(home)
	tt.Key(0, ui.KeyForward)
	tt.Frame()
	if a.route.Peek() != home {
		t.Fatalf("forward after a new page went to %+v", a.route.Peek())
	}
}
