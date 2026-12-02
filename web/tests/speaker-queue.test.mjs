import assert from 'node:assert/strict';
import { test } from 'node:test';
import {
  copiesValid,
  moveItem,
  pendingItems,
  queueRequest,
} from '../src/lib/speaker-queue.ts';

const items = ['a', 'b', 'c', 'd'].map((id) => ({ id, trackId: 'copied' }));

test('pending items exclude the current item and history, not duplicate tracks', () => {
  assert.deepEqual(pendingItems({ items, currentItemId: 'b' }), items.slice(2));
  assert.deepEqual(pendingItems({ items, currentItemId: '' }), items);
  assert.deepEqual(pendingItems({ items, currentItemId: 'd' }), []);
});

test('reordering uses entry IDs and the correct before anchor', () => {
  assert.deepEqual(moveItem(items, 0, 1), {
    action: 'move',
    itemId: 'a',
    beforeItemId: 'c',
  });
  assert.deepEqual(moveItem(items, 1, -1), {
    action: 'move',
    itemId: 'b',
    beforeItemId: 'a',
  });
  assert.deepEqual(moveItem(items, 2, 1), {
    action: 'move',
    itemId: 'c',
    beforeItemId: '',
  });
  assert.equal(moveItem(items, 0, -1), undefined);
  assert.equal(moveItem(items, 3, 1), undefined);
});

test('queue mutations capture the destination, exact revision and request ID', () => {
  const command = {
    action: 'append',
    tracks: [{ trackId: 'copied', copies: 3 }],
  };
  const request = queueRequest(
    { deviceId: 'office', revision: 'opaque:0' },
    command,
    'request-1',
  );
  assert.deepEqual(request, {
    deviceId: 'office',
    expectedRevision: 'opaque:0',
    requestId: 'request-1',
    ...command,
  });
  assert.equal(copiesValid(3, 100), true);
  for (const copies of [0, -1, 1.5, Number.NaN, 101, undefined]) {
    assert.equal(copiesValid(copies, 100), false);
  }
});
