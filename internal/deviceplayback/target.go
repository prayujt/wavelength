package deviceplayback

import (
	"crypto/sha256"
	"fmt"
	"slices"
	"strings"
)

const maxTargetRooms = 8

// ResolveTarget registers a canonical room set without reading or changing HA.
// Callers can resolve the same rooms again after restart to find their saved queue.
func (s *Service) ResolveTarget(owner string, roomIDs []string) (string, error) {
	if _, ok := s.owners[owner]; !ok {
		return "", ErrForbidden
	}
	if len(roomIDs) == 0 || len(roomIDs) > maxTargetRooms {
		return "", ErrInvalid
	}
	ids := slices.Clone(roomIDs)
	slices.Sort(ids)
	var location string
	entities := make([]string, 0, len(ids))
	for i, id := range ids {
		if !publicID.MatchString(id) || i > 0 && id == ids[i-1] {
			return "", ErrInvalid
		}
		room, ok := s.rooms[id]
		if !ok {
			return "", ErrNotFound
		}
		if i == 0 {
			location = room.LocationID
		} else if location != room.LocationID {
			return "", ErrInvalid
		}
		entities = append(entities, room.entity)
	}
	if len(ids) == 1 {
		return ids[0], nil
	}
	id := fmt.Sprintf("rooms-%x", sha256.Sum256([]byte(strings.Join(ids, "\x00"))))
	s.mu.Lock()
	defer s.mu.Unlock()
	if d := s.queues[id]; d != nil {
		if !slices.Equal(d.members, entities) {
			return "", ErrConflict
		}
	} else {
		s.queues[id] = &queueDevice{target: target{Device: Device{ID: id, LocationID: location}, members: entities}}
	}
	return id, nil
}

func (s *Service) lookupTarget(id string) *queueDevice {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.queues[id]
}

func (t target) physicalRooms() []string {
	if len(t.members) != 0 {
		return t.members
	}
	return []string{t.entity}
}

// Caller holds s.mu. A single-room request and every overlapping room set
// compete for the same physical entities, regardless of owner or coordinator.
func (s *Service) reserveRooms(t target) bool {
	for _, entity := range t.physicalRooms() {
		if s.roomLeases[entity] {
			return false
		}
	}
	for _, entity := range t.physicalRooms() {
		s.roomLeases[entity] = true
	}
	return true
}

func (s *Service) releaseRooms(t target) {
	for _, entity := range t.physicalRooms() {
		delete(s.roomLeases, entity)
	}
}
