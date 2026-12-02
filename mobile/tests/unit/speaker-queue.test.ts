import { create } from '@bufbuild/protobuf';
import { Code, ConnectError } from '@connectrpc/connect';
import { describe, expect, it } from 'vitest';
import { moveQueueItem, seekPosition, speakerQueueError } from '../../src/core/speaker-queue';
import { DeviceQueueSchema } from '../../src/gen/wavelength/v1/deviceplayback_pb';

describe('speaker queue edits', () => {
  const queue = create(DeviceQueueSchema, {
    items: ['one', 'two', 'three', 'four'].map((id) => ({ id, trackId: 'same-track' })),
  });

  it('moves duplicate tracks by entry ID and targets the right insertion point', () => {
    expect(moveQueueItem(queue, 2, -1)).toEqual({
      action: 'move',
      itemId: 'three',
      beforeItemId: 'two',
    });
    expect(moveQueueItem(queue, 0, 1)).toEqual({
      action: 'move',
      itemId: 'one',
      beforeItemId: 'three',
    });
    expect(moveQueueItem(queue, 2, 1)).toEqual({
      action: 'move',
      itemId: 'three',
      beforeItemId: '',
    });
    expect(moveQueueItem(queue, 3, 1)).toBeUndefined();
  });

  it('validates seek seconds and serializes exact milliseconds', () => {
    expect(seekPosition('0')).toBe(0n);
    expect(seekPosition('45')).toBe(45000n);
    for (const input of ['', '-2', '2.5', '1e3', '9007199254740991'])
      expect(seekPosition(input)).toBeUndefined();
  });

  it('distinguishes a stale edit from an uncertain request and definitive rejection', () => {
    expect(speakerQueueError(new ConnectError('', Code.Aborted), true)).toMatchObject({
      refresh: true,
    });
    expect(speakerQueueError(new ConnectError('', Code.Unavailable), true)).toMatchObject({
      retry: true,
    });
    const denied = speakerQueueError(new ConnectError('', Code.PermissionDenied), true);
    expect(denied).not.toHaveProperty('retry');
    expect(denied).not.toHaveProperty('refresh');
  });
});
