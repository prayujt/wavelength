import { Code, ConnectError } from '@connectrpc/connect';
import { NativeQueueClearStatus } from '../gen/wavelength/v1/deviceplayback_pb';

export function nativeQueueClearResult(status: NativeQueueClearStatus, room: string) {
  switch (status) {
    case NativeQueueClearStatus.ACKNOWLEDGED:
      return {
        message: `Home Assistant acknowledged the Sonos queue clear for ${room}. The queue contents were not verified.`,
      };
    case NativeQueueClearStatus.REJECTED:
      return { message: `The Sonos queue clear for ${room} was rejected.` };
    default:
      return {
        message: `The Sonos queue clear for ${room} could not be confirmed. Check the queue in the Sonos app.`,
        unconfirmed: true,
      };
  }
}

export function nativeQueueClearError(error: unknown) {
  switch (ConnectError.from(error).code) {
    case Code.FailedPrecondition:
      return {
        message:
          'Could not clear the Sonos queue. The room must be idle, ungrouped, and support this action.',
      };
    case Code.Unimplemented:
    case Code.PermissionDenied:
    case Code.Unauthenticated:
      return { message: 'Clearing the Sonos queue is not available for this account or server.' };
    case Code.InvalidArgument:
    case Code.NotFound:
    case Code.AlreadyExists:
      return { message: 'The Sonos queue clear request was rejected. Check the selected room.' };
    default:
      return {
        message:
          'Could not confirm the Sonos queue clear. Check in the Sonos app or retry the same request.',
        retry: true,
      };
  }
}
