package deviceplayback

import (
	"testing"
	"testing/synctest"
	"time"

	"github.com/prayujt/wavelength/internal/state"
)

func TestQueuePausedAtEndDoesNotAdvanceWithoutEvidence(t *testing.T) {
	for _, tc := range []struct {
		name, want string
		at         time.Duration
		changeEnd  func(*observation)
		control    string
	}{
		{name: "early reset", at: 98 * time.Second, want: "paused"},
		{name: "ordinary near-end pause", want: "paused", changeEnd: func(o *observation) { pos := 99.; o.Position = &pos }},
		{name: "old position timestamp", want: "paused", changeEnd: func(o *observation) { o.PositionAt = o.PositionAt.Add(-time.Minute) }},
		{name: "old state timestamp", want: "paused", changeEnd: func(o *observation) { o.StateSince = o.StateSince.Add(-time.Minute) }},
		{name: "changed duration", want: "paused", changeEnd: func(o *observation) { d := 120.; o.Duration = &d }},
		{name: "another source", want: "held", changeEnd: func(o *observation) { o.ContentID = fixtureGrantURL(99) }},
		{name: "group drift", want: "held", changeEnd: func(o *observation) { o.Grouped = true }},
		{name: "explicit pause", want: "paused", control: "pause"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p := &deferredQueuePlayer{queuePlayer{current: queueIdle(), commands: make(chan QueueCommand, 1)}}
				s, h := setupQueue(t, new(state.Memory), p)
				s.confirmInterval, s.observeInterval = 500*time.Millisecond, 3*time.Second
				const owner = "oidc:a"
				q := change(t, s, owner, "0", "add-three", copies("append", "tone", 3))
				change(t, s, owner, q.Revision, "start-three", QueueCommand{Action: "start"})
				synctest.Wait()
				began := time.Now()
				zero, duration := 0., 100.
				playing := observation{State: "playing", ContentID: p.playURLs()[0], Position: &zero, Duration: &duration,
					StateSince: began, PositionAt: began, PlaySupported: true, Features: queueFeatures}
				p.set(playing)
				time.Sleep(s.confirmInterval)
				pull(t, h.started)
				at := tc.at
				if at == 0 {
					at = 99700 * time.Millisecond
				}
				time.Sleep(time.Until(began.Add(at)))
				if tc.control != "" {
					cur := snapshot(t, s, owner)
					change(t, s, owner, cur.Revision, "pause-near-end", QueueCommand{Action: tc.control})
				}
				end := playing
				end.State, end.StateSince, end.PositionAt = "paused", time.Now(), time.Now().Add(-time.Millisecond)
				if tc.changeEnd != nil {
					tc.changeEnd(&end)
				}
				p.set(end)
				time.Sleep(3 * s.observeInterval)
				synctest.Wait()
				if got := snapshot(t, s, owner); got.State != tc.want || got.CurrentItemID != q.Items[0].ID || len(got.Items) != 3 ||
					len(p.playURLs()) != 1 || len(h.started) != 0 || len(h.ended) != 0 {
					t.Fatalf("advanced without evidence: %+v", got)
				}
			})
		})
	}
}

func TestQueuePausedEndRechecksBeforeStartingNext(t *testing.T) {
	for _, mode := range []string{"resumed", "new pause epoch", "different stream", "group drift"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p := &deferredQueuePlayer{queuePlayer{current: queueIdle()}}
				s, h := setupQueue(t, new(state.Memory), p)
				links := &handoffLinks{}
				s.links = links
				s.confirmInterval, s.observeInterval = 500*time.Millisecond, 3*time.Second
				const owner = "oidc:a"
				q := change(t, s, owner, "0", "add-two-copies", copies("append", "tone", 2))
				change(t, s, owner, q.Revision, "start-two", QueueCommand{Action: "start"})
				synctest.Wait()
				began := time.Now()
				zero, duration := 0., 100.
				o := observation{State: "playing", ContentID: p.playURLs()[0], Position: &zero, Duration: &duration,
					StateSince: began, PositionAt: began, PlaySupported: true, Features: queueFeatures}
				p.set(o)
				time.Sleep(s.confirmInterval)
				pull(t, h.started)
				time.Sleep(time.Until(began.Add(99700 * time.Millisecond)))
				o.State, o.StateSince, o.PositionAt = "paused", time.Now(), time.Now().Add(-time.Millisecond)
				// Inject the external action while preparing the successor,
				// after completion but before the final read of the speaker.
				links.beforeSecond = func() {
					switch mode {
					case "resumed":
						o.State = "playing"
					case "new pause epoch":
						o.StateSince = time.Now()
					case "different stream":
						o.ContentID = fixtureGrantURL(99)
					case "group drift":
						o.Grouped = true
					}
					p.set(o)
				}
				p.set(o)
				time.Sleep(s.observeInterval)
				synctest.Wait()
				if got := pull(t, h.ended); got != "completed" {
					t.Fatal(got)
				}
				if got := snapshot(t, s, owner); got.State != "held" || got.StatusReason != "speaker_not_idle" ||
					got.CurrentItemID != q.Items[1].ID || len(got.Items) != 1 || len(p.playURLs()) != 1 || len(h.started) != 0 {
					t.Fatalf("source changed after completion: %+v", got)
				}
			})
		})
	}
}
