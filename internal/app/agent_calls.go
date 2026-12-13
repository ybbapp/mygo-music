package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"mygo-music/internal/lyrics"
	"mygo-music/internal/mcp"
	"mygo-music/internal/music"
	"mygo-music/internal/player"
)

// What coding agents' tools do. A call runs on a goroutine of its own: it asks
// sources there, and touches the app on the main thread, through main.

// agentCall is a tool's call, by an agent.
type agentCall struct {
	a   *app
	ctx context.Context
	who string // the agent, as the listener knows it
	// wait is how long to wait for a source to answer, sourceWait if 0.
	wait time.Duration
}

// agentCalls are the tools' calls, by name.
var agentCalls map[string]func(c *agentCall, args json.RawMessage) (any, error)

func init() {
	agentCalls = map[string]func(c *agentCall, args json.RawMessage) (any, error){
		"get_now_playing":  (*agentCall).getNowPlaying,
		"control_playback": (*agentCall).controlPlayback,
		"search":           (*agentCall).search,
		"play":             (*agentCall).play,
		"get_queue":        (*agentCall).getQueue,
		"edit_queue":       (*agentCall).editQueue,
		"get_lyrics":       (*agentCall).getLyrics,
		"like":             (*agentCall).like,
		"get_library":      (*agentCall).getLibrary,
		"get_details":      (*agentCall).getDetails,
		"create_playlist":  (*agentCall).createPlaylist,
		"edit_playlist":    (*agentCall).editPlaylist,
		"list_sources":     (*agentCall).listSources,
		"show_app":         (*agentCall).showApp,
	}
}

// agentSettle is how long a call that starts a song waits for it to load, to
// say whether it plays.
var agentSettle = 8 * time.Second

// sourceWait is how long a call waits for a source to answer, and
// searchAllWait for each of all those searched at once, for one stuck not to
// keep the others' results.
const (
	sourceWait    = 30 * time.Second
	searchAllWait = 12 * time.Second
)

// agentCall runs a tool for the agent of session s.
func (a *app) agentCall(ctx context.Context, s *mcp.Session, name string, args json.RawMessage) (*mcp.ToolResult, error) {
	c := &agentCall{a: a, ctx: ctx, who: agentName(s.Client)}
	on := false
	if err := c.main(func() { on = a.settings.Agents }); err != nil {
		return nil, err
	}
	if !on {
		return nil, errors.New("Coding agents are turned off in MyGo Music. The user can turn them on in its Settings, under Coding Agents.")
	}
	call := agentCalls[name]
	if call == nil {
		return nil, fmt.Errorf("unknown tool %s", name)
	}
	out, err := call(c, args)
	if err != nil {
		return nil, err
	}
	if text, ok := out.(string); ok {
		return &mcp.ToolResult{Content: []mcp.Content{mcp.Text(text)}}, nil
	}
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(out); err != nil {
		return nil, err
	}
	return &mcp.ToolResult{Content: []mcp.Content{mcp.Text(strings.TrimSpace(b.String()))}}, nil
}

// main runs fn on the main thread, and waits for it.
func (c *agentCall) main(fn func()) error {
	done := make(chan struct{})
	c.a.post(func() {
		defer close(done)
		fn()
	})
	select {
	case <-done:
		return nil
	case <-c.ctx.Done():
		return c.ctx.Err()
	}
}

// ask waits for a source's answer, or for the call to end, whichever comes
// first: a plugin may take long, and has no way to be stopped.
func ask[T any](c *agentCall, lib *library, fn func() (T, error)) (T, error) {
	type answer struct {
		v   T
		err error
	}
	ch := make(chan answer, 1)
	go func() {
		v, err := fn()
		ch <- answer{v, err}
	}()
	wait := c.wait
	if wait == 0 {
		wait = sourceWait
	}
	ctx, cancel := context.WithTimeout(c.ctx, wait)
	defer cancel()
	select {
	case r := <-ch:
		return r.v, sourceError(lib, r.err)
	case <-ctx.Done():
		var zero T
		if c.ctx.Err() != nil {
			return zero, c.ctx.Err()
		}
		return zero, fmt.Errorf("%s didn't answer in time", lib.name())
	}
}

// do waits for a source to do something.
func do(c *agentCall, lib *library, fn func() error) error {
	_, err := ask(c, lib, func() (struct{}, error) { return struct{}{}, fn() })
	return err
}

// sourceError says what went wrong at a source, and what the user can do.
func sourceError(lib *library, err error) error {
	if err == nil {
		return nil
	}
	name := lib.name()
	reason := music.Reason(err)
	switch {
	case errors.Is(err, music.ErrSignIn):
		return fmt.Errorf("%s needs the user to sign in first, from the account menu at the top of MyGo Music's sidebar", name)
	case errors.Is(err, music.ErrSetup):
		if reason != "" {
			return fmt.Errorf("%s needs setting up first, on MyGo Music's Plugins page: %s", name, reason)
		}
		return fmt.Errorf("%s needs setting up first, on MyGo Music's Plugins page", name)
	case errors.Is(err, music.ErrUnsupported):
		return fmt.Errorf("%s can't do that", name)
	case errors.Is(err, music.ErrUnavailable):
		return fmt.Errorf("that isn't available at %s", name)
	case errors.Is(err, errNoAnswer):
		return fmt.Errorf("%s gave no answer", name)
	}
	return fmt.Errorf("%s: %v", name, err)
}

func decode(args json.RawMessage, v any) error {
	if err := json.Unmarshal(args, v); err != nil {
		return fmt.Errorf("invalid arguments: %v", err)
	}
	return nil
}

// did tells the listener what the agent did: in a toast, and among what agents
// did lately, in the settings. Main thread.
func (c *agentCall) did(what string) {
	c.a.agentDid(c.who, what)
}

// Refs

// ref names something of a source: kind:source:id.
type ref struct {
	kind, source, id string
}

func (r ref) String() string { return r.kind + ":" + r.source + ":" + r.id }

func trackRef(t *music.Track) string { return ref{"track", t.Source, t.ID}.String() }

// parseRef takes a ref apart, finding its source among those on. Main thread.
func (a *app) parseRef(s string) (ref, *library, error) {
	kind, rest, ok := strings.Cut(strings.TrimSpace(s), ":")
	switch kind {
	case "track", "album", "artist", "playlist", "show", "station":
	default:
		ok = false
	}
	if !ok {
		return ref{}, nil, fmt.Errorf("%q isn't a ref: refs look like track:local:42, and come from search and the other tools", s)
	}
	// Source IDs may have colons of their own: the longest that fits.
	var lib *library
	for _, l := range a.allLibs {
		if strings.HasPrefix(rest, l.id+":") && (lib == nil || len(l.id) > len(lib.id)) {
			lib = l
		}
	}
	if lib == nil {
		src, _, _ := strings.Cut(rest, ":")
		return ref{}, nil, fmt.Errorf("no source %q in MyGo Music: list_sources lists them", src)
	}
	if !slices.Contains(a.libs, lib) {
		return ref{}, nil, fmt.Errorf("%s is turned off in MyGo Music", lib.name())
	}
	return ref{kind, lib.id, rest[len(lib.id)+1:]}, lib, nil
}

// ref takes a ref apart, on the main thread.
func (c *agentCall) ref(s string) (r ref, lib *library, err error) {
	if e := c.main(func() { r, lib, err = c.a.parseRef(s) }); e != nil {
		return ref{}, nil, e
	}
	return r, lib, err
}

// remember keeps the songs an agent is told of, for it to play them by ref.
// Main thread.
func (a *app) remember(tracks []music.Track) {
	if a.agents.tracks == nil {
		a.agents.tracks = map[string]music.Track{}
	}
	for _, t := range tracks {
		a.agents.tracks[t.Source+"\x00"+t.ID] = t
	}
	trimCache(a.agents.tracks, 5000, "")
}

// knownTrack finds a song by its source and ID: among those agents were told
// of, the queue, and what the pages loaded. Main thread.
func (a *app) knownTrack(source, id string) (music.Track, bool) {
	if t, ok := a.agents.tracks[source+"\x00"+id]; ok {
		return t, true
	}
	is := func(t music.Track) bool { return t.ID == id && (t.Source == source || t.Source == "") }
	if t := a.pl.Current(); t != nil && is(*t) {
		return *t, true
	}
	if i := slices.IndexFunc(a.pl.Queue(), is); i >= 0 {
		return a.pl.Queue()[i], true
	}
	if lib := a.libOf(source); lib != nil {
		lists := [][]music.Track{lib.likedList, lib.recent}
		for _, pl := range lib.playlists {
			lists = append(lists, pl.Tracks)
		}
		for _, d := range lib.albums {
			if d.album != nil {
				lists = append(lists, d.album.Tracks)
			}
		}
		for _, list := range lists {
			if i := slices.IndexFunc(list, is); i >= 0 {
				t := list[i]
				t.Source = source
				return t, true
			}
		}
	}
	return music.Track{}, false
}

// track finds the song of a ref, or the one playing for none.
func (c *agentCall) track(s string) (tr music.Track, lib *library, err error) {
	e := c.main(func() {
		if strings.TrimSpace(s) == "" {
			cur := c.a.pl.Current()
			if cur == nil {
				err = errors.New("nothing is playing: give a song's ref")
				return
			}
			tr, lib = *cur, c.a.trackLib(cur)
			return
		}
		var r ref
		if r, lib, err = c.a.parseRef(s); err != nil {
			return
		}
		if r.kind != "track" {
			err = fmt.Errorf("%s is a %s, not a song", s, r.kind)
			return
		}
		var ok bool
		if tr, ok = c.a.knownTrack(r.source, r.id); !ok {
			err = fmt.Errorf("no song %s known: refs come from search, get_details, get_library and get_queue", s)
		}
	})
	if e != nil {
		return tr, lib, e
	}
	return tr, lib, err
}

// maxTracks is the most songs a call plays or adds at once.
const maxTracks = 1000

// tracks finds the songs of refs, those of albums, playlists, artists and shows
// with them, in order, and the source they're all of, if they are.
func (c *agentCall) tracks(refs []string) ([]music.Track, *library, error) {
	var out []music.Track
	var one *library
	mixed := false
	for _, s := range refs {
		r, lib, err := c.ref(s)
		if err != nil {
			return nil, nil, err
		}
		var got []music.Track
		switch r.kind {
		case "track":
			t, _, err := c.track(s)
			if err != nil {
				return nil, nil, err
			}
			got = []music.Track{t}
		case "album":
			page, err := ask(c, lib, func() (*music.AlbumPage, error) { return answered(lib.src.Album(r.id)) })
			if err != nil {
				return nil, nil, err
			}
			got = page.Tracks
		case "playlist":
			pl, err := ask(c, lib, func() (*music.Playlist, error) { return answered(lib.src.Playlist(r.id)) })
			if err != nil {
				return nil, nil, err
			}
			got = pl.Tracks
		case "artist":
			page, err := ask(c, lib, func() (*music.ArtistPage, error) { return answered(lib.src.Artist(r.id)) })
			if err != nil {
				return nil, nil, err
			}
			got = page.Tracks
		case "show":
			page, err := ask(c, lib, func() (*music.ShowPage, error) { return answered(lib.src.Show(r.id, 0)) })
			if err != nil {
				return nil, nil, err
			}
			got = page.Episodes
		case "station":
			return nil, nil, errors.New("a station plays by itself: give play its ref alone")
		}
		for i := range got {
			if got[i].Source == "" {
				got[i].Source = lib.id
			}
		}
		if one != nil && one != lib {
			mixed = true
		}
		one = lib
		out = append(out, got...)
		if len(out) >= maxTracks {
			out = out[:maxTracks]
			break
		}
	}
	c.main(func() { c.a.remember(out) })
	if mixed {
		one = nil
	}
	return out, one, nil
}

// lib finds a source by its ID or name, or the one open for "". Main thread.
func (a *app) agentLib(id string) (*library, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return a.library, nil
	}
	for _, lib := range a.libs {
		if lib.id == id || strings.EqualFold(lib.id, id) || strings.EqualFold(lib.name(), id) || strings.EqualFold(lib.src.Info().Name, id) {
			return lib, nil
		}
	}
	var ids []string
	for _, lib := range a.libs {
		ids = append(ids, lib.id)
	}
	return nil, fmt.Errorf("no source %q is on in MyGo Music; there are: %s", id, strings.Join(ids, ", "))
}

func (c *agentCall) lib(id string) (lib *library, err error) {
	if e := c.main(func() { lib, err = c.a.agentLib(id) }); e != nil {
		return nil, e
	}
	return lib, err
}

// able checks that a source does what, and has whom it needs signed in.
func (c *agentCall) able(lib *library, what, does string) error {
	var err error
	c.main(func() {
		switch {
		case !lib.can(what):
			err = fmt.Errorf("%s can't %s", lib.name(), does)
		case lib.signedOut():
			err = sourceError(lib, music.ErrSignIn)
		}
	})
	return err
}

// searchable are the sources to search: the one named, or all that can, the
// one open first.
func (c *agentCall) searchable(source string) ([]*library, error) {
	var libs []*library
	var err error
	c.main(func() {
		if strings.TrimSpace(source) != "" {
			var lib *library
			if lib, err = c.a.agentLib(source); err != nil {
				return
			}
			if !lib.can("search") {
				err = fmt.Errorf("%s can't search", lib.name())
				return
			}
			libs = []*library{lib}
			return
		}
		if c.a.library.can("search") {
			libs = append(libs, c.a.library)
		}
		for _, lib := range c.a.libs {
			if lib != c.a.library && lib.can("search") {
				libs = append(libs, lib)
			}
		}
		if len(libs) == 0 {
			err = errors.New("no source in MyGo Music can search")
		}
	})
	return libs, err
}

// What tools answer

type trackOut struct {
	Ref         string `json:"ref"`
	Title       string `json:"title"`
	Artists     string `json:"artists,omitempty"`
	Album       string `json:"album,omitempty"`
	Duration    string `json:"duration,omitempty"`
	Published   string `json:"published,omitempty"`
	Episode     bool   `json:"episode,omitempty"`
	Unavailable bool   `json:"unavailable,omitempty"`
}

func trackInfo(t music.Track) trackOut {
	out := trackOut{
		Ref: trackRef(&t), Title: t.Name, Artists: t.ArtistNames(), Album: t.Album.Name,
		Published: t.Published, Episode: t.ShowID != "", Unavailable: t.Unavailable,
	}
	if t.Duration > 0 {
		out.Duration = clock(t.Length())
	}
	return out
}

func trackInfos(tracks []music.Track, limit int) []trackOut {
	out := make([]trackOut, 0, min(len(tracks), limit))
	for _, t := range tracks[:min(len(tracks), limit)] {
		out = append(out, trackInfo(t))
	}
	return out
}

type albumOut struct {
	Ref      string `json:"ref"`
	Name     string `json:"name"`
	Artists  string `json:"artists,omitempty"`
	Released string `json:"released,omitempty"`
}

func albumInfo(source string, al music.Album) albumOut {
	names := make([]string, len(al.Artists))
	for i, ar := range al.Artists {
		names[i] = ar.Name
	}
	return albumOut{Ref: ref{"album", source, al.ID}.String(), Name: al.Name, Artists: strings.Join(names, ", "), Released: al.Released}
}

type artistOut struct {
	Ref       string `json:"ref"`
	Name      string `json:"name"`
	Following bool   `json:"following,omitempty"`
}

func artistInfo(source string, ar music.Artist) artistOut {
	return artistOut{Ref: ref{"artist", source, ar.ID}.String(), Name: ar.Name, Following: ar.Following}
}

type playlistOut struct {
	Ref         string `json:"ref"`
	Name        string `json:"name"`
	Owner       string `json:"owner,omitempty"`
	Songs       int    `json:"songs,omitempty"`
	Description string `json:"description,omitempty"`
	// Yours says it's the user's own, to edit; Fixed that its source keeps it,
	// as their liked songs.
	Yours bool `json:"yours,omitempty"`
	Fixed bool `json:"fixed,omitempty"`
}

func playlistInfo(source string, pl music.Playlist) playlistOut {
	n := pl.TrackCount
	if n == 0 {
		n = len(pl.Tracks)
	}
	return playlistOut{
		Ref: ref{"playlist", source, pl.ID}.String(), Name: pl.Name, Owner: pl.Owner, Songs: n,
		Description: brief(pl.Description), Yours: pl.Mine, Fixed: pl.Fixed,
	}
}

type showOut struct {
	Ref         string `json:"ref"`
	Name        string `json:"name"`
	Publisher   string `json:"publisher,omitempty"`
	Episodes    int    `json:"episodes,omitempty"`
	Description string `json:"description,omitempty"`
	Subscribed  bool   `json:"subscribed,omitempty"`
}

func showInfo(source string, sh music.Show) showOut {
	return showOut{
		Ref: ref{"show", source, sh.ID}.String(), Name: sh.Name, Publisher: sh.Publisher,
		Episodes: sh.EpisodeCount, Description: brief(sh.Description), Subscribed: sh.Subscribed,
	}
}

type stationOut struct {
	Ref         string `json:"ref"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

func stationInfo(source string, st music.Station) stationOut {
	return stationOut{Ref: ref{"station", source, st.ID}.String(), Name: st.Name, Description: brief(st.Description)}
}

// doneOut is what a call did, and what plays after.
type doneOut struct {
	Done       string `json:"done"`
	NowPlaying nowOut `json:"nowPlaying"`
}

// brief cuts a description to a line or two.
func brief(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > 160 {
		return string(r[:159]) + "…"
	}
	return s
}

// get_now_playing

type nowOut struct {
	State           string     `json:"state"` // playing, paused, loading or stopped
	Track           *trackOut  `json:"track,omitempty"`
	Source          string     `json:"source,omitempty"`
	Progress        string     `json:"progress,omitempty"`
	PositionSeconds *int       `json:"positionSeconds,omitempty"`
	DurationSeconds int        `json:"durationSeconds,omitempty"`
	Liked           *bool      `json:"liked,omitempty"`
	Lyric           string     `json:"lyric,omitempty"`
	NextLyric       string     `json:"nextLyric,omitempty"`
	Station         string     `json:"station,omitempty"`
	Problem         string     `json:"problem,omitempty"`
	Volume          int        `json:"volume"`
	Shuffle         bool       `json:"shuffle"`
	Repeat          string     `json:"repeat"`
	UpNext          []trackOut `json:"upNext,omitempty"`
}

var repeatNames = map[player.RepeatMode]string{player.RepeatOff: "off", player.RepeatAll: "all", player.RepeatOne: "one"}

// agentNow is what plays, as an agent hears it. Main thread.
func (a *app) agentNow() nowOut {
	pl := a.pl
	out := nowOut{Volume: int(math.Round(a.volume.Peek() * 100)), Shuffle: pl.Shuffle(), Repeat: repeatNames[pl.Repeat()]}
	tr := pl.Current()
	if tr == nil {
		out.State = "stopped"
		return out
	}
	switch {
	case pl.Loading():
		out.State = "loading"
	case pl.Playing():
		out.State = "playing"
	default:
		out.State = "paused"
	}
	info := trackInfo(*tr)
	out.Track = &info
	lib := a.trackLib(tr)
	out.Source = lib.name()
	if liked, ok := lib.liked[tr.ID]; ok && lib.canLike(tr) {
		out.Liked = &liked
	}
	pos, dur := pl.Position(), pl.Duration()
	secs := int(pos / time.Second)
	out.PositionSeconds, out.DurationSeconds = &secs, int(dur/time.Second)
	out.Progress = clock(pos) + " / " + clock(dur)
	if lines, _ := pl.Lyrics(); len(lines) > 0 {
		// Who wrote the words isn't what's sung.
		sung := func(i int) bool { return strings.TrimSpace(lines[i].Text) != "" && !lyrics.IsCredit(lines[i].Text) }
		i := lyrics.Index(lines, pos)
		if i >= 0 && sung(i) {
			out.Lyric = lines[i].Text
		}
		for k := max(i+1, 0); k < len(lines); k++ {
			if sung(k) {
				out.NextLyric = lines[k].Text
				break
			}
		}
	}
	if r := pl.Radio(); r != "" {
		out.Station = radioLabel(r)
	}
	out.Problem = pl.Err()
	up := a.upcoming(3)
	a.remember(append(up, *tr))
	out.UpNext = trackInfos(up, 3)
	return out
}

// upcoming are the next n songs of the queue. Main thread.
func (a *app) upcoming(n int) []music.Track {
	order, at := a.pl.PlayOrder()
	q := a.pl.Queue()
	var out []music.Track
	for k := at + 1; k < len(order) && len(out) < n; k++ {
		out = append(out, q[order[k]])
	}
	return out
}

func (c *agentCall) now() (out nowOut, err error) {
	err = c.main(func() { out = c.a.agentNow() })
	return out, err
}

// settled is what plays once what's on its way loaded, or after a while.
func (c *agentCall) settled() (nowOut, error) {
	deadline := time.Now().Add(agentSettle)
	for {
		var out nowOut
		busy := false
		if err := c.main(func() {
			out = c.a.agentNow()
			busy = c.a.pl.Loading() || c.a.radioStarting.Peek() != ""
		}); err != nil {
			return out, err
		}
		if !busy || !time.Now().Before(deadline) {
			return out, nil
		}
		select {
		case <-c.ctx.Done():
			return out, c.ctx.Err()
		case <-time.After(150 * time.Millisecond):
		}
	}
}

func (c *agentCall) getNowPlaying(json.RawMessage) (any, error) {
	out, err := c.now()
	if err != nil {
		return nil, err
	}
	if out.State == "stopped" {
		return struct {
			State  string `json:"state"`
			Note   string `json:"note"`
			Volume int    `json:"volume"`
		}{"stopped", "Nothing is playing. Use search and play to put something on.", out.Volume}, nil
	}
	return out, nil
}

// control_playback

func (c *agentCall) controlPlayback(args json.RawMessage) (any, error) {
	var p struct {
		Action  string   `json:"action"`
		Seek    *float64 `json:"seek"`
		Volume  *float64 `json:"volume"`
		Shuffle *bool    `json:"shuffle"`
		Repeat  string   `json:"repeat"`
	}
	if err := decode(args, &p); err != nil {
		return nil, err
	}
	want := player.RepeatOff
	switch p.Repeat {
	case "", "off":
	case "all":
		want = player.RepeatAll
	case "one":
		want = player.RepeatOne
	default:
		return nil, fmt.Errorf("repeat is off, all or one, not %q", p.Repeat)
	}
	if p.Action == "" && p.Seek == nil && p.Volume == nil && p.Shuffle == nil && p.Repeat == "" {
		return nil, errors.New("give an action, seek, volume, shuffle or repeat")
	}
	var err error
	var did []string
	skipped := false
	e := c.main(func() {
		a, pl := c.a, c.a.pl
		order, _ := pl.PlayOrder()
		empty := pl.Current() == nil && len(order) == 0
		tr := pl.Current()
		switch p.Action {
		case "":
		case "play", "pause", "toggle":
			if empty {
				err = errors.New("nothing is queued: use play to put something on")
				return
			}
			if p.Action == "toggle" || pl.Playing() != (p.Action == "play") {
				pl.TogglePlay()
			}
			if pl.Playing() {
				did = append(did, T("Played"))
			} else {
				did = append(did, T("Paused"))
			}
		case "next", "previous":
			if len(order) == 0 {
				err = errors.New("nothing is queued")
				return
			}
			if p.Action == "next" {
				pl.Next()
				did = append(did, T("Skipped to the next song"))
			} else {
				pl.Prev()
				did = append(did, T("Went back a song"))
			}
			skipped = true
		default:
			err = fmt.Errorf("action is play, pause, toggle, next or previous, not %q", p.Action)
			return
		}
		if p.Seek != nil {
			if tr == nil {
				err = errors.New("nothing is playing to seek in")
				return
			}
			to := time.Duration(max(*p.Seek, 0) * float64(time.Second))
			if d := pl.Duration(); d > 0 {
				to = min(to, d-time.Second)
			}
			pl.Seek(to)
			did = append(did, Tf("Went to %s", clock(to)))
		}
		if p.Volume != nil {
			v := min(max(*p.Volume, 0), 100) / 100
			a.volume.Set(v)
			pl.SetVolume(v)
			did = append(did, Tf("Set the volume to %d%%", int(math.Round(v*100))))
		}
		if p.Shuffle != nil && pl.Shuffle() != *p.Shuffle {
			pl.ToggleShuffle()
			if *p.Shuffle {
				did = append(did, T("Turned shuffle on"))
			} else {
				did = append(did, T("Turned shuffle off"))
			}
		}
		if p.Repeat != "" && pl.Repeat() != want {
			for pl.Repeat() != want {
				pl.CycleRepeat()
			}
			did = append(did, T("Changed repeat"))
		}
		if len(did) > 0 {
			c.did(strings.Join(did, T(", ")))
		}
	})
	if e != nil {
		return nil, e
	}
	if err != nil {
		return nil, err
	}
	if skipped {
		return c.settled()
	}
	return c.now()
}

// search

func (c *agentCall) search(args json.RawMessage) (any, error) {
	var p struct {
		Query  string `json:"query"`
		Type   string `json:"type"`
		Source string `json:"source"`
		Limit  int    `json:"limit"`
	}
	if err := decode(args, &p); err != nil {
		return nil, err
	}
	p.Query = strings.TrimSpace(p.Query)
	if p.Query == "" {
		return nil, errors.New("query is empty")
	}
	kind := music.SearchKind(p.Type)
	switch kind {
	case "":
		kind = music.SearchTracks
	case music.SearchTracks, music.SearchAlbums, music.SearchArtists, music.SearchPlaylists, music.SearchShows:
	default:
		return nil, fmt.Errorf("type is tracks, albums, artists, playlists or shows, not %q", p.Type)
	}
	limit := p.Limit
	if limit <= 0 {
		limit = 10
	}
	limit = min(limit, 50)
	libs, err := c.searchable(p.Source)
	if err != nil {
		return nil, err
	}
	type found struct {
		Source  string `json:"source"`
		Name    string `json:"name"`
		Results []any  `json:"results"`
		More    bool   `json:"more,omitempty"`
		Error   string `json:"error,omitempty"`
	}
	sc := c
	if len(libs) > 1 {
		sc = &agentCall{a: c.a, ctx: c.ctx, who: c.who, wait: searchAllWait}
	}
	all := make([]found, len(libs))
	var tracks [][]music.Track
	tracks = make([][]music.Track, len(libs))
	done := make(chan struct{}, len(libs))
	for i, lib := range libs {
		all[i] = found{Source: lib.id, Name: lib.name(), Results: []any{}}
		go func() {
			defer func() { done <- struct{}{} }()
			res, err := sc.searchAt(lib, p.Query, kind, limit)
			if err != nil {
				all[i].Error = err.Error()
				return
			}
			all[i].More = res.More
			tracks[i] = res.Tracks
			for _, t := range res.Tracks {
				all[i].Results = append(all[i].Results, trackInfo(t))
			}
			for _, al := range res.Albums {
				all[i].Results = append(all[i].Results, albumInfo(lib.id, al))
			}
			for _, ar := range res.Artists {
				all[i].Results = append(all[i].Results, artistInfo(lib.id, ar))
			}
			for _, pl := range res.Playlists {
				// Whose a playlist found is, its source may not say right.
				info := playlistInfo(lib.id, pl)
				info.Yours, info.Fixed = false, false
				all[i].Results = append(all[i].Results, info)
			}
			for _, sh := range res.Shows {
				all[i].Results = append(all[i].Results, showInfo(lib.id, sh))
			}
		}()
	}
	for range libs {
		<-done
	}
	c.main(func() {
		for _, list := range tracks {
			c.a.remember(list)
		}
	})
	if len(all) == 1 && all[0].Error != "" {
		return nil, errors.New(all[0].Error)
	}
	// Sources that found nothing are only named.
	var some []found
	var none []string
	for _, f := range all {
		if len(f.Results) > 0 || f.Error != "" {
			some = append(some, f)
		} else {
			none = append(none, f.Name)
		}
	}
	if len(some) == 0 {
		return fmt.Sprintf("Nothing found for %q in %s.", p.Query, strings.Join(none, ", ")), nil
	}
	return struct {
		Query        string           `json:"query"`
		Type         music.SearchKind `json:"type"`
		Sources      []found          `json:"sources"`
		NothingFound []string         `json:"nothingFoundIn,omitempty"`
	}{p.Query, kind, some, none}, nil
}

// searchAt searches a source for up to limit results, a few pages at most.
func (c *agentCall) searchAt(lib *library, query string, kind music.SearchKind, limit int) (*music.SearchResult, error) {
	var all music.SearchResult
	for page := 0; page < 3 && all.Len() < limit; page++ {
		offset := all.Len()
		res, err := ask(c, lib, func() (*music.SearchResult, error) { return answered(lib.src.Search(query, kind, offset)) })
		if err != nil {
			if page > 0 {
				break
			}
			return nil, err
		}
		for i := range res.Tracks {
			if res.Tracks[i].Source == "" {
				res.Tracks[i].Source = lib.id
			}
		}
		all.Tracks = append(all.Tracks, res.Tracks...)
		all.Albums = append(all.Albums, res.Albums...)
		all.Artists = append(all.Artists, res.Artists...)
		all.Playlists = append(all.Playlists, res.Playlists...)
		all.Shows = append(all.Shows, res.Shows...)
		all.More = res.More
		if !res.More || res.Len() == 0 {
			break
		}
	}
	cut := func(n int) int { return min(n, limit) }
	if all.Len() > limit {
		all.More = true
	}
	all.Tracks = all.Tracks[:cut(len(all.Tracks))]
	all.Albums = all.Albums[:cut(len(all.Albums))]
	all.Artists = all.Artists[:cut(len(all.Artists))]
	all.Playlists = all.Playlists[:cut(len(all.Playlists))]
	all.Shows = all.Shows[:cut(len(all.Shows))]
	return &all, nil
}

// play

func (c *agentCall) play(args json.RawMessage) (any, error) {
	var p struct {
		Refs    []string `json:"refs"`
		Query   string   `json:"query"`
		Source  string   `json:"source"`
		Mode    string   `json:"mode"`
		Shuffle bool     `json:"shuffle"`
	}
	if err := decode(args, &p); err != nil {
		return nil, err
	}
	switch p.Mode {
	case "":
		p.Mode = "now"
	case "now", "next", "last":
	default:
		return nil, fmt.Errorf("mode is now, next or last, not %q", p.Mode)
	}
	p.Query = strings.TrimSpace(p.Query)
	if len(p.Refs) == 0 && p.Query == "" {
		return nil, errors.New("give refs to play, or a query")
	}

	var tracks []music.Track
	picked := false // one song the agent chose, which stays if it can't play
	if len(p.Refs) == 0 {
		t, err := c.topTrack(p.Query, p.Source)
		if err != nil {
			return nil, err
		}
		tracks, picked = []music.Track{t}, true
	} else {
		if len(p.Refs) == 1 {
			if r, lib, err := c.ref(p.Refs[0]); err == nil && r.kind == "station" {
				if p.Mode != "now" {
					return nil, errors.New("a station plays by itself, now: its mode can only be now")
				}
				return c.playStation(lib, r.id)
			}
		}
		var err error
		if tracks, _, err = c.tracks(p.Refs); err != nil {
			return nil, err
		}
		picked = len(tracks) == 1 && len(p.Refs) == 1 && strings.HasPrefix(strings.TrimSpace(p.Refs[0]), "track:")
	}
	if !picked {
		tracks = playable(tracks)
	}
	if len(tracks) == 0 {
		return nil, errors.New("there's nothing there that can be played")
	}

	first := tracks[0]
	var done string
	err := c.main(func() {
		pl := c.a.pl
		order, _ := pl.PlayOrder()
		mode := p.Mode
		if mode != "now" && len(order) == 0 {
			mode = "now"
		}
		switch mode {
		case "now":
			switch {
			case p.Shuffle:
				pl.PlayShuffled(tracks)
			case picked:
				pl.PlayTrack(tracks, 0)
			default:
				pl.PlayQueue(tracks, 0)
			}
			if cur := pl.Current(); cur != nil {
				first = *cur
			}
			c.did(Tf("Played “%s”", first.Name))
			done = fmt.Sprintf("Playing %q", first.Name)
			if len(tracks) > 1 {
				done += fmt.Sprintf(", then %d more", len(tracks)-1)
			}
		case "next":
			pl.PlayNext(tracks)
			c.did(Tf("Put “%s” next", first.Name))
			done = fmt.Sprintf("Put %s after the song playing", songCount(tracks))
		case "last":
			pl.Enqueue(tracks)
			c.did(Tf("Queued “%s”", first.Name))
			done = fmt.Sprintf("Added %s to the end of the queue", songCount(tracks))
		}
	})
	if err != nil {
		return nil, err
	}
	now, err := c.settled()
	if err != nil {
		return nil, err
	}
	return doneOut{done, now}, nil
}

// songCount says how many songs, or which one for one.
func songCount(tracks []music.Track) string {
	if len(tracks) == 1 {
		return fmt.Sprintf("%q", tracks[0].Name)
	}
	return fmt.Sprintf("%d songs", len(tracks))
}

// topTrack is the song a search finds first, the source named or the one open
// first, then the others.
func (c *agentCall) topTrack(query, source string) (music.Track, error) {
	libs, err := c.searchable(source)
	if err != nil {
		return music.Track{}, err
	}
	var errs []string
	for _, lib := range libs {
		res, err := ask(c, lib, func() (*music.SearchResult, error) { return answered(lib.src.Search(query, music.SearchTracks, 0)) })
		if err != nil {
			errs = append(errs, err.Error())
			continue
		}
		if ok := playable(res.Tracks); len(ok) > 0 {
			t := ok[0]
			if t.Source == "" {
				t.Source = lib.id
			}
			c.main(func() { c.a.remember([]music.Track{t}) })
			return t, nil
		}
	}
	if len(errs) > 0 {
		return music.Track{}, fmt.Errorf("found no song for %q (%s)", query, strings.Join(errs, "; "))
	}
	return music.Track{}, fmt.Errorf("found no song for %q", query)
}

// playStation starts a station of lib's.
func (c *agentCall) playStation(lib *library, id string) (any, error) {
	if err := c.able(lib, "stationNext", "play stations"); err != nil {
		return nil, err
	}
	var st *music.Station
	c.main(func() {
		if i := slices.IndexFunc(lib.stations, func(s music.Station) bool { return s.ID == id }); i >= 0 {
			s := lib.stations[i]
			st = &s
		}
	})
	if st == nil {
		list, err := ask(c, lib, lib.src.Stations)
		if err != nil {
			return nil, err
		}
		i := slices.IndexFunc(list, func(s music.Station) bool { return s.ID == id })
		if i < 0 {
			return nil, fmt.Errorf("%s has no station %s", lib.name(), id)
		}
		st = &list[i]
	}
	c.main(func() {
		c.a.playStation(lib, st)
		c.did(Tf("Played %s", st.Name))
	})
	now, err := c.settled()
	if err != nil {
		return nil, err
	}
	return doneOut{fmt.Sprintf("Playing the station %q", st.Name), now}, nil
}

// get_queue and edit_queue

type queuedOut struct {
	Position int `json:"position"`
	trackOut
	Playing bool `json:"playing,omitempty"`
}

type queueOut struct {
	Total   int         `json:"total"`
	Playing int         `json:"playing,omitempty"` // the position of the song playing
	Station string      `json:"station,omitempty"`
	Songs   []queuedOut `json:"songs"`
	More    int         `json:"more,omitempty"` // songs after those listed
	Note    string      `json:"note,omitempty"`
}

// agentQueue is the queue around the song playing. Main thread.
func (a *app) agentQueue(limit int) queueOut {
	pl := a.pl
	order, at := pl.PlayOrder()
	q := pl.Queue()
	if at < 0 || len(order) == 0 {
		return queueOut{Songs: []queuedOut{}, Note: "The queue is empty."}
	}
	from, to := max(0, at-2), min(len(order), at+1+limit)
	songs := make([]queuedOut, 0, to-from)
	var seen []music.Track
	for k := from; k < to; k++ {
		t := q[order[k]]
		seen = append(seen, t)
		songs = append(songs, queuedOut{Position: k + 1, trackOut: trackInfo(t), Playing: k == at})
	}
	a.remember(seen)
	out := queueOut{Total: len(order), Playing: at + 1, Songs: songs, More: len(order) - to}
	if r := pl.Radio(); r != "" {
		out.Station = radioLabel(r)
	}
	return out
}

func (c *agentCall) getQueue(args json.RawMessage) (any, error) {
	var p struct {
		Limit int `json:"limit"`
	}
	if err := decode(args, &p); err != nil {
		return nil, err
	}
	if p.Limit <= 0 {
		p.Limit = 20
	}
	var out queueOut
	err := c.main(func() { out = c.a.agentQueue(min(p.Limit, 200)) })
	return out, err
}

func (c *agentCall) editQueue(args json.RawMessage) (any, error) {
	var p struct {
		Action    string `json:"action"`
		Positions []int  `json:"positions"`
	}
	if err := decode(args, &p); err != nil {
		return nil, err
	}
	var err error
	var done string
	jumped := false
	e := c.main(func() {
		pl := c.a.pl
		order, at := pl.PlayOrder()
		if len(order) == 0 {
			err = errors.New("the queue is empty")
			return
		}
		switch p.Action {
		case "jump":
			if len(p.Positions) != 1 {
				err = errors.New("jump takes one position")
				return
			}
			k := p.Positions[0] - 1
			if k < 0 || k >= len(order) {
				err = fmt.Errorf("the queue has positions 1 to %d", len(order))
				return
			}
			t := pl.Queue()[order[k]]
			pl.Jump(order[k])
			jumped = true
			done = fmt.Sprintf("Jumped to %q", t.Name)
			c.did(Tf("Played “%s”", t.Name))
		case "remove":
			var places []int
			kept := false
			for _, pos := range p.Positions {
				switch k := pos - 1; {
				case k == at:
					kept = true
				case k >= 0 && k < len(order):
					places = append(places, k)
				}
			}
			if len(places) == 0 {
				err = errors.New("no song to remove at those positions; the song playing stays")
				return
			}
			pl.Remove(places)
			done = fmt.Sprintf("Removed %d songs from the queue", len(places))
			if kept {
				done += "; the song playing stays"
			}
			c.did(T("Changed the queue"))
		case "clear":
			n := len(order) - at - 1
			pl.ClearUpcoming()
			done = fmt.Sprintf("Cleared %d songs after the one playing", n)
			c.did(T("Cleared the queue"))
		default:
			err = fmt.Errorf("action is jump, remove or clear, not %q", p.Action)
		}
	})
	if e != nil {
		return nil, e
	}
	if err != nil {
		return nil, err
	}
	if jumped {
		now, err := c.settled()
		if err != nil {
			return nil, err
		}
		return doneOut{done, now}, nil
	}
	var queue queueOut
	if err := c.main(func() { queue = c.a.agentQueue(10) }); err != nil {
		return nil, err
	}
	return struct {
		Done  string   `json:"done"`
		Queue queueOut `json:"queue"`
	}{done, queue}, nil
}

// get_lyrics

func (c *agentCall) getLyrics(args json.RawMessage) (any, error) {
	var p struct {
		Ref string `json:"ref"`
	}
	if err := decode(args, &p); err != nil {
		return nil, err
	}
	tr, lib, err := c.track(p.Ref)
	if err != nil {
		return nil, err
	}
	var lines []lyrics.Line
	loaded, current := false, false
	pos := time.Duration(-1)
	c.main(func() {
		if cur := c.a.pl.Current(); cur != nil && sameTrack(cur, &tr) {
			current = true
			lines, loaded = c.a.pl.Lyrics()
			pos = c.a.pl.Position()
		}
	})
	if !loaded {
		if !lib.can("lyrics") {
			return fmt.Sprintf("%s has no lyrics for songs.", lib.name()), nil
		}
		l, err := ask(c, lib, func() (*music.Lyrics, error) { return lib.src.Lyrics(tr.ID) })
		if err != nil {
			return nil, err
		}
		if l != nil {
			lines = lyrics.FromSource(l)
		}
	}
	title := fmt.Sprintf("%q", tr.Name)
	if by := tr.ArtistNames(); by != "" {
		title += " by " + by
	}
	if len(lines) == 0 {
		return "No lyrics for " + title + ".", nil
	}
	at := -1
	if current {
		at = lyrics.Index(lines, pos)
	}
	var b strings.Builder
	b.WriteString("Lyrics of " + title + ":\n")
	for i, l := range lines {
		text := strings.TrimSpace(l.Text)
		if text == "" {
			continue
		}
		mark := "  "
		if i == at {
			mark = "▶ "
		}
		fmt.Fprintf(&b, "%s[%s] %s", mark, clock(l.At), text)
		if tl := strings.TrimSpace(l.Translation); tl != "" {
			b.WriteString(" / " + tl)
		}
		b.WriteByte('\n')
	}
	return strings.TrimRight(b.String(), "\n"), nil
}

// like

func (c *agentCall) like(args json.RawMessage) (any, error) {
	var p struct {
		Ref   string `json:"ref"`
		Liked *bool  `json:"liked"`
	}
	if err := decode(args, &p); err != nil {
		return nil, err
	}
	on := p.Liked == nil || *p.Liked
	tr, lib, err := c.track(p.Ref)
	if err != nil {
		return nil, err
	}
	var can, out bool
	c.main(func() { can, out = lib.canLike(&tr), lib.signedOut() })
	switch {
	case !can:
		return nil, fmt.Errorf("%s can't like that", lib.name())
	case out:
		return nil, sourceError(lib, music.ErrSignIn)
	}
	send := lib.src.Like
	if tr.ShowID != "" {
		send = lib.src.LikeEpisode
	}
	if err := do(c, lib, func() error { return send(tr.ID, on) }); err != nil {
		return nil, err
	}
	c.main(func() {
		if lib.liked == nil {
			lib.liked = map[string]bool{}
		}
		lib.liked[tr.ID] = on
		bump(lib.likedRev)
		c.a.likedChanged(lib, tr, on)
		if on {
			c.did(Tf("Liked “%s”", tr.Name))
		} else {
			c.did(Tf("Unliked “%s”", tr.Name))
		}
	})
	if on {
		return fmt.Sprintf("Liked %q.", tr.Name), nil
	}
	return fmt.Sprintf("Unliked %q.", tr.Name), nil
}

// get_library

func (c *agentCall) getLibrary(args json.RawMessage) (any, error) {
	var p struct {
		Section string `json:"section"`
		Source  string `json:"source"`
		Offset  int    `json:"offset"`
		Limit   int    `json:"limit"`
	}
	if err := decode(args, &p); err != nil {
		return nil, err
	}
	if p.Limit <= 0 {
		p.Limit = 50
	}
	limit, offset := min(p.Limit, 200), max(p.Offset, 0)
	need := map[string]string{"playlists": "playlists", "liked": "liked", "albums": "savedAlbums", "stations": "stations", "shows": "shows", "recent": "recent"}[p.Section]
	lib, err := c.lib(p.Source)
	if err != nil {
		return nil, err
	}
	// The others that have the section, and without a source named, the
	// first of them, if the one open has none.
	var others []string
	c.main(func() {
		for _, l := range c.a.libs {
			if l != lib && l.can(need) {
				others = append(others, l.id)
			}
		}
		if strings.TrimSpace(p.Source) == "" && !lib.can(need) && len(others) > 0 {
			lib, _ = c.a.agentLib(others[0])
			others = others[1:]
		}
	})
	var items []any
	more := false
	switch p.Section {
	case "playlists":
		if err := c.able(lib, "playlists", "list playlists"); err != nil {
			return nil, err
		}
		lists, err := ask(c, lib, lib.src.Playlists)
		if err != nil {
			return nil, err
		}
		for _, pl := range lists[:min(len(lists), limit)] {
			items = append(items, playlistInfo(lib.id, pl))
		}
		more = len(lists) > limit
	case "liked":
		if err := c.able(lib, "liked", "list liked songs"); err != nil {
			return nil, err
		}
		tracks, more1, err := window(c, lib, offset, limit, func(at int) ([]music.Track, bool, error) {
			page, err := answered(lib.src.Liked(at))
			if err != nil {
				return nil, false, err
			}
			return page.Tracks, page.More, nil
		})
		if err != nil {
			return nil, err
		}
		more = more1
		for i := range tracks {
			if tracks[i].Source == "" {
				tracks[i].Source = lib.id
			}
		}
		c.main(func() { c.a.remember(tracks) })
		for _, t := range tracks {
			items = append(items, trackInfo(t))
		}
	case "albums":
		if err := c.able(lib, "savedAlbums", "list saved albums"); err != nil {
			return nil, err
		}
		albums, more2, err := window(c, lib, offset, limit, func(at int) ([]music.Album, bool, error) {
			list, err := answered(lib.src.SavedAlbums(at))
			if err != nil {
				return nil, false, err
			}
			return list.Albums, list.More, nil
		})
		if err != nil {
			return nil, err
		}
		for _, al := range albums {
			items = append(items, albumInfo(lib.id, al))
		}
		more = more2
	case "stations":
		if err := c.able(lib, "stations", "list stations"); err != nil {
			return nil, err
		}
		list, err := ask(c, lib, lib.src.Stations)
		if err != nil {
			return nil, err
		}
		for _, st := range list[:min(len(list), limit)] {
			items = append(items, stationInfo(lib.id, st))
		}
		more = len(list) > limit
	case "shows":
		if err := c.able(lib, "shows", "list podcasts"); err != nil {
			return nil, err
		}
		list, err := ask(c, lib, lib.src.Shows)
		if err != nil {
			return nil, err
		}
		for _, sh := range list[:min(len(list), limit)] {
			items = append(items, showInfo(lib.id, sh))
		}
		more = len(list) > limit
	case "recent":
		if err := c.able(lib, "recent", "list songs played lately"); err != nil {
			return nil, err
		}
		list, err := ask(c, lib, lib.src.Recent)
		if err != nil {
			return nil, err
		}
		for i := range list {
			if list[i].Source == "" {
				list[i].Source = lib.id
			}
		}
		list = list[:min(len(list), limit)]
		c.main(func() { c.a.remember(list) })
		for _, t := range list {
			items = append(items, trackInfo(t))
		}
	default:
		return nil, fmt.Errorf("section is playlists, liked, albums, stations, shows or recent, not %q", p.Section)
	}
	out := struct {
		Source  string `json:"source"`
		Section string `json:"section"`
		Items   []any  `json:"items"`
		More    bool   `json:"more,omitempty"`
		Note    string `json:"note,omitempty"`
	}{lib.id, p.Section, items, more, ""}
	if items == nil {
		out.Items = []any{}
		if len(others) > 0 {
			out.Note = "Nothing here at " + lib.id + "; other sources have " + p.Section + ": " + strings.Join(others, ", ")
		}
	}
	return out, nil
}

// maxPages is how many pages window reads at most.
const maxPages = 100

// window is what a source lists from offset, limit of it, and whether there's
// more after: read a page at a time from the start, as a source may answer
// all it has at once, ignoring offset, and say no more after it.
func window[T any](c *agentCall, lib *library, offset, limit int, page func(at int) ([]T, bool, error)) ([]T, bool, error) {
	var all []T
	more := false
	for n := 0; n < maxPages && len(all) < offset+limit; n++ {
		at := len(all)
		type got struct {
			items []T
			more  bool
		}
		g, err := ask(c, lib, func() (got, error) {
			items, more, err := page(at)
			return got{items, more}, err
		})
		if err != nil {
			return nil, false, err
		}
		all = append(all, g.items...)
		if more = g.more && len(g.items) > 0; !more {
			break
		}
	}
	from, to := min(offset, len(all)), min(offset+limit, len(all))
	return all[from:to], more || len(all) > to, nil
}

// get_details

func (c *agentCall) getDetails(args json.RawMessage) (any, error) {
	var p struct {
		Ref   string `json:"ref"`
		Limit int    `json:"limit"`
	}
	if err := decode(args, &p); err != nil {
		return nil, err
	}
	if p.Limit <= 0 {
		p.Limit = 100
	}
	limit := min(p.Limit, 500)
	r, lib, err := c.ref(p.Ref)
	if err != nil {
		return nil, err
	}
	stamp := func(tracks []music.Track) []music.Track {
		for i := range tracks {
			if tracks[i].Source == "" {
				tracks[i].Source = lib.id
			}
		}
		c.main(func() { c.a.remember(tracks) })
		return tracks
	}
	switch r.kind {
	case "track":
		tr, _, err := c.track(p.Ref)
		if err != nil {
			return nil, err
		}
		out := struct {
			Track       trackOut    `json:"track"`
			Album       *albumOut   `json:"album,omitempty"`
			Artists     []artistOut `json:"artists,omitempty"`
			Description string      `json:"description,omitempty"`
		}{Track: trackInfo(tr), Description: tr.Description}
		if tr.Album.ID != "" {
			al := albumInfo(lib.id, tr.Album)
			out.Album = &al
		}
		for _, ar := range tr.Artists {
			if ar.ID != "" {
				out.Artists = append(out.Artists, artistInfo(lib.id, ar))
			}
		}
		return out, nil
	case "album":
		page, err := ask(c, lib, func() (*music.AlbumPage, error) { return answered(lib.src.Album(r.id)) })
		if err != nil {
			return nil, err
		}
		tracks := stamp(page.Tracks)
		return struct {
			Album albumOut   `json:"album"`
			Total int        `json:"total"`
			Songs []trackOut `json:"songs"`
		}{albumInfo(lib.id, page.Album), len(tracks), trackInfos(tracks, limit)}, nil
	case "playlist":
		pl, err := ask(c, lib, func() (*music.Playlist, error) { return answered(lib.src.Playlist(r.id)) })
		if err != nil {
			return nil, err
		}
		tracks := stamp(pl.Tracks)
		return struct {
			Playlist playlistOut `json:"playlist"`
			Total    int         `json:"total"`
			Songs    []trackOut  `json:"songs"`
		}{playlistInfo(lib.id, *pl), len(tracks), trackInfos(tracks, limit)}, nil
	case "artist":
		page, err := ask(c, lib, func() (*music.ArtistPage, error) { return answered(lib.src.Artist(r.id)) })
		if err != nil {
			return nil, err
		}
		tracks := stamp(page.Tracks)
		albums := make([]albumOut, 0, len(page.Albums))
		for _, al := range page.Albums[:min(len(page.Albums), limit)] {
			albums = append(albums, albumInfo(lib.id, al))
		}
		return struct {
			Artist   artistOut  `json:"artist"`
			TopSongs []trackOut `json:"topSongs"`
			Albums   []albumOut `json:"albums"`
		}{artistInfo(lib.id, page.Artist), trackInfos(tracks, limit), albums}, nil
	case "show":
		page, err := ask(c, lib, func() (*music.ShowPage, error) { return answered(lib.src.Show(r.id, 0)) })
		if err != nil {
			return nil, err
		}
		eps := stamp(page.Episodes)
		return struct {
			Show     showOut    `json:"show"`
			Episodes []trackOut `json:"episodes"`
			More     bool       `json:"more,omitempty"`
		}{showInfo(lib.id, page.Show), trackInfos(eps, limit), page.More || len(eps) > limit}, nil
	}
	return nil, fmt.Errorf("a %s has no details: play it instead", r.kind)
}

// create_playlist and edit_playlist

func (c *agentCall) createPlaylist(args json.RawMessage) (any, error) {
	var p struct {
		Name   string   `json:"name"`
		Tracks []string `json:"tracks"`
		Source string   `json:"source"`
	}
	if err := decode(args, &p); err != nil {
		return nil, err
	}
	name := strings.TrimSpace(p.Name)
	if name == "" {
		return nil, errors.New("name is empty")
	}
	var tracks []music.Track
	var lib *library
	if len(p.Tracks) > 0 {
		var err error
		if tracks, lib, err = c.tracks(p.Tracks); err != nil {
			return nil, err
		}
		if lib == nil {
			return nil, errors.New("those songs are of several sources: a playlist holds the songs of one")
		}
		if p.Source != "" {
			named, err := c.lib(p.Source)
			if err != nil {
				return nil, err
			}
			if named != lib {
				return nil, fmt.Errorf("those songs are of %s, not %s: a playlist holds its own source's songs", lib.id, named.id)
			}
		}
	} else {
		var err error
		if lib, err = c.lib(p.Source); err != nil {
			return nil, err
		}
	}
	if err := c.able(lib, "createPlaylist", "make playlists"); err != nil {
		return nil, err
	}
	if len(tracks) > 0 {
		if err := c.able(lib, "addToPlaylist", "add songs to playlists"); err != nil {
			return nil, err
		}
	}
	pl, err := ask(c, lib, func() (*music.Playlist, error) { return answered(lib.src.CreatePlaylist(name)) })
	if err != nil {
		return nil, err
	}
	info := playlistInfo(lib.id, *pl)
	added := 0
	var addErr error
	if len(tracks) > 0 {
		ids := make([]string, len(tracks))
		for i, t := range tracks {
			ids[i] = t.ID
		}
		if addErr = do(c, lib, func() error { return lib.src.AddToPlaylist(pl.ID, ids) }); addErr == nil {
			added = len(ids)
		}
	}
	c.main(func() {
		c.a.loadMine(lib)
		c.did(Tf("Made the playlist “%s”", pl.Name))
	})
	info.Songs, info.Yours = added, true
	done := fmt.Sprintf("Made the playlist %q with %d songs", pl.Name, added)
	if addErr != nil {
		done = fmt.Sprintf("Made the playlist %q, but couldn't add its songs: %v", pl.Name, addErr)
	}
	return struct {
		Done     string      `json:"done"`
		Playlist playlistOut `json:"playlist"`
	}{done, info}, nil
}

func (c *agentCall) editPlaylist(args json.RawMessage) (any, error) {
	var p struct {
		Playlist string   `json:"playlist"`
		Add      []string `json:"add"`
		Remove   []string `json:"remove"`
		Name     string   `json:"name"`
	}
	if err := decode(args, &p); err != nil {
		return nil, err
	}
	name := strings.TrimSpace(p.Name)
	if len(p.Add) == 0 && len(p.Remove) == 0 && name == "" {
		return nil, errors.New("give songs to add or remove, or a name")
	}
	r, lib, err := c.ref(p.Playlist)
	if err != nil {
		return nil, err
	}
	if r.kind != "playlist" {
		return nil, fmt.Errorf("%s is a %s, not a playlist", p.Playlist, r.kind)
	}
	var fixed bool
	c.main(func() {
		i := slices.IndexFunc(lib.mine, func(pl music.Playlist) bool { return pl.ID == r.id })
		fixed = i >= 0 && lib.mine[i].Fixed
	})
	if fixed {
		return nil, fmt.Errorf("%s keeps that playlist itself, as the user's liked songs: use like instead", lib.name())
	}
	var did []string
	var errs []string
	if len(p.Add) > 0 {
		tracks, from, err := c.tracks(p.Add)
		switch {
		case err != nil:
			return nil, err
		case from != lib:
			return nil, fmt.Errorf("songs to add have to be of %s, the playlist's source", lib.id)
		}
		if err := c.able(lib, "addToPlaylist", "add songs to playlists"); err != nil {
			return nil, err
		}
		ids := make([]string, len(tracks))
		for i, t := range tracks {
			ids[i] = t.ID
		}
		if err := do(c, lib, func() error { return lib.src.AddToPlaylist(r.id, ids) }); err != nil {
			errs = append(errs, "adding: "+err.Error())
		} else {
			did = append(did, fmt.Sprintf("added %s", songCount(tracks)))
		}
	}
	if len(p.Remove) > 0 {
		if err := c.able(lib, "removeFromPlaylist", "remove songs from playlists"); err != nil {
			return nil, err
		}
		var ids []string
		for _, s := range p.Remove {
			tr, tlib, err := c.ref(s)
			if err != nil {
				return nil, err
			}
			if tr.kind != "track" || tlib != lib {
				return nil, fmt.Errorf("%s isn't a song of %s", s, lib.id)
			}
			ids = append(ids, tr.id)
		}
		if err := do(c, lib, func() error { return lib.src.RemoveFromPlaylist(r.id, ids) }); err != nil {
			errs = append(errs, "removing: "+err.Error())
		} else {
			did = append(did, fmt.Sprintf("removed %d songs", len(ids)))
		}
	}
	if name != "" {
		if err := c.able(lib, "renamePlaylist", "rename playlists"); err != nil {
			return nil, err
		}
		if err := do(c, lib, func() error { return lib.src.RenamePlaylist(r.id, name) }); err != nil {
			errs = append(errs, "renaming: "+err.Error())
		} else {
			did = append(did, fmt.Sprintf("renamed it %q", name))
		}
	}
	c.main(func() {
		if name != "" {
			lib.setPlaylistName(r.id, name)
		}
		c.a.playlistChanged(lib, r.id)
		if len(did) > 0 {
			c.did(T("Changed a playlist"))
		}
	})
	if len(did) == 0 {
		return nil, errors.New(strings.Join(errs, "; "))
	}
	done := "Done: " + strings.Join(did, ", ")
	if len(errs) > 0 {
		done += ". But " + strings.Join(errs, "; ")
	}
	return done + ".", nil
}

// list_sources

func (c *agentCall) listSources(json.RawMessage) (any, error) {
	type sourceOut struct {
		ID       string   `json:"id"`
		Name     string   `json:"name"`
		Open     bool     `json:"open,omitempty"`
		Plays    string   `json:"plays"`
		Account  string   `json:"account,omitempty"`
		SignedIn *bool    `json:"signedIn,omitempty"`
		Can      []string `json:"can"`
	}
	abilities := []struct{ cap, say string }{
		{"search", "search"}, {"playlists", "playlists"}, {"liked", "liked songs"}, {"like", "like"},
		{"savedAlbums", "saved albums"}, {"stations", "stations"}, {"shows", "podcasts"},
		{"recent", "recently played"}, {"lyrics", "lyrics"}, {"createPlaylist", "make playlists"},
		{"addToPlaylist", "edit playlists"},
	}
	var out []sourceOut
	err := c.main(func() {
		for _, lib := range c.a.libs {
			s := sourceOut{ID: lib.id, Name: lib.name(), Open: lib == c.a.library, Plays: "in the app", Can: []string{}}
			if lib.src.Info().Playback == music.PlaybackRemote {
				s.Plays = "elsewhere, in its own app"
			}
			if lib.account != nil {
				s.Account = lib.account.Name
			}
			if lib.can("signIn") && lib.accountAsked {
				in := lib.account != nil
				s.SignedIn = &in
			}
			for _, ab := range abilities {
				if lib.can(ab.cap) {
					s.Can = append(s.Can, ab.say)
				}
			}
			out = append(out, s)
		}
	})
	return struct {
		Sources []sourceOut `json:"sources"`
	}{out}, err
}

// show_app

func (c *agentCall) showApp(args json.RawMessage) (any, error) {
	var p struct {
		View string `json:"view"`
	}
	if err := decode(args, &p); err != nil {
		return nil, err
	}
	var err error
	e := c.main(func() {
		a := c.a
		switch p.View {
		case "", "main":
		case "now_playing", "lyrics", "queue":
			if a.pl.Current() == nil {
				err = errors.New("nothing is playing, so Now Playing has nothing to show")
				return
			}
			switch p.View {
			case "lyrics":
				a.npPane.Set(a.lyricsPaneChosen())
			case "queue":
				a.npPane.Set(paneQueue)
			}
			a.nowPlaying.Set(true)
		default:
			err = fmt.Errorf("view is main, now_playing, lyrics or queue, not %q", p.View)
			return
		}
		a.showMain()
	})
	if e != nil {
		return nil, e
	}
	if err != nil {
		return nil, err
	}
	return "MyGo Music is in front.", nil
}
