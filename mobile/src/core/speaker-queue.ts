import { Code, ConnectError } from '@connectrpc/connect';
import type { MessageInitShape } from '@bufbuild/protobuf';
import {
  PlaceQueueTracks_Placement as Placement,
  QueueTransport_Action as Transport,
  SetQueueRepeat_Mode as Repeat,
  type DeviceQueue,
  type UpdateDeviceQueueRequestSchema,
} from '../gen/wavelength/v1/deviceplayback_pb';
import type { PlaybackDestination } from './playback-destination';

export type QueueTrackAction = 'append' | 'insert_next' | 'replace';
export type SpeakerIntent =
  { action: 'manage' } | { action: 'play' | QueueTrackAction; trackId: string };
const placement = {
  append: Placement.END,
  insert_next: Placement.NEXT,
  replace: Placement.REPLACE_PENDING,
};
const transport = {
  start: Transport.START,
  pause: Transport.PAUSE,
  resume: Transport.RESUME,
  skip: Transport.SKIP,
  stop: Transport.STOP,
};
const repeat = { off: Repeat.OFF, one: Repeat.ONE, all: Repeat.ALL };
export const repeatOptions = ['off', 'one', 'all'] as const;
export type QueueEdit =
  | { action: QueueTrackAction; tracks: { trackId: string; copies: number }[] }
  | { action: 'move'; itemId: string; beforeItemId: string }
  | { action: 'remove'; itemId: string }
  | { action: 'set_repeat'; repeatMode: keyof typeof repeat }
  | { action: 'clear' }
  | { action: keyof typeof transport }
  | { action: 'seek'; positionMs: bigint };

export type QueueCommand = MessageInitShape<typeof UpdateDeviceQueueRequestSchema>;

export function queueCommand(
  { address, kind }: PlaybackDestination,
  expectedRevision: string,
  requestId: string,
  edit: QueueEdit,
): QueueCommand {
  const base = { ...address, expectedRevision, requestId };
  if (kind === 'speaker') return { ...base, ...edit };
  let command: NonNullable<QueueCommand['operation']>['command'];
  switch (edit.action) {
    case 'append':
    case 'insert_next':
    case 'replace':
      command = {
        case: 'place',
        value: { placement: placement[edit.action], tracks: edit.tracks },
      };
      break;
    case 'move':
      command = { case: 'move', value: { itemId: edit.itemId, beforeItemId: edit.beforeItemId } };
      break;
    case 'remove':
      command = { case: 'remove', value: { itemId: edit.itemId } };
      break;
    case 'set_repeat':
      command = { case: 'repeat', value: { mode: repeat[edit.repeatMode] } };
      break;
    case 'clear':
      command = { case: 'clear', value: {} };
      break;
    case 'seek':
      command = { case: 'seek', value: { positionMs: edit.positionMs } };
      break;
    default:
      command = { case: 'transport', value: { action: transport[edit.action] } };
  }
  return { ...base, operation: { command } };
}

export function nextRepeatMode(mode: string) {
  const index = repeatOptions.findIndex((option) => option === mode);
  return repeatOptions[(index + 1) % repeatOptions.length];
}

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

export function speakerQueueError(
  error: unknown,
  editing = false,
  kind: PlaybackDestination['kind'] = 'speaker',
) {
  const queue = kind === 'synced' ? 'synced queue' : `${kind} queue`;
  const destination = kind === 'synced' ? 'room group' : kind;
  const code = ConnectError.from(error).code;
  if (code === Code.Aborted && editing)
    return {
      message: `The ${queue} changed. Review the refreshed queue before trying again.`,
      refresh: true,
    };
  if (
    code === Code.Unimplemented ||
    code === Code.PermissionDenied ||
    code === Code.Unauthenticated
  )
    return { message: 'Remote queues are not available for this account or server.' };
  if (code === Code.NotFound)
    return {
      message: editing
        ? `That song, queue entry, or ${destination} is no longer available.`
        : `This ${destination} is no longer available.`,
      refresh: editing,
    };
  if (code === Code.FailedPrecondition)
    return {
      message: `The ${destination} is busy, already grouped, or does not support this action.`,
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
  return { message: `Could not load the ${queue}. Connect to the server and try again.` };
}
