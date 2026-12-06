package deviceplayback

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"

	"github.com/prayujt/wavelength/internal/state"
)

func TestSonosQueueConfirmsEmptyBeforeEachFile(t *testing.T) {
	const entity = "media_player.bed"
	for _, tc := range []struct {
		name      string
		clearCode int
		queueJSON string
		takeover  bool
		reason    string
		want      []string
	}{
		{"success", 200, `[]`, false, "", []string{"clear", "read", "play", "stop", "clear", "read", "play"}},
		{"clear rejected", 400, `[]`, false, "native_queue_unconfirmed", []string{"clear"}},
		{"clear uncertain", 503, `[]`, false, "native_queue_unconfirmed", []string{"clear"}},
		{"still populated", 200, `[{}]`, false, "native_queue_unconfirmed", []string{"clear", "read"}},
		{"missing queue", 200, `null`, false, "native_queue_unconfirmed", []string{"clear", "read"}},
		{"source changed during clear", 200, `[]`, true, "speaker_not_idle", []string{"clear", "read"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var mu sync.Mutex
			var commands []string
			currentState, source := "idle", ""
			ha := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				defer mu.Unlock()
				if r.URL.Path == "/api/states/"+entity {
					_ = json.NewEncoder(w).Encode(map[string]any{
						"entity_id": entity, "state": currentState, "attributes": map[string]any{
							"media_content_id": source, "media_position": 0, "media_duration": 240,
							"supported_features": queueFeatures | featureClearPlaylist,
						},
					})
					return
				}
				var request map[string]string
				if r.Method != http.MethodPost || json.NewDecoder(r.Body).Decode(&request) != nil || request["entity_id"] != entity {
					t.Error("incorrect Home Assistant write target")
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				switch r.URL.Path {
				case "/api/services/media_player/clear_playlist":
					commands = append(commands, "clear")
					w.WriteHeader(tc.clearCode)
				case "/api/services/sonos/get_queue":
					commands = append(commands, "read")
					if !r.URL.Query().Has("return_response") {
						t.Error("missing native queue response flag")
					}
					if tc.takeover {
						currentState, source = "playing", "external"
					}
					_, _ = fmt.Fprintf(w, `{"service_response":{"%s":%s}}`, entity, tc.queueJSON)
				case "/api/services/media_player/play_media":
					commands = append(commands, "play")
					if request["media_content_type"] != "music" || request["enqueue"] != "replace" || request["media_content_id"] == "" {
						t.Error("expected direct playback of one file")
					}
					currentState, source = "playing", request["media_content_id"]
				case "/api/services/media_player/media_stop":
					commands = append(commands, "stop")
					currentState = "paused"
				default:
					t.Errorf("unexpected endpoint %s", r.URL.Path)
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer ha.Close()
			s, history := setupQueue(t, new(state.Memory), newHomeAssistant(ha.URL, "fixture"))
			defer s.Close()
			const owner = "oidc:a"
			q := change(t, s, owner, "0", "initial-two", copies("replace_and_play", "tone", 2))
			if tc.reason != "" {
				q = awaitQueue(t, s, "held")
				if q.StatusReason != tc.reason || len(q.Items) != 2 {
					t.Fatal(q)
				}
			} else {
				pull(t, history.started)
				first := awaitQueue(t, s, "playing")
				change(t, s, owner, first.Revision, "skip-first", QueueCommand{Action: "skip"})
				pull(t, history.started)
				if second := awaitQueue(t, s, "playing"); second.CurrentItemID != q.Items[1].ID {
					t.Fatal(second)
				}
			}
			mu.Lock()
			defer mu.Unlock()
			if !slices.Equal(commands, tc.want) {
				t.Fatalf("got %v, want %v", commands, tc.want)
			}
		})
	}
}

func TestReplaceAndPlayInterruptsOnlyOwnedPlayback(t *testing.T) {
	for _, queued := range []bool{false, true} {
		name := "one-shot"
		if queued {
			name = "room queue"
		}
		t.Run(name, func(t *testing.T) {
			p := &queuePlayer{current: queueIdle(), pauseOnStop: true, commands: make(chan QueueCommand, 2)}
			s, history := setupQueue(t, new(state.Memory), p)
			const owner = "oidc:a"
			q := change(t, s, owner, "0", "enable-repeat", QueueCommand{Action: "set_repeat", RepeatMode: "all"})
			if queued {
				q = change(t, s, owner, q.Revision, "old-queue", copies("append", "old", 3))
				change(t, s, owner, q.Revision, "start-old", QueueCommand{Action: "start"})
				pull(t, history.started)
				q = awaitQueue(t, s, "playing")
			} else {
				if _, err := s.Play(t.Context(), owner, "old", "bed", "old-play"); err != nil {
					t.Fatal(err)
				}
				pull(t, history.started)
			}
			command := copies("replace_and_play", "new", 1)
			if _, err := s.UpdateQueue(t.Context(), "oidc:b", "bed", "0", "foreign-play", command); err != ErrBusy {
				t.Fatalf("foreign takeover: %v", err)
			}
			change(t, s, owner, q.Revision, "play-exact", command)
			if got := pull(t, p.commands); got.Action != "skip" {
				t.Fatal(got)
			}
			if ended := pull(t, history.ended); ended != "skipped" {
				t.Fatal(ended)
			}
			if started := pull(t, history.started); started != "oidc:a:new:direct" {
				t.Fatal(started)
			}
			result := awaitQueue(t, s, "playing")
			if len(result.Items) != 1 || result.Items[0].TrackID != "new" || result.RepeatMode != "off" {
				t.Fatal(result)
			}
			if replay := change(t, s, owner, q.Revision, "play-exact", command); replay.CurrentItemID != result.CurrentItemID || len(p.playURLs()) != 2 {
				t.Fatal(replay, p.playURLs())
			}
			change(t, s, owner, result.Revision, "stop-new", QueueCommand{Action: "stop"})
			if state := awaitQueue(t, s, "idle"); len(state.Items) != 0 {
				t.Fatal(state)
			}
		})
	}
}
