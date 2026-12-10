package app

import (
	"fmt"
	"slices"
	"strconv"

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
	case "password":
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
			pwSig := ui.NewSignal(draft.value)
			ui.Watch(func() string {
				a.settingEditsRev.Get()
				return getDraft().value
			}, func(v, _ string) { pwSig.Set(v) })
			ui.TextInput(pwSig).Password(true).Key("value").
				Style(s.AlignSelf(s.Start), s.Width(320), s.MaxWidth(s.Percent(100)), s.FontSize(13)).
				Label(st.Label).Disabled(savingFn).OnChange(func() {
				d := getDraft()
				d.value = pwSig.Peek()
				d.val.Set(d.value)
				bump(a.settingEditsRev)
			})
		}

		showActions := ui.NewMemo(func() bool {
			a.settingEditsRev.Get()
			return st.Type == "password" || getDraft().failed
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
	bump(a.settingEditsRev)
	value := draft.value
	a.saveSetting(lib, key, value, func(err error) {
		draft.saving, draft.failed = false, err != nil
		if err == nil {
			draft.source = value
		}
		bump(a.settingEditsRev)
	})
}
