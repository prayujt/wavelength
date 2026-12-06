package deviceplayback

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/prayujt/wavelength/internal/library"
	"github.com/prayujt/wavelength/internal/state"
)

var (
	ErrConflict    = errors.New("speaker queue revision or request ID conflict")
	ErrUnsupported = errors.New("speaker does not support this transport control")
)

const (
	queueScope       = "speaker_queues"
	maxQueueItems    = 200 // pending entries; the current item is separate
	maxTrackCopies   = 50
	maxQueueReceipts = 1024 // per owner, across all devices
)

type QueueSnapshot struct {
	DeviceID, Revision, State, RepeatMode string
	Items                                 []QueueItem
	CurrentItemID                         string
	PositionMS                            int64
	StatusReason                          string
}

type QueueItem struct{ ID, TrackID, Title, Artist string }

type QueueCommand struct {
	Action                           string
	Tracks                           []QueueTrack
	ItemID, BeforeItemID, RepeatMode string
	PositionMS                       int64
}

type QueueTrack struct {
	TrackID string
	Copies  int32
}

type QueueTrackLookup func(context.Context, string) (library.Track, error)

// SetQueueStore enables durable speaker queues. Configure before serving requests.
func (s *Service) SetQueueStore(store state.Store) { s.queueStore = store }

// SetQueueTrackLookup attaches the catalog for validation and display metadata.
// Configure before serving requests. Without a catalog the engine accepts IDs
// only; playback still validates tracks when creating each grant.
func (s *Service) SetQueueTrackLookup(lookup QueueTrackLookup) { s.queueTrack = lookup }

type queueDevice struct {
	target
	mu  sync.Mutex // serializes edits, observations and commands for this device
	run *queueRun
}

type queueRecord struct {
	Queues   map[string]QueueSnapshot `json:"queues"`
	Requests map[string]queueReceipt  `json:"requests"`
}

type queueReceipt struct {
	Fingerprint [sha256.Size]byte `json:"fingerprint"`
	At          time.Time         `json:"at"`
}

func (s *Service) queueDevice(owner, id string) (*queueDevice, error) {
	if _, ok := s.owners[owner]; !ok {
		return nil, ErrForbidden
	}
	if !publicID.MatchString(id) {
		return nil, ErrInvalid
	}
	d := s.lookupTarget(id)
	if d == nil {
		return nil, ErrNotFound
	}
	if s.queueStore == nil {
		return nil, ErrUnavailable
	}
	return d, nil
}

func decodeQueueRecord(raw json.RawMessage) (queueRecord, error) {
	r := queueRecord{Queues: make(map[string]QueueSnapshot), Requests: make(map[string]queueReceipt)}
	if len(raw) != 0 {
		if err := json.Unmarshal(raw, &r); err != nil || r.Queues == nil || r.Requests == nil {
			return queueRecord{}, ErrUnavailable
		}
	}
	return r, nil
}

func (r queueRecord) snapshot(device string) QueueSnapshot {
	if q, ok := r.Queues[device]; ok {
		return q
	}
	return QueueSnapshot{DeviceID: device, Revision: "0", State: "idle", RepeatMode: "off"}
}

func (s *Service) readQueues(ctx context.Context, owner string) (queueRecord, error) {
	if err := ctx.Err(); err != nil {
		return queueRecord{}, err
	}
	raw, err := s.queueStore.Get(ctx, queueScope, owner)
	if err != nil && !errors.Is(err, state.ErrNotFound) {
		return queueRecord{}, ErrUnavailable
	}
	return decodeQueueRecord(raw)
}

// A process that did not start this item never claims its transport or tries to
// resume it. Keep the durable item pointer; the next edit persists this view.
func (d *queueDevice) view(owner string, q QueueSnapshot) QueueSnapshot {
	if q.CurrentItemID != "" && d.run != nil && d.run.owner == owner && d.run.item == q.CurrentItemID {
		q.PositionMS = d.run.progress.pos
		return q
	}
	switch q.State {
	case "starting", "playing", "paused":
		q.State, q.StatusReason = "held", "ownership_lost"
	}
	return q
}

func (s *Service) GetQueue(ctx context.Context, owner, deviceID string) (QueueSnapshot, error) {
	d, err := s.queueDevice(owner, deviceID)
	if err != nil {
		return QueueSnapshot{}, err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	r, err := s.readQueues(ctx, owner)
	if err != nil {
		return QueueSnapshot{}, err
	}
	return d.view(owner, r.snapshot(deviceID)), nil
}

type queueMutation struct {
	id          string
	fingerprint [sha256.Size]byte
}

// Keep the intent receipt and resulting queue in the same transaction. The
// receipt deliberately stores no snapshot, grant, URL or transport identity.
// Replays return the latest snapshot without repeating the mutation.
func (s *Service) saveQueue(ctx context.Context, owner, previous string, q *QueueSnapshot, m queueMutation) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	next := *q
	next.Revision = rand.Text()
	err := s.queueStore.Update(ctx, queueScope, owner, func(raw json.RawMessage) (json.RawMessage, error) {
		r, err := decodeQueueRecord(raw)
		if err != nil {
			return nil, err
		}
		if r.snapshot(q.DeviceID).Revision != previous {
			return nil, ErrConflict
		}
		if m.id != "" {
			now := time.Now().UTC()
			for id, receipt := range r.Requests {
				if now.Sub(receipt.At) >= replayLifetime {
					delete(r.Requests, id)
				}
			}
			if _, exists := r.Requests[m.id]; exists {
				return nil, ErrConflict
			}
			if len(r.Requests) >= maxQueueReceipts {
				return nil, ErrUnavailable
			}
			r.Requests[m.id] = queueReceipt{Fingerprint: m.fingerprint, At: now}
		}
		r.Queues[q.DeviceID] = next
		return json.Marshal(r)
	})
	if err != nil {
		if errors.Is(err, ErrConflict) {
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return ErrUnavailable
	}
	*q = next
	return nil
}

func (s *Service) UpdateQueue(ctx context.Context, owner, deviceID, expectedRevision, id string, cmd QueueCommand) (QueueSnapshot, error) {
	d, err := s.queueDevice(owner, deviceID)
	if err != nil {
		return QueueSnapshot{}, err
	}
	if !requestID.MatchString(id) || !publicID.MatchString(expectedRevision) || !validQueueCommand(cmd) {
		return QueueSnapshot{}, ErrInvalid
	}
	raw, _ := json.Marshal(struct {
		DeviceID string
		Command  QueueCommand
	}{deviceID, cmd})
	m := queueMutation{id: id, fingerprint: sha256.Sum256(raw)}

	s.mu.Lock()
	if s.closed || s.ctx.Err() != nil {
		s.mu.Unlock()
		return QueueSnapshot{}, ErrUnavailable
	}
	s.wg.Add(1)
	s.mu.Unlock()
	defer s.wg.Done()

	d.mu.Lock()
	defer d.mu.Unlock()
	r, err := s.readQueues(ctx, owner)
	if err != nil {
		return QueueSnapshot{}, err
	}
	q := d.view(owner, r.snapshot(deviceID))
	if receipt, ok := r.Requests[id]; ok && time.Since(receipt.At) < replayLifetime {
		if receipt.Fingerprint != m.fingerprint {
			return QueueSnapshot{}, ErrConflict
		}
		return q, nil
	}
	if q.Revision != expectedRevision {
		return QueueSnapshot{}, ErrConflict
	}

	switch cmd.Action {
	case "replace_and_play":
		// A one-shot can be the active transport while an older room queue
		// remains detached. Use the owned stream as the current item.
		if d.run != nil && d.run.owner == owner && d.run.item == "" {
			q.Items, q.CurrentItemID, q.PositionMS = nil, "", 0
			q.State, q.StatusReason = "idle", ""
		}
		cmd.Action = "replace"
		if err := s.editQueue(ctx, &q, cmd); err != nil {
			return QueueSnapshot{}, err
		}
		q.RepeatMode = "off"
		adopted := s.adoptDirect(ctx, d, owner, &q, true)
		return s.queueTransport(ctx, d, owner, q, m, QueueCommand{Action: "skip"}, adopted)
	case "start", "pause", "resume", "skip", "stop", "seek":
		return s.queueTransport(ctx, d, owner, q, m, cmd, false)
	default:
		if err := s.editQueue(ctx, &q, cmd); err != nil {
			return QueueSnapshot{}, err
		}
		placesTracks := cmd.Action == "append" || cmd.Action == "insert_next" || (cmd.Action == "replace" && len(cmd.Tracks) > 0)
		adopted := placesTracks && s.adoptDirect(ctx, d, owner, &q, false)
		if err := s.saveQueue(ctx, owner, expectedRevision, &q, m); err != nil {
			return QueueSnapshot{}, err
		}
		if adopted {
			s.attachDirectQueue(d, q.CurrentItemID)
		}
		return q, nil
	}
}

// An edit may arm a natural handoff from a one-shot Play, not from a discovered
// external stream. Use the already tracked grant and session without replaying
// the track, issuing any command, or counting it twice.
func (s *Service) adoptDirect(ctx context.Context, d *queueDevice, owner string, q *QueueSnapshot, includePaused bool) bool {
	run := d.run
	if run == nil || run.owner != owner || run.item != "" || run.directTrack == "" || q.State != "idle" || q.CurrentItemID != "" {
		return false
	}
	current := QueueItem{ID: rand.Text(), TrackID: run.directTrack}
	if s.queueTrack != nil {
		if meta, err := s.queueTrack(ctx, run.directTrack); err == nil {
			current.Title, current.Artist = meta.Title, meta.Artist
		}
	}
	before, err := s.observeRoute(ctx, d.target, run.route)
	if err != nil || (before.State != "playing" && !(includePaused && before.State == "paused")) || !before.hasContent(run.link.URL) {
		return false
	}
	q.Items = insertItems(q.Items, 0, []QueueItem{current})
	q.CurrentItemID, q.PositionMS, q.State = current.ID, run.progress.pos, before.State
	return true
}

func (s *Service) attachDirectQueue(d *queueDevice, item string) {
	d.run.item = item
	// One-shot Play already holds the device. Keep the lease across the handoff.
	s.mu.Lock()
	s.queueActive[d.ID] = true
	s.mu.Unlock()
}

func validQueueCommand(c QueueCommand) bool {
	if len(c.Tracks) > maxQueueItems || len(c.ItemID) > 128 || len(c.BeforeItemID) > 128 || len(c.RepeatMode) > 3 {
		return false
	}
	if c.ItemID != "" && !publicID.MatchString(c.ItemID) || c.BeforeItemID != "" && !publicID.MatchString(c.BeforeItemID) {
		return false
	}
	switch c.Action {
	case "append", "insert_next", "replace", "replace_and_play":
		if len(c.Tracks) == 0 && c.Action != "replace" {
			return false
		}
		for _, t := range c.Tracks {
			if t.TrackID == "" || len(t.TrackID) > 128 || strings.TrimSpace(t.TrackID) != t.TrackID || t.Copies < 0 || t.Copies > maxTrackCopies {
				return false
			}
		}
	case "move", "remove":
		if c.ItemID == "" || c.Action == "remove" && c.BeforeItemID != "" {
			return false
		}
	case "set_repeat":
		if c.RepeatMode != "off" && c.RepeatMode != "one" && c.RepeatMode != "all" {
			return false
		}
	case "seek":
		if c.PositionMS < 0 || c.PositionMS > int64((10*grantLifetime)/time.Millisecond) {
			return false
		}
	case "clear", "start", "pause", "resume", "skip", "stop":
	default:
		return false
	}
	return (len(c.Tracks) == 0 || c.Action == "append" || c.Action == "insert_next" || c.Action == "replace" || c.Action == "replace_and_play") &&
		(c.ItemID == "" || c.Action == "move" || c.Action == "remove") &&
		(c.BeforeItemID == "" || c.Action == "move") &&
		(c.RepeatMode == "" || c.Action == "set_repeat") &&
		(c.PositionMS == 0 || c.Action == "seek")
}

func (s *Service) editQueue(ctx context.Context, q *QueueSnapshot, c QueueCommand) error {
	// The current item, when present, is always at index zero. Only pending
	// items can be moved, removed, replaced or cleared.
	first := 0
	if q.CurrentItemID != "" {
		first = 1
	}
	switch c.Action {
	case "append", "insert_next", "replace":
		kept := len(q.Items) - first
		if c.Action == "replace" {
			kept = 0
		}
		for _, track := range c.Tracks {
			kept += int(max(track.Copies, 1))
		}
		if kept > maxQueueItems {
			return ErrInvalid
		}
		added, err := s.queueItems(ctx, c.Tracks)
		if err != nil {
			return err
		}
		switch c.Action {
		case "append":
			q.Items = append(q.Items, added...)
		case "insert_next":
			q.Items = insertItems(q.Items, first, added)
		case "replace":
			q.Items = append(q.Items[:first], added...)
		}
	case "move", "remove":
		i := queueIndex(q.Items, c.ItemID)
		if i < 0 {
			return ErrNotFound
		}
		if i < first || c.BeforeItemID != "" && c.BeforeItemID == q.CurrentItemID {
			return ErrInvalid
		}
		if c.BeforeItemID == c.ItemID {
			return nil
		}
		item := q.Items[i]
		q.Items = append(q.Items[:i], q.Items[i+1:]...)
		if c.Action == "move" {
			before := len(q.Items)
			if c.BeforeItemID != "" {
				before = queueIndex(q.Items, c.BeforeItemID)
				if before < 0 {
					return ErrNotFound
				}
			}
			q.Items = insertItems(q.Items, before, []QueueItem{item})
		}
	case "clear":
		q.Items = q.Items[:first]
	case "set_repeat":
		q.RepeatMode = c.RepeatMode
	}
	return nil
}

func (s *Service) queueItems(ctx context.Context, tracks []QueueTrack) ([]QueueItem, error) {
	metadata := make(map[string]library.Track, len(tracks))
	var items []QueueItem
	for _, track := range tracks {
		meta, found := metadata[track.TrackID]
		if !found && s.queueTrack != nil {
			var err error
			meta, err = s.queueTrack(ctx, track.TrackID)
			if errors.Is(err, library.ErrNotFound) {
				return nil, ErrNotFound
			}
			if err != nil {
				return nil, ErrUnavailable
			}
			metadata[track.TrackID] = meta
		}
		for range max(track.Copies, 1) {
			items = append(items, QueueItem{ID: rand.Text(), TrackID: track.TrackID, Title: meta.Title, Artist: meta.Artist})
		}
	}
	return items, nil
}

func queueIndex(items []QueueItem, id string) int {
	for i, item := range items {
		if item.ID == id {
			return i
		}
	}
	return -1
}

func insertItems(items []QueueItem, index int, added []QueueItem) []QueueItem {
	out := make([]QueueItem, 0, len(items)+len(added))
	out = append(out, items[:index]...)
	out = append(out, added...)
	return append(out, items[index:]...)
}
