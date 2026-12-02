package deviceplayback

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/prayujt/wavelength/internal/listening"
	"github.com/prayujt/wavelength/internal/sharing"
)

const stream = "https://audio.example.test/play/fixture/audio.mp3"

type fakeLinks struct{}

func (fakeLinks) CreatePlayback(context.Context, string, string, time.Duration) (sharing.Link, error) {
	return sharing.Link{URL: stream, Grant: sharing.Grant{ID: "grant"}}, nil
}
func (fakeLinks) Revoke(context.Context, string, string) error { return nil }

type fakeHistory struct {
	started chan string
	reports chan listening.Progress
	ended   chan string
}

func (f fakeHistory) Start(_ context.Context, owner, track, origin, id string, opts ...listening.StartOptions) (listening.Session, error) {
	if len(opts) != 1 || !opts[0].CountPlay {
		return listening.Session{}, errors.New("play not counted")
	}
	f.started <- owner + ":" + track + ":" + origin
	return listening.Session{ID: id}, nil
}
func (f fakeHistory) Report(_ context.Context, _, _ string, p listening.Progress) (listening.Session, error) {
	f.reports <- p
	return listening.Session{}, nil
}
func (f fakeHistory) Finish(_ context.Context, _, _, outcome string, _ listening.Progress) (listening.Session, error) {
	f.ended <- outcome
	return listening.Session{}, nil
}

type fixturePlayer struct {
	mu     sync.Mutex
	states []observation
	sent   int
}

func (f *fixturePlayer) state(context.Context, string) (observation, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.states) == 0 {
		return observation{}, ErrUnavailable
	}
	s := f.states[0]
	f.states = f.states[1:]
	return s, nil
}
func (f *fixturePlayer) play(context.Context, string, string) error { f.sent++; return nil }

func setup(t *testing.T, states ...observation) (*Service, *fixturePlayer, fakeHistory) {
	t.Helper()
	f := &fixturePlayer{states: states}
	h := fakeHistory{make(chan string, 4), make(chan listening.Progress, 32), make(chan string, 4)}
	s := newService(context.Background(), f, fakeLinks{}, h, []target{{Device: Device{ID: "bed"}, entity: "media_player.bed"}}, map[string]struct{}{"oidc:a": {}})
	s.confirmInterval, s.observeInterval, s.confirmAttempts, s.missedLimit = time.Millisecond, 5*time.Millisecond, 2, 2
	t.Cleanup(s.Close)
	return s, f, h
}

func pull[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(time.Second):
		t.Fatal("observer did not report")
		var v T
		return v
	}
}

func TestObservePlaybackExcludesPauseAndSeek(t *testing.T) {
	now := time.Now()
	sample := func(state string, pos float64, index int) observation {
		return observation{State: state, ContentID: stream, Position: &pos, PositionAt: now.Add(time.Duration(index) * time.Second)}
	}
	s, _, h := setup(t, observation{State: "idle", PlaySupported: true}, sample("playing", 0, 0), sample("playing", 0.003, 1), sample("paused", 0.003, 2), sample("playing", 90, 3), sample("playing", 100, 4), observation{State: "idle"})
	r, err := s.Play(context.Background(), "oidc:a", "tone", "bed", "observe-test")
	if err != nil || r.Status != "playing" || r.SessionID == "" {
		t.Fatal(r, err)
	}
	if owner := pull(t, h.started); owner != "oidc:a:tone:direct" {
		t.Fatal(owner)
	}
	for i := 0; i < 4; i++ {
		p := pull(t, h.reports)
		if p.ListenedMS != 3 || p.Playing != (i != 1) {
			t.Fatalf("sample %d: %+v", i, p)
		}
	}
	if outcome := pull(t, h.ended); outcome != "stopped" {
		t.Fatal(outcome)
	}
}

func TestUnconfirmedOrGroupedDoesNotWriteHistory(t *testing.T) {
	t.Run("other source", func(t *testing.T) {
		s, f, h := setup(t, observation{State: "idle", PlaySupported: true}, observation{State: "playing", ContentID: "unrelated"})
		r, err := s.Play(context.Background(), "oidc:a", "tone", "bed", "observe-test")
		if err != nil || r.Status != "unconfirmed" || r.SessionID != "" || f.sent != 1 || len(h.started) != 0 {
			t.Fatal(r, err)
		}
	})
	t.Run("grouped", func(t *testing.T) {
		s, f, h := setup(t, observation{State: "idle", PlaySupported: true, Grouped: true})
		if _, err := s.Play(context.Background(), "oidc:a", "tone", "bed", "observe-test"); !errors.Is(err, ErrBusy) || f.sent != 0 || len(h.started) != 0 {
			t.Fatal(err)
		}
	})
	t.Run("lost source leaves outcome open", func(t *testing.T) {
		s, _, h := setup(t, observation{State: "idle", PlaySupported: true}, observation{State: "playing", ContentID: stream})
		r, err := s.Play(context.Background(), "oidc:a", "tone", "bed", "observe-test")
		if err != nil || r.Status != "playing" {
			t.Fatal(r, err)
		}
		if p := pull(t, h.reports); p.Playing || p.ListenedMS != 0 || len(h.ended) != 0 {
			t.Fatal(p)
		}
	})
}

func TestConfigRejectsAmbiguousTargetsAndMissingAllowlist(t *testing.T) {
	c := Config{URL: "https://ha.example.test", Token: "fixture", AllowedUsers: "oidc:a", LocationsJSON: `[{"id":"a","name":"A","devices":[{"id":"bed","name":"Bed","entity_id":"media_player.bed"}]}]`}
	if _, targets, _, err := parseConfig(c); err != nil || len(targets) != 1 {
		t.Fatal(targets, err)
	}
	c.LocationsJSON = `[{"id":"a","name":"A","devices":[{"id":"bed","name":"Bed","entity_id":"media_player.bed"},{"id":"same","name":"Same","entity_id":"media_player.bed"}]}]`
	if _, _, _, err := parseConfig(c); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	c.AllowedUsers = ""
	if _, _, _, err := parseConfig(c); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
}
