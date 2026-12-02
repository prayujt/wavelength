package mcp

import (
	"context"
	"errors"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/prayujt/wavelength/internal/auth"
	"github.com/prayujt/wavelength/internal/deviceplayback"
)

type playOnDeviceInput struct {
	TrackID   string `json:"track_id" jsonschema:"Local library track ID"`
	DeviceID  string `json:"device_id" jsonschema:"ID returned by list_playback_devices"`
	RequestID string `json:"request_id" jsonschema:"Unique request ID; reuse only to retry the same play"`
}

func registerDevicePlayback(s *mcp.Server, devices *deviceplayback.Service) {
	registerDeviceQueue(s, devices)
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
	mcp.AddTool(s, &mcp.Tool{Name: "play_on_device", Description: "Play one library track aloud on the specified physical speaker through Home Assistant. Only use when the user explicitly requests speaker playback. Does not set volume or change the Wavelength queue. Wavelength records verified playback; an unconfirmed result does not prove playback failed. Requires wavelength:write and wavelength:stream.", Annotations: &mcp.ToolAnnotations{DestructiveHint: &nondestructive, OpenWorldHint: &open}}, func(ctx context.Context, _ *mcp.CallToolRequest, in playOnDeviceInput) (*mcp.CallToolResult, object, error) {
		user, err := auth.PersonalID(ctx, true)
		if err == nil {
			err = auth.RequireScope(ctx, auth.ScopeStream)
		}
		if err != nil {
			return toolError(err), nil, nil
		}
		result, err := devices.Play(ctx, user, in.TrackID, in.DeviceID, in.RequestID)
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
