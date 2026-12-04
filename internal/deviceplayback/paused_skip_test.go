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
