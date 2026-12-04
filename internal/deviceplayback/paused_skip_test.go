package deviceplayback

import (
	"context"
	"errors"
	"testing"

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
	stream string
}

func (l *recoverableQueueLinks) OwnsPlayback(_ context.Context, stream, owner, track string) bool {
	return stream == l.stream && owner == "oidc:a" && (track == "" || track == "old")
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
