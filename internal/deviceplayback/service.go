// Package deviceplayback starts and observes playback on configured remote devices.
package deviceplayback

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"

	"strings"
	"sync"
	"time"

	"github.com/prayujt/wavelength/internal/listening"
	"github.com/prayujt/wavelength/internal/sharing"
	"github.com/prayujt/wavelength/internal/state"
)

var (
	ErrDisabled               = errors.New("speaker playback is not configured")
	ErrForbidden              = errors.New("you are not allowed to use speaker playback")
	ErrInvalid                = errors.New("invalid speaker playback request")
	ErrNotFound               = errors.New("playback device or track not found")
	ErrBusy                   = errors.New("speaker is busy, grouped, or the request ID is already in use")
	ErrUnavailable            = errors.New("speaker playback is unavailable")
	ErrNativeQueueUnconfirmed = errors.New("Sonos native queue could not be verified empty")
)

const grantLifetime = 3 * time.Hour
const replayLifetime = time.Hour
const queueStartTimeout = time.Minute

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
	rooms                            map[string]target // immutable configured single-room targets
	owners                           map[string]struct{}
	confirmInterval, observeInterval time.Duration
	queueStartTimeout                time.Duration
	confirmAttempts, missedLimit     int
	mu                               sync.Mutex
	requests                         map[requestKey]*playRequest
	active                           map[string]*playRequest
	queues                           map[string]*queueDevice
	roomLeases                       map[string]bool
	queueStore                       state.Store
	queueTrack                       QueueTrackLookup
	queueActive                      map[string]bool // shared arbitration with one-shot Play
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
	queues := make(map[string]*queueDevice, len(devices))
	rooms := make(map[string]target, len(devices))
	for _, device := range devices {
		queues[device.ID] = &queueDevice{target: device}
		rooms[device.ID] = device
	}
	return &Service{ctx: ctx, cancel: cancel, provider: provider, links: links, history: history, devices: devices, rooms: rooms, owners: owners,
		confirmInterval: 500 * time.Millisecond, observeInterval: 3 * time.Second, confirmAttempts: 10, missedLimit: 4,
		queueStartTimeout: queueStartTimeout,
		requests:          make(map[requestKey]*playRequest), active: make(map[string]*playRequest), queues: queues, roomLeases: make(map[string]bool), queueActive: make(map[string]bool)}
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
	key := requestKey{owner, id}
	s.mu.Lock()
	d := s.queues[deviceID]
	if d == nil {
		s.mu.Unlock()
		return Result{}, ErrNotFound
	}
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
	if s.active[deviceID] != nil || s.queueActive[deviceID] {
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
	if !s.reserveRooms(d.target) {
		s.mu.Unlock()
		return Result{}, ErrBusy
	}
	r := &playRequest{key: key, track: trackID, target: d.target, created: time.Now(), done: make(chan struct{})}
	s.requests[key], s.active[deviceID] = r, r
	s.wg.Add(1)
	s.mu.Unlock()
	go s.run(d, r)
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

func (s *Service) run(d *queueDevice, r *playRequest) {
	defer s.wg.Done()
	defer func() {
		s.mu.Lock()
		delete(s.active, d.ID)
		if !s.queueActive[d.ID] {
			s.releaseRooms(d.target)
		}
		s.mu.Unlock()
	}()
	reply := func(v Result, err error) { r.result, r.err = v, err; close(r.done) }
	route, source, err := s.preflightStart(s.ctx, d, r.key.owner, QueueSnapshot{})
	if err != nil {
		if len(d.members) == 0 && errors.Is(err, ErrUnsupported) {
			err = ErrUnavailable // preserve the legacy one-shot response
		}
		reply(Result{}, err)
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
	if source.recheck {
		before, err := s.observeRoute(s.ctx, r.target, route)
		if err != nil || !source.allows(before) || playSupport(before) != nil {
			s.revoke(r, link.Grant.ID)
			reply(Result{}, ErrBusy)
			return
		}
	} else if len(d.members) != 0 {
		route, err = s.prepareGroup(s.ctx, r.target, route)
		if err != nil {
			s.revoke(r, link.Grant.ID)
			reply(Result{}, err)
			return
		}
	}
	first, err := s.playAndConfirm(r.target, route, source, link.URL)
	if err != nil {
		s.revoke(r, link.Grant.ID)
		reply(Result{}, err)
		return
	}
	if first.State == "" {
		reply(Result{Status: "unconfirmed"}, nil)
		return
	}
	// Namespace remote-play keys so they cannot collide with app-generated listen IDs.
	id := fmt.Sprintf("ha-%x", sha256.Sum256([]byte(r.key.owner+"\x00"+r.key.id)))
	run := &queueRun{owner: r.key.owner, directTrack: r.track, route: route, link: link, progress: newPlaybackProgress(first, time.Now())}
	s.startQueueHistory(run, r.track, id)
	d.mu.Lock()
	d.run = run
	d.mu.Unlock()
	reply(Result{Status: "playing", SessionID: run.session}, nil)
	s.watchQueue(d, run)
}

func (s *Service) playAndConfirm(t target, route playbackRoute, source handoffSource, grant string) (observation, error) {
	if err := s.preparePlayback(t, route, source); err != nil {
		return observation{}, err
	}
	ctx, cancel := context.WithTimeout(s.ctx, s.queueStartTimeout)
	defer cancel()
	if err := s.provider.play(ctx, route.coordinator, grant); errors.Is(err, errRejected) {
		return observation{}, ErrUnavailable
	}
	// A network error can happen after HA received the command. Observe it; never resend.
	for wait(ctx, s.confirmInterval) {
		sample, err := s.observeRoute(ctx, t, route)
		if err == nil && sample.State == "playing" && sample.hasContent(grant) {
			return sample, nil
		}
		if errors.Is(err, ErrBusy) || err == nil && source.replacedByOtherPlayback(sample, grant) {
			break
		}
	}
	return observation{}, nil
}

func (s *Service) preparePlayback(t target, route playbackRoute, source handoffSource) error {
	preparer, ok := s.provider.(playbackPreparer)
	if !ok {
		return nil
	}
	before, err := s.observeRoute(s.ctx, t, route)
	if err != nil {
		return err
	}
	if !before.available() {
		return ErrUnavailable
	}
	if (source.recheck && !source.allows(before)) || (!source.recheck && !idleForPlay(before)) {
		return ErrBusy
	}
	if before.Features&featureClearPlaylist == 0 {
		return ErrUnsupported
	}
	if err := playSupport(before); err != nil {
		return err
	}
	if err := preparer.preparePlayback(s.ctx, route.coordinator); err != nil {
		return err
	}
	after, err := s.observeRoute(s.ctx, t, route)
	if err != nil {
		return err
	}
	// Clearing a stopped entry can leave the old source in place or reset
	// the speaker to idle. Reject a new source or a resumed track.
	idle := idleForPlay(after) && (after.ContentID == before.ContentID || after.ContentID == "" && !after.HasMediaMetadata)
	if !idle && !(source.recheck && source.allows(after)) {
		return ErrBusy
	}
	return playSupport(after)
}

func (s *Service) revoke(r *playRequest, id string) {
	s.revokeGrant(r.key.owner, id)
}

func (s *Service) revokeGrant(owner, id string) {
	ctx, cancel := context.WithTimeout(s.ctx, 3*time.Second)
	defer cancel()
	_ = s.links.Revoke(ctx, owner, id)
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
