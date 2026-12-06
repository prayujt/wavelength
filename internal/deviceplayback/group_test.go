package deviceplayback

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/prayujt/wavelength/internal/listening"
	"github.com/prayujt/wavelength/internal/state"
)

const (
	roomBed  = "media_player.bed"
	roomDesk = "media_player.desk"
	roomHall = "media_player.hall"
)

var groupRooms = []target{
	{Device: Device{ID: "bed", LocationID: "home"}, entity: roomBed},
	{Device: Device{ID: "desk", LocationID: "home"}, entity: roomDesk},
	{Device: Device{ID: "hall", LocationID: "home"}, entity: roomHall},
	{Device: Device{ID: "remote", LocationID: "away"}, entity: "media_player.remote"},
}

type groupFixture struct {
	mu          sync.Mutex
	members     map[string][]string
	states      map[string]string
	content     map[string]string
	commands    []string
	joinCode    int
	ignoreJoins bool
}

func (f *groupFixture) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if entity, ok := strings.CutPrefix(r.URL.Path, "/api/states/"); ok && r.Method == http.MethodGet {
		s := f.states[entity]
		if s == "" {
			s = "idle"
		}
		attrs := map[string]any{"group_members": f.members[entity], "supported_features": queueFeatures | featureGrouping | featureClearPlaylist, "media_content_id": f.content[entity]}
		if s == "playing" || s == "paused" {
			attrs["media_duration"], attrs["media_position"] = 240, 0
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"entity_id": entity, "state": s, "attributes": attrs})
		return
	}
	action, ok := strings.CutPrefix(r.URL.Path, "/api/services/media_player/")
	if r.URL.Path == "/api/services/sonos/get_queue" && r.URL.Query().Has("return_response") {
		action, ok = "get_queue", true
	}
	if !ok || r.Method != http.MethodPost {
		http.NotFound(w, r)
		return
	}
	var msg struct {
		Entity  string   `json:"entity_id"`
		Members []string `json:"group_members"`
		Content string   `json:"media_content_id"`
	}
	if json.NewDecoder(r.Body).Decode(&msg) != nil {
		w.WriteHeader(400)
		return
	}
	f.commands = append(f.commands, action+":"+msg.Entity)
	if action == "get_queue" {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"service_response": map[string][]any{msg.Entity: {}},
		})
		return
	}
	if action == "join" {
		if !f.ignoreJoins {
			members := append([]string{msg.Entity}, msg.Members...)
			for _, e := range members {
				f.members[e] = members
			}
		}
		if f.joinCode != 0 {
			w.WriteHeader(f.joinCode)
		}
		return
	}
	for _, e := range f.members[msg.Entity] {
		switch action {
		case "play_media":
			f.states[e], f.content[e] = "playing", msg.Content
		case "media_pause":
			f.states[e] = "paused"
		case "media_stop":
			f.states[e], f.content[e] = "idle", ""
		}
	}
}

func (f *groupFixture) sent() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.commands)
}

func setupGroup(t *testing.T, store state.Store, f *groupFixture) (*Service, fakeHistory) {
	t.Helper()
	if f.members == nil {
		f.members = map[string][]string{roomBed: {roomBed}, roomDesk: {roomDesk}, roomHall: {roomHall}}
	}
	if f.states == nil {
		f.states = map[string]string{}
	}
	if f.content == nil {
		f.content = map[string]string{}
	}
	server := httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(server.Close)
	h := fakeHistory{make(chan string, 8), make(chan listening.Progress, 256), make(chan string, 8)}
	s := newService(t.Context(), newHomeAssistant(server.URL, "fixture"), new(queueLinks), h, groupRooms, map[string]struct{}{"oidc:a": {}, "oidc:b": {}})
	s.SetQueueStore(store)
	s.confirmInterval, s.observeInterval = time.Millisecond, 5*time.Millisecond
	s.confirmAttempts = 4
	t.Cleanup(s.Close)
	return s, h
}

func groupTarget(t *testing.T, s *Service, rooms ...string) string {
	t.Helper()
	id, err := s.ResolveTarget("oidc:a", rooms)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func groupChange(t *testing.T, s *Service, group, revision, request string, c QueueCommand) QueueSnapshot {
	t.Helper()
	q, err := s.UpdateQueue(t.Context(), "oidc:a", group, revision, request, c)
	if err != nil {
		t.Fatalf("%s: %v", c.Action, err)
	}
	return q
}

func awaitGroup(t *testing.T, s *Service, id, state string) QueueSnapshot {
	t.Helper()
	until := time.Now().Add(time.Second)
	for {
		q, err := s.GetQueue(t.Context(), "oidc:a", id)
		if err != nil {
			t.Fatal(err)
		}
		if q.State == state && q.StatusReason != "control_pending" {
			return q
		}
		if time.Now().After(until) {
			t.Fatalf("wanted %s, got %+v", state, q)
		}
		time.Sleep(time.Millisecond)
	}
}

func TestResolveTargetCanonicalAndDurable(t *testing.T) {
	store := new(state.Memory)
	f := &groupFixture{}
	s, _ := setupGroup(t, store, f)
	if got := groupTarget(t, s, "bed"); got != "bed" {
		t.Fatal(got)
	}
	id := groupTarget(t, s, "desk", "bed")
	if id != groupTarget(t, s, "bed", "desk") || id == groupTarget(t, s, "hall", "desk") {
		t.Fatal("room order or set identity is wrong")
	}
	for _, tc := range []struct {
		owner string
		rooms []string
		want  error
	}{
		{"forbidden", []string{"bed"}, ErrForbidden}, {"oidc:a", nil, ErrInvalid},
		{"oidc:a", make([]string, 9), ErrInvalid}, {"oidc:a", []string{"bed", "bed"}, ErrInvalid},
		{"oidc:a", []string{"media_player.bed"}, ErrInvalid}, {"oidc:a", []string{"missing", "bed"}, ErrNotFound},
		{"oidc:a", []string{"bed", "remote"}, ErrInvalid},
	} {
		if _, err := s.ResolveTarget(tc.owner, tc.rooms); !errors.Is(err, tc.want) {
			t.Fatalf("%v: got %v, want %v", tc.rooms, err, tc.want)
		}
	}
	q := groupChange(t, s, id, "0", "append-one", copies("append", "track", 2))
	s.Close()
	reopened, _ := setupGroup(t, store, f)
	if got := groupTarget(t, reopened, "bed", "desk"); got != id {
		t.Fatal(got)
	}
	replay := groupChange(t, reopened, id, "0", "append-one", copies("append", "track", 2))
	if replay.Revision != q.Revision || !slices.Equal(replay.Items, q.Items) || len(f.sent()) != 0 {
		t.Fatal(replay)
	}
}

func TestGroupedQueueRoutesAndReservesEverySpeaker(t *testing.T) {
	f := &groupFixture{}
	s, h := setupGroup(t, new(state.Memory), f)
	id := groupTarget(t, s, "desk", "bed")
	overlap := groupTarget(t, s, "hall", "desk")
	q := groupChange(t, s, id, "0", "append-one", copies("append", "track", 2))
	other := groupChange(t, s, overlap, "0", "append-other", copies("append", "other", 1))
	if len(f.sent()) != 0 {
		t.Fatal("append actuated transport")
	}
	groupChange(t, s, id, q.Revision, "start-one", QueueCommand{Action: "start"})
	pull(t, h.started)
	q = awaitGroup(t, s, id, "playing")
	if _, err := s.Play(t.Context(), "oidc:b", "other", "desk", "other-direct"); !errors.Is(err, ErrBusy) {
		t.Fatal(err)
	}
	if _, err := s.UpdateQueue(t.Context(), "oidc:a", overlap, other.Revision, "other-start", QueueCommand{Action: "start"}); !errors.Is(err, ErrBusy) {
		t.Fatal(err)
	}
	groupChange(t, s, id, q.Revision, "skip-one", QueueCommand{Action: "skip"})
	if ended := pull(t, h.ended); ended != "skipped" {
		t.Fatal(ended)
	}
	pull(t, h.started)
	q = awaitGroup(t, s, id, "playing")
	groupChange(t, s, id, q.Revision, "pause-one", QueueCommand{Action: "pause"})
	q = awaitGroup(t, s, id, "paused")
	f.mu.Lock()
	for _, entity := range []string{roomBed, roomDesk} {
		f.members[entity] = []string{roomDesk, roomBed}
	}
	f.mu.Unlock()
	q = awaitGroup(t, s, id, "held")
	if q.StatusReason != "speaker_grouped" || len(q.Items) != 1 {
		t.Fatal(q)
	}
	if _, err := s.UpdateQueue(t.Context(), "oidc:a", id, q.Revision, "resume-one", QueueCommand{Action: "resume"}); !errors.Is(err, ErrBusy) {
		t.Fatal(err)
	}
	want := []string{
		"join:" + roomBed, "clear_playlist:" + roomBed, "get_queue:" + roomBed, "play_media:" + roomBed,
		"media_stop:" + roomBed, "clear_playlist:" + roomBed, "get_queue:" + roomBed, "play_media:" + roomBed,
		"media_pause:" + roomBed,
	}
	if got := f.sent(); !slices.Equal(got, want) {
		t.Fatalf("commands %v, want %v", got, want)
	}
}

func TestGroupedPlayReusesVerifiedCoordinator(t *testing.T) {
	members := []string{roomDesk, roomBed}
	f := &groupFixture{members: map[string][]string{roomBed: members, roomDesk: members}}
	s, h := setupGroup(t, new(state.Memory), f)
	id := groupTarget(t, s, "bed", "desk")
	result, err := s.Play(t.Context(), "oidc:a", "track", id, "direct-one")
	if err != nil || result.Status != "playing" || result.SessionID == "" {
		t.Fatal(result, err)
	}
	pull(t, h.started)
	copy := groupChange(t, s, id, "0", "adopt-one", copies("append", "track", 1))
	if len(copy.Items) != 2 || copy.State != "playing" || copy.CurrentItemID != copy.Items[0].ID {
		t.Fatal(copy)
	}
	if got := f.sent(); !slices.Equal(got, []string{"clear_playlist:" + roomDesk, "get_queue:" + roomDesk, "play_media:" + roomDesk}) {
		t.Fatal(got)
	}
}

func TestGroupStartHoldsOnAmbiguousJoin(t *testing.T) {
	for _, tc := range []struct {
		name   string
		code   int
		ignore bool
	}{
		{"possibly applied transport error", http.StatusGatewayTimeout, false}, {"acknowledged but not observed", 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &groupFixture{joinCode: tc.code, ignoreJoins: tc.ignore}
			s, h := setupGroup(t, new(state.Memory), f)
			id := groupTarget(t, s, "desk", "bed")
			q := groupChange(t, s, id, "0", "append-one", copies("append", "track", 2))
			start := QueueCommand{Action: "start"}
			groupChange(t, s, id, q.Revision, "start-one", start)
			held := awaitGroup(t, s, id, "held")
			replayed := groupChange(t, s, id, q.Revision, "start-one", start)
			if held.StatusReason != "group_unconfirmed" || replayed.Revision != held.Revision || len(h.started) != 0 || !slices.Equal(f.sent(), []string{"join:" + roomBed}) {
				t.Fatal(held, replayed, f.sent())
			}
		})
	}
}

func TestGroupStartDoesNotJoinBeforeDurableIntent(t *testing.T) {
	store := new(failQueueStore)
	f := &groupFixture{}
	s, _ := setupGroup(t, &store.Memory, f)
	id := groupTarget(t, s, "bed", "desk")
	q := groupChange(t, s, id, "0", "append-one", copies("append", "track", 1))
	s.SetQueueStore(store) // no workers have started
	if _, err := s.UpdateQueue(t.Context(), "oidc:a", id, q.Revision, "start-one", QueueCommand{Action: "start"}); !errors.Is(err, ErrUnavailable) || len(f.sent()) != 0 {
		t.Fatal(err, f.sent())
	}
}

func TestGroupedPlayRefusesUnsafeTopology(t *testing.T) {
	for _, tc := range []struct {
		name    string
		members map[string][]string
		states  map[string]string
		want    error
	}{
		{"active member", nil, map[string]string{roomDesk: "playing"}, ErrBusy},
		{"paused member", nil, map[string]string{roomDesk: "paused"}, ErrBusy},
		{"unknown member", nil, map[string]string{roomDesk: "unavailable"}, ErrUnavailable},
		{"unknown group data", map[string][]string{roomBed: {roomBed}}, nil, ErrBusy},
		{"outside member", map[string][]string{roomBed: {roomBed, roomDesk, roomHall}, roomDesk: {roomBed, roomDesk, roomHall}}, nil, ErrBusy},
		{"inconsistent coordinator", map[string][]string{roomBed: {roomBed, roomDesk}, roomDesk: {roomDesk, roomBed}}, nil, ErrBusy},
		{"partial group", map[string][]string{roomBed: {roomBed, roomDesk}, roomDesk: {roomDesk}}, nil, ErrBusy},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &groupFixture{members: tc.members, states: tc.states}
			s, _ := setupGroup(t, new(state.Memory), f)
			id := groupTarget(t, s, "bed", "desk")
			if _, err := s.Play(t.Context(), "oidc:a", "track", id, "unsafe-one"); !errors.Is(err, tc.want) || len(f.sent()) != 0 {
				t.Fatal(err, f.sent())
			}
		})
	}
}
