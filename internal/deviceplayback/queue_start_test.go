package deviceplayback

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/prayujt/wavelength/internal/state"
)

// Like a timed-out HA play_media call, dispatch records the request but doesn't
// change the observed state. A test controls when the speaker actually starts.
type deferredQueuePlayer struct{ queuePlayer }

func (p *deferredQueuePlayer) play(_ context.Context, _, url string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.plays = append(p.plays, url)
	return ErrUnavailable
}

func TestQueueLateStartPlaysThreeCopiesExactlyOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := &deferredQueuePlayer{queuePlayer{current: queueIdle()}}
		s, h := setupQueue(t, new(state.Memory), p)
		s.confirmInterval, s.observeInterval, s.confirmAttempts = 500*time.Millisecond, 3*time.Second, 10
		s.links = &handoffLinks{}
		const owner = "oidc:a"
		q := change(t, s, owner, "0", "late-append", copies("append", "tone", 3))
		start := QueueCommand{Action: "start"}
		change(t, s, owner, q.Revision, "late-start", start)
		synctest.Wait()
		for i, item := range q.Items {
			// Delay each copy well past the old cutoff. HA keeps an older
			// stream URL in idle; neither idle nor duplicate intents count.
			time.Sleep(8 * time.Second)
			before := snapshot(t, s, owner)
			if before.State != "starting" || before.CurrentItemID != item.ID || len(before.Items) != 3-i || len(h.started) != 0 {
				t.Fatalf("copy %d not awaiting confirmation: %+v", i+1, before)
			}
			change(t, s, owner, q.Revision, "late-start", start)
			urls := p.playURLs()
			if len(urls) != i+1 || i > 0 && urls[i] == urls[i-1] {
				t.Fatalf("expected one dispatch and a distinct grant per occurrence, got %d dispatches", len(urls))
			}
			zero, duration := 0., 99.857
			started := time.Now()
			p.set(observation{State: "playing", ContentID: urls[i], Position: &zero, Duration: &duration,
				StateSince: started, PositionAt: started, PlaySupported: true, Features: queueFeatures})
			time.Sleep(500 * time.Millisecond)
			synctest.Wait()
			if playing := snapshot(t, s, owner); playing.State != "playing" || playing.CurrentItemID != item.ID {
				t.Fatalf("copy %d did not confirm: %+v", i+1, playing)
			}
			if got := pull(t, h.started); got != "oidc:a:tone:direct" {
				t.Fatal(got)
			}
			time.Sleep(99500 * time.Millisecond)
			end := queueIdle()
			end.ContentID = fixtureGrantURL(99)
			p.set(end)
			time.Sleep(3 * time.Second)
			synctest.Wait()
			if got := pull(t, h.ended); got != "completed" {
				t.Fatalf("copy %d finished as %s", i+1, got)
			}
		}
		if end := snapshot(t, s, owner); end.State != "idle" || len(end.Items) != 0 || len(p.playURLs()) != 3 || len(h.started) != 0 || len(h.ended) != 0 {
			t.Fatalf("unexpected final queue or extra play: %+v", end)
		}
		for len(h.reports) > 0 {
			if (<-h.reports).ListenedMS != 0 {
				t.Fatal("static position earned listening time")
			}
		}
	})
}

func TestQueueStartDoesNotAdoptUnverifiedPlayback(t *testing.T) {
	for _, tc := range []struct {
		name, state, reason string
		observation         func(string) observation
	}{
		{"no start", "unknown", "start_unconfirmed", func(string) observation { return queueIdle() }},
		{"matching but paused", "unknown", "start_unconfirmed", func(url string) observation {
			return observation{State: "paused", ContentID: url}
		}},
		{"playing without identity", "unknown", "start_unconfirmed", func(string) observation {
			return observation{State: "playing"}
		}},
		{"different active grant", "held", "source_changed", func(string) observation {
			return observation{State: "playing", ContentID: fixtureGrantURL(99)}
		}},
		{"group drift", "held", "speaker_grouped", func(url string) observation {
			return observation{State: "playing", ContentID: url, Grouped: true}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p := &deferredQueuePlayer{queuePlayer{current: queueIdle()}}
				s, h := setupQueue(t, new(state.Memory), p)
				s.confirmInterval = 500 * time.Millisecond
				q := change(t, s, "oidc:a", "0", "late-append", copies("append", "tone", 2))
				change(t, s, "oidc:a", q.Revision, "late-start", QueueCommand{Action: "start"})
				synctest.Wait()
				urls := p.playURLs()
				if len(urls) != 1 {
					t.Fatalf("expected one dispatch, got %d", len(urls))
				}
				p.set(tc.observation(urls[0]))
				if tc.state == "held" {
					time.Sleep(s.confirmInterval)
				} else {
					time.Sleep(s.queueStartTimeout)
				}
				synctest.Wait()
				check := func() {
					got := snapshot(t, s, "oidc:a")
					if got.State != tc.state || got.StatusReason != tc.reason || len(got.Items) != 2 || got.CurrentItemID != q.Items[0].ID || len(h.started) != 0 || len(p.playURLs()) != 1 {
						t.Fatalf("unexpected start result: %+v", got)
					}
				}
				check()
				p.set(observation{State: "playing", ContentID: urls[0]})
				time.Sleep(time.Minute)
				synctest.Wait()
				check()
			})
		})
	}
}

func TestQueueStopWithStaleIdleGrantDoesNotPlayNext(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := &queuePlayer{current: queueIdle(), stopContentID: fixtureGrantURL(99), commands: make(chan QueueCommand, 1)}
		s, h := setupQueue(t, new(state.Memory), p)
		s.links = &handoffLinks{}
		q := change(t, s, "oidc:a", "0", "stop-append", copies("append", "tone", 2))
		change(t, s, "oidc:a", q.Revision, "stop-start", QueueCommand{Action: "start"})
		pull(t, h.started)
		playing := snapshot(t, s, "oidc:a")
		change(t, s, "oidc:a", playing.Revision, "stop-command", QueueCommand{Action: "stop"})
		if got := pull(t, h.ended); got != "stopped" {
			t.Fatal(got)
		}
		if got := snapshot(t, s, "oidc:a"); got.State != "idle" || got.CurrentItemID != "" || len(got.Items) != 1 || got.Items[0].ID != q.Items[1].ID || len(p.playURLs()) != 1 {
			t.Fatalf("stop changed pending playback: %+v", got)
		}
	})
}
