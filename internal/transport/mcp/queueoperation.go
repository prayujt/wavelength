package mcp

import (
	"github.com/prayujt/wavelength/internal/deviceplayback"
)

type queueOperationInput struct {
	Place     *queuePlaceInput     `json:"place,omitempty" jsonschema:"Add a batch, replace pending items, or replace the queue and play it immediately"`
	Move      *queueMoveInput      `json:"move,omitempty" jsonschema:"Move a pending entry"`
	Remove    *queueRemoveInput    `json:"remove,omitempty" jsonschema:"Remove a pending entry"`
	Repeat    *queueRepeatInput    `json:"repeat,omitempty" jsonschema:"Set repeat mode"`
	Clear     *struct{}            `json:"clear,omitempty" jsonschema:"Empty object clears pending entries, not the current entry"`
	Transport *queueTransportInput `json:"transport,omitempty" jsonschema:"Control playback of this target"`
	Seek      *queueSeekInput      `json:"seek,omitempty" jsonschema:"Seek in the current track"`
}

type queuePlaceInput struct {
	Placement string            `json:"placement" jsonschema:"end, next, replace_pending, or replace_and_play"`
	Tracks    []queueTrackInput `json:"tracks" jsonschema:"Ordered batch of library tracks; each can specify a copy count"`
}

type queueMoveInput struct {
	ItemID       string `json:"item_id" jsonschema:"Pending queue item ID"`
	BeforeItemID string `json:"before_item_id,omitempty" jsonschema:"Place before this pending item; omit to move to the end"`
}

type queueRemoveInput struct {
	ItemID string `json:"item_id" jsonschema:"Pending queue item ID"`
}
type queueRepeatInput struct {
	Mode string `json:"mode" jsonschema:"off, one, or all"`
}
type queueTransportInput struct {
	Action string `json:"action" jsonschema:"start, pause, resume, skip, or stop"`
}
type queueSeekInput struct {
	PositionMS int64 `json:"position_ms" jsonschema:"Desired offset in milliseconds"`
}

func makeQueueTracks(in []queueTrackInput) []deviceplayback.QueueTrack {
	var out []deviceplayback.QueueTrack
	for _, t := range in {
		out = append(out, deviceplayback.QueueTrack{TrackID: t.TrackID, Copies: t.Copies})
	}
	return out
}

func (in updateDeviceQueueInput) command() (deviceplayback.QueueCommand, error) {
	if in.Operation == nil {
		return deviceplayback.QueueCommand{Action: in.Action, ItemID: in.ItemID, BeforeItemID: in.BeforeItemID, RepeatMode: in.RepeatMode, PositionMS: in.PositionMS, Tracks: makeQueueTracks(in.Tracks)}, nil
	}
	invalid := func() (deviceplayback.QueueCommand, error) {
		return deviceplayback.QueueCommand{}, deviceplayback.ErrInvalid
	}
	if in.Action != "" || in.ItemID != "" || in.BeforeItemID != "" || in.RepeatMode != "" || in.PositionMS != 0 || len(in.Tracks) != 0 {
		return invalid()
	}
	v := in.Operation
	var n int
	for _, present := range []bool{v.Place != nil, v.Move != nil, v.Remove != nil, v.Repeat != nil, v.Clear != nil, v.Transport != nil, v.Seek != nil} {
		if present {
			n++
		}
	}
	if n != 1 {
		return invalid()
	}
	var c deviceplayback.QueueCommand
	switch {
	case v.Place != nil:
		switch v.Place.Placement {
		case "end":
			c.Action = "append"
		case "next":
			c.Action = "insert_next"
		case "replace_pending":
			c.Action = "replace"
		case "replace_and_play":
			c.Action = "replace_and_play"
		default:
			return invalid()
		}
		c.Tracks = makeQueueTracks(v.Place.Tracks)
	case v.Move != nil:
		c.Action, c.ItemID, c.BeforeItemID = "move", v.Move.ItemID, v.Move.BeforeItemID
	case v.Remove != nil:
		c.Action, c.ItemID = "remove", v.Remove.ItemID
	case v.Repeat != nil:
		c.Action, c.RepeatMode = "set_repeat", v.Repeat.Mode
	case v.Clear != nil:
		c.Action = "clear"
	case v.Transport != nil:
		switch v.Transport.Action {
		case "start", "pause", "resume", "skip", "stop":
			c.Action = v.Transport.Action
		default:
			return invalid()
		}
	case v.Seek != nil:
		c.Action, c.PositionMS = "seek", v.Seek.PositionMS
	}
	return c, nil
}
