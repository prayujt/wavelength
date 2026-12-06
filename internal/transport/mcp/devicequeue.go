package mcp

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/prayujt/wavelength/internal/auth"
	"github.com/prayujt/wavelength/internal/deviceplayback"
)

type getDeviceQueueInput struct {
	DeviceID string           `json:"device_id,omitempty" jsonschema:"Legacy single room ID; omit when target is supplied"`
	Target   *roomTargetInput `json:"target,omitempty" jsonschema:"One room or a synchronized set of rooms"`
}

type updateDeviceQueueInput struct {
	DeviceID         string               `json:"device_id,omitempty" jsonschema:"Legacy single room ID; omit when target is supplied"`
	Target           *roomTargetInput     `json:"target,omitempty" jsonschema:"One room or a synchronized set of rooms"`
	ExpectedRevision string               `json:"expected_revision" jsonschema:"Exact revision returned by get_device_queue; reread after a conflict"`
	RequestID        string               `json:"request_id" jsonschema:"Unique intended command ID; reuse only when retrying this same command"`
	Operation        *queueOperationInput `json:"operation,omitempty" jsonschema:"Preferred structured form: supply exactly one operation, without legacy action fields"`
	Action           string               `json:"action,omitempty" jsonschema:"Legacy action: append, insert_next, replace, replace_and_play, move, remove, clear, start, pause, resume, skip, stop, seek, or set_repeat"`
	Tracks           []queueTrackInput    `json:"tracks,omitempty" jsonschema:"Tracks for append, insert_next, or replace"`
	ItemID           string               `json:"item_id,omitempty" jsonschema:"Queue item ID for move or remove"`
	BeforeItemID     string               `json:"before_item_id,omitempty" jsonschema:"For move place before this item ID; omit to move to end"`
	RepeatMode       string               `json:"repeat_mode,omitempty" jsonschema:"For set_repeat use off, one, or all"`
	PositionMS       int64                `json:"position_ms,omitempty" jsonschema:"Desired offset in milliseconds for seek"`
}

type queueTrackInput struct {
	TrackID string `json:"track_id" jsonschema:"Local library track ID"`
	Copies  int32  `json:"copies,omitempty" jsonschema:"Total entries for this track; zero or omission means one"`
}

func deviceQueueObject(q deviceplayback.QueueSnapshot) object {
	items := make([]object, 0, len(q.Items))
	for _, item := range q.Items {
		items = append(items, object{"id": item.ID, "track_id": item.TrackID, "title": item.Title, "artist": item.Artist})
	}
	return object{"device_id": q.DeviceID, "revision": q.Revision, "state": q.State, "repeat_mode": q.RepeatMode, "items": items, "current_item_id": q.CurrentItemID, "position_ms": q.PositionMS, "status_reason": q.StatusReason}
}

func registerDeviceQueue(s *mcp.Server, devices *deviceplayback.Service) {
	addWithSchema(s, "get_device_queue", "Read your Wavelength queue for a single room or a synchronized set. Supply exactly one of target or legacy device_id. This does not group speakers or start playback.", false, false, roomInputSchema[getDeviceQueueInput](), func(ctx context.Context, in getDeviceQueueInput) (object, error) {
		user, err := auth.PersonalID(ctx, false)
		if err != nil {
			return nil, err
		}
		id, err := resolveRoomTarget(devices, user, in.DeviceID, in.Target)
		if err != nil {
			return nil, err
		}
		q, err := devices.GetQueue(ctx, user, id)
		if err != nil {
			return nil, err
		}
		return deviceQueueObject(q), nil
	})
	open := true
	mcp.AddTool(s, &mcp.Tool{Name: "update_device_queue", Description: "Edit a Wavelength room or synchronized-room queue, or control its playback. Supply target or legacy device_id; prefer operation over legacy action. Ordinary edits leave playback alone. The explicitly requested replace_and_play placement replaces the room queue, turns repeat off, and starts the new tracks, interrupting your current Wavelength playback if present. Starts can group speakers and play aloud. Requires wavelength:write and wavelength:stream.", InputSchema: roomInputSchema[updateDeviceQueueInput](), Annotations: &mcp.ToolAnnotations{DestructiveHint: &open, OpenWorldHint: &open}}, func(ctx context.Context, _ *mcp.CallToolRequest, in updateDeviceQueueInput) (*mcp.CallToolResult, object, error) {
		user, err := auth.PersonalID(ctx, true)
		if err == nil {
			err = auth.RequireScope(ctx, auth.ScopeStream)
		}
		if err != nil {
			return toolError(err), nil, nil
		}
		c, err := in.command()
		if err != nil {
			return toolError(err), nil, nil
		}
		id, err := resolveRoomTarget(devices, user, in.DeviceID, in.Target)
		if err != nil {
			return toolError(err), nil, nil
		}
		q, err := devices.UpdateQueue(ctx, user, id, in.ExpectedRevision, in.RequestID, c)
		if err != nil {
			return toolError(err), nil, nil
		}
		return nil, deviceQueueObject(q), nil
	})
}
