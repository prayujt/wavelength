package mcp

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/prayujt/wavelength/internal/auth"
	"github.com/prayujt/wavelength/internal/deviceplayback"
)

type getDeviceQueueInput struct {
	DeviceID string `json:"device_id" jsonschema:"Device ID returned by list_playback_devices"`
}

type updateDeviceQueueInput struct {
	DeviceID         string            `json:"device_id" jsonschema:"Device ID returned by list_playback_devices"`
	ExpectedRevision string            `json:"expected_revision" jsonschema:"Exact revision returned by get_device_queue; reread after a conflict"`
	RequestID        string            `json:"request_id" jsonschema:"Unique intended command ID; reuse only when retrying this same command"`
	Action           string            `json:"action" jsonschema:"append, insert_next, replace, move, remove, clear, start, pause, resume, skip, stop, seek, or set_repeat"`
	Tracks           []queueTrackInput `json:"tracks,omitempty" jsonschema:"Tracks for append, insert_next, or replace"`
	ItemID           string            `json:"item_id,omitempty" jsonschema:"Queue item ID for move or remove"`
	BeforeItemID     string            `json:"before_item_id,omitempty" jsonschema:"For move place before this item ID; omit to move to end"`
	RepeatMode       string            `json:"repeat_mode,omitempty" jsonschema:"For set_repeat use off, one, or all"`
	PositionMS       int64             `json:"position_ms,omitempty" jsonschema:"Desired offset in milliseconds for seek"`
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
	add(s, "get_device_queue", "Read your Wavelength-owned queue on a configured physical speaker. Separate from your local app queue and Sonos's own queue.", false, false, func(ctx context.Context, in getDeviceQueueInput) (object, error) {
		user, err := auth.PersonalID(ctx, false)
		if err != nil {
			return nil, err
		}
		q, err := devices.GetQueue(ctx, user, in.DeviceID)
		if err != nil {
			return nil, err
		}
		return deviceQueueObject(q), nil
	})
	open := true
	mcp.AddTool(s, &mcp.Tool{Name: "update_device_queue", Description: "Edit your Wavelength-owned queue on a physical speaker or control its playback. Some commands make audible changes; use only for an explicitly requested speaker action. Appending does not start an idle queue; start does. Requires wavelength:write and wavelength:stream.", Annotations: &mcp.ToolAnnotations{DestructiveHint: &open, OpenWorldHint: &open}}, func(ctx context.Context, _ *mcp.CallToolRequest, in updateDeviceQueueInput) (*mcp.CallToolResult, object, error) {
		user, err := auth.PersonalID(ctx, true)
		if err == nil {
			err = auth.RequireScope(ctx, auth.ScopeStream)
		}
		if err != nil {
			return toolError(err), nil, nil
		}
		c := deviceplayback.QueueCommand{Action: in.Action, ItemID: in.ItemID, BeforeItemID: in.BeforeItemID, RepeatMode: in.RepeatMode, PositionMS: in.PositionMS}
		for _, t := range in.Tracks {
			c.Tracks = append(c.Tracks, deviceplayback.QueueTrack{TrackID: t.TrackID, Copies: t.Copies})
		}
		q, err := devices.UpdateQueue(ctx, user, in.DeviceID, in.ExpectedRevision, in.RequestID, c)
		if err != nil {
			return toolError(err), nil, nil
		}
		return nil, deviceQueueObject(q), nil
	})
}
