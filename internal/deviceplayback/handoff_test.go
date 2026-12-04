package deviceplayback

import (
	"context"
	"encoding/base64"
	"strings"
	"testing"
	"time"

	"github.com/prayujt/wavelength/internal/sharing"
	"github.com/prayujt/wavelength/internal/state"
)

func fixtureGrantURL(id byte) string {
	var key [32]byte
	key[0] = id
	return "https://audio.example.test/play/" + base64.RawURLEncoding.EncodeToString(key[:]) + "/audio.mp3"
}

type handoffLinks struct {
	calls        byte
	beforeSecond func()
}

func (l *handoffLinks) CreatePlayback(context.Context, string, string, time.Duration) (sharing.Link, error) {
	l.calls++
	if l.calls == 2 && l.beforeSecond != nil {
		l.beforeSecond()
	}
	return sharing.Link{URL: fixtureGrantURL(l.calls)}, nil
}

func (*handoffLinks) Revoke(context.Context, string, string) error { return nil }

func TestQueueHandoffWithStaleWavelengthGrant(t *testing.T) {
	stale := fixtureGrantURL(99)
	for _, tc := range []struct {
		name       string
		edit       func(*queueRun, *observation)
		recheck    func(*observation)
		wantReason string
	}{
		{name: "corroborated idle and exact recheck"},
		{name: "early idle", edit: func(r *queueRun, _ *observation) { r.progress.began = time.Now().Add(-20 * time.Second) }, wantReason: "source_changed"},
		{name: "missing duration", edit: func(r *queueRun, _ *observation) { r.progress.duration = 0 }, wantReason: "source_changed"},
		{name: "observation gap", edit: func(r *queueRun, _ *observation) { r.progress.missed++ }, wantReason: "source_changed"},
		{name: "playing another grant", edit: func(_ *queueRun, o *observation) { o.State = "playing" }, wantReason: "source_changed"},
		{name: "same host unrelated path", edit: func(_ *queueRun, o *observation) { o.ContentID = "https://audio.example.test/other/audio.mp3" }, wantReason: "source_changed"},
		{name: "native marker is not a grant", edit: func(_ *queueRun, o *observation) { o.ContentID = "x-rincon-queue:RINCON_00112233445501400#0" }, wantReason: "source_changed"},
		{name: "idle with metadata", edit: func(_ *queueRun, o *observation) { o.HasMediaMetadata = true }, wantReason: "source_changed"},
		{name: "regrouped", edit: func(_ *queueRun, o *observation) { o.Grouped = true }, wantReason: "speaker_grouped"},
		{name: "different grant on recheck", recheck: func(o *observation) { o.ContentID = fixtureGrantURL(98) }, wantReason: "speaker_not_idle"},
		{name: "cleared grant on recheck", recheck: func(o *observation) { o.ContentID = "" }, wantReason: "speaker_not_idle"},
		{name: "metadata appears on recheck", recheck: func(o *observation) { p := 0.; o.Position = &p }, wantReason: "speaker_not_idle"},
		{name: "new group on recheck", recheck: func(o *observation) { o.Grouped = true }, wantReason: "speaker_not_idle"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := &queuePlayer{current: queueIdle(), duration: 99.857}
			s, h := setupQueue(t, new(state.Memory), p)
			end := queueIdle()
			end.ContentID = stale
			s.links = &handoffLinks{beforeSecond: func() {
				if tc.recheck != nil {
					fresh := end
					tc.recheck(&fresh)
					p.set(fresh)
				}
			}}
			q := change(t, s, "oidc:a", "0", "stale-append", copies("append", "track", 2))
			change(t, s, "oidc:a", q.Revision, "stale-start", QueueCommand{Action: "start"})
			pull(t, h.started)
			d := s.lookupTarget("bed")
			d.mu.Lock()
			// Corroborate the 99.857-second end without waiting a full track or
			// crediting extrapolated time. No metadata is reported in the idle sample.
			d.run.progress.began = time.Now().Add(-99740 * time.Millisecond)
			if tc.edit != nil {
				tc.edit(d.run, &end)
			}
			p.set(end)
			d.mu.Unlock()
			if tc.wantReason == "" {
				if outcome := pull(t, h.ended); outcome != "completed" {
					t.Fatal(outcome)
				}
				pull(t, h.started)
				if now := awaitQueue(t, s, "playing"); now.CurrentItemID != q.Items[1].ID || len(p.playURLs()) != 2 {
					t.Fatal("next copy did not start exactly once")
				}
			} else {
				now := awaitQueue(t, s, "held")
				wantCurrent := q.Items[0].ID
				if tc.recheck != nil {
					wantCurrent = q.Items[1].ID
				}
				if now.StatusReason != tc.wantReason || now.CurrentItemID != wantCurrent || len(p.playURLs()) != 1 {
					t.Fatalf("unexpected hold: %+v", now)
				}
			}
			for len(h.reports) > 0 {
				if got := <-h.reports; got.ListenedMS != 0 {
					t.Fatal("credited stale position as listening")
				}
			}
		})
	}
}

func TestStaleGrantRequiresCanonicalSameOriginURL(t *testing.T) {
	grant, stale := fixtureGrantURL(1), fixtureGrantURL(2)
	if !sameOriginPlaybackURL(stale, grant) {
		t.Fatal("canonical grant was refused")
	}
	for _, candidate := range []string{
		stale + "?", stale + "?x=1", stale + "#", stale + "#fragment", stale + "/extra",
		strings.Replace(stale, "https://", "http://", 1), strings.Replace(stale, ".test/", ".test:443/", 1),
		strings.Replace(stale, "https://", "https://user@", 1), strings.Replace(stale, "/play/", "/other/", 1),
		strings.Replace(stale, "/audio", "/%61udio", 1), strings.Replace(stale, "/audio", "/wrong", 1),
		strings.Replace(stale, "A/audio", "B/audio", 1), // noncanonical final base64 bits
		"https://other.example.test" + strings.TrimPrefix(stale, "https://audio.example.test"),
	} {
		if sameOriginPlaybackURL(candidate, grant) {
			t.Fatal("accepted a noncanonical or different-origin grant")
		}
	}
}
