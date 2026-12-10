package app

import (
	"strings"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// suggestDelay is how long typing pauses before suggestions are asked for.
const suggestDelay = 220 * time.Millisecond

// suggestState is what a search may be after, as its query is typed.
type suggestState struct {
	rev     *ui.Signal[int]
	query   string   // what they are for
	items   []string // what the source says it may be after
	loading bool
	failed  bool
	timer   *time.Timer // waiting for typing to pause
}

// suggest asks the source for suggestions for q, once typing pauses, if it has
// any to give.
func (a *app) suggest(q string) {
	s := &a.suggestions
	if q == s.query {
		return
	}
	a.dismissSuggestions()
	s.query = q
	lib := a.library
	if !lib.can("suggest") {
		return
	}
	s.loading = true
	bump(s.rev)
	s.timer = time.AfterFunc(suggestDelay, func() {
		items, err := lib.src.Suggest(q)
		a.post(func() {
			// Typed on, or searched since.
			if q != s.query {
				return
			}
			s.timer, s.loading, s.failed = nil, false, err != nil
			s.items = items[:min(len(items), 10)]
			bump(s.rev)
		})
	})
}

func (a *app) dismissSuggestions() {
	s := &a.suggestions
	if s.timer != nil {
		s.timer.Stop()
	}
	rev := s.rev
	*s = suggestState{rev: rev}
	bump(rev)
}

// searchField is the search field atop the sidebar, which suggests what
// its query may be after as it is typed, and, empty, lists the searches
// before.
func (a *app) searchField() {
	p := a.pal
	focused := ui.NewSignal(false)

	field := ui.Row().Style(
		style.Height(32), style.Radius(9), style.Align(style.Stretch), style.Margin(0, 0, 14, 0),
		style.Dynamic(func() style.Attr {
			if focused.Get() {
				return style.Of(
					style.Background(p.bg),
					style.Shadow(style.BoxShadow{X: 0, Y: 0, Blur: 0, Spread: 3, Color: p.accent.Alpha(0.25)}),
					style.BorderWidth(1), style.BorderColor(p.accent.Alpha(0.6)),
				)
			}
			return style.Of(
				style.Background(p.hover),
				style.BorderWidth(1), style.BorderColor(p.hairline),
			)
		}),
	)
	field.Children(func() {
		clearable := ui.NewMemo(func() bool {
			lib := a.libSig.Get()
			if lib != nil {
				lib.pageRev.Get()
			}
			return a.query.Get() != "" || (lib != nil && lib.searched.query != "" && lib.searched.src == lib.id)
		})

		cb := ui.ComboboxBase(a.query)
		cb.Input.Placeholder(T("Search")).OnSubmit(func() {
			if q := strings.TrimSpace(a.query.Peek()); q != "" {
				cb.SetOpen(false)
				a.search(q)
			}
		}).Key("search").Ref(&a.searchBox).Label(T("Search")).OnFocus(func(in bool) {
			focused.Set(in)
		}).Style(
			style.Grow(1), style.MinWidth(0), style.PaddingStart(31), style.FontSize(13),
			style.Dynamic(func() style.Attr {
				if clearable.Get() {
					return style.PaddingEnd(28)
				}
				return style.PaddingEnd(10)
			}),
		)

		ui.Icon(iconSearch).Style(style.Width(14), style.Height(14), style.TextColor(p.muted), style.Position(style.Absolute), style.Left(10), style.Top(8)).IgnoreInput(true)

		ui.Show(clearable, func() {
			x := ui.ButtonBase().Key("clear-search").Style(
				style.Width(22), style.Height(22),
				style.Align(style.Center), style.Justify(style.Center),
				style.Position(style.Absolute), style.Right(4), style.Top(4),
			).KeepFocus().FocusRing(false).Label(T("Clear Search"))
			x.Children(func() {
				ui.Box().Style(
					style.Width(14), style.Height(14), style.Radius(7),
					style.Align(style.Center), style.Justify(style.Center),
					style.Background(p.faint),
					style.Hover(style.Background(p.muted)),
				).Children(func() {
					ui.Icon(iconX).Style(style.Width(8), style.Height(8), style.TextColor(p.bg))
				})
			})
			x.OnClick(func() {
				cb.SetOpen(false)
				a.clearSearch()
			})
		})

		// Ask for suggestions while focused and open with a non-empty query;
		// close the empty popup when there is no history.
		ui.Watch(func() string {
			a.settingsRev.Get()
			q := strings.TrimSpace(a.query.Get())
			open := cb.Open()
			foc := focused.Get()
			if !open {
				return "\x00closed"
			}
			if q == "" && len(a.settings.SearchHistory) == 0 {
				return "\x00empty"
			}
			if foc && q != "" {
				return q
			}
			return "\x00idle"
		}, func(state, _ string) {
			switch state {
			case "\x00empty":
				cb.SetOpen(false)
				if a.suggestions.query != "" {
					a.dismissSuggestions()
				}
			case "\x00closed", "\x00idle":
				if a.suggestions.query != "" {
					a.dismissSuggestions()
				}
			default:
				a.suggest(state)
			}
		})

		// It drops down as NSSearchField's menu does, in the colors of the
		// sidebar's other dropdowns: a header, the options, and clearing
		// the searches before last.
		cb.Popup(func(panel ui.Element) {
			panel.Style(
				style.Padding(5), style.Gap(1), style.MaxWidth(sidebarWidth+60),
				style.Radius(12), style.Background(popColors.fill),
				style.BorderWidth(0.5), style.BorderColor(popColors.edge),
				style.Shadow(style.BoxShadow{X: 0, Y: 8, Blur: 24, Spread: -4, Color: style.RGBA(0, 0, 0, 0.2)}),
				style.Dynamic(func() style.Attr {
					if w := field.Bounds().W; w > 0 {
						return style.MinWidth(w)
					}
					return style.Attr{}
				}),
			)
			header := func(label string) {
				ui.Text(label).Style(style.FontSize(11), style.FontWeight(600), style.TextColor(p.faint), style.SingleLine(true), style.Padding(4, 8, 2, 8))
			}
			option := func(value, label string, weight int, onChoose func()) {
				row := cb.Item(value).Style(
					style.Height(26), style.Padding(0, 8, 0, 8), style.Radius(6), style.Align(style.Center),
					style.Checked(style.Background(p.press)),
				).Label(label)
				row.Children(func() {
					ui.Text(label).Style(style.FontSize(13), style.FontWeight(style.Weight(weight)), style.TextColor(p.text), style.SingleLine(true), style.Shrink(1), style.MinWidth(0))
				})
				row.OnClick(onChoose)
			}
			ui.Dynamic(func() {
				q := strings.TrimSpace(a.query.Get())
				a.settingsRev.Get()
				a.suggestions.rev.Get()
				if q == "" {
					panel.Label(T("Recent Searches"))
					if len(a.settings.SearchHistory) == 0 {
						return
					}
					header(T("Recent Searches"))
					for _, h := range a.settings.SearchHistory {
						h := h
						option(h, h, 400, func() { a.search(h) })
					}
					ui.Box().Style(style.Height(0.5), style.Margin(4, 8), style.Background(popColors.edge))
					option("", T("Clear Recent Searches"), 400, func() { a.clearSearchHistory() })
					return
				}
				panel.Label(T("Suggestions"))
				// The query first, which Enter searches as typed.
				option(q, Tf("Search for “%s”", q), 500, func() { a.search(q) })
				s := &a.suggestions
				if s.query == q && len(s.items) > 0 {
					ui.Box().Style(style.Height(0.5), style.Margin(4, 8), style.Background(popColors.edge))
					for _, item := range s.items {
						item := item
						option(item, item, 400, func() { a.search(item) })
					}
				}
			})
		}, ui.Placement{Side: ui.SideBottom, Align: style.Start, Offset: 6})
	})
}

// choose goes where the option chosen in the search field's popup goes.
func (a *app) choose(key, q string) {
	if key == "clear" {
		a.clearSearchHistory()
		return
	}
	if h, ok := strings.CutPrefix(key, "history:"); ok {
		a.query.Set(h)
		a.search(h)
		return
	}
	if key == "query" {
		a.search(q)
		return
	}
	if item, ok := strings.CutPrefix(key, "suggest:"); ok {
		a.query.Set(item)
		a.search(item)
	}
}
