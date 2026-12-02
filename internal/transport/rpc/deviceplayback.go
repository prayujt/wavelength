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
	result, err := s.devices.Play(ctx, owner, r.Msg.TrackId, r.Msg.DeviceId, r.Msg.RequestId)
	if err != nil {
		return nil, devicePlaybackError(err)
	}
	return connect.NewResponse(&pb.PlayOnDeviceResponse{Status: result.Status, SessionId: result.SessionID}), nil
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
	case errors.Is(err, deviceplayback.ErrBusy):
		return connect.NewError(connect.CodeFailedPrecondition, deviceplayback.ErrBusy)
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return failure(err)
	default:
		return connect.NewError(connect.CodeUnavailable, deviceplayback.ErrUnavailable)
	}
}
