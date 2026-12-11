package app

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"mygo-music/internal/music"
)

// These sources model plugins that change memory before a save fails. Reads
// during UI rebuilds must be synchronized just as Plugin.Setting is.
type settingSource struct {
	*fakeSource
	mu sync.Mutex
}

func (s *settingSource) Setting(key string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.vals[key]
}

func (s *settingSource) putSetting(key, value string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.vals[key] = value
}

func newSettingSource(a *app) *settingSource {
	src := &settingSource{fakeSource: fake(a)}
	a.library.src = src
	return src
}

func settingTester(a *app, st music.Setting) *ui.Tester {
	return ui.NewTester(func() { c := ui.Current(); a.sourceSetting(a.library, st, paletteFor(c.Theme())) }, 640, 500)
}

func clickSettingRole(t *testing.T, tt *ui.Tester, role ui.AccessRole, label string) {
	t.Helper()
	n, ok := tt.AccessByRole(role, label)
	if !ok {
		t.Fatalf("missing control %q", label)
	}
	r := n.Bounds
	tt.ClickAt(ui.Point{X: r.X + r.W/2, Y: r.Y + r.H/2})
}

// A switch saves canonical strings once, and ignores more clicks until completion.
func TestTypedSettingBoolean(t *testing.T) {
	a := newTestApp()
	post := posts(a)
	src := fake(a)
	kept := make(chan string, 4)
	release := make(chan struct{})
	defer close(release)
	src.setSetting = func(key, value string) error { kept <- value; <-release; return nil }
	st := music.Setting{Key: "enabled", Type: "boolean", Label: "Enabled"}
	tt := settingTester(a, st)
	tt.Frame()
	select {
	case <-kept:
		t.Fatal("rendering an empty setting must not write false")
	default:
	}
	clickSettingRole(t, tt, ui.RoleSwitch, "Enabled")
	if got := wait(t, kept, "boolean setting"); got != "true" {
		t.Fatalf("saved %q", got)
	}
	tt.Frame()
	if n, ok := tt.AccessByRole(ui.RoleSwitch, "Enabled"); !ok || !n.Disabled {
		t.Fatal("pending switch was not disabled")
	}
	clickSettingRole(t, tt, ui.RoleSwitch, "Enabled")
	select {
	case <-kept:
		t.Fatal("duplicate write while saving")
	default:
	}
	// The source owns persistence. Reflect its completed value before the UI callback.
	src.vals[st.Key] = "true"
	release <- struct{}{}
	runPost(t, post)
	tt.Frame()
	clickSettingRole(t, tt, ui.RoleSwitch, "Enabled")
	if got := wait(t, kept, "disabled boolean setting"); got != "false" {
		t.Fatalf("saved %q", got)
	}
}

// Select labels are presentation only; blank and unknown legacy values stay untouched.
func TestTypedSettingSelect(t *testing.T) {
	for _, initial := range []string{"", "older-mode"} {
		t.Run(fmt.Sprintf("value=%s", initial), func(t *testing.T) {
			a := newTestApp()
			posts(a)
			src := fake(a)
			src.vals["auth"] = initial
			kept := make(chan string, 4)
			src.setSetting = func(key, value string) error { kept <- value; return nil }
			st := music.Setting{Key: "auth", Type: "select", Label: "Sign-in method", Options: []music.SettingOption{{Value: "", Label: "Automatic"}, {Value: "token", Label: "Token"}, {Value: "legacy", Label: "Password"}}}
			tt := settingTester(a, st)
			tt.Frame()
			select {
			case <-kept:
				t.Fatal("opening a select changed the stored value")
			default:
			}
			clickSettingRole(t, tt, ui.RolePopUpButton, st.Label)
			if err := tt.Click("Password"); err != nil {
				t.Fatal(err)
			}
			if got := wait(t, kept, "selected value"); got != "legacy" {
				t.Fatalf("saved label instead of value: %q", got)
			}
		})
	}
}

// Unknown types, malformed choices and noncanonical booleans retain the old text editor.
func TestTypedSettingFallback(t *testing.T) {
	for _, st := range []music.Setting{
		{Key: "key", Label: "Field"},
		{Key: "key", Label: "Field", Type: "text"},
		{Key: "key", Label: "Field", Type: "future-type"},
		{Key: "key", Label: "Field", Type: "boolean"},
		{Key: "key", Label: "Field", Type: "select"},
		{Key: "key", Label: "Field", Type: "select", Options: []music.SettingOption{{Value: "a"}}},
		{Key: "key", Label: "Field", Type: "select", Options: []music.SettingOption{{Value: "a", Label: "Same"}, {Value: "b", Label: "Same"}}},
		{Key: "key", Label: "Field", Type: "select", Options: []music.SettingOption{{Value: "a", Label: "A"}, {Value: "a", Label: "B"}}},
	} {
		t.Run(st.Type+fmt.Sprint(st.Options), func(t *testing.T) {
			a := newTestApp()
			posts(a)
			src := fake(a)
			src.vals["key"] = "legacy-value"
			kept := make(chan string, 4)
			src.setSetting = func(key, value string) error { kept <- value; return nil }
			tt := settingTester(a, st)
			tt.Frame()
			clickSettingRole(t, tt, ui.RoleTextField, st.Label)
			tt.Key(ui.Cmd, ui.KeyA)
			tt.Type("edited")
			tt.Key(0, ui.KeyEnter)
			if got := wait(t, kept, "text setting"); got != "edited" {
				t.Fatalf("text fallback saved %q", got)
			}
		})
	}
}

// Password typing, Enter and blur do not persist partial credentials; Save preserves whitespace.
func TestTypedSettingPassword(t *testing.T) {
	a := newTestApp()
	post := posts(a)
	src := fake(a)
	src.vals["password"] = " old secret "
	kept := make(chan string, 4)
	src.setSetting = func(key, value string) error { kept <- value; return nil }
	st := music.Setting{Key: "password", Type: "password", Label: "Password"}
	tt := settingTester(a, st)
	tt.Frame()
	if n, ok := tt.AccessByRole(ui.RoleTextField, "Password"); !ok || !n.Password || n.Value != "" {
		t.Fatal("password exposed through accessibility")
	}
	clickSettingRole(t, tt, ui.RoleTextField, "Password")
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Type(" new secret ")
	tt.Key(0, ui.KeyEnter)
	tt.Key(0, ui.KeyTab)
	select {
	case <-kept:
		t.Fatal("password saved before explicit Save")
	default:
	}
	clickSettingRole(t, tt, ui.RoleButton, "Save changes")
	if got := wait(t, kept, "saved password"); got != " new secret " {
		t.Fatalf("password modified: %q", got)
	}
	src.vals["password"] = " new secret "
	runPost(t, post)
	tt.Frame()
	clickSettingRole(t, tt, ui.RoleTextField, "Password")
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Type("discard me")
	clickSettingRole(t, tt, ui.RoleButton, "Discard changes")
	tt.Frame()
	if draft := a.settingEdits[a.library.id+"\x00password"]; draft.value != " new secret " {
		t.Fatal("discard did not restore the source value")
	}
	select {
	case <-kept:
		t.Fatal("discard persisted the draft")
	default:
	}
}

// Retrying a failed save must call SetSetting again even if it changed memory before failing.
func TestTypedSettingSaveRetry(t *testing.T) {
	a := newTestApp()
	post := posts(a)
	src := newSettingSource(a)
	kept := make(chan string, 4)
	attempts := 0
	src.setSetting = func(key, value string) error {
		attempts++
		src.putSetting(key, value)
		kept <- value
		if attempts == 1 {
			return errors.New("storage unavailable")
		}
		return nil
	}
	st := music.Setting{Key: "enabled", Type: "boolean", Label: "Enabled"}
	tt := settingTester(a, st)
	tt.Frame()
	clickSettingRole(t, tt, ui.RoleSwitch, st.Label)
	wait(t, kept, "first save")
	runPost(t, post)
	tt.Frame()
	if !strings.Contains(a.toast.Get(), "storage unavailable") {
		t.Fatal("save error was not reported")
	}
	clickSettingRole(t, tt, ui.RoleButton, "Save changes")
	wait(t, kept, "retried save")
	runPost(t, post)
	tt.Frame()
	if attempts != 2 || a.settingEdits[a.library.id+"\x00enabled"].failed {
		t.Fatal("retry was incorrectly treated as already persisted")
	}
}

// Discard after a failed write restores the last successful value through the source.
func TestTypedSettingFailedDiscard(t *testing.T) {
	a := newTestApp()
	post := posts(a)
	src := newSettingSource(a)
	src.putSetting("password", "old")
	kept := make(chan string, 4)
	attempts := 0
	src.setSetting = func(key, value string) error {
		attempts++
		src.putSetting(key, value)
		kept <- value
		if attempts == 1 {
			return errors.New("storage unavailable")
		}
		return nil
	}
	st := music.Setting{Key: "password", Type: "password", Label: "Password"}
	tt := settingTester(a, st)
	tt.Frame()
	clickSettingRole(t, tt, ui.RoleTextField, st.Label)
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Type("new")
	clickSettingRole(t, tt, ui.RoleButton, "Save changes")
	wait(t, kept, "failed password save")
	runPost(t, post)
	tt.Frame()
	clickSettingRole(t, tt, ui.RoleButton, "Discard changes")
	if got := wait(t, kept, "restored password"); got != "old" {
		t.Fatalf("discard restored %q instead of the last successful value", got)
	}
	runPost(t, post)
	tt.Frame()
	if src.Setting("password") != "old" || a.settingEdits[a.library.id+"\x00password"].failed {
		t.Fatal("discard lost the pending failure without restoring the setting")
	}
}

// Settings from one source persist in initiation order instead of racing whole-map writes.
func TestTypedSettingSaveOrder(t *testing.T) {
	a := newTestApp()
	post := posts(a)
	kept := make(chan string, 32)
	fake(a).setSetting = func(key, value string) error { kept <- value; return nil }
	for i := range 20 {
		a.saveSetting(a.library, "key", fmt.Sprint(i), func(error) {})
	}
	for i := range 20 {
		if got := wait(t, kept, "ordered save"); got != fmt.Sprint(i) {
			t.Fatalf("save %d persisted out of order: %q", i, got)
		}
		runPost(t, post)
	}
}

// A blurred legacy field queues once and can undo an edit before an earlier save finishes.
func TestTypedSettingLegacyPending(t *testing.T) {
	a := newTestApp()
	post := posts(a)
	src := fake(a)
	src.vals["key"] = "A"
	kept := make(chan string, 8)
	release := make(chan struct{})
	defer close(release)
	src.setSetting = func(key, value string) error {
		kept <- key + ":" + value
		if key == "blocker" {
			<-release
		}
		return nil
	}
	a.saveSetting(a.library, "blocker", "busy", nil)
	wait(t, kept, "blocking save")
	st := music.Setting{Key: "key", Label: "Text setting"}
	tt := settingTester(a, st)
	tt.Frame()
	clickSettingRole(t, tt, ui.RoleTextField, st.Label)
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Type("B")
	tt.Key(0, ui.KeyEnter)
	tt.Key(0, ui.KeyTab)
	pendingKey := a.library.id + "\x00key"
	pending := a.settingPending[pendingKey]
	for range 5 {
		tt.Frame()
	}
	if pending == nil || a.settingPending[pendingKey] != pending {
		t.Fatal("blurred text queued duplicate writes on subsequent frames")
	}
	clickSettingRole(t, tt, ui.RoleTextField, st.Label)
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Type("A")
	tt.Key(0, ui.KeyEnter)
	if a.pendingSetting(a.library, "key") != "A" {
		t.Fatal("returning to the original value lost the latest edit")
	}
	release <- struct{}{}
	for _, want := range []string{"key:B", "key:A"} {
		if got := wait(t, kept, "queued text save"); got != want {
			t.Fatalf("got %q, want %q", got, want)
		}
	}
	for range 3 {
		runPost(t, post)
	}
}

// Typed controls remain readable at narrow/desktop widths in both themes.
func TestTypedSettingFrames(t *testing.T) {
	dir := os.Getenv("MM_FRAMES")
	if dir == "" {
		t.Skip("MM_FRAMES not set")
	}
	for _, width := range []int{640, 1000} {
		for _, dark := range []bool{false, true} {
			a := newTestApp()
			src := fake(a)
			src.vals["password"] = "not-a-real-password"
			fields := []music.Setting{
				{Key: "url", Label: "Server addresses", Help: "The original text setting is unchanged."},
				{Key: "password", Type: "password", Label: "Password", Help: "Masked here; still stored as plain text."},
				{Key: "auth", Type: "select", Label: "Sign-in method", Options: []music.SettingOption{{Value: "", Label: "Automatic (token)"}, {Value: "legacy", Label: "Legacy password"}}},
				{Key: "enabled", Type: "boolean", Label: "Save listening history", Help: "Send played tracks to your server."},
			}
			tt := ui.NewTester(func() {
				c := ui.Current()
				p := paletteFor(c.Theme())
				ui.Column().Style(style.Padding(24), style.Gap(20)).Children(func() {
					for _, st := range fields {
						a.sourceSetting(a.library, st, p)
					}
				})
			}, float32(width), 700)
			tt.SetDark(dark)
			settled(tt)
			saveFrame(t, dir, fmt.Sprintf("setting-types-%d-dark-%v", width, dark), tt.Image())
		}
	}
}

type optionSettingSource struct {
	*settingSource
	options func(string) ([]music.SettingOption, error)
}

func (s *optionSettingSource) SettingOptions(key string) ([]music.SettingOption, error) {
	return s.options(key)
}

var modelSetting = music.Setting{Key: "model", Type: "combobox", Label: "Model"}

func openModelChoices(t *testing.T, tt *ui.Tester) {
	t.Helper()
	clickSettingRole(t, tt, ui.RoleButton, "Browse options for Model")
}

// Enter saves the exact custom value even when the source has no option loader.
func TestComboboxSettingSubmit(t *testing.T) {
	a := newTestApp()
	post := posts(a)
	src := newSettingSource(a)
	kept := make(chan string, 1)
	src.setSetting = func(key, value string) error {
		src.putSetting(key, value)
		kept <- value
		return nil
	}
	tt := settingTester(a, modelSetting)
	tt.Frame()
	clickSettingRole(t, tt, ui.RoleTextField, "Model")
	tt.Type(" custom/model ")
	tt.Key(0, ui.KeyTab)
	select {
	case <-kept:
		t.Fatal("blur saved an unsubmitted draft")
	default:
	}
	clickSettingRole(t, tt, ui.RoleTextField, "Model")
	tt.Key(0, ui.KeyEnter)
	if got := wait(t, kept, "submitted model"); got != " custom/model " {
		t.Fatalf("saved %q", got)
	}
	runPost(t, post)
}

// Opening the picker loads options in the background, and filtering by ID, label or detail keeps the value selectable.
func TestComboboxSettingSelect(t *testing.T) {
	a := newTestApp()
	post := posts(a)
	src := &optionSettingSource{settingSource: newSettingSource(a)}
	a.library.src = src
	src.putSetting("model", "proxy/model-2")
	asked := make(chan string, 1)
	release := make(chan struct{})
	defer close(release)
	src.options = func(key string) ([]music.SettingOption, error) {
		asked <- key
		<-release
		return []music.SettingOption{
			{Value: "proxy/model-1", Label: "Helpful model", Detail: "128K ctx"},
			{Value: "proxy/model-2", Label: "Other model", Detail: "8K ctx"},
		}, nil
	}
	kept := make(chan string, 1)
	src.setSetting = func(key, value string) error {
		src.putSetting(key, value)
		kept <- key + "=" + value
		return nil
	}
	tt := settingTester(a, modelSetting)
	tt.Frame()
	openModelChoices(t, tt)
	if got := wait(t, asked, "requested options"); got != modelSetting.Key {
		t.Fatalf("asked for %q", got)
	}
	tt.Frame()
	if n, ok := tt.AccessByRole(ui.RoleButton, "Refresh options"); !ok || !n.Disabled {
		t.Fatal("could start a duplicate request while options were loading")
	}
	release <- struct{}{}
	runPost(t, post)
	tt.Frame()
	tt.Key(0, ui.KeyEscape)
	clickSettingRole(t, tt, ui.RoleTextField, "Model")
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Type("unsaved/model")
	openModelChoices(t, tt)
	clickSettingRole(t, tt, ui.RoleButton, "proxy/model-2")
	if in, ok := tt.AccessByRole(ui.RoleTextField, "Model"); !ok || in.Value != "proxy/model-2" {
		t.Fatal("selecting the saved option did not replace the draft")
	}
	openModelChoices(t, tt)
	for _, query := range []string{"MODEL-1", "HELPFUL", "128k CTX"} {
		clickSettingRole(t, tt, ui.RoleTextField, "Search options")
		tt.Key(ui.Cmd, ui.KeyA)
		tt.Type(query)
		if _, ok := tt.AccessByRole(ui.RoleButton, "proxy/model-2"); ok {
			t.Fatalf("search %q left an unrelated option selectable", query)
		}
		if _, ok := tt.AccessByRole(ui.RoleButton, "proxy/model-1"); !ok {
			t.Fatalf("search %q hid the matching option", query)
		}
	}
	clickSettingRole(t, tt, ui.RoleButton, "proxy/model-1")
	if got := wait(t, kept, "selected option"); got != "model=proxy/model-1" {
		t.Fatalf("saved %q", got)
	}
	runPost(t, post)
}

// A failed model request shows its reason and leaves a custom ID editable, discardable and savable.
func TestComboboxSettingCustomAfterError(t *testing.T) {
	a := newTestApp()
	post := posts(a)
	src := &optionSettingSource{settingSource: newSettingSource(a)}
	a.library.src = src
	src.putSetting("model", "existing")
	errLoad := errors.New("server refused the request")
	src.options = func(string) ([]music.SettingOption, error) { return nil, errLoad }
	kept := make(chan string, 1)
	src.setSetting = func(key, value string) error { kept <- key + "=" + value; return nil }
	tt := settingTester(a, modelSetting)
	tt.Frame()
	clickSettingRole(t, tt, ui.RoleTextField, "Model")
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Type("discard me")
	openModelChoices(t, tt)
	runPost(t, post)
	tt.Frame()
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if !slices.ContainsFunc(tt.AccessAll(), func(node ui.AccessInfo) bool {
		return node.Role == ui.RoleText && strings.Contains(node.Name, errLoad.Error())
	}) {
		t.Fatal("model loading error was hidden")
	}
	if in, ok := tt.AccessByRole(ui.RoleTextField, "Model"); !ok || in.Value != "discard me" {
		t.Fatal("opening the list lost the unsaved ID")
	}
	clickSettingRole(t, tt, ui.RoleButton, "Discard changes")
	if in, ok := tt.AccessByRole(ui.RoleTextField, "Model"); !ok || in.Value != "existing" {
		t.Fatal("discard did not restore the saved ID")
	}
	clickSettingRole(t, tt, ui.RoleTextField, "Model")
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Type("private/team-v2:latest")
	clickSettingRole(t, tt, ui.RoleButton, "Save changes")
	if got := wait(t, kept, "custom model ID"); got != "model=private/team-v2:latest" {
		t.Fatalf("saved %q", got)
	}
}

// A cached model list is reused until explicitly refreshed or another setting is saved.
func TestComboboxSettingRefreshAfterSave(t *testing.T) {
	a := newTestApp()
	post := posts(a)
	src := &optionSettingSource{settingSource: newSettingSource(a)}
	a.library.src = src
	delete(a.library.caps, "account")
	delete(a.library.caps, "playlists")
	src.putSetting("url", "old")
	type optionRequest struct {
		url   string
		reply chan string
	}
	asked := make(chan optionRequest, 4)
	stop := make(chan struct{})
	defer close(stop)
	src.options = func(string) ([]music.SettingOption, error) {
		request := optionRequest{url: src.Setting("url"), reply: make(chan string, 1)}
		asked <- request
		select {
		case value := <-request.reply:
			return []music.SettingOption{{Value: value}}, nil
		case <-stop:
			return nil, nil
		}
	}
	saving := make(chan struct{})
	allowSave := make(chan struct{})
	src.setSetting = func(key, value string) error {
		close(saving)
		select {
		case <-allowSave:
		case <-stop:
		}
		src.putSetting(key, value)
		return nil
	}
	tt := ui.NewTester(func() {
		p := paletteFor(ui.Current().Theme())
		ui.Column().Style(style.Gap(12)).Children(func() {
			a.sourceSetting(a.library, music.Setting{Key: "url", Label: "Server address"}, p)
			a.sourceSetting(a.library, modelSetting, p)
		})
	}, 640, 500)
	tt.Frame()
	openModelChoices(t, tt)
	initial := wait(t, asked, "initial load")
	if initial.url != "old" {
		t.Fatalf("queried %q", initial.url)
	}
	initial.reply <- "old/model"
	runPost(t, post)
	tt.Frame()
	tt.Key(0, ui.KeyEscape)
	openModelChoices(t, tt)
	if _, ok := tt.AccessByRole(ui.RoleButton, "old/model"); !ok {
		t.Fatal("reopening did not reuse the cached list")
	}
	clickSettingRole(t, tt, ui.RoleButton, "Refresh options")
	refresh := wait(t, asked, "explicit refresh")
	if refresh.url != "old" {
		t.Fatalf("refreshed %q", refresh.url)
	}
	tt.Key(0, ui.KeyEscape)
	clickSettingRole(t, tt, ui.RoleTextField, "Server address")
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Type("new")
	tt.Key(0, ui.KeyEnter)
	wait(t, saving, "server address save")
	openModelChoices(t, tt)
	if refresh, ok := tt.AccessByRole(ui.RoleButton, "Refresh options"); !ok || !refresh.Disabled {
		t.Fatal("refresh was available before the address finished saving")
	}
	close(allowSave)
	runPost(t, post)
	tt.Frame()
	reload := wait(t, asked, "load after changing address")
	if reload.url != "new" {
		t.Fatalf("queried stale address %q", reload.url)
	}
	reload.reply <- "new/model"
	until(t, post, func() bool {
		result := a.library.settingChoices[modelSetting.Key].Peek()
		return result != nil && !result.loading
	})
	tt.Frame()
	if _, ok := tt.AccessByRole(ui.RoleButton, "new/model"); !ok {
		t.Fatal("the newly loaded model was unavailable")
	}
	refresh.reply <- "old/late-result"
	runPost(t, post)
	tt.Frame()
	if _, ok := tt.AccessByRole(ui.RoleButton, "old/late-result"); ok {
		t.Fatal("a late response replaced the new list with old options")
	}
}

// Save and Discard stay hidden on untouched password and combobox fields until edited.
func TestTypedSettingActionsAppearOnlyWhenDirty(t *testing.T) {
	for _, st := range []music.Setting{
		{Key: "secret", Type: "password", Label: "API Key"},
		{Key: "model", Type: "combobox", Label: "Model"},
	} {
		t.Run(st.Type, func(t *testing.T) {
			a := newTestApp()
			posts(a)
			src := fake(a)
			src.vals[st.Key] = "initial"
			tt := settingTester(a, st)
			tt.Frame()
			if _, ok := tt.AccessByRole(ui.RoleButton, "Save changes"); ok {
				t.Fatal("Save changes shown before editing")
			}
			clickSettingRole(t, tt, ui.RoleTextField, st.Label)
			tt.Type("x")
			tt.Frame()
			if _, ok := tt.AccessByRole(ui.RoleButton, "Save changes"); !ok {
				t.Fatal("Save changes missing after editing")
			}
		})
	}
}
