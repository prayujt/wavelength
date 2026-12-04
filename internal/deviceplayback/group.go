package deviceplayback

import (
	"context"
	"errors"
	"slices"
	"time"
)

type groupPlayer interface {
	join(ctx context.Context, coordinator string, members []string) error
}

// Never adopt a different coordinator or group during confirmation, controls,
// or handoff. join is an explicit-start intent, never part of an active route.
type playbackRoute struct {
	coordinator string
	join        bool
}

func (s *Service) groupStates(ctx context.Context, t target, last string) (map[string]observation, error) {
	// Bound a whole topology sample, not just each individual HTTP request.
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	states := make(map[string]observation, len(t.members))
	read := func(entity string) error {
		o, err := s.provider.state(ctx, entity)
		if err != nil || !o.available() {
			return ErrUnavailable
		}
		states[entity] = o
		return nil
	}
	for _, entity := range t.members {
		if entity != last {
			if err := read(entity); err != nil {
				return nil, err
			}
		}
	}
	// Read the known coordinator's source and position closest to the command.
	if last != "" {
		if err := read(last); err != nil {
			return nil, err
		}
	}
	return states, nil
}

func exactGroup(members []string, coordinator string, observed []string) bool {
	if len(observed) == 0 || len(members) != len(observed) || observed[0] != coordinator {
		return false
	}
	// Equal lengths and unique configured members also reject duplicates in HA.
	for _, entity := range members {
		if !slices.Contains(observed, entity) {
			return false
		}
	}
	return true
}

func (s *Service) preflight(ctx context.Context, t target, last string) (playbackRoute, error) {
	if len(t.members) == 0 {
		o, err := s.provider.state(ctx, t.entity)
		if err != nil {
			return playbackRoute{}, ErrUnavailable
		}
		return playbackRoute{coordinator: t.entity}, playAllowed(o)
	}
	states, err := s.groupStates(ctx, t, last)
	if err != nil {
		return playbackRoute{}, err
	}
	standalone := true
	for entity, o := range states {
		if !idleForPlay(o) || len(o.GroupMembers) == 0 {
			return playbackRoute{}, ErrBusy
		}
		standalone = standalone && len(o.GroupMembers) == 1 && o.GroupMembers[0] == entity
	}
	if standalone {
		if _, ok := s.provider.(groupPlayer); !ok {
			return playbackRoute{}, ErrUnsupported
		}
		for _, o := range states {
			if o.Features&featureGrouping == 0 {
				return playbackRoute{}, ErrUnsupported
			}
		}
		coordinator := t.members[0]
		return playbackRoute{coordinator: coordinator, join: true}, playSupport(states[coordinator])
	}
	coordinator := states[t.members[0]].GroupMembers[0]
	for _, o := range states {
		if !exactGroup(t.members, coordinator, o.GroupMembers) {
			return playbackRoute{}, ErrBusy
		}
	}
	return playbackRoute{coordinator: coordinator}, playSupport(states[coordinator])
}

// Prepare an explicit start after its intent is saved and its grant is ready.
// Never retry a write on uncertainty; the group may already have been formed.
func (s *Service) prepareGroup(ctx context.Context, t target, route playbackRoute) (playbackRoute, error) {
	fresh, err := s.preflight(ctx, t, route.coordinator)
	if err != nil {
		return playbackRoute{}, err
	}
	if fresh != route {
		return playbackRoute{}, ErrBusy
	}
	if !route.join {
		return route, nil
	}
	if err := s.provider.(groupPlayer).join(ctx, route.coordinator, t.members[1:]); err != nil {
		return playbackRoute{}, ErrUnavailable
	}
	route.join = false
	for i := 0; i < s.confirmAttempts; i++ {
		if !wait(ctx, s.confirmInterval) {
			break
		}
		fresh, err := s.preflight(ctx, t, route.coordinator)
		if err == nil && fresh == route {
			return route, nil
		}
		// Do not follow a different coordinator, busy room, or mismatched
		// topology. A still-independent layout can simply lag the join.
		if errors.Is(err, ErrBusy) || err == nil && !fresh.join {
			break
		}
	}
	return playbackRoute{}, ErrUnavailable
}

func (s *Service) observeRoute(ctx context.Context, t target, route playbackRoute) (observation, error) {
	if len(t.members) == 0 {
		o, err := s.provider.state(ctx, route.coordinator)
		if err == nil && o.Grouped {
			return observation{}, ErrBusy
		}
		return o, err
	}
	states, err := s.groupStates(ctx, t, route.coordinator)
	if err != nil {
		return observation{}, err
	}
	coordinator := states[route.coordinator]
	for _, o := range states {
		if !exactGroup(t.members, route.coordinator, o.GroupMembers) {
			return observation{}, ErrBusy
		}
		if idleForPlay(coordinator) && !idleForPlay(o) {
			// An idle coordinator with an active follower isn't a safe end or
			// preflight; this sample may straddle a Sonos state transition.
			return observation{}, ErrUnavailable
		}
	}
	return coordinator, nil
}
