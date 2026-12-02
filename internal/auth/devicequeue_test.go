package auth_test

import (
	"context"
	"testing"

	"connectrpc.com/connect"
	pb "github.com/prayujt/wavelength/gen/wavelength/v1"
	"github.com/prayujt/wavelength/gen/wavelength/v1/wavelengthv1connect"
)

// Exercise optimistic concurrency, same-request retries and OAuth authorization
// through the public API, before allowing even the fake speaker to be started.
func exerciseDeviceQueueContract(t *testing.T, ctx context.Context, api wavelengthv1connect.DevicePlaybackServiceClient, alice, bob, noWrite, noStream, track string) *pb.DeviceQueue {
	t.Helper()
	read := &pb.GetDeviceQueueRequest{DeviceId: "bed"}
	q, err := api.GetDeviceQueue(ctx, rpcRequest(alice, read))
	if err != nil || q.Msg.GetRevision() == "" || len(q.Msg.GetItems()) != 0 {
		t.Fatal(q, err)
	}
	if _, err := api.GetDeviceQueue(ctx, rpcRequest(bob, read)); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Fatal("foreign owner read:", err)
	}
	add := &pb.UpdateDeviceQueueRequest{DeviceId: "bed", ExpectedRevision: q.Msg.Revision, RequestId: "fixture-queue-append", Action: "append", Tracks: []*pb.DeviceQueueTrack{{TrackId: track, Copies: 3}}}
	for _, token := range []string{bob, noWrite, noStream} {
		if _, err := api.UpdateDeviceQueue(ctx, rpcRequest(token, add)); connect.CodeOf(err) != connect.CodePermissionDenied {
			t.Fatal("unauthorized queue mutation:", err)
		}
	}
	missing := &pb.UpdateDeviceQueueRequest{DeviceId: "bed", ExpectedRevision: q.Msg.Revision, RequestId: "fixture-queue-missing", Action: "append", Tracks: []*pb.DeviceQueueTrack{{TrackId: "missing-track"}}}
	if _, err := api.UpdateDeviceQueue(ctx, rpcRequest(alice, missing)); connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatal("queue accepted a nonexistent library track:", err)
	}
	added, err := api.UpdateDeviceQueue(ctx, rpcRequest(alice, add))
	if err != nil || len(added.Msg.GetItems()) != 3 || added.Msg.GetRevision() == q.Msg.Revision || added.Msg.GetCurrentItemId() != "" {
		t.Fatal(added, err)
	}
	ids := make(map[string]bool)
	for _, item := range added.Msg.Items {
		if ids[item.Id] || item.Id == "" || item.TrackId != track {
			t.Fatal("copies must have distinct IDs for the same track", added)
		}
		ids[item.Id] = true
	}
	retry, err := api.UpdateDeviceQueue(ctx, rpcRequest(alice, add))
	if err != nil || len(retry.Msg.GetItems()) != 3 || retry.Msg.GetRevision() != added.Msg.Revision {
		t.Fatal("retry duplicated copies", retry, err)
	}
	stale := &pb.UpdateDeviceQueueRequest{DeviceId: "bed", ExpectedRevision: q.Msg.Revision, RequestId: "fixture-queue-stale", Action: "clear"}
	if _, err := api.UpdateDeviceQueue(ctx, rpcRequest(alice, stale)); connect.CodeOf(err) != connect.CodeAborted {
		t.Fatal("stale edit:", err)
	}
	return added.Msg
}
