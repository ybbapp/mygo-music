package app

import (
	"testing"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"mygo-music/internal/music"
)

// coverApp is Now Playing showing the second of three songs.
func coverApp(t *testing.T) (*app, *ui.Tester, ui.Rect) {
	a := newTestApp()
	a.pl.Cue([]music.Track{{ID: "1", Name: "一"}, {ID: "2", Name: "二"}, {ID: "3", Name: "三"}})
	a.pl.Next()
	a.pl.SetLyrics(nil)
	a.nowPlaying.Set(true)
	tt := ui.NewTester(a.view, 860, 560)
	// Without the tilt and the swing, which the CPU draws slowly in depth:
	// the gestures do as they would.
	tt.SetPreferences(ui.Preferences{ReduceMotion: true})
	tt.Frame()
	tt.Advance(500 * time.Millisecond)
	r, ok := tt.Find("Album Cover")
	if !ok {
		t.Fatal("no cover")
	}
	return a, tt, r
}

// drag drags from the middle of r by dx, over a few frames, and lets go
// after hold, still.
func drag(tt *ui.Tester, r ui.Rect, dx float32, hold time.Duration) {
	x, y := r.X+r.W/2, r.Y+r.H/2
	tt.Press(ui.Point{X: x, Y: y}, 0)
	for i := 1; i <= 6; i++ {
		tt.Advance(16 * time.Millisecond)
		tt.MoveTo(ui.Point{X: x + dx*float32(i)/6, Y: y})
	}
	if hold > 0 {
		tt.Advance(hold)
	}
	tt.Release(ui.Point{X: x + dx, Y: y})
	tt.Advance(time.Second)
	tt.Frame()
}

// Flung far to the left, the cover flies off for the next song; to the
// right, for the one before, however far this one has played.
func TestFlingCover(t *testing.T) {
	a, tt, r := coverApp(t)
	if a.pl.Current().ID != "2" {
		t.Fatalf("playing %s", a.pl.Current().ID)
	}
	drag(tt, r, -r.W*0.8, 0)
	if id := a.pl.Current().ID; id != "3" {
		t.Fatalf("flung left: playing %s", id)
	}
	if r2, ok := tt.Find("Album Cover"); !ok || r2.X < r.X-2 || r2.X > r.X+2 {
		t.Errorf("the next cover rests at %v, not %v", r2, r)
	}
	drag(tt, r, r.W*0.8, 0)
	if id := a.pl.Current().ID; id != "2" {
		t.Errorf("flung right: playing %s", id)
	}
}

// A drag too short, let go still, springs back, the song playing on.
func TestCoverSpringsBack(t *testing.T) {
	a, tt, r := coverApp(t)
	drag(tt, r, -r.W*0.3, 300*time.Millisecond)
	if id := a.pl.Current().ID; id != "2" {
		t.Fatalf("a short drag changed the song to %s", id)
	}
	if r2, _ := tt.Find("Album Cover"); r2.X < r.X-2 || r2.X > r.X+2 {
		t.Errorf("the cover rests at %v, not %v", r2, r)
	}
}

// Two fingers swiping across the trackpad fling it too.
func TestSwipeCover(t *testing.T) {
	a, tt, r := coverApp(t)
	x, y := r.X+r.W/2, r.Y+r.H/2
	for range 10 {
		tt.Scroll(ui.Point{X: x, Y: y}, r.W*0.06, 0)
		tt.Advance(16 * time.Millisecond)
	}
	tt.Advance(time.Second)
	tt.Frame()
	if id := a.pl.Current().ID; id != "3" {
		t.Errorf("swiped left: playing %s", id)
	}
}

// Played from the menu or the keys, the next song's cover slides in from
// the right and the one before's from the left, each coming to rest in its
// place.
func TestCoverSlidesWithTheSong(t *testing.T) {
	a, tt, r := coverApp(t)
	tt.SetPreferences(ui.Preferences{})
	for _, step := range []struct {
		name string
		play func()
		id   string
		dir  float32
	}{{"next", a.pl.Next, "3", 1}, {"prev", a.pl.Prev, "2", -1}} {
		step.play()
		tt.Frame()
		tt.Advance(60 * time.Millisecond)
		tt.Frame()
		if id := a.pl.Current().ID; id != step.id {
			t.Fatalf("%s: playing %s", step.name, id)
		}
		if r2, _ := tt.Find("Album Cover"); (r2.X-r.X)*step.dir < r.W*0.1 {
			t.Errorf("%s: the cover comes in at %v, from %v", step.name, r2.X, r.X)
		}
		tt.Advance(time.Second)
		tt.Frame()
		if r2, _ := tt.Find("Album Cover"); r2.X < r.X-2 || r2.X > r.X+2 {
			t.Errorf("%s: the cover rests at %v, not %v", step.name, r2, r)
		}
	}
	if got := tt.Untracked(); len(got) > 0 {
		t.Errorf("untracked signal reads while sliding covers: %v", got)
	}
}

// Flung to switch songs with motion on, the incoming cover settles flat and
// opaque: sharing the drag offset signal across exiting and incoming covers
// let the exiting cover's spring write its flung offset back, leaving the new
// cover rotated in 3D and dimmed.
func TestFlingCoverSettlesFlatAndBright(t *testing.T) {
	a := newTestApp()
	tracks := []music.Track{
		{ID: "1", Name: "一", Album: music.Album{ImageURL: "cov1"}},
		{ID: "2", Name: "二", Album: music.Album{ImageURL: "cov2"}},
		{ID: "3", Name: "三", Album: music.Album{ImageURL: "cov3"}},
	}
	a.pl.Cue(tracks)
	a.pl.Next()
	a.pl.SetLyrics(nil)
	giveCover(a, "cov2", coverImage(style.RGB(230, 80, 80), style.RGB(230, 80, 80)))
	giveCover(a, "cov3", coverImage(style.RGB(80, 220, 120), style.RGB(80, 220, 120)))
	a.nowPlaying.Set(true)
	tt := ui.NewTester(a.view, 860, 560)
	settled(tt)

	r, ok := tt.Find("Album Cover")
	if !ok {
		t.Fatal("no cover")
	}
	drag(tt, r, -r.W*0.8, 0)
	// Move the pointer off the cover so hover tilt is 0, then let springs settle.
	tt.MoveTo(ui.Point{X: 10, Y: 10})
	tt.Advance(2 * time.Second)
	tt.Frame()

	if id := a.pl.Current().ID; id != "3" {
		t.Fatalf("playing %s, want 3", id)
	}
	r2, ok := tt.Find("Album Cover")
	if !ok || r2.X < r.X-2 || r2.X > r.X+2 || r2.W < r.W-2 || r2.W > r.W+2 {
		t.Fatalf("incoming cover bounds %v, want %v", r2, r)
	}
	// The incoming cover is bright green (G ~ 220/255): dimmed to 0.15 opacity
	// over the dark backdrop, its green channel drops below 0x5000.
	img := tt.Image()
	sc := float32(img.Bounds().Dx()) / 860
	_, g, _, _ := img.At(int((r2.X+r2.W/2)*sc), int((r2.Y+r2.H/2)*sc)).RGBA()
	if g < 0xb000 {
		t.Errorf("incoming cover center green = 0x%x, want bright opaque cover", g)
	}
	// Unrotated, both top-left and top-right inset corners show the green cover.
	for _, x := range []float32{r2.X + 20, r2.X + r2.W - 20} {
		_, cg, _, _ := img.At(int(x*sc), int((r2.Y+20)*sc)).RGBA()
		if cg < 0xb000 {
			t.Errorf("incoming cover corner at x=%v green = 0x%x (still rotated or dimmed)", x, cg)
		}
	}
	if got := tt.Untracked(); len(got) > 0 {
		t.Errorf("untracked signal reads: %v", got)
	}
}
