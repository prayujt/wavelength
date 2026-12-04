import type { MessageInitShape } from '@bufbuild/protobuf';
import type {
  DeviceQueue,
  PlaybackQueueOperationSchema,
} from '../gen/wavelength/v1/deviceplayback_pb';

export type SpeakerSelector =
  | { deviceId: string; target?: never }
  | { target: { roomIds: string[] }; deviceId?: never };

export type RoomQueueOperation = MessageInitShape<
  typeof PlaybackQueueOperationSchema
>;

export type QueueAction =
  | {
      action: 'append' | 'insert_next' | 'replace';
      tracks: { trackId: string; copies: number }[];
    }
  | { action: 'move'; itemId: string; beforeItemId: string }
  | { action: 'remove'; itemId: string }
  | { action: 'set_repeat'; repeatMode: 'off' | 'one' | 'all' }
  | { action: 'seek'; positionMs: bigint }
  | { action: 'clear' | 'start' | 'pause' | 'resume' | 'skip' | 'stop' };

export function pendingItems(queue: DeviceQueue) {
  const current = queue.items.findIndex(
    (item) => item.id === queue.currentItemId,
  );
  return queue.items.slice(current + 1);
}

export function moveItem(
  items: readonly { id: string }[],
  index: number,
  direction: -1 | 1,
): QueueAction | undefined {
  const target = index + direction;
  if (
    index < 0 ||
    index >= items.length ||
    target < 0 ||
    target >= items.length
  )
    return;
  // When moving down, the item after the target is the insertion anchor.
  return {
    action: 'move',
    itemId: items[index].id,
    beforeItemId: items[direction === -1 ? target : target + 1]?.id ?? '',
  };
}

export function queueRequest(
  selector: SpeakerSelector,
  revision: string,
  command: QueueAction | { operation: RoomQueueOperation },
  requestId: string,
) {
  return {
    ...selector,
    expectedRevision: revision,
    requestId,
    ...command,
  };
}

export function copiesValid(
  copies: number | undefined,
  limit: number,
): copies is number {
  return (
    copies !== undefined &&
    Number.isInteger(copies) &&
    copies >= 1 &&
    copies <= limit
  );
}
