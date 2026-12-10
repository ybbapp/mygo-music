package app

import (
	"math"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"mygo-music/internal/lyrics"
	"mygo-music/internal/music"
)

// The stage shows lyrics as Folia's classic visualizer does: one line at a
// time, its words scattered a little, each springing in as it is sung,
// lighting up with a glow, then settling and drifting. Everything follows
// from where playback is, so seeking shows the same frame playing would.

// wordShape is where a word sits and leans, the same for a line each time;
// last says it ends its line.
type wordShape struct {
	x, y, rotate, scale, drift float32
	margin                     float32
	last                       bool
}

// lineRandom is a small random number generator seeded by a line and a word,
// so a line is laid out the same way every time it shows.
func lineRandom(seed, offset float64) float32 {
	x := math.Sin(seed+offset) * 10000
	return float32(x - math.Floor(x))
}

// springStep is how far a critically-ish damped spring (stiffness 200,
// damping 20, Folia's) has gone towards its target t seconds after it set
// off: it overshoots a little and settles in about half a second.
func springStep(t float32) float32 {
	if t <= 0 {
		return 0
	}
	e := float32(math.Exp(-10 * float64(t)))
	return 1 - e*(float32(math.Cos(10*float64(t)))+float32(math.Sin(10*float64(t))))
}

func clamp01(v float32) float32 { return min(1, max(0, v)) }

func lerp(a, b, t float32) float32 { return a + (b-a)*t }

func easeOutCubic(t float32) float32 {
	t = clamp01(t)
	return 1 - (1-t)*(1-t)*(1-t)
}

// stageShapes lays out the words of a line at font size f.
func stageShapes(l *lyrics.Line, f float32) []wordShape {
	seed := float64(l.At / time.Millisecond)
	shapes := make([]wordShape, len(l.Words))
	widths := make([]float32, len(l.Words))
	st := style.Of(style.FontSize(f), style.FontWeight(800))
	for i, w := range l.Words {
		widths[i] = ui.ShapeText(w.Text, st, 0).Width
	}
	for i := range l.Words {
		ws := seed + float64(i)
		shapes[i] = wordShape{
			x:      (lineRandom(ws, 1) - 0.5) * 36,
			y:      (lineRandom(ws, 2) - 0.5) * 36,
			rotate: (lineRandom(ws, 3) - 0.5) * 10,
			scale:  1.1 + lineRandom(ws, 4)*0.2,
			drift:  (lineRandom(ws, 5) - 0.5) * 10,
		}
	}
	spaceWords(shapes, widths, f*0.08)
	if len(shapes) > 0 {
		shapes[len(shapes)-1].last = true
	}
	return shapes
}

// spaceWords leaves room after each word, so that a word swelling as it
// is sung does not run into the next: half of each one's growth, and how
// far it is moved towards the next, as Folia spaces them, and gap.
func spaceWords(shapes []wordShape, widths []float32, gap float32) {
	for i := range shapes {
		grow := widths[i] * (shapes[i].scale*1.4 - 1) / 2
		next, toward := float32(0), float32(0)
		if i+1 < len(shapes) {
			next = widths[i+1] * (shapes[i+1].scale*1.4 - 1) / 2
			toward = shapes[i].x - shapes[i+1].x
		}
		shapes[i].margin = max(2*gap, grow+next+toward+gap)
	}
}

// stage shows the lyrics of tr on the whole stage.
func (a *app) stage(tr *music.Track, accent func() style.Color) {
	c := ui.Current()
	pl := a.pl
	size := c.Size()
	wFn := func() float32 { return size.Get().Width }
	fFn := func() float32 { return min(64, max(36, wFn()*0.045)) }

	linesFn := func() ([]lyrics.Line, bool) {
		a.ps.lyricsRev.Get()
		return pl.Lyrics()
	}

	box := ui.Box().Key("stage").Style(style.Grow(1))
	a.npRise(box, 1)
	// In a quiet part a hot comment takes the middle, the lyrics nearly
	// gone under it (ui_quiet.go).
	q := a.quietShown(tr, linesFn)

	hasLyrics := ui.NewMemo(func() int {
		lines, loaded := linesFn()
		if len(lines) > 0 {
			return 2
		}
		if loaded {
			return 1
		}
		return 0
	})

	box.Children(func() {
		ui.DynamicOn(hasLyrics.Get, func(mode int) {
			if mode < 2 {
				quietUnder(ui.Column().Style(
					style.Position(style.Absolute), style.Top(0), style.Left(0), style.Right(0), style.Bottom(0),
					style.Align(style.Center), style.Justify(style.Center),
				), q.dim).Children(func() {
					if mode == 0 {
						ui.Dynamic(func() {
							stageSkeleton(npShimmer(), fFn(), wFn())
						})
						return
					}
					ui.Text(T("No lyrics. Enjoy the music.")).Style(style.FontSize(28), style.FontWeight(800), style.TextColor(white.Alpha(0.4)))
				})
				return
			}

			lines, _ := pl.Lyrics()
			posSig := ui.NewSignal(pl.Position()).OwnedWrite()
			tick := ui.NewSignal(0).OwnedWrite()
			dimHidden := ui.NewMemo(func() bool { return q.dim.Get() > 0.98 })

			// Drive posSig at the rate the current lyric animation needs, and
			// stop completely while paused or hidden under a hot comment.
			type schedState struct {
				playing bool
				hidden  bool
				lead    time.Duration
				seek    int
				tick    int
			}
			ui.Watch(func() schedState {
				a.settingsRev.Get()
				lead := 80 * time.Millisecond
				if a.settings.StageStyle == "tilt" {
					lead = tiltLead
				}
				return schedState{
					playing: a.ps.playing.Get(),
					hidden:  q.quiet.Get() && dimHidden.Get(),
					lead:    lead,
					seek:    a.ps.seekRev.Get(),
					tick:    tick.Get(),
				}
			}, func(st, _ schedState) {
				pos := pl.Position()
				posSig.Set(pos)
				if !st.playing || st.hidden {
					return
				}
				cur := lyrics.Index(lines, pos)
				wait := stageNextWait(lines, cur, pos, st.lead)
				if wait == 0 {
					var lastTick time.Time
					loop := ui.OnFrame(func(f ui.Frame) bool {
						if !lastTick.IsZero() && f.Now.Sub(lastTick) < 15*time.Millisecond {
							return true
						}
						lastTick = f.Now
						p := pl.Position()
						posSig.Set(p)
						if !pl.Playing() {
							return false
						}
						if stageNextWait(lines, lyrics.Index(lines, p), p, st.lead) > 0 {
							tick.Set(tick.Peek() + 1)
							return false
						}
						return true
					})
					ui.OnCleanup(loop.Stop)
					return
				}
				cancel := c.After(wait, func() {
					tick.Set(tick.Peek() + 1)
				})
				ui.OnCleanup(cancel)
			})

			// Japanese lyrics are drawn in a Japanese font, kanji and kana alike;
			// their translations in the app's language.
			lang := lyrics.Lang(lines)
			curMemo := ui.NewMemo(func() int {
				return lyrics.Index(lines, posSig.Get())
			})
			prevShown := ui.NewMemo(func() int {
				cur := curMemo.Get()
				if cur > 0 && float32((posSig.Get()-lines[cur].At).Seconds())/0.4 < 1 {
					return cur - 1
				}
				return -1
			})
			inBreak := ui.NewMemo(func() bool {
				cur := curMemo.Get()
				pos := posSig.Get()
				return cur < 0 || (cur+1 < len(lines) && pos > lines[cur].End+time.Second && lines[cur+1].At-lines[cur].End > 4*time.Second)
			})
			type stagePrevKey struct {
				style  string
				sparks bool
				prev   int
				curAt  time.Duration
				w, h   int
			}
			prevKeyMemo := ui.NewMemo(func() stagePrevKey {
				a.settingsRev.Get()
				sz := size.Get()
				prev := prevShown.Get()
				var curAt time.Duration
				if prev >= 0 {
					if cur := curMemo.Get(); cur > 0 {
						curAt = lines[cur].At
					} else {
						prev = -1
					}
				}
				return stagePrevKey{
					style:  a.settings.StageStyle,
					sparks: a.settings.StageSparks,
					prev:   prev,
					curAt:  curAt,
					w:      int(sz.Width),
					h:      int(sz.Height),
				}
			})
			type stageCurKey struct {
				style  string
				sparks bool
				cur    int
				brk    bool
				w, h   int
			}
			curKeyMemo := ui.NewMemo(func() stageCurKey {
				a.settingsRev.Get()
				sz := size.Get()
				return stageCurKey{
					style:  a.settings.StageStyle,
					sparks: a.settings.StageSparks,
					cur:    curMemo.Get(),
					brk:    inBreak.Get(),
					w:      int(sz.Width),
					h:      int(sz.Height),
				}
			})

			quietUnder(ui.Box().Key("sung").Lang(lang).Style(
				style.Position(style.Absolute), style.Top(0), style.Left(0), style.Right(0), style.Bottom(0),
			).PassThrough(true), q.dim).Children(func() {
				// The line before goes as the new one comes, mounted separately
				// so its exit does not rebuild the active line.
				ui.DynamicOn(prevKeyMemo.Get, func(k stagePrevKey) {
					if k.prev < 0 {
						return
					}
					w, h := float32(k.w), float32(k.h)
					f := min(64, max(36, w*0.045))
					at := k.curAt
					a.stageLine(k.prev, &lines[k.prev], posSig.Get, f, w, h, func() float32 {
						gone := float32((posSig.Get() - at).Seconds()) / 0.4
						return 1 - easeOutCubic(gone)
					}, accent)
				})
				ui.DynamicOn(curKeyMemo.Get, func(k stageCurKey) {
					w, h := float32(k.w), float32(k.h)
					f := min(64, max(36, w*0.045))
					switch {
					case k.cur < 0:
						a.interlude(posSig.Get, 0, lines[0].At)
					case k.brk && k.cur+1 < len(lines):
						a.interlude(posSig.Get, lines[k.cur].End, lines[k.cur+1].At)
					default:
						a.stageLine(k.cur, &lines[k.cur], posSig.Get, f, w, h, func() float32 { return 1 }, accent)
					}
				})

				// The translation, and the line coming next, along the foot.
				ui.Column().Style(style.Position(style.Absolute), style.Left(0), style.Right(0), style.Bottom(24), style.Align(style.Center), style.Gap(8)).PassThrough(true).Children(func() {
					ui.Show(func() bool {
						cur := curMemo.Get()
						return cur >= 0 && lines[cur].Translation != ""
					}, func() {
						ui.Text(func() string {
							cur := curMemo.Get()
							if cur >= 0 {
								return lines[cur].Translation
							}
							return ""
						}).Key("translation").Lang(c.Locale()).Style(style.FontSize(18), style.FontWeight(600), style.TextColor(white.Alpha(0.72)), style.TextAlign(style.Center))
					})
					ui.Show(func() bool {
						return curMemo.Get()+1 < len(lines)
					}, func() {
						ui.Text(func() string {
							cur := curMemo.Get()
							if cur+1 < len(lines) {
								return lines[cur+1].Text
							}
							return ""
						}).Key("next").Style(style.FontSize(14), style.TextColor(white.Alpha(0.32)), style.TextAlign(style.Center), style.SingleLine(true))
					})
				})
			})
		})
		a.stageQuiet(q, fFn, wFn)
	})
}

// stageNextWait returns how long until the stage needs its next update:
// 0 while a word springs in or its glow changes (every animation frame),
// a short interval while words drift, or until the next word is due.
func stageNextWait(lines []lyrics.Line, cur int, pos, lead time.Duration) time.Duration {
	if cur < 0 {
		if len(lines) > 0 {
			return max(time.Millisecond, min(100*time.Millisecond, lines[0].At-pos))
		}
		return 100 * time.Millisecond
	}
	next, drifting := time.Duration(-1), false
	for i := max(cur-1, 0); i <= min(cur+1, len(lines)-1); i++ {
		for _, w := range lines[i].Words {
			start, end := w.Start-lead, max(w.End, w.Start+150*time.Millisecond)
			switch {
			case pos >= start && pos < max(start+700*time.Millisecond, end+900*time.Millisecond):
				// Springing in, filling, or its glow fading.
				return 0
			case pos >= end && pos < end+5*time.Second:
				drifting = true
			case pos < start && (next < 0 || start-pos < next):
				next = start - pos
			}
		}
	}
	wait := 100 * time.Millisecond // the drift, and the breathing of a break
	if !drifting && next > 0 {
		wait = min(next, 250*time.Millisecond)
	}
	return max(time.Millisecond, wait)
}

// stageLine shows the words of l as they are at pos, the whole line at
// opacity fade.
func (a *app) stageLine(idx int, l *lyrics.Line, posFn func() time.Duration, f, w, h float32, fadeFn func() float32, accent func() style.Color) {
	switch a.settings.StageStyle {
	case "partita":
		a.partitaLine(idx, l, posFn, f, h, fadeFn, accent)
		return
	case "tilt":
		tiltLine(idx, l, posFn, w, fadeFn, accent, a.settings.StageSparks)
		return
	}
	seed := float64(l.At / time.Millisecond)
	shapes := stageShapes(l, f)
	// Where the line sits: to one side or the middle, a little up or down.
	justify := []style.Alignment{style.Start, style.Center, style.End}[int(seed)%3]
	lift := []float32{-0.14, 0, 0.12}[int(seed*2)%3] * h

	ui.Row().Key(idx).Style(
		style.Position(style.Absolute), style.Top(0), style.Left(0), style.Right(0), style.Bottom(0),
		style.Padding(0, w*0.1), style.Wrap(true), style.Justify(justify), style.AlignContent(style.Center), style.Align(style.Center),
		style.Y(lift),
		ui.LiveOpacity(fadeFn),
	).PassThrough(true).Children(func() {
		for i, word := range l.Words {
			a.stageWord(i, word, shapes[i], posFn, f, accent)
		}
	})
}

type wordVisual struct {
	x, y, scale, rotate, opacity, blur, glow float32
	color                                    style.Color
}

func evalStageWord(word lyrics.Word, s wordShape, pos time.Duration) wordVisual {
	const lookahead = 80 * time.Millisecond
	start := word.Start - lookahead
	end := max(word.End, word.Start+150*time.Millisecond)
	since := float32((pos - start).Seconds())
	after := float32((pos - end).Seconds())
	singing := float32(max(0.08, (end - word.Start).Seconds()))

	// Waiting: small, off to the side, turned and unseen.
	x := s.x + float32(math.Sin(float64(s.y)))*100
	y := s.y + float32(math.Cos(float64(s.x)))*50
	scale, rotate, opacity, blur := float32(0.5), s.rotate+20, float32(0), float32(10)
	color := white.Alpha(0.5)
	glow := float32(0)
	if since > 0 {
		// Sung: springing to its place, larger, sharp, filling with light.
		e := springStep(since)
		x, y = lerp(x, s.x, e), lerp(y, s.y, e)
		scale, rotate = lerp(0.5, s.scale*1.4, e), lerp(s.rotate+20, s.rotate, e)
		opacity = clamp01(since / 0.1)
		blur = 10 * (1 - clamp01(since/0.2))
		color = white.Alpha(lerp(0.5, 1, clamp01(since/singing)))
		glow = clamp01(since / max(0.08, 0.3*singing))
	}
	if after > 0 {
		// Past: back to its size, a little dimmer, drifting as it rests.
		q := easeOutCubic(after / 0.5)
		scale = lerp(s.scale*1.4, s.scale, q)
		opacity = lerp(1, 0.82, q)
		rotate = s.rotate + s.drift*clamp01(after/5)
		color = white.Alpha(lerp(1, 0.5, easeOutCubic(after/0.8)))
		glow = 1 - clamp01(after/0.9)
	}
	return wordVisual{x, y, scale, rotate, opacity, blur, glow, color}
}

// stageWord shows a word as it is at pos: waiting to be sung, being sung,
// or sung.
func (a *app) stageWord(key any, word lyrics.Word, s wordShape, posFn func() time.Duration, f float32, accent func() style.Color) {
	vis := ui.NewMemo(func() wordVisual {
		return evalStageWord(word, s, posFn())
	})
	box := ui.Box().Key(key).Style(
		style.MarginEnd(s.margin),
		ui.LiveOpacity(func() float32 { return vis.Get().opacity }),
		ui.LivePose(func() style.Transform {
			v := vis.Get()
			return style.Transform{X: v.x, Y: v.y, Rotate: v.rotate, Scale: v.scale}
		}),
	)
	box.Children(func() {
		ui.Text(word.Text).Key("body").Style(
			style.FontSize(f), style.FontWeight(800), style.NoWrap(true),
			style.TextColor(func() style.Color { return vis.Get().color }),
			style.Blur(func() float32 {
				b := vis.Get().blur
				if b > 0.3 {
					return float32(math.Round(float64(b)*2) / 2)
				}
				return 0
			}),
		)
		ui.Show(func() bool { return vis.Get().glow > 0.01 }, func() {
			// The glow: the word again, in light, blurred around it.
			ui.Text(word.Text).Key("glow").Style(
				style.Position(style.Absolute), style.Top(0), style.Left(0),
				style.FontSize(f), style.FontWeight(800), style.NoWrap(true),
				style.TextColor(func() style.Color { return accent().Alpha(0.85 * vis.Get().glow) }),
				style.Blur(f*0.2),
			).PassThrough(true)
		})
	})
	if a.settings.StageSparks {
		stageSparks(box, func() float32 { return float32((posFn() - word.Start).Seconds()) }, float64(word.Start/time.Millisecond), s.last, accent)
	}
}

// interlude shows three dots breathing through a break, filling as the
// next line nears.
func (a *app) interlude(posFn func() time.Duration, from, to time.Duration) {
	ui.Row().Key("interlude").Style(
		style.Position(style.Absolute), style.Top(0), style.Left(0), style.Right(0), style.Bottom(0),
		style.Align(style.Center), style.Justify(style.Center), style.Gap(18),
	).PassThrough(true).Children(func() {
		for i := range 3 {
			ui.Box().Key(i).Style(
				style.Width(16), style.Height(16), style.Radius(8),
				style.Background(func() style.Color {
					pos := posFn()
					progress := clamp01(float32((pos - from).Seconds() / max(0.1, (to-from).Seconds())))
					lit := clamp01(progress*3 - float32(i))
					return white.Alpha(0.2 + 0.7*lit)
				}),
				ui.LivePose(func() style.Transform {
					breath := 1 + 0.12*float32(math.Sin(posFn().Seconds()/0.42))
					return style.Transform{Scale: breath}
				}),
			)
		}
	})
}
