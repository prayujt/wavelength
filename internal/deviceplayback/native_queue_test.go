package deviceplayback

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/prayujt/wavelength/internal/database"
	"github.com/prayujt/wavelength/internal/state"
)

const clearOwner = "oidc:a"
const clearID = "native-clear-01"

var clearRoom = []string{"bed"}

type clearFixture struct {
	reads, writes atomic.Int32
	state         func(int32, string) (string, int, []string)
	response      int // zero simulates loss of the response after HA received the command
}

func (f *clearFixture) serve(t *testing.T, w http.ResponseWriter, r *http.Request) {
	t.Helper()
	if r.Header.Get("Authorization") != "Bearer fixture" || r.URL.RawQuery != "" {
		t.Error("unexpected HA request headers or query")
	}
	if entity, ok := strings.CutPrefix(r.URL.Path, "/api/states/"); ok && r.Method == http.MethodGet {
		n := f.reads.Add(1)
		if entity != roomBed && entity != roomDesk {
			t.Errorf("read unexpected entity %q", entity)
		}
		status, features, members := "idle", 512|8192, []string(nil)
		if f.state != nil {
			status, features, members = f.state(n, entity)
		}
		attrs := map[string]any{"supported_features": features}
		if members != nil {
			attrs["group_members"] = members
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"entity_id": entity, "state": status, "attributes": attrs})
		return
	}
	f.writes.Add(1)
	body, err := io.ReadAll(r.Body)
	if r.Method != http.MethodPost || r.URL.Path != "/api/services/media_player/clear_playlist" ||
		r.Header.Get("Content-Type") != "application/json" || err != nil ||
		(string(body) != `{"entity_id":"media_player.bed"}` && string(body) != `{"entity_id":"media_player.desk"}`) {
		t.Errorf("unexpected HA write: %s %s %s", r.Method, r.URL.Path, body)
	}
	if f.response == 0 {
		conn, _, err := http.NewResponseController(w).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		_ = conn.Close()
		return
	}
	w.WriteHeader(f.response)
}

func clearServer(t *testing.T, f *clearFixture) player {
	t.Helper()
	ha := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { f.serve(t, w, r) }))
	t.Cleanup(ha.Close)
	return newHomeAssistant(ha.URL, "fixture")
}

func TestNativeQueueClearIsSeparateFromWavelengthClear(t *testing.T) {
	ctx := t.Context()
	f := &clearFixture{response: http.StatusOK}
	store := new(state.Memory)
	s, h := setupQueue(t, store, clearServer(t, f))
	b := change(t, s, "oidc:b", "0", "append-b1", copies("append", "other", 2))
	q := change(t, s, clearOwner, "0", "append-a1", copies("append", "track", 2))
	before, err := store.Get(ctx, queueScope, clearOwner)
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.ClearNativeQueue(ctx, clearOwner, clearRoom, clearID)
	if got != NativeQueueClearAcknowledged || err != nil {
		t.Fatalf("clear = %q, %v", got, err)
	}
	if after, err := store.Get(ctx, queueScope, clearOwner); err != nil || !bytes.Equal(before, after) {
		t.Fatalf("Wavelength record changed: before %s, after %s, err %v", before, after, err)
	}
	if other := snapshot(t, s, "oidc:b"); other.Revision != b.Revision || len(other.Items) != 2 {
		t.Fatal(other)
	}
	// Even an identical request ID is independent for a Wavelength queue edit.
	if q = change(t, s, clearOwner, q.Revision, clearID, QueueCommand{Action: "clear"}); len(q.Items) != 0 {
		t.Fatal(q)
	}
	if f.reads.Load() != 2 || f.writes.Load() != 1 || len(h.started)+len(h.reports)+len(h.ended) != 0 {
		t.Fatalf("reads=%d writes=%d history=%v", f.reads.Load(), f.writes.Load(), len(h.started)+len(h.reports)+len(h.ended))
	}
}

func TestNativeQueueClearRejectsInvalidTargetsAndLeases(t *testing.T) {
	ctx := t.Context()
	f := &clearFixture{response: http.StatusOK}
	s, _ := setupQueue(t, new(state.Memory), clearServer(t, f))
	group := groupTarget(t, s, "bed", "desk")
	for _, tc := range []struct {
		owner string
		rooms []string
		id    string
		want  error
	}{
		{"oidc:other", clearRoom, clearID, ErrForbidden},
		{clearOwner, nil, clearID, ErrInvalid},
		{clearOwner, []string{"bed", "desk"}, clearID, ErrInvalid},
		{clearOwner, []string{group}, clearID, ErrNotFound},
		{clearOwner, []string{"no-such-room"}, clearID, ErrNotFound},
		{clearOwner, []string{roomBed}, clearID, ErrInvalid},
		{clearOwner, clearRoom, "bad", ErrInvalid},
	} {
		if status, err := s.ClearNativeQueue(ctx, tc.owner, tc.rooms, tc.id); status != "" || !errors.Is(err, tc.want) {
			t.Errorf("%q %v: got %q, %v; want %v", tc.owner, tc.rooms, status, err, tc.want)
		}
	}
	for _, id := range []string{"bed", group} {
		d := s.lookupTarget(id)
		if err := s.reserveQueue(d); err != nil {
			t.Fatal(err)
		}
		if status, err := s.ClearNativeQueue(ctx, clearOwner, clearRoom, clearID); status != "" || !errors.Is(err, ErrBusy) {
			t.Errorf("lease on %s: got %q, %v", id, status, err)
		}
		s.releaseQueue(d)
	}
	if f.reads.Load() != 0 || f.writes.Load() != 0 {
		t.Fatal("invalid request reached HA")
	}
}

func TestNativeQueueClearPreflightAndRecheck(t *testing.T) {
	for _, tc := range []struct {
		name, status string
		features     int
		members      []string
		want         error
	}{
		{"unsupported", "idle", 4096, []string{roomBed}, ErrUnsupported},
		{"group coordinator", "idle", 8192, []string{roomBed, roomDesk}, ErrBusy},
		{"group follower", "idle", 8192, []string{roomDesk, roomBed}, ErrBusy},
		{"mismatched singleton", "idle", 8192, []string{roomDesk}, ErrBusy},

		{"playing", "playing", 8192, []string{roomBed}, ErrBusy},
		{"paused", "paused", 8192, []string{roomBed}, ErrBusy},
		{"buffering", "buffering", 8192, []string{roomBed}, ErrBusy},
		{"off", "off", 8192, []string{roomBed}, ErrBusy},
		{"unknown", "unknown", 8192, []string{roomBed}, ErrUnavailable},
		{"unavailable", "unavailable", 8192, []string{roomBed}, ErrUnavailable},
	} {
		for _, failAt := range []int32{1, 2} {
			t.Run(fmt.Sprintf("%s/read-%d", tc.name, failAt), func(t *testing.T) {
				f := &clearFixture{state: func(n int32, entity string) (string, int, []string) {
					if n == failAt {
						return tc.status, tc.features, tc.members
					}
					return "idle", 8192, []string{entity}
				}}
				s, _ := setupQueue(t, new(state.Memory), clearServer(t, f))
				assertError := func() {
					t.Helper()
					got, err := s.ClearNativeQueue(t.Context(), clearOwner, clearRoom, clearID)
					if got != "" || !errors.Is(err, tc.want) {
						t.Fatalf("clear = %q, %v; want %v", got, err, tc.want)
					}
				}
				assertError()
				if failAt == 2 {
					assertError() // Same ID still fails closed even though HA is safe again.
				}
				if f.reads.Load() != failAt || f.writes.Load() != 0 {
					t.Fatalf("unexpected HA calls: %d reads, %d writes", f.reads.Load(), f.writes.Load())
				}
			})
		}
	}
}

func TestNativeQueueClearDurableReplay(t *testing.T) {
	for _, tc := range []struct {
		name     string
		response int
		want     NativeQueueClearStatus
	}{
		{"acknowledged", http.StatusOK, NativeQueueClearAcknowledged},
		{"rejected", http.StatusBadRequest, NativeQueueClearRejected},
		{"ambiguous response", http.StatusBadGateway, NativeQueueClearUnconfirmed},
		{"lost response", 0, NativeQueueClearUnconfirmed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			f := &clearFixture{response: tc.response}
			ha, dir := clearServer(t, f), t.TempDir()
			open := func() (*Service, func()) {
				t.Helper()
				db, err := database.Open(ctx, dir)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = db.Close() })
				s, _ := setupQueue(t, database.StateStore{DB: db}, ha)
				return s, func() {
					s.Close()
					if err := db.Close(); err != nil {
						t.Fatal(err)
					}
				}
			}
			s, closeService := open()
			for range 2 {
				if got, err := s.ClearNativeQueue(ctx, clearOwner, clearRoom, clearID); got != tc.want || err != nil {
					t.Fatalf("clear = %q, %v; want %q", got, err, tc.want)
				}
			}
			closeService()
			reopened, _ := open()
			if got, err := reopened.ClearNativeQueue(ctx, clearOwner, clearRoom, clearID); got != tc.want || err != nil {
				t.Fatalf("replayed clear = %q, %v; want %q", got, err, tc.want)
			}
			if got, err := reopened.ClearNativeQueue(ctx, clearOwner, []string{"desk"}, clearID); got != "" || !errors.Is(err, ErrConflict) {
				t.Fatalf("different room = %q, %v", got, err)
			}
			if f.reads.Load() != 2 || f.writes.Load() != 1 {
				t.Fatalf("unexpected HA calls: %d reads, %d writes", f.reads.Load(), f.writes.Load())
			}
			if got, err := reopened.ClearNativeQueue(ctx, "oidc:b", clearRoom, clearID); got != tc.want || err != nil || f.writes.Load() != 2 {
				t.Fatalf("independent owner = %q, %v; writes=%d", got, err, f.writes.Load())
			}
		})
	}
}

type nativeQueueUpdateStore struct {
	state.Memory
	updates  int
	failAt   int
	onCommit func()
}

func (s *nativeQueueUpdateStore) Update(ctx context.Context, scope, key string, f func(json.RawMessage) (json.RawMessage, error)) error {
	s.updates++
	if s.updates == s.failAt {
		return errors.New("storage unavailable")
	}
	err := s.Memory.Update(ctx, scope, key, f)
	if err == nil && s.onCommit != nil {
		s.onCommit()
	}
	return err
}

func TestNativeQueueClearDurableIntentAndCallerCancellation(t *testing.T) {
	for _, tc := range []struct {
		name               string
		failAt             int
		cancelAfterReceipt bool
		want               NativeQueueClearStatus
		wantErr            error
		writes             int32
	}{
		{"failed intent never dispatches", 1, false, "", ErrUnavailable, 0},
		{"failed final receipt remains unconfirmed", 2, false, NativeQueueClearUnconfirmed, nil, 1},
		{"caller disconnect after saving intent", 0, true, NativeQueueClearAcknowledged, nil, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			store := &nativeQueueUpdateStore{failAt: tc.failAt}
			if tc.cancelAfterReceipt {
				store.onCommit = cancel
			}
			f := &clearFixture{response: http.StatusOK}
			s, _ := setupQueue(t, store, clearServer(t, f))
			if got, err := s.ClearNativeQueue(ctx, clearOwner, clearRoom, clearID); got != tc.want || !errors.Is(err, tc.wantErr) {
				t.Fatalf("clear = %q, %v; want %q, %v", got, err, tc.want, tc.wantErr)
			}
			if tc.writes != 0 {
				if got, err := s.ClearNativeQueue(t.Context(), clearOwner, clearRoom, clearID); got != tc.want || err != nil {
					t.Fatalf("replay = %q, %v; want %q", got, err, tc.want)
				}
			}
			if f.writes.Load() != tc.writes {
				t.Fatalf("writes = %d; want %d", f.writes.Load(), tc.writes)
			}
		})
	}
}
