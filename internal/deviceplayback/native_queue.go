package deviceplayback

import (
	"context"
	"errors"
	"time"

	"github.com/prayujt/wavelength/internal/state"
)

type NativeQueueClearStatus string

const (
	NativeQueueClearAcknowledged NativeQueueClearStatus = "acknowledged" // HA accepted the command; contents aren't verified.
	NativeQueueClearUnconfirmed  NativeQueueClearStatus = "unconfirmed"
	NativeQueueClearRejected     NativeQueueClearStatus = "rejected"

	// Internal outcomes for a recheck failure after committing the receipt.
	nativeQueueClearBusy        NativeQueueClearStatus = "busy"
	nativeQueueClearUnsupported NativeQueueClearStatus = "unsupported"
	nativeQueueClearUnavailable NativeQueueClearStatus = "unavailable"

	nativeQueueClearScope = "native_queue_clears"
)

type nativeQueueClearReceipt struct {
	RoomID  string                 `json:"room_id"`
	Outcome NativeQueueClearStatus `json:"outcome"`
	At      time.Time              `json:"at"`
}

type nativeQueueClearReceipts map[string]nativeQueueClearReceipt

func (r nativeQueueClearReceipt) result(roomID string) (NativeQueueClearStatus, error) {
	if r.RoomID != roomID {
		return "", ErrConflict
	}
	switch r.Outcome {
	case NativeQueueClearAcknowledged, NativeQueueClearRejected, NativeQueueClearUnconfirmed:
		return r.Outcome, nil
	case nativeQueueClearBusy:
		return "", ErrBusy
	case nativeQueueClearUnsupported:
		return "", ErrUnsupported
	default:
		return "", ErrUnavailable
	}
}

// ClearNativeQueue requests a native playlist clear for one idle, ungrouped
// room. It does not edit a Wavelength queue, operate playback, or read back
// the native playlist. An ambiguous send is never retried by this service.
func (s *Service) ClearNativeQueue(ctx context.Context, owner string, roomIDs []string, id string) (NativeQueueClearStatus, error) {
	if _, ok := s.owners[owner]; !ok {
		return "", ErrForbidden
	}
	if len(roomIDs) != 1 || !publicID.MatchString(roomIDs[0]) || !requestID.MatchString(id) {
		return "", ErrInvalid
	}
	roomID := roomIDs[0]
	room, ok := s.rooms[roomID]
	if !ok {
		return "", ErrNotFound
	}
	if s.queueStore == nil {
		return "", ErrUnavailable
	}

	s.mu.Lock()
	if s.closed || s.ctx.Err() != nil {
		s.mu.Unlock()
		return "", ErrUnavailable
	}
	d := s.queues[roomID]
	s.wg.Add(1)
	s.mu.Unlock()
	defer s.wg.Done()

	d.mu.Lock()
	defer d.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return "", err
	}
	receipts, err := state.Read[nativeQueueClearReceipts](ctx, s.queueStore, nativeQueueClearScope, owner)
	if err != nil && !errors.Is(err, state.ErrNotFound) {
		return "", ErrUnavailable
	}
	if r, ok := receipts[id]; ok && time.Since(r.At) < replayLifetime {
		return r.result(roomID)
	}
	adapter, ok := s.provider.(nativeQueuePlayer)
	if !ok {
		return "", ErrUnsupported
	}

	// Use the same physical lease as playback, also excluding a starting
	// one-shot command or queue on an overlapping synchronized target.
	s.mu.Lock()
	if s.closed || s.ctx.Err() != nil {
		s.mu.Unlock()
		return "", ErrUnavailable
	}
	if !s.reserveRooms(room) {
		s.mu.Unlock()
		return "", ErrBusy
	}
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.releaseRooms(room)
		s.mu.Unlock()
	}()

	if err := s.nativeQueueClearPreflight(ctx, room.entity); err != nil {
		return "", err
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	var receipt nativeQueueClearReceipt
	var replay bool
	// Save an unconfirmed receipt before dispatch. A lost response or restart
	// between the HA call and updating the receipt must never resend a clear.
	err = state.Modify(ctx, s.queueStore, nativeQueueClearScope, owner, func(rs *nativeQueueClearReceipts, _ bool) error {
		now := time.Now().UTC()
		if r, ok := (*rs)[id]; ok && now.Sub(r.At) < replayLifetime {
			receipt, replay = r, true // Another target may have raced this request ID.
			return nil
		}
		for key, r := range *rs {
			if now.Sub(r.At) >= replayLifetime {
				delete(*rs, key)
			}
		}
		if len(*rs) >= maxQueueReceipts {
			return ErrUnavailable
		}
		if *rs == nil {
			*rs = make(nativeQueueClearReceipts)
		}
		receipt = nativeQueueClearReceipt{RoomID: roomID, Outcome: NativeQueueClearUnconfirmed, At: now}
		(*rs)[id] = receipt
		return nil
	})
	if err != nil {
		return "", ErrUnavailable
	}
	if replay {
		return receipt.result(roomID)
	}

	// Recheck the exact room immediately before the one HA write. Once the
	// intent is durable, caller cancellation can't interrupt it or cause a retry.
	outcome := NativeQueueClearUnconfirmed
	switch err := s.nativeQueueClearPreflight(s.ctx, room.entity); err {
	case ErrBusy:
		outcome = nativeQueueClearBusy
	case ErrUnsupported:
		outcome = nativeQueueClearUnsupported
	case nil:
		switch err := adapter.clearNativeQueue(s.ctx, room.entity); {
		case err == nil:
			outcome = NativeQueueClearAcknowledged
		case errors.Is(err, errRejected):
			outcome = NativeQueueClearRejected
		}
	default:
		outcome = nativeQueueClearUnavailable
	}
	if outcome != NativeQueueClearUnconfirmed {
		if err := state.Modify(s.ctx, s.queueStore, nativeQueueClearScope, owner, func(rs *nativeQueueClearReceipts, _ bool) error {
			if (*rs)[id] != receipt {
				return ErrConflict
			}
			updated := receipt
			updated.Outcome = outcome
			(*rs)[id] = updated
			return nil
		}); err != nil {
			// A retry can only recover the durable unconfirmed outcome.
			return NativeQueueClearUnconfirmed, nil
		}
	}
	receipt.Outcome = outcome
	return receipt.result(roomID)
}

func (s *Service) nativeQueueClearPreflight(ctx context.Context, entity string) error {
	if ctx.Err() != nil {
		return ErrUnavailable
	}
	o, err := s.provider.state(ctx, entity)
	if err != nil || !o.available() || ctx.Err() != nil {
		return ErrUnavailable
	}
	// Sonos redirects clear_playlist to the coordinator. Follow our
	// single-room observation convention: absent membership is standalone,
	// but every reported membership must point only to this room.
	if o.State != "idle" || o.Grouped || len(o.GroupMembers) != 0 && (len(o.GroupMembers) != 1 || o.GroupMembers[0] != entity) {
		return ErrBusy
	}
	if o.Features&featureClearPlaylist == 0 {
		return ErrUnsupported
	}
	return nil
}
