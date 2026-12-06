package rpc

import (
	"context"
	"errors"
	"net/http"

	"connectrpc.com/connect"
	pb "github.com/prayujt/wavelength/gen/wavelength/v1"
	"github.com/prayujt/wavelength/gen/wavelength/v1/wavelengthv1connect"
	"github.com/prayujt/wavelength/internal/auth"
	"github.com/prayujt/wavelength/internal/deviceplayback"
)

type devicePlaybackService struct{ devices *deviceplayback.Service }

func (s *devicePlaybackService) target(owner, legacy string, target *pb.PlaybackTarget) (string, error) {
	if target == nil {
		return s.devices.ResolveTarget(owner, []string{legacy})
	}
	if legacy != "" {
		return "", deviceplayback.ErrInvalid
	}
	return s.devices.ResolveTarget(owner, target.GetRoomIds())
}

func DevicePlaybackHandler(devices *deviceplayback.Service, manager *auth.Manager) (string, http.Handler) {
	path, handler := wavelengthv1connect.NewDevicePlaybackServiceHandler(&devicePlaybackService{devices}, connect.WithReadMaxBytes(16<<10))
	return path, protect(handler, manager)
}

func (s *devicePlaybackService) ListPlaybackDevices(ctx context.Context, _ *connect.Request[pb.ListPlaybackDevicesRequest]) (*connect.Response[pb.ListPlaybackDevicesResponse], error) {
	owner, err := auth.PersonalID(ctx, false)
	if err != nil {
		return nil, failure(err)
	}
	out := &pb.ListPlaybackDevicesResponse{}
	if s.devices != nil {
		devices, err := s.devices.List(owner)
		if err != nil && !errors.Is(err, deviceplayback.ErrForbidden) {
			return nil, devicePlaybackError(err)
		}
		for _, d := range devices {
			out.Devices = append(out.Devices, &pb.PlaybackDevice{Id: d.ID, Name: d.Name, LocationId: d.LocationID, LocationName: d.LocationName})
		}
	}
	return connect.NewResponse(out), nil
}

func (s *devicePlaybackService) ListPlaybackRooms(ctx context.Context, _ *connect.Request[pb.ListPlaybackRoomsRequest]) (*connect.Response[pb.ListPlaybackRoomsResponse], error) {
	owner, err := auth.PersonalID(ctx, false)
	if err != nil {
		return nil, failure(err)
	}
	out := &pb.ListPlaybackRoomsResponse{}
	if s.devices == nil {
		return connect.NewResponse(out), nil
	}
	devices, err := s.devices.List(owner)
	if err != nil && !errors.Is(err, deviceplayback.ErrForbidden) {
		return nil, devicePlaybackError(err)
	}
	locations := make(map[string]*pb.PlaybackLocation)
	for _, d := range devices {
		location := locations[d.LocationID]
		if location == nil {
			location = &pb.PlaybackLocation{Id: d.LocationID, Name: d.LocationName}
			locations[d.LocationID] = location
			out.Locations = append(out.Locations, location)
		}
		location.Rooms = append(location.Rooms, &pb.PlaybackRoom{Id: d.ID, Name: d.Name})
	}
	return connect.NewResponse(out), nil
}

func (s *devicePlaybackService) PlayOnDevice(ctx context.Context, r *connect.Request[pb.PlayOnDeviceRequest]) (*connect.Response[pb.PlayOnDeviceResponse], error) {
	owner, err := auth.PersonalID(ctx, true)
	if err != nil {
		return nil, failure(err)
	}
	if err := auth.RequireScope(ctx, auth.ScopeStream); err != nil {
		return nil, failure(err)
	}
	if s.devices == nil {
		return nil, devicePlaybackError(deviceplayback.ErrDisabled)
	}
	id, err := s.target(owner, r.Msg.GetDeviceId(), r.Msg.GetTarget())
	if err != nil {
		return nil, devicePlaybackError(err)
	}
	result, err := s.devices.Play(ctx, owner, r.Msg.TrackId, id, r.Msg.RequestId)
	if err != nil {
		return nil, devicePlaybackError(err)
	}
	return connect.NewResponse(&pb.PlayOnDeviceResponse{Status: result.Status, SessionId: result.SessionID}), nil
}

func (s *devicePlaybackService) GetDeviceQueue(ctx context.Context, r *connect.Request[pb.GetDeviceQueueRequest]) (*connect.Response[pb.DeviceQueue], error) {
	owner, err := auth.PersonalID(ctx, false)
	if err != nil {
		return nil, failure(err)
	}
	if s.devices == nil {
		return nil, devicePlaybackError(deviceplayback.ErrDisabled)
	}
	id, err := s.target(owner, r.Msg.GetDeviceId(), r.Msg.GetTarget())
	if err != nil {
		return nil, devicePlaybackError(err)
	}
	q, err := s.devices.GetQueue(ctx, owner, id)
	if err != nil {
		return nil, devicePlaybackError(err)
	}
	return connect.NewResponse(deviceQueueMessage(q)), nil
}

func (s *devicePlaybackService) UpdateDeviceQueue(ctx context.Context, r *connect.Request[pb.UpdateDeviceQueueRequest]) (*connect.Response[pb.DeviceQueue], error) {
	owner, err := auth.PersonalID(ctx, true)
	if err != nil {
		return nil, failure(err)
	}
	// A queued track may issue a stream grant later, without this request still connected.
	if err := auth.RequireScope(ctx, auth.ScopeStream); err != nil {
		return nil, failure(err)
	}
	if s.devices == nil {
		return nil, devicePlaybackError(deviceplayback.ErrDisabled)
	}
	m := r.Msg
	c, err := queueCommand(m)
	if err != nil {
		return nil, devicePlaybackError(err)
	}
	id, err := s.target(owner, m.GetDeviceId(), m.GetTarget())
	if err != nil {
		return nil, devicePlaybackError(err)
	}
	q, err := s.devices.UpdateQueue(ctx, owner, id, m.GetExpectedRevision(), m.GetRequestId(), c)
	if err != nil {
		return nil, devicePlaybackError(err)
	}
	return connect.NewResponse(deviceQueueMessage(q)), nil
}

func deviceQueueMessage(q deviceplayback.QueueSnapshot) *pb.DeviceQueue {
	out := &pb.DeviceQueue{DeviceId: q.DeviceID, Revision: q.Revision, State: q.State, RepeatMode: q.RepeatMode, CurrentItemId: q.CurrentItemID, PositionMs: q.PositionMS, StatusReason: q.StatusReason}
	for _, item := range q.Items {
		out.Items = append(out.Items, &pb.DeviceQueueItem{Id: item.ID, TrackId: item.TrackID, Title: item.Title, Artist: item.Artist})
	}
	return out
}

func (s *devicePlaybackService) ClearNativeQueue(ctx context.Context, r *connect.Request[pb.ClearNativeQueueRequest]) (*connect.Response[pb.ClearNativeQueueResponse], error) {
	owner, err := auth.PersonalID(ctx, true)
	if err != nil {
		return nil, failure(err)
	}
	if s.devices == nil {
		return nil, devicePlaybackError(deviceplayback.ErrDisabled)
	}
	result, err := s.devices.ClearNativeQueue(ctx, owner, r.Msg.GetTarget().GetRoomIds(), r.Msg.GetRequestId())
	if err != nil {
		return nil, devicePlaybackError(err)
	}
	status := pb.NativeQueueClearStatus_NATIVE_QUEUE_CLEAR_STATUS_UNCONFIRMED
	switch result {
	case "acknowledged":
		status = pb.NativeQueueClearStatus_NATIVE_QUEUE_CLEAR_STATUS_ACKNOWLEDGED
	case "rejected":
		status = pb.NativeQueueClearStatus_NATIVE_QUEUE_CLEAR_STATUS_REJECTED
	}
	return connect.NewResponse(&pb.ClearNativeQueueResponse{Status: status}), nil
}

func devicePlaybackError(err error) error {
	switch {
	case errors.Is(err, deviceplayback.ErrDisabled):
		return connect.NewError(connect.CodeFailedPrecondition, deviceplayback.ErrDisabled)
	case errors.Is(err, deviceplayback.ErrForbidden):
		return connect.NewError(connect.CodePermissionDenied, deviceplayback.ErrForbidden)
	case errors.Is(err, deviceplayback.ErrInvalid):
		return connect.NewError(connect.CodeInvalidArgument, deviceplayback.ErrInvalid)
	case errors.Is(err, deviceplayback.ErrNotFound):
		return connect.NewError(connect.CodeNotFound, deviceplayback.ErrNotFound)
	case errors.Is(err, deviceplayback.ErrConflict):
		return connect.NewError(connect.CodeAborted, deviceplayback.ErrConflict)
	case errors.Is(err, deviceplayback.ErrUnsupported):
		return connect.NewError(connect.CodeFailedPrecondition, deviceplayback.ErrUnsupported)
	case errors.Is(err, deviceplayback.ErrBusy):
		return connect.NewError(connect.CodeFailedPrecondition, deviceplayback.ErrBusy)
	case errors.Is(err, deviceplayback.ErrNativeQueueUnconfirmed):
		return connect.NewError(connect.CodeUnavailable, deviceplayback.ErrNativeQueueUnconfirmed)
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return failure(err)
	default:
		return connect.NewError(connect.CodeUnavailable, deviceplayback.ErrUnavailable)
	}
}
