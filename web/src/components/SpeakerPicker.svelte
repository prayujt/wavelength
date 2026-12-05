<script lang="ts">
  import { onMount, tick } from 'svelte';
  import { Code, ConnectError } from '@connectrpc/connect';
  import type {
    PlaybackDevice,
    PlaybackLocation,
  } from '../gen/wavelength/v1/deviceplayback_pb';
  import { api } from '../lib/session.svelte';
  import type { PlayerState } from '../lib/player.svelte';
  import Modal from './Modal.svelte';
  import Notice from './Notice.svelte';
  import SpeakerQueue from './SpeakerQueue.svelte';

  let {
    player,
    trackId,
    title,
    close,
  }: {
    player: PlayerState;
    trackId?: string;
    title?: string;
    close: () => void;
  } = $props();
  let devices = $state<PlaybackDevice[]>([]);
  let locations = $state<PlaybackLocation[]>();
  let loading = $state(true);
  let loadError = $state('');
  let deviceId = $state('');
  let roomLocationId = $state('');
  let roomIds = $state<string[]>([]);
  let sending = $state(false);
  let queueBusy = $state(false);
  // Keep uncertain native clears tied to their original room across reselection.
  const nativeClearRequests = new Map<string, string>();
  const busy = $derived(sending || queueBusy);
  const selected = $derived.by(() => {
    if (locations) {
      const location = locations.find(({ id }) => id === roomLocationId);
      const rooms = location?.rooms.filter(({ id }) => roomIds.includes(id));
      if (!location || !rooms?.length) return;
      return {
        key: JSON.stringify(['rooms', location.id, roomIds]),
        name: `${rooms.map(({ name }) => name).join(' + ')} (${location.name})`,
        selector: { target: { roomIds } },
      };
    }
    const device = devices.find(({ id }) => id === deviceId);
    if (device)
      return {
        key: JSON.stringify(['device', device.id]),
        name: device.name,
        selector: { deviceId: device.id },
      };
  });
  const hasDestinations = $derived(
    locations
      ? locations.some(({ rooms }) => rooms.length > 0)
      : devices.length > 0,
  );
  const label = $derived(trackId ? 'Play on speaker' : 'Speakers');
  let playError = $state('');
  let outcome = $state('');
  let closeButton: HTMLButtonElement;
  let requestId = '';
  const controller = new AbortController();
  const legacyLocations = $derived.by(() => {
    const groups = new Map<
      string,
      { name: string; devices: PlaybackDevice[] }
    >();
    for (const device of devices) {
      const key = device.locationId
        ? `id:${device.locationId}`
        : `name:${device.locationName}`;
      const group = groups.get(key) ?? {
        name: device.locationName || 'Other speakers',
        devices: [],
      };
      group.devices.push(device);
      groups.set(key, group);
    }
    return Array.from(groups.values());
  });

  onMount(() => {
    void load();
    return () => controller.abort();
  });

  async function load() {
    loading = true;
    loadError = '';
    try {
      const options = { signal: controller.signal };
      try {
        const response = await api.devicePlayback.listPlaybackRooms(
          {},
          options,
        );
        locations = response.locations;
      } catch (cause) {
        if (ConnectError.from(cause).code !== Code.Unimplemented) throw cause;
        const response = await api.devicePlayback.listPlaybackDevices(
          {},
          options,
        );
        devices = response.devices;
      }
    } catch (cause) {
      if (controller.signal.aborted) return;
      const code = ConnectError.from(cause).code;
      loadError =
        code === Code.Unimplemented || code === Code.PermissionDenied
          ? 'Speaker playback is not available.'
          : 'Could not load speakers. Try again.';
    } finally {
      loading = false;
    }
  }

  function resetPlayRequest() {
    requestId = '';
    playError = '';
  }

  function selectDevice(id: string) {
    if (busy || deviceId === id) return;
    deviceId = id;
    resetPlayRequest();
  }

  function toggleRoom(locationId: string, id: string) {
    if (busy) return;
    roomIds =
      roomLocationId !== locationId
        ? [id]
        : roomIds.includes(id)
          ? roomIds.filter((roomId) => roomId !== id)
          : [...roomIds, id].sort();
    roomLocationId = locationId;
    resetPlayRequest();
  }

  async function play() {
    if (busy || outcome || !trackId || !selected) return;
    const { name, selector } = selected;
    sending = true;
    playError = '';
    try {
      // A retry of this selection must not dispatch another playback request.
      requestId ||= crypto.randomUUID();
      const response = await api.devicePlayback.playOnDevice({
        trackId,
        ...selector,
        requestId,
      });
      if (response.status === 'playing') player.pauseForSpeaker();
      outcome =
        response.status === 'playing'
          ? `Playing on ${name}.`
          : `Playback on ${name} could not be confirmed. Check the destination.`;
    } catch (cause) {
      const code = ConnectError.from(cause).code;
      playError =
        code === Code.Unimplemented || code === Code.PermissionDenied
          ? 'Speaker playback is not available.'
          : 'Could not confirm the playback request. Try again or check the speaker.';
    } finally {
      sending = false;
    }
    if (outcome) {
      await tick();
      closeButton?.focus();
    }
  }
</script>

<Modal
  {label}
  close={() => {
    if (!busy) close();
  }}
>
  <h2>{label}</h2>
  {#if title}<p class="muted">{title}</p>{/if}
  <div class="speaker-status" role="status">
    {#if loading}Loading speakers…
    {:else if outcome}{outcome}
    {:else if sending}Sending playback request…
    {:else if !loadError && !hasDestinations}{locations
        ? 'No rooms are available.'
        : 'No speakers are available.'}
    {/if}
  </div>
  <Notice message={loadError || playError} />
  {#if !outcome && !loading && !loadError}
    {#if locations && hasDestinations}
      <p class="muted selection-help">
        Pick one or more rooms in the same location. Picking a room in another
        location replaces your selection. Selecting rooms won’t start playback.
      </p>
      {#each locations as location (location.id)}
        {#if location.rooms.length}
          <fieldset disabled={busy}>
            <legend>{location.name}</legend>
            {#each location.rooms as room (room.id)}
              <label class="speaker-choice">
                <input
                  type="checkbox"
                  checked={roomLocationId === location.id &&
                    roomIds.includes(room.id)}
                  onchange={() => toggleRoom(location.id, room.id)}
                />
                {room.name}
              </label>
            {/each}
          </fieldset>
        {/if}
      {/each}
    {/if}
    {#each legacyLocations as location}
      <fieldset disabled={busy}>
        <legend>{location.name}</legend>
        {#each location.devices as device (device.id)}
          <label class="speaker-choice">
            <input
              type="radio"
              name="speaker"
              value={device.id}
              checked={deviceId === device.id}
              onchange={() => selectDevice(device.id)}
            />
            {device.name}
          </label>
        {/each}
      </fieldset>
    {/each}
    {#if selected}
      {#key selected.key}
        <SpeakerQueue
          selector={selected.selector}
          name={selected.name}
          {trackId}
          {title}
          {nativeClearRequests}
          disabled={sending}
          onBusyChange={(value) => (queueBusy = value)}
        />
      {/key}
    {/if}
  {/if}
  <div class="dialog-actions">
    <button
      class="button secondary"
      disabled={busy}
      bind:this={closeButton}
      onclick={close}
    >
      {outcome ? 'Done' : 'Close'}
    </button>
    {#if loadError}
      <button class="button primary" onclick={load}>Reload speakers</button>
    {:else if !outcome && trackId && hasDestinations}
      <button
        class="button primary"
        disabled={!selected || busy}
        onclick={play}
      >
        {sending
          ? 'Sending…'
          : playError
            ? 'Retry playback'
            : 'Play on speaker'}
      </button>
    {/if}
  </div>
</Modal>

<style>
  .speaker-status:not(:empty) {
    margin-top: 16px;
  }
  .selection-help {
    margin-top: 12px;
  }
  fieldset {
    margin: 16px 0 0;
    min-inline-size: 0;
    border: 1px solid var(--border);
    border-radius: 6px;
    padding: 4px 12px 8px;
  }
  legend {
    color: var(--muted);
    padding: 0 4px;
    font-size: 12px;
  }
  .speaker-choice {
    flex-direction: row;
    align-items: center;
    gap: 10px;
    min-height: 38px;
    color: var(--text);
    font-size: 13px;
    overflow-wrap: anywhere;
    cursor: pointer;
  }
  .speaker-choice input {
    flex-shrink: 0;
    accent-color: var(--accent);
  }
</style>
