package rpc

import (
	pb "github.com/prayujt/wavelength/gen/wavelength/v1"
	"github.com/prayujt/wavelength/internal/deviceplayback"
)

func queueTracks(tracks []*pb.DeviceQueueTrack) []deviceplayback.QueueTrack {
	var out []deviceplayback.QueueTrack
	for _, t := range tracks {
		out = append(out, deviceplayback.QueueTrack{TrackID: t.GetTrackId(), Copies: t.GetCopies()})
	}
	return out
}

func queueCommand(m *pb.UpdateDeviceQueueRequest) (deviceplayback.QueueCommand, error) {
	legacy := deviceplayback.QueueCommand{Action: m.GetAction(), ItemID: m.GetItemId(), BeforeItemID: m.GetBeforeItemId(), RepeatMode: m.GetRepeatMode(), PositionMS: m.GetPositionMs(), Tracks: queueTracks(m.GetTracks())}
	if m.GetOperation() == nil {
		return legacy, nil
	}
	invalid := func() (deviceplayback.QueueCommand, error) {
		return deviceplayback.QueueCommand{}, deviceplayback.ErrInvalid
	}
	if legacy.Action != "" || legacy.ItemID != "" || legacy.BeforeItemID != "" || legacy.RepeatMode != "" || legacy.PositionMS != 0 || len(legacy.Tracks) != 0 {
		return invalid()
	}
	var c deviceplayback.QueueCommand
	switch cmd := m.GetOperation().GetCommand().(type) {
	case *pb.PlaybackQueueOperation_Place:
		switch cmd.Place.GetPlacement() {
		case pb.PlaceQueueTracks_PLACEMENT_END:
			c.Action = "append"
		case pb.PlaceQueueTracks_PLACEMENT_NEXT:
			c.Action = "insert_next"
		case pb.PlaceQueueTracks_PLACEMENT_REPLACE_PENDING:
			c.Action = "replace"
		default:
			return invalid()
		}
		c.Tracks = queueTracks(cmd.Place.GetTracks())
	case *pb.PlaybackQueueOperation_Move:
		c.Action, c.ItemID, c.BeforeItemID = "move", cmd.Move.GetItemId(), cmd.Move.GetBeforeItemId()
	case *pb.PlaybackQueueOperation_Remove:
		c.Action, c.ItemID = "remove", cmd.Remove.GetItemId()
	case *pb.PlaybackQueueOperation_Repeat:
		c.Action = "set_repeat"
		switch cmd.Repeat.GetMode() {
		case pb.SetQueueRepeat_MODE_OFF:
			c.RepeatMode = "off"
		case pb.SetQueueRepeat_MODE_ONE:
			c.RepeatMode = "one"
		case pb.SetQueueRepeat_MODE_ALL:
			c.RepeatMode = "all"
		default:
			return invalid()
		}
	case *pb.PlaybackQueueOperation_Clear:
		c.Action = "clear"
	case *pb.PlaybackQueueOperation_Transport:
		switch cmd.Transport.GetAction() {
		case pb.QueueTransport_ACTION_START:
			c.Action = "start"
		case pb.QueueTransport_ACTION_PAUSE:
			c.Action = "pause"
		case pb.QueueTransport_ACTION_RESUME:
			c.Action = "resume"
		case pb.QueueTransport_ACTION_SKIP:
			c.Action = "skip"
		case pb.QueueTransport_ACTION_STOP:
			c.Action = "stop"
		default:
			return invalid()
		}
	case *pb.PlaybackQueueOperation_Seek:
		if cmd.Seek == nil {
			return invalid()
		}
		c.Action, c.PositionMS = "seek", cmd.Seek.GetPositionMs()
	default:
		return invalid()
	}
	return c, nil
}
