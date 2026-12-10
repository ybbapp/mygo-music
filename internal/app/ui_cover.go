package app

import (
	"math"
	"sync"
	"time"

	mygostyle "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/shader"
)

// The cover of Now Playing is a thing to touch. It tilts toward the
// pointer in depth, a glare following the pointer over it as light over a
// card held up. Dragged or swiped across, it swings as it goes, and flung
// far enough it flies off: to the left for the next song, to the right
// for the one before, and the new cover comes in from the other side. A
// fling too weak springs back. Another song played by the buttons, the
// keys or the queue slides in the same way, the cover before sliding off.
// Asked for less motion, it neither tilts nor swings, and a song coming
// fades in over the one going.

// coverState is the cover as the pointer and the trackpad move it.
type coverState struct {
	gen   *ui.Signal[int] // counts flings when the track stays the same
	enter float32         // where the next cover comes in from, 0 for none
	// A trackpad's swipe: how far it has gone, its rest timer, and
	// whether it was decided, the momentum after it swallowed.
	swipe       float32
	swipeCancel func()
	decided     bool
	// The song the cover shows, where it is in the play order, and which
	// way the last song change moved (+1 next, -1 prev, 0 initial).
	track    string
	at       int
	dir      float32
	wasFlung bool
}

func (cs *coverState) init() {
	if cs.gen == nil {
		cs.gen = ui.NewSignal(0)
	}
}

type coverKey struct {
	id  string
	gen int
}

// glareSource paints the glare as the shadow of a point, grown by Core
// and blurred by Sigma, would be: the blur of a square Core from Center
// each way. It rounds the cover's corners itself, where a clip would be
// rasterized anew each frame the cover tilts in depth.
const glareSource = `package main

var Center vec2
var Core float
var Sigma float
var Alpha float

// erf approximates the error function, within 0.0002.
func erf(x float) float {
	x2 := x * x
	return sign(x) * sqrt(1.0-exp(-x2*(1.2732395+0.147*x2)/(1.0+0.147*x2)))
}

// spread is how much of a line of length 2*Core around 0, blurred, is at d.
func spread(d float) float {
	k := 0.70710678 / Sigma
	return 0.5 * (erf((d+Core)*k) - erf((d-Core)*k))
}

func Fragment(dst vec4, pos vec2) vec4 {
	d := pos - Center
	a := Alpha * spread(d.x) * spread(d.y)
	return vec4(a, a, a, a)
}
`

var glareShader = sync.OnceValue(func() *shader.Shader { return shader.MustCompile(glareSource) })

// coverSwing is how the cover goes to rest, or off.
var coverSwing = ui.Animation{Spring: ui.SpringOptions{Duration: 480 * time.Millisecond, Bounce: 0.18}}

// coverSlide is how a cover slides in, or off, as the song changes.
var coverSlide = ui.Animation{Spring: ui.SpringOptions{Duration: 520 * time.Millisecond, Bounce: 0.12}}

// swipeRest is how long a swipe is still before it is let go, for a
// trackpad that sends no momentum after it.
const swipeRest = 140 * time.Millisecond

// npCover shows the cover of the current track, size across, which the
// pointer tilts, drags and flings.
func (a *app) npCover(artFn func() *artwork, sizeFn func() float32, tintFn func() mygostyle.Color) {
	c := ui.Current()
	cs, pl := &a.npCoverState, a.pl
	cs.init()

	// keyMemo tracks song changes and flings so each cover mounts with the
	// right enter/exit direction.
	keyMemo := ui.NewMemo(func() coverKey {
		tr := a.ps.track.Get()
		gen := cs.gen.Get()
		if tr == nil {
			return coverKey{gen: gen}
		}
		key := tr.Source + "\x00" + tr.ID
		order, at := pl.PlayOrder()
		if cs.track != key {
			if cs.track != "" && cs.enter == 0 {
				cs.dir = float32(stepDir(cs.at, at, len(order)))
				cs.wasFlung = false
			} else if cs.enter != 0 {
				cs.dir = 0
				cs.wasFlung = true
			} else {
				cs.dir = 0
				cs.wasFlung = false
			}
			cs.track, cs.at = key, at
		}
		return coverKey{id: tr.ID, gen: gen}
	})

	slot := ui.Box().Style(mygostyle.Width(mygostyle.Fill), mygostyle.Height(mygostyle.Fill)).ChildExit(
		mygostyle.Dynamic(func() mygostyle.Attr {
			if cs.wasFlung || cs.dir == 0 {
				return mygostyle.Opacity(0)
			}
			return mygostyle.Of(mygostyle.X(-cs.dir*sizeFn()*0.5), mygostyle.Scale(0.92), mygostyle.Opacity(0))
		}),
	)

	slot.Children(func() {
		ui.DynamicOn(keyMemo.Get, func(k coverKey) {
			tr := a.ps.track.Peek()
			if tr == nil {
				return
			}
			enterFrom := cs.enter
			cs.enter = 0
			slideDir := cs.dir

			far := func() float32 { return sizeFn() * 1.5 }

			// Per-cover drag signals so an exiting cover's Draggable spring
			// can never write its flung offset into the incoming cover.
			off := ui.NewSignal(ui.Point{})
			shown := ui.NewSignal(ui.Point{})
			flung := 0

			dragging := ui.NewSignal(false)
			hovered := ui.NewSignal(false)
			ptr := ui.NewSignal(ui.Point{})

			fling := func(dir int) {
				flung = dir
				off.Set(ui.Point{X: -float32(dir) * ui.Untrack(far)})
			}

			finishFling := func(at ui.Point) {
				if flung == 0 {
					return
				}
				f := ui.Untrack(far)
				if math.Abs(float64(at.X)) < float64(f)*0.97 {
					return
				}
				dir := flung
				flung = 0
				cs.wasFlung = true
				cs.enter = float32(dir) * f
				was := a.ps.track.Peek()
				if dir > 0 {
					pl.Next()
				} else {
					pl.Prev()
				}
				if cur := a.ps.track.Peek(); was != nil && cur != nil && cur.ID == was.ID && cur.Source == was.Source {
					cs.gen.Set(cs.gen.Peek() + 1)
				}
			}

			ui.Watch(shown.Get, func(at, _ ui.Point) {
				finishFling(at)
			})
			ui.OnCleanup(func() {
				if cs.swipeCancel != nil {
					cs.swipeCancel()
					cs.swipeCancel = nil
				}
			})

			var animAttrs []mygostyle.Attr
			if enterFrom != 0 {
				animAttrs = append(animAttrs,
					mygostyle.Enter(mygostyle.X(enterFrom), mygostyle.Opacity(0.15)),
					mygostyle.Exit(mygostyle.Opacity(0)),
					ui.Animate(&ui.Transition{Animation: coverSwing, Pose: true, Opacity: true}),
				)
			} else if slideDir != 0 {
				sz := ui.Untrack(sizeFn)
				animAttrs = append(animAttrs,
					mygostyle.Enter(mygostyle.X(slideDir*sz*0.5), mygostyle.Scale(0.92), mygostyle.Opacity(0)),
					mygostyle.Exit(mygostyle.Scale(0.92), mygostyle.Opacity(0)),
					ui.Animate(&ui.Transition{Animation: coverSlide, Pose: true, Opacity: true}),
				)
			} else {
				animAttrs = append(animAttrs,
					mygostyle.Exit(mygostyle.Scale(0.92), mygostyle.Opacity(0)),
					ui.Animate(&ui.Transition{Animation: coverSlide, Pose: true, Opacity: true}),
				)
			}

			// Flying to or from the bar, it neither tilts nor shines.
			over := ui.NewMemo(func() bool {
				return hovered.Get() && a.npT.Get() >= 1
			})

			wrap := ui.Box().Key(k).Style(
				mygostyle.Width(mygostyle.Fill),
				mygostyle.Height(mygostyle.Fill),
				mygostyle.AlignSelf(mygostyle.Start),
				mygostyle.Cursor(func() mygostyle.CursorShape {
					if over.Get() || dragging.Get() {
						return mygostyle.CursorGrab
					}
					return mygostyle.CursorDefault
				}),
				ui.LiveOpacity(func() float32 {
					at := shown.Get()
					f := float32(math.Abs(float64(at.X))) / max(1, far())
					if f > 0.01 {
						return 1 - 0.85*min(f, 1)
					}
					return 1
				}),
			).Style(animAttrs...).Label(T("Album Cover"))

			wrap.Draggable(off, ui.DraggableOptions{
				Axis: mygostyle.Horizontal,
				Snap: func(p ui.Point) ui.Point {
					sz := ui.Untrack(sizeFn)
					switch {
					case p.X < -sz*0.4:
						fling(1)
					case p.X > sz*0.4:
						fling(-1)
					default:
						return ui.Point{}
					}
					return off.Peek()
				},
				Animation: coverSwing,
				Dragging:  dragging,
				Shown:     shown,
				OnSettle:  finishFling,
			})

			wrap.OnHover(func(in bool) { hovered.Set(in) })
			wrap.OnPointerMove(func(x, y float32) { ptr.Set(ui.Point{X: x, Y: y}) })

			// Two fingers swiping across the trackpad move it as a drag does.
			wrap.OnScroll(func(ev ui.ScrollEvent) bool {
				if !ev.Precise || flung != 0 {
					return false
				}
				sz := ui.Untrack(sizeFn)
				if ev.Momentum {
					if cs.swipe != 0 {
						a.letSwipeGo(sz, off, fling)
					}
					return cs.decided
				}
				if cs.swipe == 0 && math.Abs(float64(ev.DX)) <= math.Abs(float64(ev.DY)) {
					return false
				}
				cs.decided = false
				cs.swipe -= ev.DX
				off.Set(ui.Point{X: rubber(cs.swipe, sz)})
				if cs.swipeCancel != nil {
					cs.swipeCancel()
				}
				cs.swipeCancel = c.After(swipeRest, func() {
					cs.swipeCancel = nil
					if cs.swipe != 0 {
						a.letSwipeGo(ui.Untrack(sizeFn), off, fling)
					}
				})
				return true
			})

			// It tilts toward the pointer, and swings as it is dragged.
			tilt := ui.Animation{Spring: ui.SpringOptions{Duration: 500 * time.Millisecond, Bounce: 0.2}}
			ry := ui.AnimateTo(func() float32 {
				if c.Preferences().ReduceMotion {
					return 0
				}
				sz := max(1, sizeFn())
				tx := float32(0)
				if over.Get() && !dragging.Get() {
					tx = clamp1(ptr.Get().X/sz*2 - 1)
				}
				swing := clamp1(shown.Get().X/sz) * 16
				return tx*7 + swing
			}, tilt)
			rx := ui.AnimateTo(func() float32 {
				if c.Preferences().ReduceMotion {
					return 0
				}
				sz := max(1, sizeFn())
				if over.Get() && !dragging.Get() {
					ty := clamp1(ptr.Get().Y/sz*2 - 1)
					return -ty * 7
				}
				return 0
			}, tilt)
			shine := ui.AnimateTo(func() float32 {
				if over.Get() {
					return 1
				}
				return 0
			}, ui.Animation{Duration: 300 * time.Millisecond})
			gx := ui.AnimateTo(func() float32 { return ptr.Get().X }, tilt)
			gy := ui.AnimateTo(func() float32 { return ptr.Get().Y }, tilt)

			// The cover breathes: smaller while paused, a little nearer under
			// the pointer. A retro player shows a pause as it stops turning.
			breathe := ui.AnimateTo(func() float32 {
				a.settingsRev.Get()
				sc := float32(1)
				if !a.ps.playing.Get() && a.settings.PlayerStyle == "" {
					sc = 0.88
				}
				if over.Get() {
					sc *= 1.02
				}
				return sc
			}, ui.Animation{Spring: ui.SpringOptions{Duration: 600 * time.Millisecond, Bounce: 0.25}})

			poseFn := func() mygostyle.Transform {
				sc := breathe.Get()
				if t := a.npT.Get(); t < 1 && !a.npStill.Get() {
					sc = lerp(1, sc, clamp01(t))
				}
				x, y := rx.Get(), ry.Get()
				tr := mygostyle.Transform{Scale: sc}
				if math.Abs(float64(x))+math.Abs(float64(y)) > 0.05 {
					// In depth only while tilted: flat, it draws as an image does.
					tr.RotateX = x
					tr.RotateY = y
					tr.Perspective = 900
				}
				return tr
			}

			wrap.Children(func() {
				pStyle := ui.NewMemo(func() string {
					a.settingsRev.Get()
					return a.settings.PlayerStyle
				})
				ui.DynamicOn(pStyle.Get, func(ps string) {
					if ps != "" {
						ui.Box().Style(
							mygostyle.Width(mygostyle.Fill), mygostyle.Height(mygostyle.Fill),
							ui.LivePose(poseFn),
						).Children(func() {
							a.retroPlayer(ps, tr, artFn, sizeFn, tintFn)
						})
						return
					}

					radiusFn := func() float32 { return a.npRadius(16, sizeFn()) }
					missingFn := ui.NewMemo(func() bool {
						art := artFn()
						return tr.Album.ImageURL == "" || (art != nil && art.failed)
					})
					bmpMemo := ui.NewMemo(func() *ui.Bitmap { return bitmap(artFn()) })
					initOp := float32(1)
					if bmpMemo.Peek() == nil && !missingFn.Peek() {
						initOp = 0
					}
					artOp := ui.NewAnimated(initOp, artFade)
					ui.Watch(bmpMemo.Get, func(bmp, _ *ui.Bitmap) {
						if bmp != nil && artOp.Peek() < 1 {
							artOp.Set(1)
						}
					})

					box := ui.Box().Style(
						mygostyle.Width(mygostyle.Fill), mygostyle.Height(mygostyle.Fill),
						mygostyle.Radius(radiusFn),
						mygostyle.Shadow(mygostyle.BoxShadow{X: 0, Y: 30, Blur: 60, Spread: -12, Color: mygostyle.RGBA(0, 0, 0, 0.55)}),
						mygostyle.Align(mygostyle.Center), mygostyle.Justify(mygostyle.Center),
						mygostyle.Dynamic(func() mygostyle.Attr {
							if missingFn.Get() {
								return mygostyle.Of(
									ui.GradientFill(ui.LinearGradient{Angle: 160, Oklab: true, From: mygostyle.RGB(84, 84, 92), To: mygostyle.RGB(38, 38, 44)}),
									mygostyle.BorderWidth(1), mygostyle.BorderColor(white.Alpha(0.07)),
								)
							}
							if artOp.Get() < 1 {
								return mygostyle.Background(white.Alpha(0.08))
							}
							return mygostyle.Of()
						}),
						ui.LivePose(poseFn),
					)
					box.Children(func() {
						ui.Show(missingFn.Get, func() {
							ui.Icon(iconNote).Style(
								mygostyle.Width(func() mygostyle.Length { return mygostyle.Length(sizeFn() * 0.3) }),
								mygostyle.Height(func() mygostyle.Length { return mygostyle.Length(sizeFn() * 0.3) }),
								mygostyle.TextColor(white.Alpha(0.32)),
							)
						})
						ui.Show(func() bool { return bmpMemo.Get() != nil }, func() {
							ui.Image(func() ui.ImageSource { return bmpMemo.Get() }).Fit(ui.Cover).Style(
								mygostyle.Position(mygostyle.Absolute), mygostyle.Top(0), mygostyle.Left(0), mygostyle.Right(0), mygostyle.Bottom(0),
								mygostyle.Radius(radiusFn),
								ui.LiveOpacity(artOp),
							)
						})
						ui.Show(func() bool { return shine.Get() > 0.01 }, func() {
							glare := ui.Box().Style(
								mygostyle.Position(mygostyle.Absolute), mygostyle.Top(0), mygostyle.Left(0), mygostyle.Right(0), mygostyle.Bottom(0),
							).PassThrough(true)
							ui.Effect(func() {
								shine.Get()
								gx.Get()
								gy.Get()
								radiusFn()
								glare.Repaint()
							})
							glare.Draw(func(p *ui.Painter, r ui.Rect) {
								glareShader().Draw(p, r, shader.Options{Radius: ui.Untrack(radiusFn), Uniforms: map[string]any{
									"Center": [2]float32{gx.Peek(), gy.Peek()}, "Core": r.W * 0.16, "Sigma": r.W * 0.225, "Alpha": 0.26 * shine.Peek(),
								}})
							})
						})
					})
				})
			})
		})
	})
}

// letSwipeGo ends a trackpad's swipe: flung if it went far enough,
// springing back if not.
func (a *app) letSwipeGo(size float32, off *ui.Signal[ui.Point], fling func(int)) {
	cs := &a.npCoverState
	switch {
	case cs.swipe < -size*0.3:
		fling(1)
	case cs.swipe > size*0.3:
		fling(-1)
	default:
		off.Set(ui.Point{})
	}
	cs.swipe, cs.decided = 0, true
}

// stepDir tells which way the play order went from from to to, of n
// songs: 1 on, -1 back, around its end as Next and Prev go.
func stepDir(from, to, n int) int {
	switch {
	case n > 2 && from == n-1 && to == 0:
		return 1
	case n > 2 && from == 0 && to == n-1:
		return -1
	case to < from:
		return -1
	}
	return 1
}

// rubber holds a swipe's travel back past where it would fling, as a
// drag past an edge.
func rubber(d, size float32) float32 {
	return ui.Rubberband(d, -size*0.5, size*0.5, size)
}

func clamp1(v float32) float32 { return max(-1, min(v, 1)) }
