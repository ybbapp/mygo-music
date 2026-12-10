package app

import (
	"math"
	"slices"
	"time"

	"github.com/egoist/mygo/plugins/glass"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"mygo-music/internal/lyrics"
	"mygo-music/internal/music"
)

// The wall lays the queue out as a wall of its covers, under the song
// playing: dragged, it moves every way and, thrown, glides on; swiped
// across the trackpad, it follows the fingers; a click on a cover plays
// it. Where the wall meets the song above, its covers fade into a frost
// as they go under it.

// The wall's covers, the gaps between them, and how far one is from the
// next.
const (
	wallTile  = 112
	wallGap   = 14
	wallPitch = wallTile + wallGap
)

// wallGlide is how the wall glides on once thrown, and to the song
// playing.
var wallGlide = ui.Animation{Spring: ui.SpringOptions{Duration: 800 * time.Millisecond}}

// wallState is the wall as the pointer and the trackpad move it.
type wallState struct {
	off   *ui.Signal[ui.Point] // where Draggable rests it
	pan   *ui.Signal[ui.Point] // where the trackpad moved it, besides
	shown *ui.Signal[ui.Point] // where Draggable showed it in the last frame
	// The song the wall last brought into view, "" until it shows.
	track string
}

func (ws *wallState) init() {
	if ws.off == nil {
		ws.off = ui.NewSignal(ui.Point{})
	}
	if ws.pan == nil {
		ws.pan = ui.NewSignal(ui.Point{})
	}
	if ws.shown == nil {
		ws.shown = ui.NewSignal(ui.Point{})
	}
}

// wallLayout is how the wall lays out its covers in an area: as many
// columns as rows, and the offsets it rests at, within bounds.
type wallLayout struct {
	cols, rows int
	bounds     ui.Rect
}

// layWall lays n covers out in an area w×h, keeping the first row top
// down from the area's top, out of the frost, and the last foot up from
// its foot, above the controls. A long queue makes a wall wider than tall,
// and wider than the area, which the pointer then moves along both axes;
// a short one is centered, as wide as it needs.
func layWall(n int, w, h, top, foot float32) wallLayout {
	const pad = 48
	fit := max(1, int((w-2*pad+wallGap)/wallPitch))
	cols := max(min(n, fit), int(math.Ceil(math.Sqrt(float64(n)*2.5))))
	cols = max(1, min(cols, n))
	rows := (n + cols - 1) / cols
	cw, ch := float32(cols)*wallPitch-wallGap, float32(rows)*wallPitch-wallGap
	b := ui.Rect{X: w - pad - cw, W: cw + 2*pad - w, Y: h - foot - ch, H: ch + top + foot - h}
	if b.W < 0 {
		b.X, b.W = (w-cw)/2, 0
	}
	if b.H < 0 {
		b.Y, b.H = top, 0
	}
	return wallLayout{cols, rows, b}
}

// clamp returns p held within the offsets the wall rests at.
func (l wallLayout) clamp(p ui.Point) ui.Point {
	b := l.bounds
	return ui.Point{X: max(b.X, min(p.X, b.X+b.W)), Y: max(b.Y, min(p.Y, b.Y+b.H))}
}

// cell returns where the cover of the i-th song is on the wall.
func (l wallLayout) cell(i int) ui.Point {
	return ui.Point{X: float32(i%l.cols) * wallPitch, Y: float32(i/l.cols) * wallPitch}
}

// centre returns the offset that brings the i-th song's cover to the
// middle of the area w×h between top and foot, as near as the wall goes.
func (l wallLayout) centre(i int, w, h, top, foot float32) ui.Point {
	at := l.cell(i)
	return l.clamp(ui.Point{X: w/2 - at.X - wallTile/2, Y: (top+h-foot)/2 - at.Y - wallTile/2})
}

// shows reports whether the i-th song's cover is wholly in the area w×h
// between top and foot, with the wall at off.
func (l wallLayout) shows(i int, off ui.Point, w, h, top, foot float32) bool {
	at := l.cell(i)
	x, y := off.X+at.X, off.Y+at.Y
	return x >= 0 && x+wallTile <= w && y >= top && y+wallTile <= h-foot
}

// wallPane fills Now Playing with the wall, the song playing over it and
// the controls along its foot.
func (a *app) wallPane(artFn func() *artwork, accent func() s.Color, pointerIn *ui.Signal[bool]) {
	c := ui.Current()
	size := c.Size()
	// The song starts under the tabs, which are over its left.
	top := topBar() + npTabsHeight
	songHFn := func() float32 { return min(max(size.Get().Height*0.36, 200), 320) }
	// The wall goes on under the foot of the song, into the frost; at
	// rest, its first row is clear of the frost and its last of the
	// controls' blur, which only covers going by pass under.
	const frost, foot = 72, 112
	wallYFn := func() float32 { return top + songHFn() - frost/2 }

	a.wall(wallYFn, func() float32 { return size.Get().Width }, func() float32 { return size.Get().Height - wallYFn() }, frost, foot, frost)

	// Up into the frost, covers blur more and more and fade into the
	// backdrop, painted again over them, opaque by the frost's top: there
	// it shows what shows above it, so that no edge does.
	frostBox := a.npRise(ui.Box().Key("wall-frost"), 2).Style(
		s.Position(s.Absolute),
		s.Top(func() s.Length { return s.Length(wallYFn()) }),
		s.Left(0), s.Right(0), s.Height(frost),
	).PassThrough(true).
		Material(glass.Blur{Radius: 16, Mask: &ui.LinearGradient{From: s.RGB(0, 0, 0), To: s.Transparent, Angle: 180}}).
		Draw(func(p *ui.Painter, r ui.Rect) {
			sz := ui.Untrack(size.Get)
			a.backdropOver(p, ui.Rect{W: sz.Width, H: sz.Height}, r, func(t float32) float32 {
				return 1 - smoothstep(0.1, 0.85, t)
			})
		})
	_ = frostBox

	// Down under the controls, they blur and fade most of the way, for
	// the controls to read over them.
	a.npRise(ui.Box().Key("wall-foot"), 2).Style(s.Position(s.Absolute), s.Left(0), s.Right(0), s.Bottom(0), s.Height(foot)).PassThrough(true).
		Material(glass.Blur{Radius: 14, Mask: &ui.LinearGradient{From: s.RGB(0, 0, 0), To: s.Transparent, Angle: 0}}).
		Draw(func(p *ui.Painter, r ui.Rect) {
			sz := ui.Untrack(size.Get)
			a.backdropOver(p, ui.Rect{W: sz.Width, H: sz.Height}, r, func(t float32) float32 { return 0.7 * smoothstep(0, 0.9, t) })
		})

	a.wallSong(artFn, top, songHFn)
	a.wallBar(accent)
	a.npRise(reveal(npTabsRow(func() float32 { return size.Get().Width }), pointerIn), 0).Children(func() { a.paneTabs() })
}

// wallSong is the song playing, over the wall: its cover, which breathes
// as Now Playing's does, its name, and the line of its lyrics sung, with
// the next.
func (a *app) wallSong(artFn func() *artwork, top float32, hFn func() float32) {
	pl := a.pl
	ui.Row().Key("wall-song").Style(
		s.Position(s.Absolute), s.Top(top), s.Left(0), s.Right(0),
		s.Height(func() s.Length { return s.Length(hFn()) }),
		s.Padding(0, 72), s.Gap(36), s.Justify(s.Center), s.Align(s.Center),
	).Children(func() {
		ui.DynamicOn(func() *music.Track { return a.ps.track.Get() }, func(tr *music.Track) {
			if tr == nil {
				return
			}
			// Not Now Playing's cover, which the pointer tilts and flings: here
			// the wall is what the pointer moves.
			covSizeFn := func() float32 { return hFn() - 48 }
			radiusFn := func() float32 { return a.npRadius(16, covSizeFn()) }
			// It flies out of the bar's cover as Now Playing opens, and
			// breathes within: two boxes, for the breath to scale it about its
			// middle, where the flight scales it about its corner.
			fly := ui.Box().Key(coverKey{tr.ID, 0}).Style(
				s.Width(func() s.Length { return s.Length(covSizeFn()) }),
				s.Height(func() s.Length { return s.Length(covSizeFn()) }),
				s.NoShrink(true),
			)
			a.npMorph(fly).Children(func() {
				bmpMemo := ui.NewMemo(func() *ui.Bitmap { return bitmap(artFn()) })
				initOp := float32(1)
				if bmpMemo.Peek() == nil {
					initOp = 0
				}
				artOp := ui.NewAnimated(initOp, artFade)
				ui.Watch(bmpMemo.Get, func(bmp, _ *ui.Bitmap) {
					if bmp != nil && artOp.Peek() < 1 {
						artOp.Set(1)
					}
				})
				breathe := ui.AnimateTo(func() float32 {
					if !a.ps.playing.Get() {
						return 0.92
					}
					return 1
				}, ui.Animation{Spring: ui.SpringOptions{Duration: 600 * time.Millisecond, Bounce: 0.25}})
				cov := ui.Box().Style(
					s.Width(s.Fill), s.Height(s.Fill),
					s.Radius(radiusFn),
					s.Shadow(s.BoxShadow{X: 0, Y: 24, Blur: 50, Spread: -12, Color: s.RGBA(0, 0, 0, 0.55)}),
					s.Background(func() s.Color {
						if artOp.Get() < 1 {
							return white.Alpha(0.08)
						}
						return s.Transparent
					}),
					ui.LivePose(func() s.Transform {
						sc := breathe.Get()
						if t := a.npT.Get(); t < 1 && !a.npStill.Get() {
							sc = lerp(1, sc, clamp01(t))
						}
						return s.Transform{Scale: sc}
					}),
				)
				cov.Children(func() {
					ui.Show(func() bool { return bmpMemo.Get() != nil }, func() {
						ui.Image(func() ui.ImageSource { return bmpMemo.Get() }).Fit(ui.Cover).Style(
							s.Position(s.Absolute), s.Top(0), s.Left(0), s.Right(0), s.Bottom(0),
							s.Radius(radiusFn),
							ui.LiveOpacity(artOp),
						)
					})
				})
			})
			a.npRise(ui.Column().Style(s.Width(440), s.Shrink(1), s.MinWidth(0), s.Gap(4)), 1).Children(func() {
				ui.Show(func() bool { return a.ps.radio.Get() != "" }, func() {
					a.radioChip(a.ps.radio.Get)
				})
				ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
					ui.Text(tr.Name).Style(s.FontSize(26), s.FontWeight(800), s.LetterSpacing(-0.4), s.SingleLine(true), s.Shrink(1), s.MinWidth(0))
					a.likeButton(tr, 20, white.Alpha(0.7))
					a.songMenu(tr, 20, white.Alpha(0.7)).Style(s.Margin(0, -8, 0, 0))
				})
				a.artistLinks(tr, white.Alpha(0.6), white, true).Style(s.FontSize(14), s.SingleLine(true))
				linesFn := func() []lyrics.Line {
					a.ps.lyricsRev.Get()
					l, _ := pl.Lyrics()
					return l
				}
				ui.Show(func() bool { return len(linesFn()) > 0 }, func() {
					cur := a.watchTimedIndex(linesFn, nil)
					lang := ui.NewMemo(func() string { return lyrics.Lang(linesFn()) })
					ui.Text(func() string {
						lines := linesFn()
						if i := cur.Get(); i >= 0 && i < len(lines) {
							return lines[i].Text
						}
						return ""
					}).Lang(lang).Style(s.FontSize(17), s.FontWeight(700), s.TextColor(white.Alpha(0.85)), s.MaxLines(2), s.Margin(14, 0, 0, 0))
					ui.Show(func() bool {
						lines := linesFn()
						return cur.Get()+1 < len(lines)
					}, func() {
						ui.Text(func() string {
							lines := linesFn()
							if i := cur.Get() + 1; i >= 0 && i < len(lines) {
								return lines[i].Text
							}
							return ""
						}).Lang(lang).Style(s.FontSize(14), s.FontWeight(600), s.TextColor(white.Alpha(0.38)), s.SingleLine(true))
					})
				})
			})
		})
	})
}

// wall lays the queue's covers out in an area from y down to the
// window's foot, w×h, its first row top down from the area's top and its
// last foot above its foot, frost the height of the frost over its top.
func (a *app) wall(yFn, wFn, hFn func() float32, top, foot, frost float32) {
	c := ui.Current()
	pl, ws := a.pl, &a.wallState
	ws.init()

	layoutMemo := ui.NewMemo(func() wallLayout {
		a.ps.queueRev.Get()
		return layWall(len(pl.Queue()), wFn(), hFn(), top, foot)
	})
	playingMemo := ui.NewMemo(func() int {
		a.ps.queueRev.Get()
		a.ps.track.Get()
		if order, at := pl.PlayOrder(); at >= 0 && at < len(order) {
			return order[at]
		}
		return -1
	})

	bounds := new(ui.Rect)
	syncBounds := func(l wallLayout, pan ui.Point) {
		b := l.bounds
		b.X -= pan.X
		b.Y -= pan.Y
		*bounds = b
	}
	syncBounds(layoutMemo.Peek(), ws.pan.Peek())
	ui.Effect(func() {
		syncBounds(layoutMemo.Get(), ws.pan.Get())
	})

	// Shown, the wall brings the song playing to its middle; after, it
	// glides to the next as little as shows it, unless held.
	type trackSnap struct {
		key     string
		playing int
		l       wallLayout
		w, h    float32
	}
	ui.Watch(func() trackSnap {
		tr := a.ps.track.Get()
		key := ""
		if tr != nil {
			key = tr.Source + "\x00" + tr.ID
		}
		return trackSnap{key: key, playing: playingMemo.Get(), l: layoutMemo.Get(), w: wFn(), h: hFn()}
	}, func(st, _ trackSnap) {
		if st.key == "" || st.key == ws.track || st.playing < 0 {
			return
		}
		if ws.track == "" {
			ws.pan.Set(ui.Point{})
			dest := st.l.centre(st.playing, st.w, st.h, top, foot)
			syncBounds(st.l, ui.Point{})
			ws.off.Set(dest)
			ws.shown.Set(dest)
		} else if !st.l.shows(st.playing, addPoint(ws.shown.Peek(), ws.pan.Peek()), st.w, st.h, top, foot) {
			ws.off.Set(subPoint(st.l.centre(st.playing, st.w, st.h, top, foot), ws.pan.Peek()))
		}
		ws.track = st.key
	})

	// Covers go only into the frost, never past it over the song: the area
	// clips them, standing still as they move in it.
	area := ui.Box().Key("wall").Style(
		s.Position(s.Absolute),
		s.Top(func() s.Length { return s.Length(yFn()) }),
		s.Left(0), s.Right(0), s.Bottom(0),
		s.Overflow(s.Clip),
	)
	a.npRise(area, 2)
	// The trackpad and the wheel move it at once: the fingers carry it,
	// and their momentum, as far as it goes.
	area.OnScroll(func(ev ui.ScrollEvent) bool {
		l := layoutMemo.Peek()
		shown := ws.shown.Peek()
		ws.off.Set(shown) // a glide stops where it shows
		at := addPoint(shown, ws.pan.Peek())
		nextPan := subPoint(l.clamp(ui.Point{X: at.X - ev.DX, Y: at.Y - ev.DY}), shown)
		syncBounds(l, nextPan)
		ws.pan.Set(nextPan)
		return true
	})

	area.Children(func() {
		dragging := ui.NewSignal(false)
		planeHovered := ui.NewSignal(false)
		planePressed := ui.NewSignal(false)
		ptr := ui.NewSignal(ui.Point{})
		hoverSig := ui.NewSignal(-1)
		rowAnims := map[int]*ui.Animated{}

		atFn := func() ui.Point { return addPoint(ws.shown.Get(), ws.pan.Get()) }
		findTile := func(px, py float32) int {
			l := layoutMemo.Peek()
			h := ui.Untrack(hFn)
			at := addPoint(ws.shown.Peek(), ws.pan.Peek())
			if px < 0 || py < 0 || at.Y+py <= frost/2 || at.Y+py >= h-foot {
				return -1
			}
			r := int(py / wallPitch)
			if py-float32(r)*wallPitch >= wallTile {
				return -1
			}
			x := px
			if anim := rowAnims[r]; anim != nil {
				x -= anim.Peek()
			}
			col := int(math.Floor(float64(x / wallPitch)))
			i := r*l.cols + col
			if x >= 0 && col < l.cols && i < len(pl.Queue()) && x-float32(col)*wallPitch < wallTile {
				return i
			}
			return -1
		}

		updateHover := func() {
			if !planeHovered.Peek() || dragging.Peek() {
				hoverSig.Set(-1)
				return
			}
			p := ptr.Peek()
			hoverSig.Set(findTile(p.X, p.Y))
		}

		// The rows sway while the song plays, and settle while it is paused.
		swaying := ui.NewMemo(func() bool {
			return a.ps.playing.Get() && !c.Preferences().ReduceMotion
		})
		swayTurn := ui.NewSignal(int64(0)).OwnedWrite()
		ui.Watch(func() struct {
			on   bool
			turn int64
		} {
			return struct {
				on   bool
				turn int64
			}{swaying.Get(), swayTurn.Get()}
		}, func(st, _ struct {
			on   bool
			turn int64
		}) {
			if !st.on {
				return
			}
			_, wait := rowSwayTarget(0, c.Now())
			cancel := c.After(max(time.Millisecond, wait), func() {
				swayTurn.Set(swayTurn.Peek() + 1)
			})
			ui.OnCleanup(cancel)
		})

		plane := ui.Box().Key("wall-plane").Style(
			s.Position(s.Absolute), s.Top(0), s.Left(0),
			s.Width(func() s.Length { return s.Length(float32(layoutMemo.Get().cols) * wallPitch) }),
			s.Height(func() s.Length { return s.Length(float32(layoutMemo.Get().rows) * wallPitch) }),
			s.Cursor(func() s.CursorShape {
				if hoverSig.Get() >= 0 {
					return s.CursorPointer
				}
				return s.CursorDefault
			}),
			ui.LivePose(func() s.Transform {
				p := ws.pan.Get()
				return s.Transform{X: p.X, Y: p.Y}
			}),
		).Draggable(ws.off, ui.DraggableOptions{
			Bounds:    bounds,
			Snap:      func(p ui.Point) ui.Point { return p },
			Animation: wallGlide,
			Dragging:  dragging,
			Shown:     ws.shown,
		})

		plane.OnHover(func(in bool) {
			planeHovered.Set(in)
			updateHover()
		})
		plane.OnPointerMove(func(x, y float32) {
			ptr.Set(ui.Point{X: x, Y: y})
			updateHover()
		})
		plane.OnPointer(func(ev ui.PointerEvent) {
			switch ev.Kind {
			case ui.PointerPress:
				ptr.Set(ui.Point{X: ev.X, Y: ev.Y})
				planePressed.Set(true)
				updateHover()
			case ui.PointerRelease, ui.PointerCancel:
				planePressed.Set(false)
				updateHover()
			}
		})
		plane.OnClick(func() {
			p := ptr.Peek()
			hit := findTile(p.X, p.Y)
			q := pl.Queue()
			if hit >= 0 && hit < len(q) && hit != playingMemo.Peek() && !q[hit].Unavailable {
				pl.Jump(hit)
			}
		})
		ui.Watch(dragging.Get, func(d, _ bool) {
			if d {
				hoverSig.Set(-1)
			}
		})

		// Only the covers in view, or nearly, as far as the rows sway.
		visRows := ui.NewMemoFunc(func() []int {
			l := layoutMemo.Get()
			at := atFn()
			h := hFn()
			r0 := max(0, int(math.Floor(float64(-at.Y/wallPitch))))
			r1 := min(l.rows-1, int(math.Floor(float64((h-at.Y)/wallPitch))))
			var out []int
			for r := r0; r <= r1; r++ {
				if at.Y+float32(r)*wallPitch+wallTile < frost*0.1 {
					continue
				}
				out = append(out, r)
			}
			return out
		}, slices.Equal)

		visCols := ui.NewMemoFunc(func() []int {
			l := layoutMemo.Get()
			at := atFn()
			w := wFn()
			c0 := max(0, int(math.Floor(float64((-at.X-wallSway)/wallPitch))))
			c1 := min(l.cols-1, int(math.Floor(float64((w-at.X+wallSway)/wallPitch))))
			if c0 > c1 {
				return nil
			}
			out := make([]int, 0, c1-c0+1)
			for col := c0; col <= c1; col++ {
				out = append(out, col)
			}
			return out
		}, slices.Equal)

		plane.Children(func() {
			ui.For(visRows, func(r int) wallRow { return wallRow(r) }, func(r int) {
				swayAnim := ui.NewAnimated(0, ui.Animation{Duration: wallSwayHalf, Ease: ui.EaseInOut})
				rowAnims[r] = swayAnim
				ui.OnCleanup(func() { delete(rowAnims, r) })
				ui.Watch(func() struct {
					on   bool
					turn int64
				} {
					return struct {
						on   bool
						turn int64
					}{swaying.Get(), swayTurn.Get()}
				}, func(st, _ struct {
					on   bool
					turn int64
				}) {
					if st.on {
						to, _ := rowSwayTarget(r, c.Now())
						swayAnim.Animate(to, ui.Animation{Duration: wallSwayHalf, Ease: ui.EaseInOut})
					} else {
						swayAnim.Animate(0, ui.Animation{Spring: ui.SpringOptions{Duration: 1200 * time.Millisecond}})
					}
				})

				row := ui.Box().Key(wallRow(r)).Style(
					s.Position(s.Absolute), s.Top(float32(r)*wallPitch), s.Left(0),
					s.Width(func() s.Length { return s.Length(float32(layoutMemo.Get().cols) * wallPitch) }),
					s.Height(wallTile),
					ui.LivePose(ui.AnimatedPose{X: swayAnim}),
				)
				row.Children(func() {
					ui.For(visCols, func(col int) int { return col }, func(col int) {
						idxMemo := ui.NewMemo(func() int {
							a.ps.queueRev.Get()
							l := layoutMemo.Get()
							i := r*l.cols + col
							if i >= len(pl.Queue()) {
								return -1
							}
							return i
						})
						ui.DynamicOn(idxMemo.Get, func(i int) {
							q := pl.Queue()
							if i < 0 || i >= len(q) {
								return
							}
							a.wallTile(&q[i], i, float32(col)*wallPitch, playingMemo, hoverSig, planePressed)
						})
					})
				})
			})
		})
	})
}

// wallRow keys a row of the wall.
type wallRow int

// How far the rows sway across, either way, and how long one takes to
// sway from one side to the other.
const (
	wallSway     = 36
	wallSwayHalf = 7 * time.Second
)

// rowSwayTarget returns the side row r sways to at now, rows next to each
// other going opposite ways, and when it turns for the other.
func rowSwayTarget(r int, now time.Time) (float32, time.Duration) {
	half := int64(wallSwayHalf)
	k := now.UnixNano() / half
	to := float32(wallSway)
	if (k+int64(r))%2 != 0 {
		to = -to
	}
	return to, time.Duration(half - now.UnixNano()%half)
}

// wallTile is the cover of the i-th song of the queue, tr, x along its
// row: the song playing stands out, ringed, and the one under the pointer
// says what it is.
func (a *app) wallTile(tr *music.Track, i int, x float32, playingMemo *ui.Memo[int], hoverSig *ui.Signal[int], pressedSig *ui.Signal[bool]) {
	playing := ui.NewMemo(func() bool { return playingMemo.Get() == i })
	hovered := ui.NewMemo(func() bool { return hoverSig.Get() == i })
	lift := ui.AnimateTo(func() float32 {
		switch {
		case playing.Get():
			return 1.08
		case hovered.Get() && pressedSig.Get():
			return 0.96
		case hovered.Get():
			return 1.04
		default:
			return 1
		}
	}, ui.Animation{Spring: ui.SpringOptions{Duration: 400 * time.Millisecond, Bounce: 0.2}})

	tile := ui.Box().Key(i).Style(
		s.Position(s.Absolute), s.Left(x), s.Top(0), s.Width(wallTile), s.Height(wallTile), s.Radius(12),
		s.Dynamic(func() s.Attr {
			if playing.Get() {
				return s.Shadow(s.BoxShadow{X: 0, Y: 14, Blur: 30, Spread: -8, Color: s.RGBA(0, 0, 0, 0.6)})
			}
			return s.Of()
		}),
		ui.LivePose(ui.AnimatedPose{Scale: lift}),
	).Label(tr.Name).ContextMenu(a.songItems(tr, ""))
	if tr.Unavailable {
		tile.Style(s.Opacity(0.4))
	}
	tile.Children(func() {
		a.cover(tr.Album.ImageURL, 240, wallTile, 12)
		ui.Show(hovered.Get, func() {
			// Its name and artists over a shade along its foot, on the
			// cover, so that they move with it.
			ui.Column().Key("caption").Style(
				s.Position(s.Absolute), s.Top(0), s.Left(0), s.Right(0), s.Bottom(0),
				s.Radius(12), s.Padding(8), s.Gap(1), s.Justify(s.End), s.TextColor(white),
				ui.GradientFill(ui.LinearGradient{From: s.RGBA(0, 0, 0, 0.78), To: s.Transparent, Angle: 0}),
			).PassThrough(true).Children(func() {
				ui.Text(tr.Name).Style(s.FontSize(12), s.FontWeight(700), s.SingleLine(true))
				if names := tr.ArtistNames(); names != "" {
					ui.Text(names).Style(s.FontSize(10.5), s.TextColor(white.Alpha(0.7)), s.SingleLine(true))
				}
			})
		})
		ui.Show(playing.Get, func() {
			ui.Box().Style(
				s.Position(s.Absolute), s.Top(0), s.Left(0), s.Right(0), s.Bottom(0),
				s.Radius(12), s.BorderWidth(2), s.BorderColor(white.Alpha(0.9)),
			).PassThrough(true)
		})
	})
}

// wallBar is the controls along the foot of the wall: where the song is,
// and the transport between how far it has gone and how far it has left.
func (a *app) wallBar(accent func() s.Color) {
	a.npRise(ui.Column().Key("wall-bar").Style(s.Position(s.Absolute), s.Left(0), s.Right(0), s.Bottom(0), s.Padding(0, 48, 24, 48), s.Gap(10)), 3).Children(func() {
		a.scrubber(&a.npScrub, white.Alpha(0.18), white.Alpha(0.9), 14, func() s.Color { return accent().Mix(white, 0.35) })
		ui.Row().Style(s.Gap(14), s.Align(s.Center)).Children(func() {
			ui.Row().Style(s.Grow(1), s.Basis(0), s.MinWidth(0)).Children(func() {
				ui.Text(func() string { return clock(a.ps.pos.Get()) }).Style(s.FontSize(11.5), s.FontFeatures("tnum"), s.TextColor(white.Alpha(0.5)))
			})
			a.transport(white, white.Alpha(0.45), white, 22)
			ui.Row().Style(s.Grow(1), s.Basis(0), s.MinWidth(0), s.Justify(s.End)).Children(func() {
				ui.Text(func() string { return "-" + clock(a.ps.dur.Get()-a.ps.pos.Get()) }).Style(s.FontSize(11.5), s.FontFeatures("tnum"), s.TextColor(white.Alpha(0.5)))
			})
		})
	})
}

func addPoint(p, q ui.Point) ui.Point { return ui.Point{X: p.X + q.X, Y: p.Y + q.Y} }

func subPoint(p, q ui.Point) ui.Point { return ui.Point{X: p.X - q.X, Y: p.Y - q.Y} }

// smoothstep goes from 0 at a to 1 at b, easing in and out.
func smoothstep(a, b, t float32) float32 {
	t = clamp01((t - a) / (b - a))
	return t * t * (3 - 2*t)
}
