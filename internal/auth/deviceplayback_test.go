package auth_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	pb "github.com/prayujt/wavelength/gen/wavelength/v1"
	"github.com/prayujt/wavelength/gen/wavelength/v1/wavelengthv1connect"
	"github.com/prayujt/wavelength/internal/auth"
	"github.com/prayujt/wavelength/internal/deviceplayback"
)

func TestDevicePlaybackMCPAndConnect(t *testing.T) {
	ctx := context.Background()
	music := t.TempDir()
	if err := os.WriteFile(filepath.Join(music, "tone.mp3"), []byte("fixture audio"), 0600); err != nil {
		t.Fatal(err)
	}
	issuer := provider(t, "")
	hash := sha256.Sum256([]byte(issuer.URL + "\x00alice"))
	owner := "oidc:" + hex.EncodeToString(hash[:])
	var mu sync.Mutex
	commands, nativeClears, queueReads, stops := 0, 0, 0, 0
	stream := ""
	ha := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer fixture-ha-token" {
			w.WriteHeader(401)
			return
		}
		switch r.URL.Path {
		case "/api/services/media_player/play_media":
			var in map[string]string
			if r.Method != http.MethodPost || json.NewDecoder(r.Body).Decode(&in) != nil || len(in) != 4 || in["entity_id"] != "media_player.bedroom" || in["media_content_type"] != "music" || in["enqueue"] != "replace" || !strings.Contains(in["media_content_id"], "/play/") || nativeClears != commands+2 || queueReads != commands+1 {
				t.Error("unexpected speaker action")
				w.WriteHeader(400)
				return
			}
			commands++
			stream = in["media_content_id"]
			w.WriteHeader(200)
		case "/api/services/media_player/clear_playlist":
			var in map[string]string
			if r.Method != http.MethodPost || json.NewDecoder(r.Body).Decode(&in) != nil || len(in) != 1 || in["entity_id"] != "media_player.bedroom" {
				t.Error("unexpected native clear action")
				w.WriteHeader(400)
				return
			}
			nativeClears++
			w.WriteHeader(200)
		case "/api/services/sonos/get_queue":
			var in map[string]string
			if r.Method != http.MethodPost || !r.URL.Query().Has("return_response") || json.NewDecoder(r.Body).Decode(&in) != nil || in["entity_id"] != "media_player.bedroom" || nativeClears != commands+2 {
				t.Error("unexpected native queue read")
				w.WriteHeader(400)
				return
			}
			queueReads++
			_, _ = w.Write([]byte(`{"service_response":{"media_player.bedroom":[]}}`))
		case "/api/services/media_player/media_stop":
			stops++
			stream = ""
		case "/api/states/media_player.bedroom":
			state := "idle"
			if stream != "" {
				state = "playing"
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"entity_id": "media_player.bedroom", "state": state, "attributes": map[string]any{"supported_features": 512 | 4096 | 8192, "media_content_id": stream}})
		default:
			t.Error("unexpected Home Assistant endpoint")
			w.WriteHeader(404)
		}
	}))
	defer ha.Close()
	s, db := appWithDeviceConfig(t, issuer.URL, t.TempDir(), music, nil, deviceplayback.Config{URL: ha.URL, Token: "fixture-ha-token", AllowedUsers: owner, LocationsJSON: `[{"id":"home","name":"Home","devices":[{"id":"bed","name":"Bedroom","entity_id":"media_player.bedroom"},{"id":"den","name":"Living Room","entity_id":"media_player.living_room"}]},{"id":"office","name":"Office","devices":[{"id":"desk","name":"Desk","entity_id":"media_player.desk"}]}]`})
	reg := register(t, s, "none")
	scopes := auth.ScopeRead + " " + auth.ScopeWrite + " " + auth.ScopeStream
	alice := grant(t, s, reg, scopes, "alice")
	bob := grant(t, s, reg, scopes, "bob")
	noWrite := grant(t, s, reg, auth.ScopeRead+" "+auth.ScopeStream, "alice")
	noStream := grant(t, s, reg, auth.ScopeRead+" "+auth.ScopeWrite, "alice")
	lib := wavelengthv1connect.NewLibraryServiceClient(s.Client(), s.URL)
	catalog, err := lib.ListTracks(ctx, rpcRequest(alice.Access, &pb.ListTracksRequest{}))
	if err != nil || len(catalog.Msg.Tracks) != 1 {
		t.Fatal(catalog, err)
	}
	track := catalog.Msg.Tracks[0].Id
	api := wavelengthv1connect.NewDevicePlaybackServiceClient(s.Client(), s.URL)
	result, err := api.ListPlaybackDevices(ctx, rpcRequest(alice.Access, &pb.ListPlaybackDevicesRequest{}))
	if err != nil || len(result.Msg.Devices) != 3 || result.Msg.Devices[0].LocationName != "Home" || result.Msg.Devices[2].LocationName != "Office" {
		t.Fatal(result, err)
	}
	foreign, err := api.ListPlaybackDevices(ctx, rpcRequest(bob.Access, &pb.ListPlaybackDevicesRequest{}))
	if err != nil || len(foreign.Msg.Devices) != 0 {
		t.Fatal(foreign, err)
	}
	in := &pb.PlayOnDeviceRequest{TrackId: track, DeviceId: "bed", RequestId: "fixture-play-id"}
	for _, token := range []string{bob.Access, noWrite.Access, noStream.Access} {
		if _, err := api.PlayOnDevice(ctx, rpcRequest(token, in)); connect.CodeOf(err) != connect.CodePermissionDenied {
			t.Fatal(err)
		}
	}
	mcp := mcpClient(t, s, alice.Access)
	output := tool(t, mcp, "list_playback_devices", nil, false)
	if len(output["devices"].([]any)) != 3 {
		t.Fatal(output)
	}
	exerciseRoomQueueContract(t, ctx, api, mcp, alice.Access, bob.Access, track)
	q := exerciseDeviceQueueContract(t, ctx, api, alice.Access, bob.Access, noWrite.Access, noStream.Access, track)
	updated := tool(t, mcp, "update_device_queue", map[string]any{
		"device_id": "bed", "expected_revision": q.Revision, "request_id": "fixture-queue-insert", "action": "insert_next",
		"tracks": []map[string]any{{"track_id": track}},
	}, false)
	read := &pb.GetDeviceQueueRequest{DeviceId: "bed"}
	got, err := api.GetDeviceQueue(ctx, rpcRequest(alice.Access, read))
	if err != nil || len(got.Msg.GetItems()) != 4 || got.Msg.GetRevision() != updated["revision"] {
		t.Fatal(got, updated, err)
	}
	if readback := tool(t, mcp, "get_device_queue", map[string]any{"device_id": "bed"}, false); readback["revision"] != got.Msg.Revision || len(readback["items"].([]any)) != 4 {
		t.Fatal(readback)
	}
	mu.Lock()
	queueCommands := commands
	mu.Unlock()
	if queueCommands != 0 {
		t.Fatalf("editing an idle queue issued %d physical commands", queueCommands)
	}
	native := &pb.ClearNativeQueueRequest{Target: &pb.PlaybackTarget{RoomIds: []string{"bed"}}, RequestId: "fixture-native-clear"}
	for _, token := range []string{bob.Access, noWrite.Access} {
		if _, err := api.ClearNativeQueue(ctx, rpcRequest(token, native)); connect.CodeOf(err) != connect.CodePermissionDenied {
			t.Fatalf("unauthorized native clear: %v", err)
		}
	}
	if _, err := api.ClearNativeQueue(ctx, rpcRequest(alice.Access, &pb.ClearNativeQueueRequest{
		Target: &pb.PlaybackTarget{RoomIds: []string{"bed", "den"}}, RequestId: native.RequestId,
	})); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Fatalf("multi-room native clear: %v", err)
	}
	clear, err := api.ClearNativeQueue(ctx, rpcRequest(noStream.Access, native))
	if err != nil || clear.Msg.GetStatus() != pb.NativeQueueClearStatus_NATIVE_QUEUE_CLEAR_STATUS_ACKNOWLEDGED {
		t.Fatal(clear, err)
	}
	if again, err := api.ClearNativeQueue(ctx, rpcRequest(noStream.Access, native)); err != nil || again.Msg.GetStatus() != pb.NativeQueueClearStatus_NATIVE_QUEUE_CLEAR_STATUS_ACKNOWLEDGED {
		t.Fatal(again, err)
	}
	tools, err := mcp.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, listed := range tools.Tools {
		if listed.Name == "clear_native_queue" {
			t.Fatal("standalone native clear must not be exposed through MCP")
		}
	}
	mu.Lock()
	clears, plays := nativeClears, commands
	mu.Unlock()
	if clears != 1 || plays != 0 {
		t.Fatalf("native clear replayed or played: clears=%d, plays=%d", clears, plays)
	}
	if after, err := api.GetDeviceQueue(ctx, rpcRequest(alice.Access, read)); err != nil || after.Msg.GetRevision() != got.Msg.GetRevision() || len(after.Msg.GetItems()) != 4 {
		t.Fatal("native clear touched Wavelength queue", after, err)
	}
	first := tool(t, mcp, "play_on_device", map[string]any{"track_id": track, "device_id": "bed", "request_id": in.RequestId}, false)
	if first["status"] != "playing" || first["session_id"] == nil || first["url"] != nil {
		t.Fatal(first)
	}
	retry, err := api.PlayOnDevice(ctx, rpcRequest(alice.Access, in))
	if err != nil || retry.Msg.SessionId != first["session_id"] {
		t.Fatal(retry, err)
	}
	conflict := &pb.PlayOnDeviceRequest{TrackId: track, DeviceId: "desk", RequestId: in.RequestId}
	if _, err := api.PlayOnDevice(ctx, rpcRequest(alice.Access, conflict)); connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Fatal(err)
	}
	mu.Lock()
	count, audioURL := commands, stream
	mu.Unlock()
	if count != 1 {
		t.Fatalf("got %d speaker commands", count)
	}
	if resp := do(t, http.DefaultClient, "GET", audioURL, nil); resp.StatusCode != http.StatusOK {
		t.Fatal(resp.StatusCode)
	}
	var sessions int
	if err := db.QueryRow("SELECT count(*) FROM listening_sessions WHERE owner=? AND track_id=?", owner, track).Scan(&sessions); err != nil || sessions != 1 {
		t.Fatal(sessions, err)
	}
	want := tool(t, mcp, "update_device_queue", map[string]any{
		"target": map[string]any{"room_ids": []string{"bed"}}, "expected_revision": got.Msg.Revision,
		"request_id": "play-exact-from-mcp", "operation": map[string]any{
			"place": map[string]any{"placement": "replace_and_play", "tracks": []map[string]any{{"track_id": track}}},
		},
	}, false)
	items := want["items"].([]any)
	pending := items[len(items)-1].(map[string]any)["id"]
	deadline := time.Now().Add(10 * time.Second)
	for {
		current := tool(t, mcp, "get_device_queue", map[string]any{"device_id": "bed"}, false)
		if current["state"] == "playing" && current["current_item_id"] == pending {
			if current["repeat_mode"] != "off" || len(current["items"].([]any)) != 1 {
				t.Fatal(current)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal(current)
		}
		time.Sleep(50 * time.Millisecond)
	}
	mu.Lock()
	clears, plays, readbacks, skips := nativeClears, commands, queueReads, stops
	mu.Unlock()
	if clears != 3 || plays != 2 || readbacks != 2 || skips != 1 {
		t.Fatalf("exact play issued %d clears, %d readbacks, %d stops, %d plays", clears, readbacks, skips, plays)
	}
}
