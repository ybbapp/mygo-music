package app

import (
	"testing"
	"time"

	mygostyle "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"mygo-music/internal/lyrics"
	"mygo-music/internal/music"
)

// playingApp is an app playing a track with lyrics, at a position the test
// sets with pl.Seek, and the number of times its view was built.
func playingApp() (*app, *ui.Tester, *int) {
	a := newTestApp()
	a.pl.Cue([]music.Track{song("7", "宝船", "DOUDOU")})
	// A line every 10 seconds, sung over the first 5 of them.
	var lrc string
	for i := range 12 {
		lrc += "[0" + string(rune('0'+i*10/60)) + ":" + string(rune('0'+i*10%60/10)) + "0.00]一二三四五六\n"
	}
	lines := lyrics.Build(lrc, "")
	for i := range lines {
		l := &lines[i]
		l.End = l.At + 5*time.Second
		l.Words = lyrics.SpreadWords(l.Text, l.At, l.End)
	}
	a.pl.SetLyrics(lines)
	a.pl.Hold(0)
	builds := 0
	tt := ui.NewTester(func() { builds++; a.view() }, 1200, 800)
	return a, tt, &builds
}

// framesAt counts the frames the view asks for over a second, at 60 a
// second, with playback held at pos.
func framesAt(a *app, tt *ui.Tester, pos time.Duration) int {
	a.pl.Seek(pos)
	tt.Frame()
	tt.Advance(time.Second)
	tt.Frame()
	asked := 0
	for range 60 {
		tt.Advance(time.Second / 60)
		if tt.FrameRequested() {
			asked++
			tt.Frame()
		}
	}
	return asked
}

// Now Playing asks for frames only as fast as what it shows changes. The
// Tester runs timers as it settles a frame, so this counts only what does
// not change for a while: a frame log of the app (MYGO_FRAME_STATS) measures
// the rest.
func TestNowPlayingFrameBudget(t *testing.T) {
	a, tt, _ := playingApp()
	if n := framesAt(a, tt, 12*time.Second); n > 3 {
		t.Errorf("a page under the player: %d frames a second", n)
	}
	// Its rows still, the wall asks for no more than the lyrics beside it
	// do: it moves only as it is moved.
	tt.SetPreferences(ui.Preferences{ReduceMotion: true})
	a.nowPlaying.Set(true)
	a.npPane.Set(paneLyrics)
	lyricsFrames := framesAt(a, tt, 12*time.Second)
	a.npPane.Set(paneWall)
	if n := framesAt(a, tt, 12*time.Second); n > lyricsFrames+3 {
		t.Errorf("the wall, still: %d frames a second, the lyrics %d", n, lyricsFrames)
	}
	tt.SetPreferences(ui.Preferences{})
	a.npPane.Set(paneStage)
	a.settings.StageSparks = true
	bump(a.settingsRev)
	for _, s := range stageStyles {
		a.settings.StageStyle = s.id
		bump(a.settingsRev)
		if n := framesAt(a, tt, 18*time.Second); n > 12 {
			t.Errorf("the stage between lines, in %s: %d frames a second", s.label, n)
		}
	}
}

// Home with a source's own page, its feature card at rest while nothing plays,
// asks for no frames once shown.
func TestHomeFrameBudget(t *testing.T) {
	a := newTestApp()
	a.home = &music.Browse{Sections: []music.Section{
		{Title: "For You", Tracks: []music.Track{song("1", "一"), song("2", "二")}},
		{Title: "New Albums", Albums: []music.Album{{ID: "8", Name: "迷跡波"}}},
	}}
	tt := ui.NewTester(a.view, 1200, 800)
	tt.Advance(2 * time.Second)
	tt.Frame()
	tt.Advance(time.Second)
	if tt.FrameRequested() {
		t.Error("Home asks for frames while idle")
	}
}

// Another song's backdrop fades in over the last one's, which is then let
// go, so that the backdrop stops asking for frames.
func TestBackdropFadeEnds(t *testing.T) {
	a, tt, _ := coverApp(t)
	a.art.add(sized("a", 600)+"#backdrop", &artwork{tint: mygostyle.RGB(200, 40, 40)})
	a.art.add(sized("b", 600)+"#backdrop", &artwork{tint: mygostyle.RGB(40, 40, 200)})
	q := a.pl.Queue()
	q[1].Album.ImageURL, q[2].Album.ImageURL = "a", "b"
	a.syncPlayer()
	tt.Frame()
	a.pl.Next()
	tt.Frame()
	if a.backdropCache.before == nil {
		t.Fatal("the backdrop changed songs without fading")
	}
	tt.Advance(backdropFade + 100*time.Millisecond)
	tt.Frame()
	if a.backdropCache.before != nil {
		t.Error("the last song's backdrop still fades after the fade")
	}
}

// A retro player paused, its record or reels still and its tonearm at
// rest, asks for no frames.
func TestRetroPlayerPausedFrameBudget(t *testing.T) {
	for _, style := range playerStyles[1:] {
		a := newTestApp()
		a.settings.PlayerStyle = style.id
		a.pl.Cue([]music.Track{song("7", "宝船", "DOUDOU")})
		a.pl.Seek(12 * time.Second) // cued, not playing
		a.nowPlaying.Set(true)
		a.npPane.Set(paneQueue)
		tt := ui.NewTester(a.view, 1200, 800)
		settled(tt)
		tt.Advance(2 * time.Second)
		tt.Frame()
		tt.Advance(time.Second)
		if tt.FrameRequested() {
			t.Errorf("%s paused: asks for frames", style.id)
		}
	}
}

// Navigating across pages, Now Playing panes, settings, dialogs, and the notch
// leaves no untracked signal reads, owned writes, static effects, or unguarded
// store writes.
func TestSignalHygiene(t *testing.T) {
	check := func(t *testing.T, name string, tt *ui.Tester) {
		t.Helper()
		if got := tt.Untracked(); len(got) > 0 {
			t.Errorf("%s: Untracked: %v", name, got)
		}
		if got := tt.OwnedWrites(); len(got) > 0 {
			t.Errorf("%s: OwnedWrites: %v", name, got)
		}
		if got := tt.StaticEffects(); len(got) > 0 {
			t.Errorf("%s: StaticEffects: %v", name, got)
		}
		if got := tt.StoreWrites(); len(got) > 0 {
			t.Errorf("%s: StoreWrites: %v", name, got)
		}
	}

	t.Run("main-and-now-playing", func(t *testing.T) {
		a, tt, _ := playingApp()
		a.account = &music.Account{ID: "1", Name: "小明"}
		a.home = &music.Browse{Sections: []music.Section{
			{Title: "For You", Tracks: []music.Track{song("1", "一"), song("2", "二")}},
			{Title: "Albums", Albums: []music.Album{{ID: "8", Name: "迷跡波"}}},
		}}
		a.playlists["10"] = &music.Playlist{ID: "10", Name: "列表", Tracks: []music.Track{song("1", "一")}}
		a.artists["12"] = &artistData{page: &music.ArtistPage{Artist: music.Artist{ID: "12", Name: "DOUDOU"}, Tracks: []music.Track{song("1", "一")}}}
		a.albums["8"] = &albumData{album: &music.AlbumPage{Album: music.Album{ID: "8", Name: "迷跡波"}, Tracks: []music.Track{song("1", "一")}}}
		a.shows["5"] = &showData{show: &music.Show{ID: "5", Name: "夜航"}, episodes: []music.Track{{ID: "e1", Name: "第一集", ShowID: "5", Duration: 60000}}, page: paged{loaded: true}}
		a.stations, a.stationsOnce = []music.Station{{ID: "st", Name: "Night Drive"}}, true
		a.comments.loaded, a.comments.total = true, 1
		a.comments.list = []music.Comment{{ID: "c1", Author: "甲", Text: "好听", Likes: 3}}
		bump(a.comments.rev)
		settled(tt)

		for _, r := range []route{
			{page: pageHome, src: "fake"},
			{page: pagePlaylist, src: "fake", id: "10"},
			{page: pageArtist, src: "fake", id: "12"},
			{page: pageAlbum, src: "fake", id: "8"},
			{page: pageShow, src: "fake", id: "5"},
			{page: pageShows, src: "fake"},
			{page: pageStations, src: "fake"},
			{page: pageLiked, src: "fake"},
			{page: pageSavedAlbums, src: "fake"},
			{page: pagePlugins, src: "fake"},
			{page: pagePlugins, src: "fake", id: communityTab},
		} {
			a.route.Set(r)
			settled(tt)
		}

		a.nowPlaying.Set(true)
		for _, pane := range []int{paneLyrics, paneStage, paneQueue, paneWall, paneComments} {
			a.npPane.Set(pane)
			settled(tt)
		}
		a.npPane.Set(paneStage)
		a.settings.StageSparks = true
		for _, st := range stageStyles {
			a.settings.StageStyle = st.id
			bump(a.settingsRev)
			settled(tt)
		}
		// Stage skeleton while lyrics haven't loaded yet, and duplicate-timestamp lines.
		a.pl.Cue([]music.Track{song("8", "加载中")})
		settled(tt)
		a.pl.SetLyrics([]lyrics.Line{
			{At: 0, End: 2 * time.Second, Text: "title", Words: lyrics.SpreadWords("title", 0, 2*time.Second)},
			{At: 0, End: 4 * time.Second, Text: "artist", Words: lyrics.SpreadWords("artist", 0, 4*time.Second)},
		})
		a.pl.Hold(100 * time.Millisecond)
		settled(tt)
		a.npPane.Set(paneLyrics)
		for _, ps := range playerStyles {
			a.settings.PlayerStyle = ps.id
			bump(a.settingsRev)
			settled(tt)
		}
		a.nowPlaying.Set(false)
		settled(tt)

		// Dialogs.
		a.promptSignIn(a.library)
		settled(tt)
		a.signIn.open.Set(false)
		settled(tt)

		check(t, "main-and-now-playing", tt)
	})

	t.Run("settings", func(t *testing.T) {
		checks, downloads, checked := true, false, 0
		defer fakeUpdater(&checks, &downloads, &checked)()
		a := newTestApp()
		a.updates = true
		tt := ui.NewTester(a.settingsView, 780, 800)
		settled(tt)
		for _, p := range []string{"general", "playback", "cache", "updates"} {
			a.settingsPage.Set(p)
			settled(tt)
		}
		a.settingsQuery.Set("quality")
		settled(tt)
		a.settingsQuery.Set("")
		settled(tt)
		check(t, "settings", tt)
	})

	t.Run("notch", func(t *testing.T) {
		a := newTestApp()
		a.pl.Cue([]music.Track{song("7", "宝船", "DOUDOU")})
		n := &notch{a: a, real: true, w0: 185, h0: 32, winW: notchOpenW + 60, winH: 240}
		a.notch = n
		tt := ui.NewTester(n.view, n.winW, n.winH)
		settled(tt)
		n.greet()
		settled(tt)
		n.hello, n.open = false, true
		n.bump()
		settled(tt)
		check(t, "notch", tt)
	})
}

// Once a lyric line's last word has been sung, the karaoke word loop stops
// asking for frames until the next line starts instead of ticking at 25 Hz.
func TestLyricsIdleAfterLineEnds(t *testing.T) {
	a, tt, _ := playingApp()
	a.settings.Smoke = false
	a.nowPlaying.Set(true)
	a.npPane.Set(paneLyrics)
	settled(tt)
	// Line 1 runs from 10s to 15s, next line starts at 20s.
	if n := framesAt(a, tt, 16*time.Second); n > 3 {
		t.Errorf("lyrics after line ended: %d frames a second, want <= 3", n)
	}
}

// Closing Now Playing releases cached backdrop canvases so GPU and heap memory
// return to baseline while browsing.
func TestBackdropReleasedWhenNowPlayingCloses(t *testing.T) {
	a, tt, _ := coverApp(t)
	tt.Frame()
	if a.backdropCache.canvas == nil {
		t.Fatal("backdrop canvas was not created while Now Playing was open")
	}
	a.nowPlaying.Set(false)
	settled(tt)
	if a.backdropCache.canvas != nil || a.backdropCache.before != nil {
		t.Error("backdrop canvases were retained after Now Playing closed")
	}
}

// trimCache caps cached pages to the limit while always preserving the active key.
func TestTrimCacheBoundsSize(t *testing.T) {
	m := map[int]string{}
	for i := range 40 {
		m[i] = "page"
		trimCache(m, 24, i)
	}
	if len(m) != 24 {
		t.Fatalf("len(m) = %d, want 24", len(m))
	}
	if _, ok := m[39]; !ok {
		t.Error("active key was evicted")
	}
}
