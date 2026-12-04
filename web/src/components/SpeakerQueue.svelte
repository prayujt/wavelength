<script lang="ts">
  import { onMount } from 'svelte';
  import { Code, ConnectError } from '@connectrpc/connect';
  import { ArrowDown, ArrowUp, X } from '@lucide/svelte';
  import {
    NativeQueueClearStatus,
    type DeviceQueue,
  } from '../gen/wavelength/v1/deviceplayback_pb';
  import { duration } from '../lib/format';
  import { roomQueueOperation } from '../lib/room-queue-operation';
  import { api } from '../lib/session.svelte';
  import {
    copiesValid,
    moveItem,
    pendingItems,
    queueRequest,
    type QueueAction,
    type SpeakerSelector,
  } from '../lib/speaker-queue';
  import Notice from './Notice.svelte';

  let {
    selector,
    name,
    trackId,
    title,
    nativeClearRequests,
    disabled,
    onBusyChange,
  }: {
    selector: SpeakerSelector;
    name: string;
    trackId?: string;
    title?: string;
    nativeClearRequests: Map<string, string>;
    disabled: boolean;
    onBusyChange: (busy: boolean) => void;
  } = $props();

  const controller = new AbortController();
  const copiesLimit = 100;
  let queue = $state<DeviceQueue>();
  let loading = $state(true);
  let sending = $state(false);
  let unavailable = $state(false);
  let error = $state('');
  let feedback = $state('');
  let retry = $state<ReturnType<typeof queueRequest>>();
  let confirmation = $state<'clear' | 'replace' | 'clearNative'>();
  let nativeSending = $state(false);
  let nativeFeedback = $state('');
  let nativeError = $state('');
  const nativeTarget = $derived(
    selector.target?.roomIds.length === 1 ? selector.target : undefined,
  );
  let copies = $state<number | undefined>(1);
  let seekSeconds = $state<number>();
  const pending = $derived(queue ? pendingItems(queue) : []);
  const current = $derived(
    queue?.items.find((item) => item.id === queue?.currentItemId),
  );
  const blocked = $derived(
    disabled ||
      loading ||
      sending ||
      nativeSending ||
      !queue?.revision ||
      !!retry ||
      !!confirmation,
  );
  const active = $derived(
    queue?.state === 'playing' || queue?.state === 'paused',
  );
  const canStart = $derived(
    !!queue &&
      ['idle', 'stopped', 'completed', 'held', 'unknown'].includes(
        queue.state,
      ) &&
      queue.items.length > 0,
  );
  const stateLabels: Record<string, string> = {
    idle: 'Idle',
    playing: 'Playing',
    paused: 'Paused',
    stopped: 'Stopped',
    starting: 'Starting',
    completed: 'Finished',
    held: 'On hold',
    unknown: 'Playback not confirmed',
    unconfirmed: 'Playback not confirmed',
    interrupted: 'Interrupted',
    unavailable: 'Unavailable',
  };

  onMount(() => {
    void refresh();
    return () => controller.abort();
  });

  async function refresh(message = '') {
    loading = true;
    error = '';
    feedback = message;
    retry = undefined;
    confirmation = undefined;
    unavailable = false;
    queue = undefined;
    try {
      queue = await api.devicePlayback.getDeviceQueue(selector, {
        signal: controller.signal,
      });
    } catch (cause) {
      if (controller.signal.aborted) return;
      const code = ConnectError.from(cause).code;
      unavailable =
        code === Code.Unimplemented || code === Code.PermissionDenied;
      error = unavailable
        ? 'The speaker queue is not available.'
        : 'Could not load the speaker queue. Refresh to try again.';
    } finally {
      loading = false;
    }
  }

  function run(action: QueueAction) {
    if (blocked || !queue) return;
    void send(
      queueRequest(
        selector,
        queue.revision,
        selector.target ? { operation: roomQueueOperation(action) } : action,
        crypto.randomUUID(),
      ),
    );
  }

  async function send(request: ReturnType<typeof queueRequest>) {
    if (disabled || sending || nativeSending || loading) return;
    sending = true;
    onBusyChange(true);
    error = '';
    feedback = '';
    try {
      queue = await api.devicePlayback.updateDeviceQueue(request, {
        signal: controller.signal,
      });
      retry = undefined;
      feedback = 'Speaker queue updated.';
    } catch (cause) {
      if (controller.signal.aborted) return;
      const code = ConnectError.from(cause).code;
      if (code === Code.Aborted) {
        await refresh(
          'The speaker queue changed. Review the latest queue before trying again.',
        );
      } else if (
        code === Code.Unimplemented ||
        code === Code.PermissionDenied
      ) {
        queue = undefined;
        retry = undefined;
        unavailable = true;
        error = 'The speaker queue is not available.';
      } else if (
        code === Code.InvalidArgument ||
        code === Code.FailedPrecondition ||
        code === Code.NotFound ||
        code === Code.OutOfRange
      ) {
        await refresh(
          'The speaker could not apply that change. Review the queue and try again.',
        );
      } else {
        retry = request;
        error =
          'Could not confirm the change. Retry that same request or refresh the queue to check what happened.';
      }
    } finally {
      sending = false;
      if (!controller.signal.aborted) onBusyChange(false);
    }
  }

  function add(action: 'append' | 'insert_next' | 'replace') {
    if (!trackId || !copiesValid(copies, copiesLimit)) return;
    run({ action, tracks: [{ trackId, copies }] });
  }

  function move(index: number, direction: -1 | 1) {
    const action = moveItem(pending, index, direction);
    if (action) run(action);
  }

  function confirm() {
    const action = confirmation;
    confirmation = undefined;
    if (action === 'clear') run({ action });
    if (action === 'replace') add(action);
  }

  async function clearNative() {
    if (
      confirmation !== 'clearNative' ||
      !nativeTarget ||
      disabled ||
      sending ||
      nativeSending
    )
      return;

    confirmation = undefined;
    nativeSending = true;
    onBusyChange(true);
    nativeError = '';
    nativeFeedback = '';
    const unconfirmed =
      'Could not confirm the Sonos queue clear. Check the Sonos app before trying again.';
    const target = nativeTarget;
    const roomId = target.roomIds[0];
    try {
      // A manual retry after an uncertain outcome must reuse the same intent.
      const requestId = nativeClearRequests.get(roomId) ?? crypto.randomUUID();
      nativeClearRequests.set(roomId, requestId);
      const { status } = await api.devicePlayback.clearNativeQueue(
        { target, requestId },
        { signal: controller.signal },
      );
      if (status === NativeQueueClearStatus.ACKNOWLEDGED) {
        nativeClearRequests.delete(roomId);
        nativeFeedback =
          'Home Assistant acknowledged the clear request. The Sonos queue contents were not verified.';
      } else if (status === NativeQueueClearStatus.REJECTED) {
        nativeClearRequests.delete(roomId);
        nativeError =
          'The Sonos queue clear was rejected. Make sure the room is idle and ungrouped.';
      } else {
        nativeError = unconfirmed;
      }
    } catch (cause) {
      if (controller.signal.aborted) return;
      const code = ConnectError.from(cause).code;
      nativeError =
        code === Code.Unimplemented || code === Code.PermissionDenied
          ? 'Clearing the Sonos queue is not available.'
          : unconfirmed;
    } finally {
      nativeSending = false;
      if (!controller.signal.aborted) onBusyChange(false);
    }
  }
</script>

<section
  class="speaker-queue"
  aria-label={`${name} speaker queue`}
  aria-busy={loading || sending}
>
  <div class="queue-heading">
    <h3>{name} queue</h3>
    {#if !unavailable}
      <button
        class="button secondary"
        disabled={disabled ||
          loading ||
          sending ||
          nativeSending ||
          confirmation === 'clearNative'}
        onclick={() => refresh()}>Refresh queue</button
      >
    {/if}
  </div>
  <p class="muted" role="status">
    {#if loading}Loading speaker queue…
    {:else if sending}Updating speaker queue…
    {:else}{feedback}{/if}
  </p>
  <Notice message={error} />
  {#if retry}
    <button
      class="button secondary"
      disabled={disabled ||
        sending ||
        nativeSending ||
        confirmation === 'clearNative'}
      onclick={() => retry && send(retry)}>Retry change</button
    >
  {/if}
  {#if queue}
    <p class="muted">
      {stateLabels[queue.state] ?? 'Status unknown'}
      {#if current}
        · {current.title || 'Untitled track'} · {duration(
          Number(queue.positionMs) / 1000,
        )}{/if}
      {#if queue.statusReason && !active}
        · Check the speaker if playback was interrupted.{/if}
    </p>
    <div class="queue-controls">
      {#if queue.state === 'playing'}
        <button
          class="button secondary"
          disabled={blocked}
          onclick={() => run({ action: 'pause' })}>Pause speaker</button
        >
      {:else if queue.state === 'paused'}
        <button
          class="button secondary"
          disabled={blocked}
          onclick={() => run({ action: 'resume' })}>Resume speaker</button
        >
      {:else}
        <button
          class="button secondary"
          disabled={blocked || !canStart}
          onclick={() => run({ action: 'start' })}>Start speaker queue</button
        >
      {/if}
      <button
        class="button secondary"
        disabled={blocked || !active}
        onclick={() => run({ action: 'skip' })}>Skip on speaker</button
      >
      <button
        class="button secondary"
        disabled={blocked || !active}
        onclick={() => run({ action: 'stop' })}>Stop speaker</button
      >
      <label>
        Repeat
        <select
          disabled={blocked}
          value={queue.repeatMode || 'off'}
          onchange={(event) => {
            const select = event.currentTarget;
            const repeatMode = select.value;
            // Let the server snapshot, not the native select, reflect the result.
            select.value = queue?.repeatMode || 'off';
            if (
              repeatMode === 'off' ||
              repeatMode === 'one' ||
              repeatMode === 'all'
            )
              run({ action: 'set_repeat', repeatMode });
          }}
        >
          <option value="off">Off</option>
          <option value="one">One track</option>
          <option value="all">Whole queue</option>
        </select>
      </label>
    </div>
    {#if active && current}
      <div class="queue-controls">
        <label
          >Seek to (seconds) <input
            type="number"
            min="0"
            step="1"
            bind:value={seekSeconds}
            disabled={blocked}
          /></label
        >
        <button
          class="button secondary"
          disabled={blocked ||
            seekSeconds === undefined ||
            !Number.isSafeInteger(seekSeconds) ||
            seekSeconds < 0}
          onclick={() => {
            if (seekSeconds !== undefined)
              run({ action: 'seek', positionMs: BigInt(seekSeconds) * 1000n });
          }}>Seek on speaker</button
        >
      </div>
    {/if}
    {#if trackId}
      <div class="queue-controls" aria-label={`Queue ${title ?? 'track'}`}>
        <label
          >Copies <input
            type="number"
            min="1"
            max={copiesLimit}
            step="1"
            bind:value={copies}
            disabled={blocked}
          /></label
        >
        <button
          class="button secondary"
          disabled={blocked || !copiesValid(copies, copiesLimit)}
          onclick={() => add('insert_next')}>Play next on speaker</button
        >
        <button
          class="button secondary"
          disabled={blocked || !copiesValid(copies, copiesLimit)}
          onclick={() => add('append')}>Add to speaker queue</button
        >
        <button
          class="button secondary"
          disabled={blocked ||
            !pending.length ||
            !copiesValid(copies, copiesLimit)}
          onclick={() => (confirmation = 'replace')}>Replace upcoming</button
        >
      </div>
    {/if}
    <div class="queue-heading">
      <h4>Up next <span class="muted">({pending.length})</span></h4>
      <button
        class="button secondary"
        disabled={blocked || !pending.length}
        onclick={() => (confirmation = 'clear')}>Clear upcoming</button
      >
    </div>
    {#if confirmation === 'clear' || confirmation === 'replace'}
      <div class="queue-controls">
        <span
          >{confirmation === 'clear'
            ? 'Clear all upcoming tracks?'
            : 'Replace all upcoming tracks with this selection?'}</span
        >
        <button
          class="button secondary"
          onclick={() => (confirmation = undefined)}>Cancel</button
        >
        <button class="button primary" onclick={confirm}
          >{confirmation === 'clear'
            ? 'Clear tracks'
            : 'Replace tracks'}</button
        >
      </div>
    {/if}
    {#if !pending.length}
      <p class="muted">No upcoming tracks.</p>
    {:else}
      <ol>
        {#each pending as item, index (item.id)}
          <li>
            <div class="entry">
              <span class="entry-label"
                ><strong>{item.title || 'Untitled track'}</strong
                >{#if item.artist}<small class="muted">{item.artist}</small
                  >{/if}</span
              >
              <button
                class="icon-button"
                title="Move up"
                aria-label={`Move ${item.title || 'track'} up`}
                disabled={blocked || index === 0}
                onclick={() => move(index, -1)}><ArrowUp size={16} /></button
              >
              <button
                class="icon-button"
                title="Move down"
                aria-label={`Move ${item.title || 'track'} down`}
                disabled={blocked || index === pending.length - 1}
                onclick={() => move(index, 1)}><ArrowDown size={16} /></button
              >
              <button
                class="icon-button"
                title="Remove from speaker queue"
                aria-label={`Remove ${item.title || 'track'} from speaker queue`}
                disabled={blocked}
                onclick={() => run({ action: 'remove', itemId: item.id })}
                ><X size={16} /></button
              >
            </div>
          </li>
        {/each}
      </ol>
    {/if}
  {/if}
</section>

{#if nativeTarget}
  <section
    class="speaker-queue"
    aria-label="Sonos queue"
    aria-busy={nativeSending}
  >
    <div class="queue-heading">
      <h3>Sonos queue</h3>
      <button
        class="button secondary"
        disabled={disabled ||
          loading ||
          sending ||
          nativeSending ||
          !!confirmation}
        onclick={() => (confirmation = 'clearNative')}>Clear Sonos queue</button
      >
    </div>
    {#if confirmation === 'clearNative'}
      <div class="queue-controls">
        <p>
          Clear the entire Sonos queue for <strong>{name}</strong>? This
          includes items added in the Sonos app. It won’t change Wavelength
          queue items or reset Now Playing. The room must be idle and ungrouped.
        </p>
        <button
          class="button secondary"
          onclick={() => (confirmation = undefined)}>Cancel</button
        >
        <button class="button primary" {disabled} onclick={clearNative}
          >Confirm Sonos queue clear</button
        >
      </div>
    {/if}
    <p class="muted" role="status">
      {nativeSending ? 'Sending Sonos queue clear request…' : nativeFeedback}
    </p>
    <Notice message={nativeError} />
  </section>
{/if}

<style>
  .speaker-queue {
    border-top: 1px solid var(--border);
    margin-top: 16px;
    padding-top: 12px;
  }
  .queue-heading,
  .queue-controls,
  .entry {
    display: flex;
    align-items: center;
    gap: 8px;
  }
  .queue-heading {
    justify-content: space-between;
    margin-top: 8px;
  }
  .queue-controls {
    flex-wrap: wrap;
    align-items: end;
    margin-block: 12px;
  }
  .queue-controls select,
  .queue-controls input {
    background: var(--surface-raised);
    border: 1px solid var(--border);
    border-radius: 6px;
    color: var(--text);
    padding: 7px;
  }
  .queue-controls input {
    width: 7em;
  }
  .entry-label {
    display: flex;
    flex: 1;
    flex-direction: column;
    min-width: 0;
    overflow-wrap: anywhere;
  }
  li {
    padding-block: 3px;
  }
</style>
