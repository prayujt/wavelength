package auth_test

import (
	"context"
	"testing"

	"connectrpc.com/connect"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	pb "github.com/prayujt/wavelength/gen/wavelength/v1"
	"github.com/prayujt/wavelength/gen/wavelength/v1/wavelengthv1connect"
)

func exerciseRoomQueueContract(t *testing.T, ctx context.Context, api wavelengthv1connect.DevicePlaybackServiceClient, session *mcp.ClientSession, alice, bob, track string) {
	t.Helper()
	rooms, err := api.ListPlaybackRooms(ctx, rpcRequest(alice, &pb.ListPlaybackRoomsRequest{}))
	if err != nil || len(rooms.Msg.Locations) != 2 || rooms.Msg.Locations[0].Id != "home" || len(rooms.Msg.Locations[0].Rooms) != 2 {
		t.Fatal(rooms, err)
	}
	foreign, err := api.ListPlaybackRooms(ctx, rpcRequest(bob, &pb.ListPlaybackRoomsRequest{}))
	if err != nil || len(foreign.Msg.Locations) != 0 {
		t.Fatal(foreign, err)
	}
	listed := tool(t, session, "list_playback_rooms", nil, false)
	locations := listed["locations"].([]any)
	if len(locations) != 2 || len(locations[0].(map[string]any)["rooms"].([]any)) != 2 {
		t.Fatal(listed)
	}
	selection := &pb.PlaybackTarget{RoomIds: []string{"bed", "den"}}
	for _, in := range []*pb.GetDeviceQueueRequest{
		{DeviceId: "bed", Target: selection},
		{Target: &pb.PlaybackTarget{}},
		{Target: &pb.PlaybackTarget{RoomIds: []string{"bed", "bed"}}},
		{Target: &pb.PlaybackTarget{RoomIds: []string{"bed", "desk"}}},
	} {
		if _, err := api.GetDeviceQueue(ctx, rpcRequest(alice, in)); connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Fatalf("invalid selector accepted: %v, %v", in, err)
		}
	}
	read := &pb.GetDeviceQueueRequest{Target: selection}
	initial, err := api.GetDeviceQueue(ctx, rpcRequest(alice, read))
	if err != nil || initial.Msg.State != "idle" || len(initial.Msg.Items) != 0 {
		t.Fatal(initial, err)
	}
	if _, err := api.GetDeviceQueue(ctx, rpcRequest(bob, read)); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Fatal(err)
	}
	place := &pb.UpdateDeviceQueueRequest{Target: selection, ExpectedRevision: initial.Msg.Revision, RequestId: "fixture-room-add", Operation: &pb.PlaybackQueueOperation{Command: &pb.PlaybackQueueOperation_Place{Place: &pb.PlaceQueueTracks{
		Placement: pb.PlaceQueueTracks_PLACEMENT_END, Tracks: []*pb.DeviceQueueTrack{{TrackId: track, Copies: 2}},
	}}}}
	place.Action = "append"
	if _, err := api.UpdateDeviceQueue(ctx, rpcRequest(alice, place)); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Fatal("legacy and typed operations must be exclusive", err)
	}
	place.Action = ""
	added, err := api.UpdateDeviceQueue(ctx, rpcRequest(alice, place))
	if err != nil || len(added.Msg.GetItems()) != 2 || added.Msg.GetState() != "idle" {
		t.Fatal(added, err)
	}
	if _, err := api.GetDeviceQueue(ctx, rpcRequest(alice, &pb.GetDeviceQueueRequest{DeviceId: added.Msg.GetDeviceId()})); err == nil {
		t.Fatal("internal group ID resolved through the legacy single-room field")
	}
	selector := map[string]any{"room_ids": []string{"den", "bed"}}
	readback := tool(t, session, "get_device_queue", map[string]any{"target": selector}, false)
	if readback["revision"] != added.Msg.Revision || len(readback["items"].([]any)) != 2 {
		t.Fatal(readback)
	}
	req := map[string]any{"target": selector, "expected_revision": added.Msg.Revision, "request_id": "fixture-room-repeat", "operation": map[string]any{"repeat": map[string]any{"mode": "one"}, "clear": map[string]any{}}}
	tool(t, session, "update_device_queue", req, true)
	delete(req["operation"].(map[string]any), "clear")
	tool(t, session, "update_device_queue", req, false)
	updated, err := api.GetDeviceQueue(ctx, rpcRequest(alice, read))
	if err != nil || updated.Msg.RepeatMode != "one" || len(updated.Msg.Items) != 2 {
		t.Fatal(updated, err)
	}
	legacy, err := api.GetDeviceQueue(ctx, rpcRequest(alice, &pb.GetDeviceQueueRequest{DeviceId: "bed"}))
	if err != nil {
		t.Fatal(err)
	}
	solo, err := api.GetDeviceQueue(ctx, rpcRequest(alice, &pb.GetDeviceQueueRequest{Target: &pb.PlaybackTarget{RoomIds: []string{"bed"}}}))
	if err != nil || legacy.Msg.DeviceId != solo.Msg.DeviceId || legacy.Msg.Revision != solo.Msg.Revision || len(solo.Msg.Items) != 0 {
		t.Fatal(solo, err)
	}
}
