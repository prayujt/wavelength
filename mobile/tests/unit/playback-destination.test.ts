import { create } from '@bufbuild/protobuf';
import { Code, ConnectError } from '@connectrpc/connect';
import { describe, expect, it, vi } from 'vitest';
import { loadPlaybackCatalog, playbackDestination } from '../../src/core/playback-destination';
import {
  ListPlaybackDevicesResponseSchema,
  ListPlaybackRoomsResponseSchema,
} from '../../src/gen/wavelength/v1/deviceplayback_pb';

const home = {
  id: 'home',
  name: 'Home',
  members: [
    { id: 'bed', name: 'Bedroom' },
    { id: 'den', name: 'Den' },
  ],
};

function client() {
  return {
    listPlaybackRooms: vi.fn().mockResolvedValue(create(ListPlaybackRoomsResponseSchema)),
    listPlaybackDevices: vi.fn().mockResolvedValue(
      create(ListPlaybackDevicesResponseSchema, {
        devices: [{ id: 'bed', name: 'Bedroom', locationId: 'home', locationName: 'Home' }],
      }),
    ),
  };
}

describe('playback destinations', () => {
  it('keeps locations distinct and never falls back from an empty room directory', async () => {
    const api = client();
    const signal = new AbortController().signal;
    expect(await loadPlaybackCatalog(api, signal)).toEqual({ mode: 'rooms', locations: [] });
    api.listPlaybackRooms.mockResolvedValue(
      create(ListPlaybackRoomsResponseSchema, {
        locations: [{ id: home.id, name: home.name, rooms: home.members }, { id: 'empty' }],
      }),
    );
    expect(await loadPlaybackCatalog(api, signal)).toMatchObject({
      mode: 'rooms',
      locations: [home],
    });
    expect(api.listPlaybackDevices).not.toHaveBeenCalled();
  });

  it('groups legacy speakers only when room discovery is unimplemented', async () => {
    const api = client();
    const signal = new AbortController().signal;
    api.listPlaybackRooms.mockRejectedValue(new ConnectError('', Code.Unimplemented));
    expect(await loadPlaybackCatalog(api, signal)).toEqual({
      mode: 'legacy',
      locations: [{ ...home, members: [home.members[0]] }],
    });
    expect(api.listPlaybackDevices).toHaveBeenCalledWith({}, { signal, timeoutMs: 10000 });
  });

  it.each([Code.PermissionDenied, Code.Unavailable, Code.Unauthenticated, Code.Canceled])(
    'propagates discovery error %s without trying the legacy API',
    async (code) => {
      const api = client();
      const error = new ConnectError('', code);
      api.listPlaybackRooms.mockRejectedValue(error);
      await expect(loadPlaybackCatalog(api, new AbortController().signal)).rejects.toBe(error);
      expect(api.listPlaybackDevices).not.toHaveBeenCalled();
    },
  );

  it('does not try the legacy API after a canceled unimplemented discovery', async () => {
    const api = client();
    const error = new ConnectError('', Code.Unimplemented);
    api.listPlaybackRooms.mockRejectedValue(error);
    await expect(loadPlaybackCatalog(api, AbortSignal.abort())).rejects.toBe(error);
    expect(api.listPlaybackDevices).not.toHaveBeenCalled();
  });

  it('addresses only exact, current selections with one selector', () => {
    expect(playbackDestination('rooms', home, ['bed'])).toEqual({
      kind: 'room',
      name: 'Bedroom',
      locationName: 'Home',
      address: { target: { roomIds: ['bed'] } },
    });
    expect(playbackDestination('rooms', home, ['den', 'bed'])).toEqual({
      kind: 'synced',
      name: 'Bedroom + Den',
      locationName: 'Home',
      address: { target: { roomIds: ['bed', 'den'] } },
    });
    for (const selection of [[], ['bed', 'bed'], ['bed', 'different-location']]) {
      expect(playbackDestination('rooms', home, selection)).toBeUndefined();
    }
    expect(playbackDestination('legacy', home, ['bed', 'den'])).toBeUndefined();
    expect(playbackDestination('legacy', home, ['bed'])?.address).toEqual({ deviceId: 'bed' });
  });
});
