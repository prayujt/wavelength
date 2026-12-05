package deviceplayback

import (
	"context"
	"errors"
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
	t.Run("idle with stale URI", func(t *testing.T) { testQueueLateStartPlaysThreeCopies(t, false) })
	t.Run("Sonos paused reset", func(t *testing.T) { testQueueLateStartPlaysThreeCopies(t, true) })
}

func testQueueLateStartPlaysThreeCopies(t *testing.T, pausedReset bool) {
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
			if pausedReset {
				duration = 100 // Home Assistant reports whole seconds for Sonos.
			}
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
			// Production trace: Sonos advertises 100 seconds and the pause
			// transition lands at ~99.7 seconds, with a fresh position of zero.
			time.Sleep(99200 * time.Millisecond)
			end := queueIdle()
			end.ContentID = fixtureGrantURL(99)
			if pausedReset {
				end.State, end.ContentID, end.Position, end.Duration = "paused", urls[i], &zero, &duration
				end.StateSince, end.PositionAt = time.Now(), time.Now().Add(-time.Millisecond)
			}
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

func TestQueueRetryWaitsForSonosToReplaceThePausedStream(t *testing.T) {
	for _, tc := range []struct {
		name, state, reason string
		observation         func(string) observation
	}{
		{"new grant starts", "playing", "", func(url string) observation {
			return observation{State: "playing", ContentID: url, Features: queueFeatures}
		}},
		{"different grant takes over", "held", "source_changed", func(string) observation {
			return observation{State: "playing", ContentID: fixtureGrantURL(2), Features: queueFeatures}
		}},
		{"old grant stays paused", "unknown", "start_unconfirmed", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p := &deferredQueuePlayer{}
				s, h := setupQueue(t, new(state.Memory), p)
				s.confirmInterval = 500 * time.Millisecond
				oldURL := fixtureGrantURL(1)
				s.links = &recoverableQueueLinks{stream: oldURL}
				const owner = "oidc:a"
				q := change(t, s, owner, "0", "missed-item", copies("append", "first-replacement", 1))
				q = change(t, s, owner, q.Revision, "retry-item", copies("append", "next", 1))
				q.State, q.StatusReason, q.CurrentItemID = "held", "source_changed", q.Items[0].ID
				if err := s.saveQueue(t.Context(), owner, q.Revision, &q, queueMutation{}); err != nil {
					t.Fatal(err)
				}
				zero := 0.
				paused := observation{State: "paused", ContentID: fixtureGrantURL(2), Position: &zero, Features: queueFeatures}
				p.set(paused)
				attempt := QueueCommand{Action: "skip"}
				if _, err := s.UpdateQueue(t.Context(), owner, "bed", q.Revision, "foreign-skip", attempt); !errors.Is(err, ErrBusy) {
					t.Fatalf("foreign paused source: %v", err)
				}
				paused.ContentID = oldURL
				p.set(paused)
				change(t, s, owner, q.Revision, "owned-skip", attempt)
				time.Sleep(2 * time.Second)
				synctest.Wait()
				before := snapshot(t, s, owner)
				urls := p.playURLs()
				if before.State != "starting" || before.CurrentItemID != q.Items[1].ID || len(h.started) != 0 || len(urls) != 1 {
					t.Fatalf("retry should await the new stream: %+v", before)
				}
				if tc.observation != nil {
					p.set(tc.observation(urls[0]))
					time.Sleep(s.confirmInterval)
				} else {
					time.Sleep(s.queueStartTimeout)
				}
				synctest.Wait()
				got := snapshot(t, s, owner)
				if got.State != tc.state || got.StatusReason != tc.reason || got.CurrentItemID != q.Items[1].ID || len(p.playURLs()) != 1 {
					t.Fatalf("unexpected retry result: %+v", got)
				}
				if tc.state == "playing" {
					if event := pull(t, h.started); event != "oidc:a:next:direct" {
						t.Fatal(event)
					}
				}
				if len(h.started) != 0 {
					t.Fatal("unexpected playback history")
				}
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
