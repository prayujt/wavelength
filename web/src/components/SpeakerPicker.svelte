<script lang="ts">
  import { onMount, tick } from 'svelte';
  import { Code, ConnectError } from '@connectrpc/connect';
  import type { PlaybackDevice } from '../gen/wavelength/v1/deviceplayback_pb';
  import { api } from '../lib/session.svelte';
  import Modal from './Modal.svelte';
  import Notice from './Notice.svelte';
  import SpeakerQueue from './SpeakerQueue.svelte';

  let {
    trackId,
    title,
    close,
  }: { trackId?: string; title?: string; close: () => void } = $props();
  let devices = $state<PlaybackDevice[]>([]);
  let loading = $state(true);
  let loadError = $state('');
  let selectedId = $state('');
  let sending = $state(false);
  let queueBusy = $state(false);
  const busy = $derived(sending || queueBusy);
  const selected = $derived(devices.find((device) => device.id === selectedId));
  const label = $derived(trackId ? 'Play on speaker' : 'Speakers');
  let playError = $state('');
  let outcome = $state('');
  let closeButton: HTMLButtonElement;
  let requestId = '';
  const controller = new AbortController();
  const locations = $derived.by(() => {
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
      const response = await api.devicePlayback.listPlaybackDevices(
        {},
        { signal: controller.signal },
      );
      devices = response.devices;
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

  function select(id: string) {
    if (selectedId === id) return;
    selectedId = id;
    requestId = '';
    playError = '';
  }

  async function play() {
    if (busy || outcome || !trackId || !selected) return;
    const device = selected;
    sending = true;
    playError = '';
    try {
      // A retry of this selection must not dispatch another playback request.
      requestId ||= crypto.randomUUID();
      const response = await api.devicePlayback.playOnDevice({
        trackId,
        deviceId: device.id,
        requestId,
      });
      outcome =
        response.status === 'playing'
          ? `Playing on ${device.name}.`
          : `Playback on ${device.name} could not be confirmed. Check the speaker.`;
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
  <p class="muted">
    {#if title}{title} ·
    {/if}Browser playback and queue won’t change.
  </p>
  <div class="speaker-status" role="status">
    {#if loading}Loading speakers…
    {:else if outcome}{outcome}
    {:else if sending}Sending playback request…
    {:else if !loadError && !devices.length}No speakers are available.
    {/if}
  </div>
  <Notice message={loadError || playError} />
  {#if !outcome}
    {#each locations as location}
      <fieldset disabled={busy}>
        <legend>{location.name}</legend>
        {#each location.devices as device (device.id)}
          <label class="speaker-choice">
            <input
              type="radio"
              name="speaker"
              value={device.id}
              checked={selectedId === device.id}
              onchange={() => select(device.id)}
            />
            {device.name}
          </label>
        {/each}
      </fieldset>
    {/each}
    {#if selected}
      {#key selected.id}
        <SpeakerQueue
          deviceId={selected.id}
          name={selected.name}
          {trackId}
          {title}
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
    {:else if !outcome && trackId && devices.length}
      <button
        class="button primary"
        disabled={!selectedId || busy}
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
