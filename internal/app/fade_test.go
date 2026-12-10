package app

import (
	"image"
	"testing"

	"github.com/egoist/mygo/ui"
)

// A cover that loads while its place shows fades in; one ready as its
// place first shows is there at once.
func TestArtFadesIn(t *testing.T) {
	a := newTestApp()
	tt := ui.NewTester(func() { a.cover("cover:1", 80, 40, 6) }, 100, 100)
	tt.Frame()
	if tt.FrameRequested() {
		t.Fatal("animating while loading")
	}
	bmp := ui.NewBitmap(image.NewRGBA(image.Rect(0, 0, 4, 4)))
	a.art.add(sized("cover:1", 80), &artwork{bmp: bmp})
	tt.Frame()
	tt.Advance(artFade.Duration / 3)
	if !tt.FrameRequested() {
		t.Error("not fading in a third of the way")
	}
	tt.Advance(artFade.Duration)
	tt.Frame()
	if tt.FrameRequested() {
		t.Error("still asking for frames once faded in")
	}

	ready := ui.NewTester(func() { a.cover("cover:1", 80, 40, 6) }, 100, 100)
	ready.Frame()
	if ready.FrameRequested() {
		t.Error("a cover ready at once faded in")
	}
}
