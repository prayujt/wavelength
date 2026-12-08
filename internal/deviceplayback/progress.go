package deviceplayback

import (
	"math"
	"time"

	"github.com/prayujt/wavelength/internal/listening"
)

func millis(seconds *float64) (int64, bool) {
	if seconds == nil || math.IsNaN(*seconds) || math.IsInf(*seconds, 0) || *seconds < 0 || *seconds > float64(grantLifetime/time.Second)*10 {
		return 0, false
	}
	return int64(*seconds * 1000), true
}

// Playback evidence and credited listening time are deliberately independent.
// Sonos can keep returning the same position and timestamp for a whole track.
// Wall-clock evidence may authorize a handoff, but never counts as listening.
type playbackProgress struct {
	last                                         observation
	lastAt, began, motionAt                      time.Time
	baseline, pos, listened, duration, motionPos int64
	reportedPos                                  int64
	missed                                       int
	wallClock, discontinuous                     bool
}

func newPlaybackProgress(first observation, now time.Time) playbackProgress {
	pos, known := millis(first.Position)
	duration, _ := millis(first.Duration)
	reportedPos := pos
	if known {
		reportedPos = positionAtObservation(first, pos, duration, now)
	}
	return playbackProgress{last: first, lastAt: now, began: now, baseline: pos, pos: pos, duration: duration,
		reportedPos: reportedPos,
		wallClock:   known && pos <= min(2000, duration/10) && duration > 0}
}

// Home Assistant reports the position at media_position_updated_at. A Sonos
// stream can keep this sample for the entire track even while it plays.
func positionAtObservation(o observation, pos, duration int64, now time.Time) int64 {
	if duration <= 0 {
		return pos
	}
	if o.State == "playing" && !o.PositionAt.IsZero() {
		anchor := o.PositionAt
		if o.StateSince.After(anchor) {
			anchor = o.StateSince
		}
		pos += max(0, now.Sub(anchor).Milliseconds())
	}
	return min(pos, duration)
}

func (p *playbackProgress) updateReportedPosition(next observation, pos, previous int64, newer bool, now time.Time) {
	if !newer && pos != previous {
		return // An older measurement cannot establish a new position.
	}
	estimate := positionAtObservation(next, pos, p.duration, now)
	switch {
	case !p.discontinuous && p.duration > 0:
		floor := p.reportedPos
		if pos == previous {
			// Keep moving when the speaker repeats a sample, even if its timestamp changes.
			floor += now.Sub(p.lastAt).Milliseconds()
		}
		estimate = min(p.duration, max(estimate, floor))
	case pos == previous && (next.State == "paused" || p.last.State == "paused"):
		// A pause or resume can leave the last raw sample unchanged.
		estimate = max(estimate, p.reportedPos)
	}
	p.reportedPos = estimate
}

func (p *playbackProgress) interrupt() {
	p.wallClock = false
	p.motionAt = time.Time{}
	p.discontinuous = true
}

func (p *playbackProgress) sample(next observation, now time.Time, cadence time.Duration) {
	elapsed := now.Sub(p.lastAt)
	if next.State != "playing" || p.last.State != "playing" || elapsed > maxSampleGap(cadence) {
		p.interrupt()
	}
	// HA can expose a new playing epoch even if a pause/resume happened
	// entirely between polls. Don't bridge it with wall-clock evidence.
	if !p.last.StateSince.IsZero() && !next.StateSince.IsZero() && !next.StateSince.Equal(p.last.StateSince) {
		p.interrupt()
	}
	if duration, ok := millis(next.Duration); ok && duration > 0 && duration != p.duration {
		if p.duration > 0 {
			p.interrupt()
		}
		p.duration = duration
	}
	if pos, ok := millis(next.Position); ok {
		previous, known := millis(p.last.Position)
		delta := pos - previous
		newer := p.last.PositionAt.IsZero() || next.PositionAt.IsZero() || next.PositionAt.After(p.last.PositionAt)
		if known && !newer && delta != 0 {
			p.interrupt()
		}
		if known && newer {
			if delta < 0 || delta > elapsed.Milliseconds()+1000 {
				p.interrupt()
			}
			if !p.discontinuous && delta > 0 {
				p.listened += min(delta, elapsed.Milliseconds())
				p.motionAt = now
				p.motionPos = pos
			}
		}
		p.updateReportedPosition(next, pos, previous, newer, now)
		p.pos = pos
	}
	p.last, p.lastAt, p.missed, p.discontinuous = next, now, 0, false
}

func maxSampleGap(cadence time.Duration) time.Duration { return 2*cadence + time.Second }

// pausedNaturalEnd recognizes the Sonos stop-at-zero transition, not a
// paused snapshot in isolation. HA maps both STOPPED and PAUSED_PLAYBACK
// with a loaded title to paused, so require a fresh reset of the owned
// stream near its independently estimated or measured end.
func (p *playbackProgress) pausedNaturalEnd(next observation, now time.Time, cadence time.Duration) bool {
	end := next.StateSince
	duration, known := millis(next.Duration)
	if !next.pausedAtStart() || !known || duration != p.duration || p.last.StateSince.IsZero() ||
		end.IsZero() || !end.After(p.last.StateSince) || end.Before(p.lastAt.Add(-time.Second)) || end.After(now) ||
		now.Sub(p.lastAt) > maxSampleGap(cadence) ||
		next.PositionAt.IsZero() || next.PositionAt.After(now) ||
		next.PositionAt.Sub(end).Abs() > time.Second || !next.PositionAt.After(p.last.PositionAt) {
		return false
	}
	// Evaluate the end at the transition itself, not the polling time: a
	// pause just before the end must not become eligible by sitting paused.
	return p.naturalEnd(next, true, end, cadence)
}

func (p *playbackProgress) naturalEnd(end observation, matching bool, now time.Time, cadence time.Duration) bool {
	if p.missed != 0 || p.discontinuous || p.last.State != "playing" || p.duration <= 0 || now.Sub(p.lastAt) > maxSampleGap(cadence) {
		return false
	}
	if d, ok := millis(end.Duration); matching && ok && d != p.duration {
		return false
	}
	tolerance := max(int64(1), min(1000, p.duration/10))
	// Trust recently measured progress near the end, not an arbitrary final
	// position or a stale near-end anchor after a pause, seek, or outage.
	measured := !p.motionAt.IsZero() && now.Sub(p.motionAt) <= maxSampleGap(cadence) && within(p.motionPos, p.duration, tolerance)
	candidate := p.baseline + now.Sub(p.began).Milliseconds()
	clocked := p.wallClock && candidate >= p.duration-tolerance && candidate <= p.duration+maxSampleGap(cadence).Milliseconds()
	if measured || clocked {
		if pos, ok := millis(end.Position); matching && ok && within(pos, p.duration, tolerance) {
			p.pos = pos
		}
		return true
	}
	return false
}

func (p *playbackProgress) progress(playing bool) listening.Progress {
	return listening.Progress{PositionMS: p.reportedPos, ListenedMS: p.listened, Playing: playing}
}
