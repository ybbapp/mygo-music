package app

import (
	"os"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"mygo-music/internal/music"
)

// skeletonScenes are the views that load, as they show while they do.
var skeletonScenes = []struct {
	name string
	set  func(a *app)
}{
	{"home", func(a *app) {}},
	{"playlist", func(a *app) {
		a.route.Set(route{page: pagePlaylist, src: "fake", id: "7"})
		a.loadingPl["7"] = true
	}},
	{"search", func(a *app) {
		r := route{page: pageSearch, src: "fake", query: "迷星叫", kind: music.SearchTracks}
		a.route.Set(r)
		a.searches[r] = &searchData{page: paged{loading: true}}
	}},
	{"artists", func(a *app) {
		r := route{page: pageSearch, src: "fake", query: "迷星叫", kind: music.SearchArtists}
		a.route.Set(r)
		a.searches[r] = &searchData{page: paged{loading: true}}
	}},
	{"comments", func(a *app) {
		a.nowPlaying.Set(true)
		a.npPane.Set(paneComments)
		a.comments.track, a.comments.lib, a.comments.id, a.comments.loading = "\x001", a.library, "1", true
		bump(a.comments.rev)
	}},
	{"more-comments", func(a *app) {
		a.nowPlaying.Set(true)
		a.npPane.Set(paneComments)
		a.comments.track, a.comments.lib, a.comments.id, a.comments.loading = "\x001", a.library, "1", true
		a.comments.loaded, a.comments.total = true, 1
		a.comments.list = []music.Comment{{ID: "1", Text: "好听"}}
		bump(a.comments.rev)
	}},
	{"lyrics", func(a *app) { a.nowPlaying.Set(true); a.npPane.Set(paneLyrics) }},
	{"stage", func(a *app) { a.nowPlaying.Set(true); a.npPane.Set(paneStage) }},
}

func skeletonApp(set func(a *app)) *app {
	a := newTestApp()
	a.homeLoading = true
	a.pl.Cue([]music.Track{{ID: "1", Name: "迷星叫"}})
	set(a)
	return a
}

// With MM_FRAMES set, saves each skeleton in the light and the dark, the
// shimmer partway across.
func TestSkeletonFrames(t *testing.T) {
	dir := os.Getenv("MM_FRAMES")
	if dir == "" {
		t.Skip()
	}
	for _, s := range skeletonScenes {
		for _, dark := range []bool{false, true} {
			a := skeletonApp(s.set)
			tt := ui.NewTester(a.view, 1200, 800)
			tt.SetDark(dark)
			tt.Advance(450 * time.Millisecond)
			tt.Frame()
			name := s.name
			if dark {
				name += "-dark"
			}
			saveFrame(t, dir, "skeleton-"+name+".png", tt.Image())
		}
	}
}
