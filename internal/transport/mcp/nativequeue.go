package mcp

import (
	"context"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/prayujt/wavelength/internal/auth"
	"github.com/prayujt/wavelength/internal/deviceplayback"
)

type nativeQueueTarget struct {
	RoomIDs []string `json:"room_ids" jsonschema:"Exactly one configured room ID from list_playback_rooms"`
}

type clearNativeQueueInput struct {
	Target    nativeQueueTarget `json:"target" jsonschema:"One idle and ungrouped room; never a group"`
	RequestID string            `json:"request_id" jsonschema:"Unique intent ID; reuse only to retry this exact clear"`
}

type clearNativeQueueOutput struct {
	Status string `json:"status" jsonschema:"acknowledged, unconfirmed, or rejected; acknowledgment is not an independent queue readback"`
}

func registerNativeQueueClear(server *mcp.Server, devices *deviceplayback.Service) {
	input, err := jsonschema.For[clearNativeQueueInput](nil)
	if err != nil {
		panic(err) // static tool schema
	}
	ids := input.Properties["target"].Properties["room_ids"]
	ids.MinItems, ids.MaxItems = jsonschema.Ptr(1), jsonschema.Ptr(1)
	output, err := jsonschema.For[clearNativeQueueOutput](nil)
	if err != nil {
		panic(err)
	}
	output.Properties["status"].Enum = []any{"acknowledged", "unconfirmed", "rejected"}
	yes := true
	mcp.AddTool(server, &mcp.Tool{
		Name:         "clear_native_queue",
		Description:  "Clear the entire native speaker queue in one idle, ungrouped room through Home Assistant, including items added outside Wavelength. Only call when the user explicitly asks to clear the native Sonos/speaker queue. Does not change the Wavelength queue, stop or start playback, or reset Now Playing. Requires wavelength:write. Acknowledged means Home Assistant accepted the clear, not an independent empty-queue readback. Reuse the same request ID after an uncertain response; never send a new ID to retry it.",
		InputSchema:  input,
		OutputSchema: output,
		Annotations:  &mcp.ToolAnnotations{DestructiveHint: &yes, IdempotentHint: true, OpenWorldHint: &yes},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in clearNativeQueueInput) (*mcp.CallToolResult, clearNativeQueueOutput, error) {
		owner, err := auth.PersonalID(ctx, true)
		if err != nil {
			return toolError(err), clearNativeQueueOutput{}, nil
		}
		status, err := devices.ClearNativeQueue(ctx, owner, in.Target.RoomIDs, in.RequestID)
		if err != nil {
			return toolError(err), clearNativeQueueOutput{}, nil
		}
		return nil, clearNativeQueueOutput{Status: string(status)}, nil
	})
}
