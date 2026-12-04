import {
  PlaceQueueTracks_Placement as Placement,
  QueueTransport_Action as Transport,
  SetQueueRepeat_Mode as Repeat,
} from '../gen/wavelength/v1/deviceplayback_pb';
import type { QueueAction, RoomQueueOperation } from './speaker-queue';

const placements = {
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
const repeatModes = { off: Repeat.OFF, one: Repeat.ONE, all: Repeat.ALL };

export function roomQueueOperation(action: QueueAction): RoomQueueOperation {
  switch (action.action) {
    case 'append':
    case 'insert_next':
    case 'replace':
      return {
        command: {
          case: 'place',
          value: {
            placement: placements[action.action],
            tracks: action.tracks,
          },
        },
      };
    case 'move':
      return {
        command: {
          case: 'move',
          value: { itemId: action.itemId, beforeItemId: action.beforeItemId },
        },
      };
    case 'remove':
      return { command: { case: 'remove', value: { itemId: action.itemId } } };
    case 'set_repeat':
      return {
        command: {
          case: 'repeat',
          value: { mode: repeatModes[action.repeatMode] },
        },
      };
    case 'seek':
      return {
        command: { case: 'seek', value: { positionMs: action.positionMs } },
      };
    case 'clear':
      return { command: { case: 'clear', value: {} } };
    default:
      return {
        command: {
          case: 'transport',
          value: { action: transport[action.action] },
        },
      };
  }
}
