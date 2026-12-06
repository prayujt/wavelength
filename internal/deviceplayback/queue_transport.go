package deviceplayback

import (
	"context"
	"crypto/rand"
	"errors"
	"time"

	"github.com/prayujt/wavelength/internal/listening"
	"github.com/prayujt/wavelength/internal/sharing"
)

type queueRun struct {
	owner, item, session, directTrack string
	route                             playbackRoute
	link                              sharing.Link
	progress                          playbackProgress
	control                           string
	controlAt                         time.Time
	startSentAt                       time.Time
	startSource                       handoffSource
	seekMS                            int64
}

func (s *Service) reserveQueue(d *queueDevice) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.ctx.Err() != nil {
		return ErrUnavailable
	}
	if !s.reserveRooms(d.target) {
		return ErrBusy
	}
	s.queueActive[d.ID] = true
	return nil
}

func (s *Service) releaseQueue(d *queueDevice) {
	d.run = nil
	s.mu.Lock()
	delete(s.queueActive, d.ID)
	if s.active[d.ID] == nil {
		s.releaseRooms(d.target)
	}
	s.mu.Unlock()
}

func idleForPlay(o observation) bool {
	return o.State == "idle" || o.State == "off" || o.State == "standby"
}

func playAllowed(o observation) error {
	if o.Grouped {
		return ErrBusy
	}
	if !o.available() {
		return ErrUnavailable
	}
	if !idleForPlay(o) {
		return ErrBusy
	}
	return playSupport(o)
}

func playSupport(o observation) error {
	if !o.PlaySupported && o.Features&featurePlayMedia == 0 {
		return ErrUnsupported
	}
	return nil
}

func (s *Service) queueTransport(ctx context.Context, d *queueDevice, owner string, q QueueSnapshot, m queueMutation, c QueueCommand, adopted bool) (QueueSnapshot, error) {
	run := d.run
	if run != nil && (run.owner != owner || (!adopted && (run.item == "" || run.item != q.CurrentItemID))) {
		return QueueSnapshot{}, ErrBusy
	}
	if run == nil {
		switch c.Action {
		case "stop":
			// A detached current item may be discarded, never remotely stopped.
			consumeCurrent(&q)
			q.State, q.StatusReason = "idle", ""
		case "start", "skip":
			var skipped QueueSnapshot
			if c.Action == "skip" {
				skipped = q
				consumeCurrent(&q)
			}
			if len(q.Items) == 0 {
				if c.Action == "start" {
					return QueueSnapshot{}, ErrNotFound
				}
				q.State, q.StatusReason = "idle", ""
				break
			}
			if err := s.reserveQueue(d); err != nil {
				return QueueSnapshot{}, err
			}
			route, source, err := s.preflightStart(ctx, d, owner, skipped)
			if err != nil {
				s.releaseQueue(d)
				return QueueSnapshot{}, err
			}
			selectCurrent(&q)
			if err := s.saveQueue(ctx, owner, q.Revision, &q, m); err != nil {
				s.releaseQueue(d)
				return QueueSnapshot{}, err
			}
			s.launchQueue(d, owner, q, route, source)
			return q, nil
		default:
			return QueueSnapshot{}, ErrBusy
		}
		if err := s.saveQueue(ctx, owner, q.Revision, &q, m); err != nil {
			return QueueSnapshot{}, err
		}
		return q, nil
	}
	if run.control != "" || q.State == "starting" || c.Action == "start" {
		return QueueSnapshot{}, ErrBusy
	}
	adapter, ok := s.provider.(transportPlayer)
	if !ok {
		return QueueSnapshot{}, ErrUnsupported
	}
	before, err := s.observeRoute(ctx, d.target, run.route)
	if errors.Is(err, ErrBusy) {
		return QueueSnapshot{}, ErrBusy
	}
	if err != nil || !before.available() {
		return QueueSnapshot{}, ErrUnavailable
	}
	if !before.hasContent(run.link.URL) || (before.State != "playing" && before.State != "paused") {
		return QueueSnapshot{}, ErrBusy
	}
	var feature uint64
	switch c.Action {
	case "pause":
		feature = featurePause
	case "resume":
		feature = featurePlay
	case "seek":
		feature = featureSeek
	case "stop", "skip":
		feature = featureStop
	}
	if before.Features&feature == 0 {
		return QueueSnapshot{}, ErrUnsupported
	}
	if c.Action == "pause" && before.State == "paused" || c.Action == "resume" && before.State == "playing" {
		q.State, q.StatusReason = before.State, ""
		if err := s.saveQueue(ctx, owner, q.Revision, &q, m); err != nil {
			return QueueSnapshot{}, err
		}
		return q, nil
	}
	if duration, ok := millis(before.Duration); c.Action == "seek" && ok && duration > 0 && c.PositionMS > duration {
		return QueueSnapshot{}, ErrInvalid
	}
	q.StatusReason = "control_pending"
	if err := s.saveQueue(ctx, owner, q.Revision, &q, m); err != nil {
		return QueueSnapshot{}, err
	}
	if adopted {
		s.attachDirectQueue(d, q.CurrentItemID)
	}
	// From here use the service context: a caller disconnect cannot roll back a
	// durable intent. Never retry a command after any transport error.
	fresh, err := s.observeRoute(s.ctx, d.target, run.route)
	if err != nil || fresh.State != before.State || !fresh.hasContent(run.link.URL) || fresh.Features&feature == 0 {
		s.abandonQueue(d, run, &q, "held", "control_preflight_changed", false)
		return q, nil
	}
	sentAt := time.Now()
	if err := adapter.control(s.ctx, run.route.coordinator, c.Action, c.PositionMS); err != nil {
		if s.ctx.Err() != nil {
			return q, nil
		}
		if errors.Is(err, errRejected) {
			q.StatusReason = "command_rejected"
		} else {
			s.abandonQueue(d, run, &q, "unknown", "control_unconfirmed", false)
			return q, nil
		}
		_ = s.saveQueue(s.ctx, owner, q.Revision, &q, queueMutation{})
		return q, nil
	}
	run.control, run.controlAt, run.seekMS = c.Action, sentAt, c.PositionMS
	run.progress.interrupt()
	return q, nil
}

func selectCurrent(q *QueueSnapshot) {
	q.CurrentItemID, q.PositionMS = q.Items[0].ID, 0
	q.State, q.StatusReason = "starting", ""
}

func consumeCurrent(q *QueueSnapshot) {
	if q.CurrentItemID != "" && len(q.Items) != 0 && q.Items[0].ID == q.CurrentItemID {
		q.Items = q.Items[1:]
	}
	q.CurrentItemID, q.PositionMS = "", 0
}

// Called under the device lock by an already-counted operation or worker.
func (s *Service) launchQueue(d *queueDevice, owner string, q QueueSnapshot, route playbackRoute, source handoffSource) {
	run := &queueRun{owner: owner, item: q.CurrentItemID, route: route}
	d.run = run
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		d.mu.Lock()
		if d.run != run || s.ctx.Err() != nil {
			d.mu.Unlock()
			return
		}
		ok := s.startQueueItem(d, run, q.Items[0], source)
		d.mu.Unlock()
		if ok {
			s.watchQueue(d, run)
		}
	}()
}

func (s *Service) ownedSnapshot(d *queueDevice, run *queueRun) (QueueSnapshot, error) {
	record, err := s.readQueues(s.ctx, run.owner)
	if err != nil {
		return QueueSnapshot{}, err
	}
	q := record.snapshot(d.ID)
	if q.CurrentItemID != run.item || len(q.Items) == 0 || q.Items[0].ID != run.item {
		return QueueSnapshot{}, ErrConflict
	}
	q.PositionMS = run.progress.pos
	return q, nil
}

func (s *Service) startQueueItem(d *queueDevice, run *queueRun, item QueueItem, source handoffSource) bool {
	q, err := s.ownedSnapshot(d, run)
	if err != nil {
		s.releaseQueue(d)
		return false
	}
	link, err := s.links.CreatePlayback(s.ctx, run.owner, item.TrackID, grantLifetime)
	if err != nil {
		reason := "grant_unavailable"
		if errors.Is(err, sharing.ErrNotFound) {
			reason = "track_unavailable"
		}
		s.abandonQueue(d, run, &q, "held", reason, false)
		return false
	}
	run.link = link
	switch {
	case source.recheck:
		// Never regroup during automatic advance, including after an explicit skip.
		before, err := s.observeRoute(s.ctx, d.target, run.route)
		if err != nil || !source.allows(before) || playSupport(before) != nil {
			s.abandonQueue(d, run, &q, "held", "speaker_not_idle", true)
			return false
		}
		run.startSource = source
	case len(d.members) != 0:
		run.route, err = s.prepareGroup(s.ctx, d.target, run.route)
		if err != nil {
			s.abandonQueue(d, run, &q, "held", "group_unconfirmed", true)
			return false
		}
	default:
		if _, err := s.preflight(s.ctx, d.target, ""); err != nil {
			s.abandonQueue(d, run, &q, "held", "speaker_not_idle", true)
			return false
		}
	}
	if err := s.preparePlayback(d.target, run.route, source); err != nil {
		reason := "speaker_not_idle"
		if errors.Is(err, ErrNativeQueueUnconfirmed) {
			reason = "native_queue_unconfirmed"
		}
		s.abandonQueue(d, run, &q, "held", reason, true)
		return false
	}
	if s.ctx.Err() != nil {
		return false
	}
	// Start the budget at dispatch, not after HA returns: a transport error
	// is not proof that the command failed, and must never trigger a second play.
	run.startSentAt = time.Now()
	ctx, cancel := context.WithDeadline(s.ctx, run.startSentAt.Add(s.queueStartTimeout))
	defer cancel()
	if err := s.provider.play(ctx, run.route.coordinator, link.URL); errors.Is(err, errRejected) {
		s.abandonQueue(d, run, &q, "held", "command_rejected", true)
		return false
	}
	return true // possibly delivered; observe, never resend
}

func (s *Service) watchQueue(d *queueDevice, run *queueRun) {
	expires := run.link.Grant.ExpiresAt
	if expires.IsZero() {
		expires = time.Now().Add(grantLifetime)
	}
	startDeadline := run.startSentAt.Add(s.queueStartTimeout)
	if expires.Before(startDeadline) {
		startDeadline = expires
	}
	for {
		interval := s.observeInterval
		if run.progress.last.State == "" {
			interval = min(s.confirmInterval, max(0, time.Until(startDeadline)))
		}
		if !wait(s.ctx, interval) {
			return
		}
		d.mu.Lock()
		if d.run != run || s.ctx.Err() != nil {
			d.mu.Unlock()
			return
		}
		keep := s.pollQueue(d, run, startDeadline, expires)
		d.mu.Unlock()
		if !keep {
			return
		}
	}
}

func (s *Service) pollQueue(d *queueDevice, run *queueRun, startDeadline, expires time.Time) bool {
	var q QueueSnapshot
	if run.item != "" {
		var err error
		q, err = s.ownedSnapshot(d, run)
		if err != nil {
			if s.ctx.Err() == nil {
				s.reportRun(run, false)
			}
			s.releaseQueue(d)
			return false
		}
	}
	ctx := s.ctx
	awaitingStart := run.progress.last.State == ""
	if awaitingStart {
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, startDeadline)
		defer cancel()
	}
	next, err := s.observeRoute(ctx, d.target, run.route)
	if s.ctx.Err() != nil {
		return false
	}
	now := time.Now()
	if !now.Before(expires) {
		s.abandonQueue(d, run, &q, "unknown", "grant_expired", false)
		return false
	}
	if awaitingStart {
		if !now.Before(startDeadline) {
			s.abandonQueue(d, run, &q, "unknown", "start_unconfirmed", false)
			return false
		}
		if err == nil && next.State == "playing" && next.hasContent(run.link.URL) {
			run.startSource = handoffSource{}
			run.progress = newPlaybackProgress(next, now)
			// HA's actual transition avoids shifting a static zero-position
			// stream's expected end by the delay between observation polls.
			if next.Position != nil && *next.Position == 0 &&
				!next.StateSince.Before(run.startSentAt) && !next.StateSince.After(now) {
				run.progress.began = next.StateSince
			}
			q.State, q.StatusReason = "playing", ""
			if !s.persistObservation(d, run, &q) {
				return false
			}
			s.startQueueHistory(run, q.Items[0].TrackID, "ha-queue-"+rand.Text())
			return true
		}
		if errors.Is(err, ErrBusy) {
			s.abandonQueue(d, run, &q, "held", "speaker_grouped", false)
			return false
		}
		// Sonos can still report the paused stream we just replaced. Wait for
		// the new grant within the same startup deadline, without resending play.
		if err == nil && run.startSource.replacedByOtherPlayback(next, run.link.URL) {
			s.abandonQueue(d, run, &q, "held", "source_changed", false)
			return false
		}
		return true
	}
	if errors.Is(err, ErrBusy) {
		s.abandonQueue(d, run, &q, "held", "speaker_grouped", false)
		return false
	}
	if err != nil || !next.available() {
		return s.missQueue(d, run, &q)
	}
	matching := next.hasContent(run.link.URL)
	staleIdle := !matching && run.item != "" &&
		next.idleWithoutMedia() && sameOriginPlaybackURL(next.ContentID, run.link.URL) && run.progress.last.hasContent(run.link.URL)
	canFinish := run.item != "" && run.control == ""
	pausedEnd := canFinish && matching && run.progress.pausedNaturalEnd(next, now, s.observeInterval)
	naturalEnd := pausedEnd || (canFinish && next.State == "idle" && (matching || next.ContentID == "" || staleIdle) &&
		run.progress.naturalEnd(next, matching, now, s.observeInterval))
	// An acknowledged stop or skip can leave a stale URI on an idle speaker.
	// A subsequent play still rechecks that the speaker has no active media.
	stopped := (run.control == "stop" || run.control == "skip") && staleIdle
	if !matching && next.ContentID != "" && !(staleIdle && naturalEnd) && !stopped {
		s.abandonQueue(d, run, &q, "held", "source_changed", true)
		return false
	}
	// Some Sonos transports acknowledge a stop but expose paused at zero.
	// Finish an explicit stop or skip only while the exact grant still matches.
	pausedStop := (run.control == "stop" || run.control == "skip") && matching && next.pausedAtStart()
	if idleForPlay(next) || pausedStop || pausedEnd {
		if run.item == "" {
			// Preserve the historical one-shot outcome without authorizing a
			// subsequent command based on that less stringent heuristic.
			outcome := "stopped"
			pos := run.progress.pos
			if p, ok := millis(next.Position); matching && ok {
				pos = p
			}
			if duration, ok := millis(run.progress.last.Duration); ok && duration > 0 && pos >= duration-1000 && run.progress.last.State == "playing" {
				outcome = "completed"
			}
			run.progress.pos = pos
			s.finishRun(run, outcome)
			s.revokeRun(run)
			s.releaseQueue(d)
			return false
		}
		if run.control == "stop" || run.control == "skip" {
			outcome := "stopped"
			if run.control == "skip" {
				outcome = "skipped"
			}
			s.finishRun(run, outcome)
			s.advanceQueue(d, run, &q, run.control, handoffSource{recheck: true, contentID: next.ContentID, staleIdle: staleIdle, pausedReset: pausedStop})
		} else if naturalEnd {
			s.finishRun(run, "completed")
			source := handoffSource{recheck: true, contentID: next.ContentID, staleIdle: staleIdle, pausedReset: pausedEnd}
			if pausedEnd {
				source.endedAt = next.StateSince
			}
			s.advanceQueue(d, run, &q, "completed", source)
		} else {
			if run.progress.missed == 0 && run.control == "" {
				s.finishRun(run, "stopped")

			}
			s.abandonQueue(d, run, &q, "held", "end_unconfirmed", true)
		}
		return false
	}
	if !matching {
		return s.missQueue(d, run, &q)
	}
	run.progress.sample(next, now, s.observeInterval)
	s.reportRun(run, next.State == "playing")
	if run.item == "" {
		return true
	}
	state := q.State
	if next.State == "playing" || next.State == "paused" {
		state = next.State
	}
	reason := q.StatusReason
	if run.control != "" {
		pos, known := millis(next.Position)
		confirmed := run.control == "pause" && next.State == "paused" || run.control == "resume" && next.State == "playing" ||
			run.control == "seek" && known && !next.PositionAt.IsZero() && next.PositionAt.After(run.controlAt) && within(pos, run.seekMS, 1500)
		if confirmed {
			run.control, reason = "", ""
		} else if now.Sub(run.controlAt) > max(10*time.Second, 2*s.observeInterval) {
			s.abandonQueue(d, run, &q, "unknown", "control_unconfirmed", false)
			return false
		}
	}
	if q.State != state || q.StatusReason != reason {
		q.State, q.StatusReason, q.PositionMS = state, reason, run.progress.pos
		return s.persistObservation(d, run, &q)
	}
	return true
}

func within(a, b, distance int64) bool { return a >= b-distance && a <= b+distance }

func (s *Service) persistObservation(d *queueDevice, run *queueRun, q *QueueSnapshot) bool {
	if s.saveQueue(s.ctx, run.owner, q.Revision, q, queueMutation{}) == nil {
		return true
	}
	if s.ctx.Err() == nil {
		s.reportRun(run, false)
	}
	s.releaseQueue(d)
	return false
}

func (s *Service) missQueue(d *queueDevice, run *queueRun, q *QueueSnapshot) bool {
	run.progress.interrupt()
	run.progress.missed++
	if run.progress.missed < s.missedLimit {
		return true
	}
	s.abandonQueue(d, run, q, "unknown", "observation_lost", false)
	return false
}

func (s *Service) abandonQueue(d *queueDevice, run *queueRun, q *QueueSnapshot, state, reason string, revoke bool) {
	if s.ctx.Err() == nil {
		if run.item != "" {
			q.State, q.StatusReason, q.PositionMS = state, reason, run.progress.pos
			_ = s.saveQueue(s.ctx, run.owner, q.Revision, q, queueMutation{})
		}
		s.reportRun(run, false)
		if revoke {
			s.revokeRun(run)
		}
	}
	s.releaseQueue(d)
}

func (s *Service) advanceQueue(d *queueDevice, run *queueRun, q *QueueSnapshot, cause string, source handoffSource) {
	current := q.Items[0]
	if cause != "completed" || q.RepeatMode != "one" {
		consumeCurrent(q)
		if cause == "completed" && q.RepeatMode == "all" {
			q.Items = append(q.Items, current)
		}
	}
	start := cause != "stop" && len(q.Items) > 0
	if start {
		selectCurrent(q)
	} else {
		q.State, q.StatusReason = "idle", ""
	}
	// No next play until the new current item is durably committed.
	ok := s.persistObservation(d, run, q)
	s.revokeRun(run)
	if !ok {
		return
	}
	if start {
		s.launchQueue(d, run.owner, *q, run.route, source)
	} else {
		s.releaseQueue(d)
	}
}

func (s *Service) startQueueHistory(run *queueRun, track, id string) {
	session, err := s.history.Start(s.ctx, run.owner, track, "direct", id, listening.StartOptions{CountPlay: true})
	if err == nil {
		run.session = session.ID
	}
}

func (s *Service) reportRun(run *queueRun, playing bool) {
	if run.session != "" {
		_, _ = s.history.Report(s.ctx, run.owner, run.session, run.progress.progress(playing))
	}
}

func (s *Service) finishRun(run *queueRun, outcome string) {
	if run.session != "" {
		_, _ = s.history.Finish(s.ctx, run.owner, run.session, outcome, run.progress.progress(false))
		run.session = ""
	}
}

func (s *Service) revokeRun(run *queueRun) {
	if run.link.Grant.ID != "" {
		s.revokeGrant(run.owner, run.link.Grant.ID)
	}
}
