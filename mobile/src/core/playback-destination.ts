import { Code, ConnectError } from '@connectrpc/connect';
import type { Client } from '@connectrpc/connect';
import type { DevicePlaybackService } from '../gen/wavelength/v1/deviceplayback_pb';

type DestinationAddress =
  { target: { roomIds: string[] }; deviceId?: never } | { deviceId: string; target?: never };
export type PlaybackDestination = {
  kind: 'speaker' | 'room' | 'synced';
  name: string;
  locationName: string;
  address: DestinationAddress;
};

type Member = { id: string; name: string };
export type PlaybackLocation = { id: string; name: string; members: Member[] };
export type PlaybackCatalog = { mode: 'rooms' | 'legacy'; locations: PlaybackLocation[] };

export async function loadPlaybackCatalog(
  api: Pick<Client<typeof DevicePlaybackService>, 'listPlaybackRooms' | 'listPlaybackDevices'>,
  signal: AbortSignal,
): Promise<PlaybackCatalog> {
  const options = { signal, timeoutMs: 10000 };
  try {
    const { locations } = await api.listPlaybackRooms({}, options);
    return {
      mode: 'rooms',
      locations: locations
        .filter(({ rooms }) => rooms.length > 0)
        .map(({ id, name, rooms }) => ({ id, name, members: rooms })),
    };
  } catch (error) {
    // A failed or empty room directory does not authorize a legacy destination.
    if (signal.aborted || ConnectError.from(error).code !== Code.Unimplemented) throw error;
  }
  const { devices } = await api.listPlaybackDevices({}, options);
  const locations = new Map<string, PlaybackLocation>();
  for (const { id, name, locationId, locationName } of devices) {
    const location = locations.get(locationId) ?? {
      id: locationId,
      name: locationName,
      members: [],
    };
    location.members.push({ id, name });
    locations.set(locationId, location);
  }
  return { mode: 'legacy', locations: [...locations.values()] };
}

export function playbackDestination(
  mode: PlaybackCatalog['mode'],
  location: PlaybackLocation,
  selectedIds: string[],
): PlaybackDestination | undefined {
  // Use the directory order and reject stale selections; a command must not
  // silently address fewer rooms or a different location than was selected.
  const members = location.members.filter(({ id }) => selectedIds.includes(id));
  if (!members.length || members.length !== selectedIds.length) return;
  const locationName = location.name;
  if (mode === 'legacy') {
    if (members.length !== 1) return;
    return {
      kind: 'speaker',
      name: members[0].name,
      locationName,
      address: { deviceId: members[0].id },
    };
  }
  return {
    kind: members.length > 1 ? 'synced' : 'room',
    name: members.map(({ name }) => name).join(' + '),
    locationName,
    address: { target: { roomIds: members.map(({ id }) => id) } },
  };
}
