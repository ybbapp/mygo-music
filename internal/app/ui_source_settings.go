package app

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"mygo-music/internal/music"
)

// settingEdit belongs to one source/key. Only the main thread changes it;
// pending writes disable the control until their posted completion arrives.
type settingEdit struct {
	source string
	value  string
	val    *ui.Signal[string]
	saving bool
	failed bool
}

// typedSourceSetting reports whether the metadata can safely use a native
// control. Unsupported metadata or an unrecognized boolean keeps the existing
// text editor instead of silently normalizing a saved value.
func (a *app) typedSourceSetting(lib *library, st music.Setting, p palette) bool {
	source := lib.src.Setting(st.Key)
	switch st.Type {
	case "password", "combobox":
	case "boolean":
		if source != "" && source != "true" && source != "false" {
			return false
		}
	case "select":
		if !validSettingOptions(st.Options) {
			return false
		}
	default:
		return false
	}
	if a.settingEdits == nil {
		a.settingEdits = map[string]*settingEdit{}
	}
	key := lib.id + "\x00" + st.Key
	getDraft := func() *settingEdit {
		src := lib.src.Setting(st.Key)
		d := a.settingEdits[key]
		if d == nil || (!d.saving && !d.failed && d.value == d.source && src != d.source) {
			d = &settingEdit{source: src, value: src, val: ui.NewSignal(src)}
			a.settingEdits[key] = d
		}
		if d.val == nil {
			d.val = ui.NewSignal(d.value)
		}
		return d
	}
	draft := getDraft()
	savingFn := func() bool {
		a.settingEditsRev.Get()
		return getDraft().saving
	}

	ui.Column().Key(st.Key).Style(s.Gap(4)).Children(func() {
		switch st.Type {
		case "boolean":
			on := ui.NewSignal(draft.value == "true")
			ui.Watch(func() bool {
				a.settingEditsRev.Get()
				return getDraft().value == "true"
			}, func(v, _ bool) { on.Set(v) })
			ui.Row().Style(s.Gap(10), s.Align(s.Center)).Children(func() {
				ui.Switch(on, "").Key("value").Label(st.Label).Disabled(savingFn).OnChange(func() {
					d := getDraft()
					d.value = strconv.FormatBool(on.Peek())
					d.val.Set(d.value)
					a.keepTypedSetting(lib, st.Key, d)
				})
				// Label is accessibility metadata, not the switch's visible text.
				ui.Text(st.Label).Style(s.FontSize(12.5), s.FontWeight(500))
			})
		case "select":
			ui.Text(st.Label).Style(s.FontSize(12.5), s.FontWeight(500))
			buildOptions := func(val string) ([]string, string) {
				names := make([]string, 0, len(st.Options)+1)
				chosen := ""
				found := false
				for _, option := range st.Options {
					names = append(names, option.Label)
					if option.Value == val {
						chosen, found = option.Label, true
					}
				}
				if !found {
					// Keep an unlisted legacy value visible and untouched until the
					// listener deliberately chooses one of the declared options.
					chosen = fmt.Sprintf("%s [%s]", T("Current value"), val)
					for slices.Contains(names, chosen) {
						chosen += " "
					}
					names = append([]string{chosen}, names...)
				}
				return names, chosen
			}
			initNames, initChosen := buildOptions(draft.value)
			chosenSig := ui.NewSignal(initChosen)
			namesMemo := ui.NewMemoFunc(func() []string {
				a.settingEditsRev.Get()
				names, _ := buildOptions(getDraft().value)
				return names
			}, slices.Equal)
			ui.Watch(func() string {
				a.settingEditsRev.Get()
				_, ch := buildOptions(getDraft().value)
				return ch
			}, func(v, _ string) { chosenSig.Set(v) })
			_ = initNames
			ui.Select(chosenSig, namesMemo).Key("value").Style(s.AlignSelf(s.Start), s.MaxWidth(s.Percent(100))).Label(st.Label).Disabled(savingFn).OnChange(func() {
				v := chosenSig.Peek()
				d := getDraft()
				for _, option := range st.Options {
					if v == option.Label {
						d.value = option.Value
						d.val.Set(option.Value)
						a.keepTypedSetting(lib, st.Key, d)
						break
					}
				}
			})
		case "password":
			ui.Text(st.Label).Style(s.FontSize(12.5), s.FontWeight(500))
			text := ui.NewSignal(draft.value)
			ui.Watch(func() string {
				a.settingEditsRev.Get()
				return getDraft().value
			}, func(v, _ string) { text.Set(v) })
			ui.TextInput(text).Password(true).Key("value").
				Style(s.Width(s.Percent(100)), s.FontSize(13)).
				Label(st.Label).Disabled(savingFn).OnChange(func() {
				d := getDraft()
				d.value = text.Peek()
				d.val.Set(d.value)
				bump(a.settingEditsRev)
			})
		case "combobox":
			ui.Text(st.Label).Style(s.FontSize(12.5), s.FontWeight(500))
			text := ui.NewSignal(draft.value)
			ui.Watch(func() string {
				a.settingEditsRev.Get()
				return getDraft().value
			}, func(v, _ string) { text.Set(v) })
			edit := func(value string) *settingEdit {
				d := getDraft()
				d.value = value
				d.val.Set(value)
				bump(a.settingEditsRev)
				return d
			}
			a.settingCombobox(lib, st, text, savingFn, edit, func(value string) {
				a.keepTypedSetting(lib, st.Key, edit(value))
			}, p)
		}

		showActions := ui.NewMemo(func() bool {
			a.settingEditsRev.Get()
			d := getDraft()
			return d.failed || d.value != d.source
		})
		ui.Show(showActions.Get, func() {
			disabled := ui.NewMemo(func() bool {
				a.settingEditsRev.Get()
				d := getDraft()
				dirty := d.failed || d.value != d.source
				return d.saving || !dirty
			})
			ui.Row().Style(s.Gap(8)).Children(func() {
				ui.Button(T("Save changes")).Key("save").Disabled(disabled.Get).OnClick(func() {
					a.keepTypedSetting(lib, st.Key, getDraft())
				})
				ui.Button(T("Discard changes")).Key("discard").Disabled(disabled.Get).OnClick(func() {
					d := getDraft()
					if d.failed {
						// A source can change memory before persistence fails. Restore
						// the previous value through SetSetting, not just the editor.
						d.value = d.source
						d.val.Set(d.source)
						a.keepTypedSetting(lib, st.Key, d)
					} else {
						delete(a.settingEdits, key)
						bump(a.settingEditsRev)
					}
				})
			})
		})
		if st.Help != "" {
			ui.Text(st.Help).Style(s.FontSize(11.5), s.TextColor(p.muted), s.LineHeight(1.4))
		}
		if st.Link != "" {
			ui.RichText(func() { ui.Link(st.Link, st.Link) }).Style(s.FontSize(11.5))
		}
	})
	return true
}

type settingOptionsResult struct {
	loading bool
	options []music.SettingOption
	err     error
}

func (a *app) settingCombobox(lib *library, st music.Setting, text *ui.Signal[string], settingSaving func() bool, edit func(string) *settingEdit, choose func(string), p palette) {
	loader, ok := lib.src.(music.OptionLoader)
	renderInput := func(inline bool) {
		in := ui.TextInput(text).OnSubmit(func() { a.keepTypedSetting(lib, st.Key, edit(text.Peek())) })
		if inline {
			in.Style(s.Grow(1), s.Shrink(1), s.MinWidth(0), s.FontSize(13))
		} else {
			in.Style(s.Width(s.Percent(100)), s.FontSize(13))
		}
		in.Key("value").Label(st.Label).Disabled(settingSaving).OnChange(func() {
			edit(text.Peek())
		})
	}
	if !ok {
		renderInput(false)
		return
	}
	if lib.settingChoices == nil {
		lib.settingChoices = make(map[string]*ui.Signal[*settingOptionsResult])
	}
	result := lib.settingChoices[st.Key]
	if result == nil {
		result = ui.NewSignal[*settingOptionsResult](nil)
		lib.settingChoices[st.Key] = result
	}
	open := ui.NewSignal(false)
	query := ui.NewSignal("")
	saving := ui.NewMemo(func() bool {
		a.settingEditsRev.Get()
		return a.settingSaves[lib] != nil
	})
	load := func() { a.loadSettingChoices(result, loader, st.Key) }
	var anchor ui.Element
	ui.Row().Style(s.Gap(8), s.Align(s.Center), s.Width(s.Percent(100))).Children(func() {
		renderInput(true)
		anchor = ui.Button(T("Browse options")).Key("choices").Style(s.NoShrink(true)).
			Label(Tf("Browse options for %s", st.Label)).Disabled(settingSaving).OnClick(func() {
			if open.Peek() {
				open.Set(false)
				return
			}
			query.Set("")
			if current := result.Peek(); current != nil && current.err != nil {
				result.Set(nil)
			}
			open.Set(true)
		})
	})
	ui.Watch(func() bool {
		return open.Get() && !saving.Get() && result.Get() == nil
	}, func(ready, _ bool) {
		if ready {
			load()
		}
	})
	ui.Show(func() bool {
		current := result.Get()
		return !open.Get() && current != nil && current.err != nil
	}, func() {
		ui.Text(func() string {
			if current := result.Get(); current != nil && current.err != nil {
				return Tf("Couldn't load options: %s", current.err)
			}
			return ""
		}).Style(s.FontSize(11.5), s.TextColor(p.accent))
	})
	ui.PopoverBase(anchor, open, func(panel ui.Element) {
		panel.Key("options-panel").Style(
			s.Width(360), s.MaxWidth(s.Percent(100)), s.Padding(10), s.Gap(8),
			s.Radius(10), s.Background(popColors.fill), s.BorderWidth(1), s.BorderColor(popColors.edge),
			s.Shadow(s.BoxShadow{Y: 8, Blur: 24, Spread: -4, Color: s.RGBA(0, 0, 0, 0.2)}),
		)
		ui.Row().Style(s.Gap(6)).Children(func() {
			ui.TextInput(query).Placeholder(T("Search options")).Key("filter").Label(T("Search options")).
				Style(s.Grow(1), s.Shrink(1), s.MinWidth(0), s.FontSize(13)).AutoFocus()
			ui.Button(T("Refresh options")).Key("refresh").Disabled(func() bool {
				current := result.Get()
				return saving.Get() || current == nil || current.loading
			}).OnClick(load)
		})
		ui.Show(saving.Get, func() {
			ui.Text(T("Saving settings…")).Style(s.FontSize(12), s.TextColor(p.muted))
		}, func() {
			ui.DynamicOn(result.Get, func(current *settingOptionsResult) {
				switch {
				case current == nil || current.loading:
					ui.Text(T("Loading options…")).Style(s.FontSize(12), s.TextColor(p.muted))
				case current.err != nil:
					ui.Text(Tf("Couldn't load options: %s", current.err)).Style(s.FontSize(12), s.TextColor(p.accent))
				default:
					ui.DynamicOn(func() string {
						return strings.ToLower(strings.TrimSpace(query.Get()))
					}, func(filter string) {
						settingOptionRows(current.options, filter, func(value string) {
							open.Set(false)
							choose(value)
						}, p)
					})
				}
			})
		})
	}, ui.Placement{Offset: 4})
}

func settingOptionRows(options []music.SettingOption, filter string, choose func(string), p palette) {
	matches := make([]music.SettingOption, 0, len(options))
	for _, option := range options {
		if strings.Contains(strings.ToLower(option.Value), filter) ||
			strings.Contains(strings.ToLower(option.Label), filter) ||
			strings.Contains(strings.ToLower(option.Detail), filter) {
			matches = append(matches, option)
		}
	}
	if len(matches) == 0 {
		ui.Text(T("No matching options")).Style(s.FontSize(12), s.TextColor(p.muted))
		return
	}
	ui.ScrollView().Style(s.MaxHeight(224), s.Gap(2)).Children(func() {
		for i, option := range matches {
			ui.ButtonBase().Key(i).Label(option.Value).Style(
				s.Padding(5, 8), s.Radius(6), s.Hover(s.Background(p.hover)), s.Focused(s.Background(p.hover)),
			).OnClick(func() { choose(option.Value) }).Children(func() {
				ui.Column().Style(s.Grow(1), s.Shrink(1), s.MinWidth(0), s.Gap(2)).Children(func() {
					if option.Label != "" && option.Label != option.Value {
						ui.Text(option.Label).Style(s.FontSize(12), s.FontWeight(500))
					}
					ui.Text(option.Value).Style(s.FontSize(12))
					if option.Detail != "" {
						ui.Text(option.Detail).Style(s.FontSize(11), s.TextColor(p.muted))
					}
				})
			})
		}
	})
}

func (a *app) loadSettingChoices(result *ui.Signal[*settingOptionsResult], loader music.OptionLoader, key string) {
	request := &settingOptionsResult{loading: true}
	result.Set(request)
	go func() {
		options, err := loader.SettingOptions(key)
		a.post(func() {
			// A successful save can clear the cache while this request is out.
			if result.Peek() == request {
				result.Set(&settingOptionsResult{options: options, err: err})
			}
		})
	}()
}

// Ambiguous or incomplete selects fall back to text, never coercing a value.
func validSettingOptions(options []music.SettingOption) bool {
	if len(options) == 0 {
		return false
	}
	values, labels := map[string]bool{}, map[string]bool{}
	for _, option := range options {
		if option.Label == "" || values[option.Value] || labels[option.Label] {
			return false
		}
		values[option.Value], labels[option.Label] = true, true
	}
	return true
}

func (a *app) keepTypedSetting(lib *library, key string, draft *settingEdit) {
	if draft.saving || !draft.failed && draft.value == draft.source {
		return
	}
	draft.saving = true
	value := draft.value
	a.saveSetting(lib, key, value, func(err error) {
		draft.saving, draft.failed = false, err != nil
		if err == nil {
			draft.source = value
		}
	})
}
