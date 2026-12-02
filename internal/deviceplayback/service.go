// Package deviceplayback starts and observes playback on configured remote devices.
package deviceplayback

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/prayujt/wavelength/internal/listening"
	"github.com/prayujt/wavelength/internal/sharing"
)

var (
	ErrDisabled    = errors.New("speaker playback is not configured")
	ErrForbidden   = errors.New("you are not allowed to use speaker playback")
	ErrInvalid     = errors.New("invalid speaker playback request")
	ErrNotFound    = errors.New("playback device or track not found")
	ErrBusy        = errors.New("speaker is busy, grouped, or the request ID is already in use")
	ErrUnavailable = errors.New("speaker playback is unavailable")
)

const grantLifetime = 3 * time.Hour
const replayLifetime = time.Hour

type Result struct{ Status, SessionID string }
type linkService interface {
	CreatePlayback(context.Context, string, string, time.Duration) (sharing.Link, error)
	Revoke(context.Context, string, string) error
}
type listeningService interface {
	Start(context.Context, string, string, string, string, ...listening.StartOptions) (listening.Session, error)
	Report(context.Context, string, string, listening.Progress) (listening.Session, error)
	Finish(context.Context, string, string, string, listening.Progress) (listening.Session, error)
}
type requestKey struct{ owner, id string }
type playRequest struct {
	key     requestKey
	track   string
	target  target
	done    chan struct{}
	result  Result
	err     error
	created time.Time
}
type Service struct {
	ctx                              context.Context
	cancel                           context.CancelFunc
	links                            linkService
	history                          listeningService
	provider                         player
	devices                          []target
	owners                           map[string]struct{}
	confirmInterval, observeInterval time.Duration
	confirmAttempts, missedLimit     int
	mu                               sync.Mutex
	requests                         map[requestKey]*playRequest
	active                           map[string]*playRequest
	closed                           bool
	wg                               sync.WaitGroup
}

func New(ctx context.Context, cfg Config, links *sharing.Service, history *listening.Service) (*Service, error) {
	if cfg == (Config{}) {
		return nil, nil
	}
	if links == nil || history == nil {
		return nil, ErrInvalid
	}
	base, devices, owners, err := parseConfig(cfg)
	if err != nil {
		return nil, err
	}
	return newService(ctx, newHomeAssistant(base, cfg.Token), links, history, devices, owners), nil
}

func newService(ctx context.Context, provider player, links linkService, history listeningService, devices []target, owners map[string]struct{}) *Service {
	ctx, cancel := context.WithCancel(ctx)
	return &Service{ctx: ctx, cancel: cancel, provider: provider, links: links, history: history, devices: devices, owners: owners,
		confirmInterval: 500 * time.Millisecond, observeInterval: 3 * time.Second, confirmAttempts: 10, missedLimit: 4,
		requests: make(map[requestKey]*playRequest), active: make(map[string]*playRequest)}
}

// Close stops observers without stopping physical speakers or revoking audio they may still need.
func (s *Service) Close() {
	s.mu.Lock()
	s.closed = true
	s.cancel()
	s.mu.Unlock()
	s.wg.Wait()
}

func (s *Service) List(owner string) ([]Device, error) {
	if _, ok := s.owners[owner]; !ok {
		return nil, ErrForbidden
	}
	list := make([]Device, 0, len(s.devices))
	for _, d := range s.devices {
		list = append(list, d.Device)
	}
	return list, nil
}

func (s *Service) Play(ctx context.Context, owner, trackID, deviceID, id string) (Result, error) {
	if _, ok := s.owners[owner]; !ok {
		return Result{}, ErrForbidden
	}
	if !requestID.MatchString(id) || !publicID.MatchString(deviceID) || trackID == "" || len(trackID) > 128 || strings.TrimSpace(trackID) != trackID {
		return Result{}, ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	var dst *target
	for i := range s.devices {
		if s.devices[i].ID == deviceID {
			dst = &s.devices[i]
			break
		}
	}
	if dst == nil {
		return Result{}, ErrNotFound
	}
	key := requestKey{owner, id}
	s.mu.Lock()
	if s.closed || s.ctx.Err() != nil {
		s.mu.Unlock()
		return Result{}, ErrUnavailable
	}
	if r := s.requests[key]; r != nil && (time.Since(r.created) < replayLifetime || s.active[r.target.ID] == r) {
		s.mu.Unlock()
		if r.target.ID != deviceID || r.track != trackID {
			return Result{}, ErrBusy
		}
		return await(ctx, r)
	}
	if s.active[deviceID] != nil {
		s.mu.Unlock()
		return Result{}, ErrBusy
	}
	for k, r := range s.requests {
		if time.Since(r.created) >= replayLifetime && s.active[r.target.ID] != r {
			delete(s.requests, k)
		}
	}
	if len(s.requests) >= 4096 {
		s.mu.Unlock()
		return Result{}, ErrUnavailable
	}
	r := &playRequest{key: key, track: trackID, target: *dst, created: time.Now(), done: make(chan struct{})}
	s.requests[key], s.active[deviceID] = r, r
	s.wg.Add(1)
	s.mu.Unlock()
	go s.run(r)
	return await(ctx, r)
}

func await(ctx context.Context, r *playRequest) (Result, error) {
	select {
	case <-r.done:
		return r.result, r.err
	case <-ctx.Done():
		return Result{}, ctx.Err()
	}
}

func (s *Service) run(r *playRequest) {
	defer s.wg.Done()
	defer func() { s.mu.Lock(); delete(s.active, r.target.ID); s.mu.Unlock() }()
	reply := func(v Result, err error) { r.result, r.err = v, err; close(r.done) }
	before, err := s.provider.state(s.ctx, r.target.entity)
	if err != nil || before.State == "unavailable" || before.State == "unknown" || !before.PlaySupported {
		reply(Result{}, ErrUnavailable)
		return
	}
	if before.Grouped || before.State == "playing" || before.State == "paused" || before.State == "buffering" {
		reply(Result{}, ErrBusy)
		return
	}
	link, err := s.links.CreatePlayback(s.ctx, r.key.owner, r.track, grantLifetime)
	if errors.Is(err, sharing.ErrNotFound) {
		reply(Result{}, ErrNotFound)
		return
	}
	if err != nil {
		reply(Result{}, ErrUnavailable)
		return
	}
	if err := s.provider.play(s.ctx, r.target.entity, link.URL); errors.Is(err, errRejected) {
		s.revoke(r, link.Grant.ID)
		reply(Result{}, ErrUnavailable)
		return
	}
	// A network error can happen after HA received the command. Observe it; never resend.
	var first observation
	for i := 0; i < s.confirmAttempts; i++ {
		if !wait(s.ctx, s.confirmInterval) {
			break
		}
		sample, err := s.provider.state(s.ctx, r.target.entity)
		if err == nil && sample.State == "playing" && sample.hasContent(link.URL) {
			first = sample
			break
		}
	}
	if first.State == "" {
		reply(Result{Status: "unconfirmed"}, nil)
		return
	}
	// Namespace remote-play keys so they cannot collide with app-generated listen IDs.
	id := fmt.Sprintf("ha-%x", sha256.Sum256([]byte(r.key.owner+"\x00"+r.key.id)))
	session, err := s.history.Start(s.ctx, r.key.owner, r.track, "direct", id, listening.StartOptions{CountPlay: true})
	if err != nil {
		reply(Result{Status: "playing"}, nil)
		return
	}
	reply(Result{Status: "playing", SessionID: session.ID}, nil)
	s.observe(r, link, session.ID, first)
}

func (s *Service) revoke(r *playRequest, id string) {
	ctx, cancel := context.WithTimeout(s.ctx, 3*time.Second)
	defer cancel()
	_ = s.links.Revoke(ctx, r.key.owner, id)
}

func wait(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func millis(seconds *float64) (int64, bool) {
	if seconds == nil || math.IsNaN(*seconds) || math.IsInf(*seconds, 0) || *seconds < 0 || *seconds > float64(grantLifetime/time.Second)*10 {
		return 0, false
	}
	return int64(*seconds * 1000), true
}

// Only credit elapsed sound when two adjacent samples of the same URI show
// plausible progress. Stale anchors, seeks, pauses and outages are not time listened.
func (s *Service) observe(r *playRequest, link sharing.Link, id string, last observation) {
	ctx, cancel := context.WithTimeout(s.ctx, grantLifetime)
	defer cancel()
	lastAt := time.Now()
	pos, _ := millis(last.Position)
	var listened int64
	missed := 0
	report := func(playing bool) {
		_, _ = s.history.Report(ctx, r.key.owner, id, listening.Progress{PositionMS: pos, ListenedMS: listened, Playing: playing})
	}
	for wait(ctx, s.observeInterval) {
		next, err := s.provider.state(ctx, r.target.entity)
		now := time.Now()
		if err != nil || next.State == "unknown" || next.State == "unavailable" {
			missed++
			if missed >= s.missedLimit {
				if s.ctx.Err() == nil {
					report(false)
				}
				return
			}
			continue
		}
		matching := next.hasContent(link.URL)
		idle := next.State == "idle" || next.State == "off" || next.State == "standby"
		// HA reports no URI on some transitions. Do not assign an outcome to a lost/ambiguous source.
		if !matching || idle {
			if idle {
				if matching {
					if p, ok := millis(next.Position); ok {
						pos = p
					}
				}
				duration, ok := millis(last.Duration)
				outcome := "stopped"
				// Completion is only credited with a reported near-end position and an idle transition.
				if ok && duration > 0 && pos >= duration-1000 && last.State == "playing" {
					outcome = "completed"
				}
				_, _ = s.history.Finish(ctx, r.key.owner, id, outcome, listening.Progress{PositionMS: pos, ListenedMS: listened})
				s.revoke(r, link.Grant.ID)
			} else if next.ContentID != "" {
				// A different source ended observation, but it may not have been a deliberate skip.
				report(false)
				s.revoke(r, link.Grant.ID)
			} else {
				missed++
				if missed < s.missedLimit {
					continue
				}
				report(false)
			}
			return
		}
		if p, ok := millis(next.Position); ok {
			previous, known := millis(last.Position)
			elapsed := now.Sub(lastAt).Milliseconds()
			delta := p - previous
			newer := last.PositionAt.IsZero() || next.PositionAt.IsZero() || next.PositionAt.After(last.PositionAt)
			if missed == 0 && newer && known && last.State == "playing" && next.State == "playing" && delta > 0 && delta <= elapsed+1000 {
				listened += min(delta, elapsed)
			}
			pos = p
		}
		missed = 0
		report(next.State == "playing")
		last, lastAt = next, now
	}
}
