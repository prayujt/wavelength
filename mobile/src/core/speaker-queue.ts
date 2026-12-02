import { Code, ConnectError } from '@connectrpc/connect';
import type { DeviceQueue } from '../gen/wavelength/v1/deviceplayback_pb';

export type QueueTrackAction = 'append' | 'insert_next' | 'replace';
export type SpeakerIntent =
  { action: 'manage' } | { action: 'play' | QueueTrackAction; trackId: string };
export type QueueEdit = {
  action: string;
  tracks?: { trackId: string; copies: number }[];
  itemId?: string;
  beforeItemId?: string;
  repeatMode?: string;
  positionMs?: bigint;
};

export function moveQueueItem(
  queue: DeviceQueue,
  index: number,
  direction: -1 | 1,
): QueueEdit | undefined {
  const destination = index + direction;
  if (
    index < 0 ||
    index >= queue.items.length ||
    destination < 0 ||
    destination >= queue.items.length
  )
    return;
  return {
    action: 'move',
    itemId: queue.items[index].id,
    beforeItemId: queue.items[direction === -1 ? destination : destination + 1]?.id ?? '',
  };
}

export function seekPosition(seconds: string): bigint | undefined {
  if (!/^\d+$/.test(seconds)) return;
  const value = Number(seconds) * 1000;
  if (Number.isSafeInteger(value)) return BigInt(value);
}

export function speakerQueueError(error: unknown, editing = false) {
  const code = ConnectError.from(error).code;
  if (code === Code.Aborted && editing)
    return {
      message: 'The speaker queue changed. Review the refreshed queue before trying again.',
      refresh: true,
    };
  if (
    code === Code.Unimplemented ||
    code === Code.PermissionDenied ||
    code === Code.Unauthenticated
  )
    return { message: 'Speaker queues are not available for this account or server.' };
  if (code === Code.NotFound)
    return {
      message: editing
        ? 'That song, queue entry, or speaker is no longer available.'
        : 'This speaker is no longer available.',
      refresh: editing,
    };
  if (code === Code.FailedPrecondition)
    return {
      message: 'The speaker is busy, grouped, or does not support this action.',
      refresh: editing,
    };
  if (code === Code.InvalidArgument && editing)
    return { message: 'This edit was rejected. Check the queue limits and try a different edit.' };
  if (editing)
    return {
      message:
        'The change could not be confirmed. Retry the same request, or reload to check the queue.',
      retry: true,
    };
  return { message: 'Could not load the speaker queue. Connect to the server and try again.' };
}
