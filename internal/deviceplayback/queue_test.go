package deviceplayback

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/prayujt/wavelength/internal/library"
	"github.com/prayujt/wavelength/internal/listening"
	"github.com/prayujt/wavelength/internal/sharing"
	"github.com/prayujt/wavelength/internal/state"
)

const queueFeatures = featurePause | featureSeek | featurePlayMedia | featureStop | featurePlay

type queuePlayer struct {
	mu                  sync.Mutex
	current             observation
	plays               []string
	commands            chan QueueCommand
	playErr, controlErr error
	stateErr            error
	duration            float64 // fixture override in seconds
	stopContentID       string
	pauseOnStop         bool
}

func queueIdle() observation {
	return observation{State: "idle", Features: queueFeatures, PlaySupported: true}
}
func (p *queuePlayer) set(o observation) { p.mu.Lock(); defer p.mu.Unlock(); p.current = o }
func (p *queuePlayer) state(context.Context, string) (observation, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.current, p.stateErr
}
func (p *queuePlayer) play(_ context.Context, _, url string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.plays = append(p.plays, url)
	zero, duration := 0., 240.
	if p.duration > 0 {
		duration = p.duration
	}
	p.current = observation{State: "playing", ContentID: url, Position: &zero, Duration: &duration,
		PositionAt: time.Now(), Features: queueFeatures, PlaySupported: true}
	return p.playErr
}
func (p *queuePlayer) control(_ context.Context, _, action string, positionMS int64) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.commands <- QueueCommand{Action: action, PositionMS: positionMS}
	if p.controlErr != nil {
		return p.controlErr
	}
	switch action {
	case "pause":
		p.current.State = "paused"
	case "resume":
		p.current.State = "playing"
	case "seek":
		pos := float64(positionMS) / 1000
		p.current.Position, p.current.PositionAt = &pos, time.Now()
	case "skip", "stop":
		if p.pauseOnStop {
			zero := 0.
			p.current.State, p.current.Position, p.current.PositionAt = "paused", &zero, time.Now()
		} else {
			p.current = queueIdle()
			p.current.ContentID = p.stopContentID
		}
	}
	return nil
}

func (p *queuePlayer) playURLs() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.plays...)
}

type queueLinks struct {
	mu     sync.Mutex
	serial int
}

func (l *queueLinks) CreatePlayback(_ context.Context, _, id string, _ time.Duration) (sharing.Link, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.serial++
	key := fmt.Sprintf("%s-%d", id, l.serial)
	return sharing.Link{URL: "https://audio.invalid/play/" + key, Grant: sharing.Grant{ID: key}}, nil
}
func (*queueLinks) Revoke(context.Context, string, string) error { return nil }

func setupQueue(t *testing.T, store state.Store, p player) (*Service, fakeHistory) {
	t.Helper()
	h := fakeHistory{make(chan string, 32), make(chan listening.Progress, 2048), make(chan string, 32)}
	s := newService(t.Context(), p, new(queueLinks), h, []target{
		{Device: Device{ID: "bed"}, entity: "media_player.bed"}, {Device: Device{ID: "desk"}, entity: "media_player.desk"},
	}, map[string]struct{}{"oidc:a": {}, "oidc:b": {}})
	s.SetQueueStore(store)
	s.SetQueueTrackLookup(func(_ context.Context, id string) (library.Track, error) {
		if id == "missing" {
			return library.Track{}, library.ErrNotFound
		}
		return library.Track{ID: id, Title: "Title " + id, Artist: "Artist", Path: "/private/path"}, nil
	})
	s.confirmInterval, s.observeInterval, s.confirmAttempts, s.missedLimit = time.Millisecond, 2*time.Millisecond, 5, 2
	t.Cleanup(s.Close)
	return s, h
}

func change(t *testing.T, s *Service, owner, revision, id string, c QueueCommand) QueueSnapshot {
	t.Helper()
	q, err := s.UpdateQueue(t.Context(), owner, "bed", revision, id, c)
	if err != nil {
		t.Fatalf("%s: %v", c.Action, err)
	}
	return q
}
func snapshot(t *testing.T, s *Service, owner string) QueueSnapshot {
	t.Helper()
	q, err := s.GetQueue(t.Context(), owner, "bed")
	if err != nil {
		t.Fatal(err)
	}
	return q
}
func awaitQueue(t *testing.T, s *Service, state string) QueueSnapshot {
	t.Helper()
	until := time.Now().Add(time.Second)
	for {
		q := snapshot(t, s, "oidc:a")
		if q.State == state && q.StatusReason != "control_pending" {
			return q
		}
		if !time.Now().Before(until) {
			t.Fatalf("wanted %s, got %+v", state, q)
		}
		time.Sleep(time.Millisecond)
	}
}
func copies(action, track string, copies int32) QueueCommand {
	return QueueCommand{Action: action, Tracks: []QueueTrack{{TrackID: track, Copies: copies}}}
}

func TestQueueEditsIsolationAndDurableReplay(t *testing.T) {
	ctx := t.Context()
	store, p := new(state.Memory), &queuePlayer{current: queueIdle()}
	s, _ := setupQueue(t, store, p)
	a := "oidc:a"
	initial := snapshot(t, s, a)
	if initial.Revision != "0" || initial.State != "idle" || initial.RepeatMode != "off" {
		t.Fatal(initial)
	}
	cmd := copies("append", "tone", 3)
	q := change(t, s, a, "0", "append-01", cmd)
	if len(q.Items) != 3 || q.Items[0].ID == q.Items[1].ID || q.Items[0].Title != "Title tone" {
		t.Fatal(q)
	}
	first, second, third := q.Items[0].ID, q.Items[1].ID, q.Items[2].ID
	q = change(t, s, a, q.Revision, "insert-01", copies("insert_next", "first", 0))
	if len(q.Items) != 4 || q.Items[0].TrackID != "first" {
		t.Fatal(q)
	}
	q = change(t, s, a, q.Revision, "move-item", QueueCommand{Action: "move", ItemID: third, BeforeItemID: first})
	if q.Items[1].ID != third || q.Items[2].ID != first {
		t.Fatal(q)
	}
	q = change(t, s, a, q.Revision, "remove-it", QueueCommand{Action: "remove", ItemID: second})
	if len(q.Items) != 3 || q.Items[2].ID != first {
		t.Fatal(q)
	}
	q = change(t, s, a, q.Revision, "repeat-all", QueueCommand{Action: "set_repeat", RepeatMode: "all"})
	for _, tc := range []struct {
		owner, device, revision, id string
		cmd                         QueueCommand
		want                        error
	}{
		{a, "bed", "0", "new-stale", cmd, ErrConflict},
		{a, "bed", q.Revision, "append-01", copies("append", "tone", 2), ErrConflict},
		{a, "desk", "0", "append-01", cmd, ErrConflict},
		{a, "bed", q.Revision, "bad-count", copies("append", "tone", maxTrackCopies+1), ErrInvalid},
		{a, "bed", q.Revision, "not-found", copies("append", "missing", 1), ErrNotFound},
		{"oidc:other", "bed", "0", "forbidden", cmd, ErrForbidden},
	} {
		if _, err := s.UpdateQueue(ctx, tc.owner, tc.device, tc.revision, tc.id, tc.cmd); !errors.Is(err, tc.want) {
			t.Fatalf("%s: got %v, want %v", tc.id, err, tc.want)
		}
	}
	if b := snapshot(t, s, "oidc:b"); len(b.Items) != 0 || b.Revision != "0" {
		t.Fatal(b)
	}
	s.Close()
	reopened, _ := setupQueue(t, store, p)
	replay := change(t, reopened, a, "0", "append-01", cmd)
	if replay.Revision != q.Revision || len(replay.Items) != 3 || replay.RepeatMode != "all" || replay.Items[1].ID != third {
		t.Fatal(replay)
	}
	q = change(t, reopened, a, q.Revision, "replace-1", copies("replace", "replacement", 2))
	if len(q.Items) != 2 || q.Items[0].TrackID != "replacement" {
		t.Fatal(q)
	}
	q = change(t, reopened, a, q.Revision, "clear-01", QueueCommand{Action: "clear"})
	if len(q.Items) != 0 || len(p.playURLs()) != 0 {
		t.Fatal(q, p.playURLs())
	}
}

// Advance the fake track's playback clock without crediting any listening time.
// Hold the device lock so the synthetic idle observation cannot race setup.
func naturalIdle(t *testing.T, s *Service, p *queuePlayer) {
	t.Helper()
	d := s.queues["bed"]
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.run == nil || !d.run.progress.wallClock {
		t.Fatal("no continuous playback evidence")
	}
	d.run.progress.began = time.Now().Add(-time.Duration(d.run.progress.duration) * time.Millisecond)
	p.set(queueIdle())
}

func TestReplacePendingTracksFollowsOwnedDirectPlayback(t *testing.T) {
	p := &queuePlayer{current: queueIdle(), pauseOnStop: true, commands: make(chan QueueCommand, 1)}
	s, h := setupQueue(t, new(state.Memory), p)
	const owner = "oidc:a"
	q := change(t, s, owner, "0", "pending-before-play", copies("append", "discard", 1))
	if result, err := s.Play(t.Context(), owner, "current", "bed", "play-current"); err != nil || result.Status != "playing" {
		t.Fatal(result, err)
	}
	pull(t, h.started)
	other := change(t, s, "oidc:b", "0", "replace-other", copies("replace", "other", 1))
	if other.State != "idle" || other.CurrentItemID != "" {
		t.Fatalf("replacement adopted another listener's playback: %+v", other)
	}
	q = change(t, s, owner, q.Revision, "replace-after-play", copies("replace", "next", 1))
	if q.State != "playing" || len(q.Items) != 2 || q.Items[0].TrackID != "current" || q.Items[1].TrackID != "next" || len(p.playURLs()) != 1 {
		t.Fatalf("replacement should keep the current track and replace the pending items: %+v", q)
	}
	change(t, s, owner, q.Revision, "skip-to-next", QueueCommand{Action: "skip"})
	if end := pull(t, h.ended); end != "skipped" {
		t.Fatal(end)
	}
	if got := pull(t, h.started); got != "oidc:a:next:direct" || len(p.playURLs()) != 2 {
		t.Fatalf("replacement did not play once after the skip: %s", got)
	}
}

func TestQueueAdoptsOnlyOwnedDirectTrackAndPlaysEveryCopy(t *testing.T) {
	store := new(state.Memory)
	p := &queuePlayer{current: queueIdle()}
	s, history := setupQueue(t, store, p)
	result, err := s.Play(t.Context(), "oidc:a", "previous", "bed", "single-track")
	if err != nil || result.Status != "playing" || result.SessionID == "" {
		t.Fatal(result, err)
	}
	if got := pull(t, history.started); got != "oidc:a:previous:direct" {
		t.Fatal(got)
	}
	b := change(t, s, "oidc:b", "0", "append-b", copies("append", "other", 1))
	if b.State != "idle" || b.CurrentItemID != "" {
		t.Fatal(b)
	}
	a := change(t, s, "oidc:a", "0", "append-a", copies("append", "repeat", 3))
	if a.State != "playing" || len(a.Items) != 4 || a.CurrentItemID != a.Items[0].ID || a.Items[0].TrackID != "previous" || len(p.playURLs()) != 1 {
		t.Fatal(a, p.playURLs())
	}
	if _, err := s.Play(t.Context(), "oidc:b", "other", "bed", "direct-b"); !errors.Is(err, ErrBusy) {
		t.Fatal(err)
	}
	for i := 1; i <= 3; i++ {
		naturalIdle(t, s, p)
		if end := pull(t, history.ended); end != "completed" {
			t.Fatal(end)
		}
		if got := pull(t, history.started); got != "oidc:a:repeat:direct" {
			t.Fatal(got)
		}
		q := awaitQueue(t, s, "playing")
		if q.CurrentItemID != a.Items[i].ID || len(q.Items) != 4-i {
			t.Fatal(q)
		}
	}
	naturalIdle(t, s, p)
	if end := pull(t, history.ended); end != "completed" {
		t.Fatal(end)
	}
	if q := awaitQueue(t, s, "idle"); len(q.Items) != 0 || q.CurrentItemID != "" {
		t.Fatal(q)
	}
	urls := p.playURLs()
	if len(urls) != 4 {
		t.Fatal(urls)
	}
	seen := make(map[string]bool)
	for _, url := range urls {
		if seen[url] {
			t.Fatalf("grant reused: %s", url)
		}
		seen[url] = true
	}
	if q := snapshot(t, s, "oidc:b"); q.Revision != b.Revision || len(q.Items) != 1 {
		t.Fatal(q)
	}
	raw, err := store.Get(t.Context(), queueScope, "oidc:a")
	if err != nil || strings.Contains(string(raw), "https://") || strings.Contains(string(raw), "/private/path") || strings.Contains(string(raw), result.SessionID) {
		t.Fatal("private transport data persisted", err)
	}
}

func TestQueueControlsAndRestartDoNotTakeOverSpeaker(t *testing.T) {
	store := new(state.Memory)
	p := &queuePlayer{current: queueIdle(), commands: make(chan QueueCommand, 10)}
	s, history := setupQueue(t, store, p)
	a := "oidc:a"
	q := change(t, s, a, "0", "controls-append", copies("append", "track", 3))
	_ = change(t, s, a, q.Revision, "controls-start", QueueCommand{Action: "start"})
	pull(t, history.started)
	q = awaitQueue(t, s, "playing")
	currentID := q.CurrentItemID
	if _, err := s.UpdateQueue(t.Context(), a, "bed", q.Revision, "remove-current", QueueCommand{Action: "remove", ItemID: currentID}); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	for _, action := range []struct {
		action, state string
		pos           int64
	}{
		{"pause", "paused", 0}, {"seek", "paused", 12345}, {"resume", "playing", 0},
	} {
		c := QueueCommand{Action: action.action, PositionMS: action.pos}
		change(t, s, a, q.Revision, "request-"+action.action, c)
		if got := pull(t, p.commands); got.Action != c.Action || got.PositionMS != c.PositionMS {
			t.Fatal(got)
		}
		q = awaitQueue(t, s, action.state)
		if q.CurrentItemID != currentID || action.pos > 0 && q.PositionMS != action.pos {
			t.Fatal(q)
		}
	}
	change(t, s, a, q.Revision, "request-skip", QueueCommand{Action: "skip"})
	if c := pull(t, p.commands); c.Action != "skip" {
		t.Fatal(c)
	}
	if end := pull(t, history.ended); end != "skipped" {
		t.Fatal(end)
	}
	pull(t, history.started)
	q = awaitQueue(t, s, "playing")
	if q.CurrentItemID == currentID || len(q.Items) != 2 {
		t.Fatal(q)
	}
	change(t, s, a, q.Revision, "request-stop", QueueCommand{Action: "stop"})
	if c := pull(t, p.commands); c.Action != "stop" {
		t.Fatal(c)
	}
	if end := pull(t, history.ended); end != "stopped" {
		t.Fatal(end)
	}
	q = awaitQueue(t, s, "idle")
	if len(q.Items) != 1 || q.CurrentItemID != "" {
		t.Fatal(q)
	}
	startRevision := q.Revision
	start := QueueCommand{Action: "start"}
	change(t, s, a, startRevision, "start-before-restart", start)
	pull(t, history.started)
	q = awaitQueue(t, s, "playing")
	s.Close()
	restarted, _ := setupQueue(t, store, p)
	if replay := change(t, restarted, a, startRevision, "start-before-restart", start); replay.State != "held" || replay.CurrentItemID != q.CurrentItemID || replay.Revision != q.Revision {
		t.Fatal(replay)
	}
	if _, err := restarted.UpdateQueue(t.Context(), a, "bed", q.Revision, "no-take-over", start); !errors.Is(err, ErrBusy) {
		t.Fatal(err)
	}
	q = change(t, restarted, a, q.Revision, "discard-current", QueueCommand{Action: "stop"})
	if q.State != "idle" || q.CurrentItemID != "" || len(p.commands) != 0 || len(p.playURLs()) != 3 {
		t.Fatal(q, p.playURLs())
	}
}

func TestQueueRefusesExternalGroupedAndUnsupported(t *testing.T) {
	for _, test := range []struct {
		name   string
		mutate func(*observation)
		want   error
	}{
		{"external", func(o *observation) { o.ContentID = "external" }, ErrBusy},
		{"grouped", func(o *observation) { o.Grouped = true }, ErrBusy},
		{"no pause", func(o *observation) { o.Features &^= featurePause }, ErrUnsupported},
	} {
		t.Run(test.name, func(t *testing.T) {
			p := &queuePlayer{current: queueIdle(), commands: make(chan QueueCommand, 2)}
			s, h := setupQueue(t, new(state.Memory), p)
			q := change(t, s, "oidc:a", "0", "safety-append", copies("append", "track", 2))
			change(t, s, "oidc:a", q.Revision, "safety-start", QueueCommand{Action: "start"})
			pull(t, h.started)
			d := s.queues["bed"]
			d.mu.Lock()
			o, _ := p.state(t.Context(), "")
			test.mutate(&o)
			p.set(o)
			d.mu.Unlock()
			q = snapshot(t, s, "oidc:a")
			_, err := s.UpdateQueue(t.Context(), "oidc:a", "bed", q.Revision, "safety-pause", QueueCommand{Action: "pause"})
			// A poll can run first and release ownership; then control is still refused.
			if !errors.Is(err, test.want) && !errors.Is(err, ErrConflict) {
				t.Fatal(err)
			}
			if test.name != "no pause" {
				q = awaitQueue(t, s, "held")
				if len(q.Items) != 2 {
					t.Fatal(q)
				}
			}
			if len(p.commands) != 0 || len(p.playURLs()) != 1 {
				t.Fatal(p.playURLs())
			}
		})
	}
}

type failQueueStore struct{ state.Memory }

func (*failQueueStore) Update(context.Context, string, string, func(json.RawMessage) (json.RawMessage, error)) error {
	return errors.New("storage unavailable")
}

func TestQueueDoesNotSendPlayWithoutDurableIntent(t *testing.T) {
	p := &queuePlayer{current: queueIdle()}
	store := new(failQueueStore)
	s, _ := setupQueue(t, &store.Memory, p)
	q := change(t, s, "oidc:a", "0", "append-01", copies("append", "track", 1))
	s.SetQueueStore(store) // no workers have started
	_, err := s.UpdateQueue(t.Context(), "oidc:a", "bed", q.Revision, "start-01", QueueCommand{Action: "start"})
	if !errors.Is(err, ErrUnavailable) || len(p.playURLs()) != 0 {
		t.Fatal(err, p.playURLs())
	}
}

func TestReportedSonosPositionAdvancesWhileItsSampleIsStale(t *testing.T) {
	at := time.Now()
	position, duration := 7., 100.
	playing := observation{State: "playing", StateSince: at, Position: &position, PositionAt: at, Duration: &duration}
	p := newPlaybackProgress(playing, at.Add(time.Second))
	check := func(want int64, active bool) {
		t.Helper()
		if got := p.progress(active); got.PositionMS != want || got.ListenedMS != 0 {
			t.Fatalf("reported %+v, want position %d without listening credit", got, want)
		}
	}
	check(8000, true)
	p.sample(playing, at.Add(4*time.Second), 3*time.Second)
	check(11000, true)
	playing.PositionAt = at.Add(7 * time.Second)
	p.sample(playing, at.Add(7*time.Second), 3*time.Second)
	check(14000, true)

	paused := playing
	paused.State, paused.StateSince = "paused", at.Add(10*time.Second)
	p.sample(paused, paused.StateSince, 3*time.Second)
	check(14000, false)
	p.sample(paused, at.Add(13*time.Second), 3*time.Second)
	check(14000, false)
	playing.StateSince = at.Add(16 * time.Second)
	p.sample(playing, playing.StateSince, 3*time.Second)
	check(14000, true)
	p.sample(playing, at.Add(19*time.Second), 3*time.Second)
	check(17000, true)

	// A real seek with a new observation can move progress backwards.
	seekPos := 5.
	playing.Position, playing.PositionAt = &seekPos, at.Add(22*time.Second)
	p.sample(playing, playing.PositionAt, 3*time.Second)
	check(5000, true)
}

func TestNaturalEndEvidenceIsSeparateFromListeningCredit(t *testing.T) {
	at := time.Now()
	zero, duration := 0., 240.
	playing := observation{State: "playing", Position: &zero, PositionAt: at, Duration: &duration}
	idle := observation{State: "idle"}
	for _, tc := range []struct {
		name    string
		disrupt func(*playbackProgress)
		want    bool
	}{
		{"continuous stale Sonos position", func(*playbackProgress) {}, true},
		{"pause", func(p *playbackProgress) {
			paused := playing
			paused.State = "paused"
			p.sample(paused, at.Add(235*time.Second), 3*time.Second)
		}, false},
		{"seek", func(p *playbackProgress) {
			seek := playing
			pos := 238.
			seek.Position, seek.PositionAt = &pos, at.Add(235*time.Second)
			p.sample(seek, at.Add(235*time.Second), 3*time.Second)
		}, false},
		{"gap", func(p *playbackProgress) { p.interrupt(); p.missed++ }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newPlaybackProgress(playing, at)
			for seconds := 3; seconds <= 234; seconds += 3 {
				p.sample(playing, at.Add(time.Duration(seconds)*time.Second), 3*time.Second)
			}
			tc.disrupt(&p)
			if got := p.naturalEnd(idle, false, at.Add(240*time.Second), 3*time.Second); got != tc.want || p.listened != 0 {
				t.Fatal(got, p.listened)
			}
			if p.naturalEnd(idle, false, at.Add(235*time.Second), 3*time.Second) {
				t.Fatal("premature completion")
			}
		})
	}
}
