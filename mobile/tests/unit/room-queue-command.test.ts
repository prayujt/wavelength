import { create, toJson } from '@bufbuild/protobuf';
import { describe, expect, it } from 'vitest';
import { playbackDestination } from '../../src/core/playback-destination';
import { queueCommand, type QueueEdit } from '../../src/core/speaker-queue';
import { UpdateDeviceQueueRequestSchema } from '../../src/gen/wavelength/v1/deviceplayback_pb';

describe('remote queue wire formats', () => {
  const home = {
    id: 'home',
    name: 'Home',
    members: [
      { id: 'bed', name: 'Bedroom' },
      { id: 'den', name: 'Den' },
    ],
  };
  const tracks = [{ trackId: 'song', copies: 2 }];
  const edits: [QueueEdit, object][] = [
    [{ action: 'append', tracks }, { place: { placement: 'PLACEMENT_END', tracks } }],
    [{ action: 'insert_next', tracks }, { place: { placement: 'PLACEMENT_NEXT', tracks } }],
    [{ action: 'replace', tracks }, { place: { placement: 'PLACEMENT_REPLACE_PENDING', tracks } }],
    [
      { action: 'move', itemId: 'b', beforeItemId: 'a' },
      { move: { itemId: 'b', beforeItemId: 'a' } },
    ],
    [{ action: 'remove', itemId: 'b' }, { remove: { itemId: 'b' } }],
    [{ action: 'set_repeat', repeatMode: 'off' }, { repeat: { mode: 'MODE_OFF' } }],
    [{ action: 'set_repeat', repeatMode: 'one' }, { repeat: { mode: 'MODE_ONE' } }],
    [{ action: 'set_repeat', repeatMode: 'all' }, { repeat: { mode: 'MODE_ALL' } }],
    [{ action: 'clear' }, { clear: {} }],
    [{ action: 'start' }, { transport: { action: 'ACTION_START' } }],
    [{ action: 'pause' }, { transport: { action: 'ACTION_PAUSE' } }],
    [{ action: 'resume' }, { transport: { action: 'ACTION_RESUME' } }],
    [{ action: 'skip' }, { transport: { action: 'ACTION_SKIP' } }],
    [{ action: 'stop' }, { transport: { action: 'ACTION_STOP' } }],
    [{ action: 'seek', positionMs: 45000n }, { seek: { positionMs: '45000' } }],
    [{ action: 'seek', positionMs: 0n }, { seek: {} }],
  ];

  it.each(edits)('serializes %o as a structured room operation only', (edit, operation) => {
    const destination = playbackDestination('rooms', home, ['den', 'bed'])!;
    const command = queueCommand(destination, 'r1', 'id', edit);
    expect(
      toJson(UpdateDeviceQueueRequestSchema, create(UpdateDeviceQueueRequestSchema, command)),
    ).toEqual({
      target: { roomIds: ['bed', 'den'] },
      expectedRevision: 'r1',
      requestId: 'id',
      operation,
    });
  });

  it('keeps the legacy device selector and action fields for a speaker', () => {
    const destination = playbackDestination('legacy', home, ['bed'])!;
    const command = queueCommand(destination, 'r1', 'id', { action: 'append', tracks });
    expect(
      toJson(UpdateDeviceQueueRequestSchema, create(UpdateDeviceQueueRequestSchema, command)),
    ).toEqual({
      deviceId: 'bed',
      expectedRevision: 'r1',
      requestId: 'id',
      action: 'append',
      tracks,
    });
  });
});
