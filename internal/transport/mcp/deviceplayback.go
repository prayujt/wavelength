package mcp

import (
	"context"
	"errors"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/prayujt/wavelength/internal/auth"
	"github.com/prayujt/wavelength/internal/deviceplayback"
)

type playOnDeviceInput struct {
	TrackID   string           `json:"track_id" jsonschema:"Local library track ID"`
	DeviceID  string           `json:"device_id,omitempty" jsonschema:"Legacy single room ID; omit when target is supplied"`
	Target    *roomTargetInput `json:"target,omitempty" jsonschema:"One room or multiple same-location rooms for synchronized playback"`
	RequestID string           `json:"request_id" jsonschema:"Unique request ID; reuse only to retry the same play"`
}

type roomTargetInput struct {
	RoomIDs []string `json:"room_ids" jsonschema:"One to eight distinct room IDs from a single location in list_playback_rooms"`
}

func resolveRoomTarget(devices *deviceplayback.Service, owner, legacy string, target *roomTargetInput) (string, error) {
	if target == nil {
		return devices.ResolveTarget(owner, []string{legacy})
	}
	if legacy != "" {
		return "", deviceplayback.ErrInvalid
	}
	return devices.ResolveTarget(owner, target.RoomIDs)
}

func registerDevicePlayback(s *mcp.Server, devices *deviceplayback.Service) {
	registerDeviceQueue(s, devices)
	registerNativeQueueClear(s, devices)
	add(s, "list_playback_rooms", "List authorized playback rooms by location. Select one room, or select multiple rooms from one location as a synchronized target. Read-only; does not group speakers or start audio.", false, false, func(ctx context.Context, _ struct{}) (object, error) {
		user, err := auth.PersonalID(ctx, false)
		if err != nil {
			return nil, err
		}
		list, err := devices.List(user)
		if err != nil && !errors.Is(err, deviceplayback.ErrForbidden) {
			return nil, err
		}
		locations := make([]object, 0)
		byID := make(map[string]object)
		for _, d := range list {
			location := byID[d.LocationID]
			if location == nil {
				location = object{"id": d.LocationID, "name": d.LocationName, "rooms": []object{}}
				locations = append(locations, location)
				byID[d.LocationID] = location
			}
			location["rooms"] = append(location["rooms"].([]object), object{"id": d.ID, "name": d.Name})
		}
		return object{"locations": locations}, nil
	})
	add(s, "list_playback_devices", "List available physical playback devices grouped by configured location. Does not play audio.", false, false, func(ctx context.Context, _ struct{}) (object, error) {
		list, err := devices.List(owner(ctx))
		if err != nil && !errors.Is(err, deviceplayback.ErrForbidden) {
			return nil, err
		}
		out := make([]object, 0, len(list))
		for _, d := range list {
			out = append(out, object{"id": d.ID, "name": d.Name, "location_id": d.LocationID, "location_name": d.LocationName})
		}
		return object{"devices": out}, nil
	})
	open, nondestructive := true, false
	mcp.AddTool(s, &mcp.Tool{Name: "play_on_device", Description: "Play one library track aloud in one room or a synced set through Home Assistant. Supply exactly one of target or legacy device_id. Selecting multiple rooms may group those rooms; only act when explicitly requested. Does not change volume or the Wavelength queue. An unconfirmed result does not prove playback failed. Requires wavelength:write and wavelength:stream.", InputSchema: roomInputSchema[playOnDeviceInput](), Annotations: &mcp.ToolAnnotations{DestructiveHint: &nondestructive, OpenWorldHint: &open}}, func(ctx context.Context, _ *mcp.CallToolRequest, in playOnDeviceInput) (*mcp.CallToolResult, object, error) {
		user, err := auth.PersonalID(ctx, true)
		if err == nil {
			err = auth.RequireScope(ctx, auth.ScopeStream)
		}
		if err != nil {
			return toolError(err), nil, nil
		}
		id, err := resolveRoomTarget(devices, user, in.DeviceID, in.Target)
		if err != nil {
			return toolError(err), nil, nil
		}
		result, err := devices.Play(ctx, user, in.TrackID, id, in.RequestID)
		if err != nil {
			return toolError(err), nil, nil
		}
		out := object{"status": result.Status}
		if result.SessionID != "" {
			out["session_id"] = result.SessionID
		}
		return nil, out, nil
	})
}
