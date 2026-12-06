package deviceplayback

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/prayujt/wavelength/internal/state"
)

func TestQueueSkipAdvancesAfterASonosStop(t *testing.T) {
	for _, mode := range []struct {
		name, staleURL string
		paused         bool
	}{
		{name: "paused at zero", paused: true},
		{name: "idle with a stale URI", staleURL: fixtureGrantURL(99)},
	} {
		t.Run(mode.name, func(t *testing.T) {
			p := &queuePlayer{current: queueIdle(), pauseOnStop: mode.paused,
				stopContentID: mode.staleURL, commands: make(chan QueueCommand, 1)}
			s, h := setupQueue(t, new(state.Memory), p)
			s.links = &handoffLinks{}
			owner := "oidc:a"
			q := change(t, s, owner, "0", "pause-reset-add", copies("append", "tone", 2))
			change(t, s, owner, q.Revision, "pause-reset-start", QueueCommand{Action: "start"})
			pull(t, h.started)
			first := awaitQueue(t, s, "playing")
			change(t, s, owner, first.Revision, "pause-reset-skip", QueueCommand{Action: "skip"})
			if ended := pull(t, h.ended); ended != "skipped" {
				t.Fatal(ended)
			}
			pull(t, h.started)
			next := awaitQueue(t, s, "playing")
			if next.CurrentItemID != q.Items[1].ID || len(p.playURLs()) != 2 {
				t.Fatalf("skip did not start the second item: %+v", next)
			}
		})
	}
}

type recoverableQueueLinks struct {
	queueLinks
	stream, unavailable string
}

func (l *recoverableQueueLinks) OwnsPlayback(_ context.Context, stream, owner, track string) bool {
	return stream == l.stream && owner == "oidc:a" && (track == "" || track == "old")
}

func (l *recoverableQueueLinks) PlaybackUnavailable(_ context.Context, stream string) bool {
	return stream == l.unavailable
}

func TestExplicitSkipRecoversOnlyAnOwnedDetachedPausedStream(t *testing.T) {
	p := &queuePlayer{current: queueIdle()}
	s, h := setupQueue(t, new(state.Memory), p)
	links := &recoverableQueueLinks{stream: fixtureGrantURL(1)}
	s.links = links
	owner := "oidc:a"
	q := change(t, s, owner, "0", "recover-old", copies("append", "old", 1))
	q = change(t, s, owner, q.Revision, "recover-next", copies("append", "next", 1))
	q.State, q.StatusReason, q.CurrentItemID = "unknown", "control_unconfirmed", q.Items[0].ID
	if err := s.saveQueue(t.Context(), owner, q.Revision, &q, queueMutation{}); err != nil {
		t.Fatal(err)
	}
	zero := 0.
	paused := observation{State: "paused", ContentID: fixtureGrantURL(2), Position: &zero, Features: queueFeatures}
	p.set(paused)
	if _, err := s.UpdateQueue(t.Context(), owner, "bed", q.Revision, "recover-foreign", QueueCommand{Action: "skip"}); !errors.Is(err, ErrBusy) {
		t.Fatalf("foreign paused source: %v", err)
	}
	if got := snapshot(t, s, owner); got.Revision != q.Revision || len(p.playURLs()) != 0 {
		t.Fatalf("foreign source changed the queue: %+v", got)
	}
	paused.ContentID = links.stream
	p.set(paused)
	change(t, s, owner, q.Revision, "recover-owned", QueueCommand{Action: "skip"})
	pull(t, h.started)
	if got := awaitQueue(t, s, "playing"); got.CurrentItemID != q.Items[1].ID || len(p.playURLs()) != 1 {
		t.Fatalf("did not replace the owned paused source: %+v", got)
	}
}

type detachedQueueLinks struct{ handoffLinks }

func (*detachedQueueLinks) OwnsPlayback(_ context.Context, stream, owner, track string) bool {
	return owner == "oidc:a" && (stream == fixtureGrantURL(1) && track == "old" ||
		stream == fixtureGrantURL(99) && track == "other")
}

func (*detachedQueueLinks) PlaybackUnavailable(context.Context, string) bool { return false }

func TestReplaceAndPlayRecoversAnOwnedStreamAfterObservationIsLost(t *testing.T) {
	for _, tc := range []struct {
		name, state, reason string
		restart             bool
	}{
		{"Home Assistant outage", "unknown", "observation_lost", false},
		{"Wavelength restart", "held", "ownership_lost", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := &queuePlayer{current: queueIdle(), commands: make(chan QueueCommand, 1)}
			store := new(state.Memory)
			links := new(detachedQueueLinks)
			s, history := setupQueue(t, store, p)
			s.links = links
			const owner = "oidc:a"
			change(t, s, owner, "0", "play-before-outage", copies("replace_and_play", "old", 1))
			pull(t, history.started)
			awaitQueue(t, s, "playing")
			if tc.restart {
				s.Close()
				s, history = setupQueue(t, store, p)
				s.links = links
			} else {
				p.mu.Lock()
				p.stateErr = ErrUnavailable
				p.mu.Unlock()
			}
			detached := awaitQueue(t, s, tc.state)
			if detached.StatusReason != tc.reason {
				t.Fatal(detached)
			}
			p.mu.Lock()
			p.stateErr = nil
			p.mu.Unlock()

			zero, nonzero := 0., 18.
			paused := observation{State: "paused", ContentID: fixtureGrantURL(1), Position: &zero, Features: queueFeatures}
			replacement := copies("replace_and_play", "next", 1)
			for _, unsafe := range []observation{
				{State: "playing", ContentID: paused.ContentID, Position: &zero, Features: queueFeatures},
				{State: "paused", ContentID: paused.ContentID, Position: &nonzero, Features: queueFeatures},
				{State: "paused", ContentID: fixtureGrantURL(99), Position: &zero, Features: queueFeatures},
			} {
				p.set(unsafe)
				if _, err := s.UpdateQueue(t.Context(), owner, "bed", detached.Revision, "unsafe-recovery", replacement); !errors.Is(err, ErrBusy) {
					t.Fatalf("unsafe recovery: %v", err)
				}
			}
			if got := snapshot(t, s, owner); got.Revision != detached.Revision || len(p.playURLs()) != 1 {
				t.Fatal(got, p.playURLs())
			}
			p.set(paused)
			change(t, s, owner, detached.Revision, "recover-after-outage", replacement)
			if started := pull(t, history.started); started != "oidc:a:next:direct" {
				t.Fatal(started)
			}
			if got := awaitQueue(t, s, "playing"); len(got.Items) != 1 || got.Items[0].TrackID != "next" || len(p.playURLs()) != 2 {
				t.Fatal(got, p.playURLs())
			}
		})
	}
}

func TestQueueStartAndSkipCanReplaceAnExpiredPausedStream(t *testing.T) {
	for _, action := range []string{"start", "skip"} {
		t.Run(action, func(t *testing.T) {
			zero := 0.
			paused := observation{State: "paused", ContentID: fixtureGrantURL(1), Position: &zero, Features: queueFeatures}
			p := &queuePlayer{current: paused}
			s, h := setupQueue(t, new(state.Memory), p)
			s.links = &recoverableQueueLinks{unavailable: paused.ContentID}
			const owner = "oidc:a"
			q := change(t, s, owner, "0", "expired-current", copies("append", "old", 1))
			q = change(t, s, owner, q.Revision, "expired-next", copies("append", "next", 1))
			q.State, q.StatusReason, q.CurrentItemID = "held", "source_changed", q.Items[0].ID
			if err := s.saveQueue(t.Context(), owner, q.Revision, &q, queueMutation{}); err != nil {
				t.Fatal(err)
			}
			change(t, s, owner, q.Revision, "expired-recover", QueueCommand{Action: action})
			pull(t, h.started)
			want := q.Items[0].ID
			if action == "skip" {
				want = q.Items[1].ID
			}
			if got := awaitQueue(t, s, "playing"); got.CurrentItemID != want || len(p.playURLs()) != 1 {
				t.Fatalf("expired stream was not replaced: %+v", got)
			}
		})
	}
}

func TestPlayOnDeviceWaitsForReplacementOfExpiredPausedStream(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		zero := 0.
		paused := observation{State: "paused", ContentID: fixtureGrantURL(1), Position: &zero, Features: queueFeatures}
		p := &deferredQueuePlayer{queuePlayer{current: paused}}
		s, h := setupQueue(t, new(state.Memory), p)
		s.links = &recoverableQueueLinks{unavailable: paused.ContentID}
		s.confirmInterval = 500 * time.Millisecond
		for _, state := range []observation{
			{State: "playing", ContentID: paused.ContentID, Position: &zero, Features: queueFeatures},
			{State: "paused", ContentID: fixtureGrantURL(2), Position: &zero, Features: queueFeatures},
		} {
			p.set(state)
			if _, err := s.Play(t.Context(), "oidc:a", "next", "bed", "another-source-"+state.State); !errors.Is(err, ErrBusy) {
				t.Fatalf("other playback was eligible for replacement: %v", err)
			}
		}
		p.set(paused)
		results := make(chan Result, 1)
		go func() {
			got, err := s.Play(t.Context(), "oidc:a", "next", "bed", "expired-direct")
			if err != nil {
				t.Error(err)
			}
			results <- got
		}()
		time.Sleep(12 * time.Second)
		synctest.Wait()
		urls := p.playURLs()
		if len(urls) != 1 || len(results) != 0 || len(h.started) != 0 {
			t.Fatal("expected one play and no history while the old stream was still paused")
		}
		p.set(observation{State: "playing", ContentID: urls[0], Features: queueFeatures})
		time.Sleep(s.confirmInterval)
		synctest.Wait()
		if result := pull(t, results); result.Status != "playing" || pull(t, h.started) != "oidc:a:next:direct" {
			t.Fatalf("replacement was not confirmed: %+v", result)
		}
	})
}
