import { useEffect, useRef, useState } from 'react';
import { ScrollView, StyleSheet, TextInput, View } from 'react-native';
import * as Crypto from 'expo-crypto';
import { ArrowDown, ArrowUp, Minus, Plus, Trash2 } from 'lucide-react-native';
import type { DeviceQueue } from '../gen/wavelength/v1/deviceplayback_pb';
import { nativeQueueClearError, nativeQueueClearResult } from '../core/native-queue';
import type { PlaybackDestination } from '../core/playback-destination';
import { clock } from '../core/queue';
import {
  moveQueueItem,
  nextRepeatMode,
  queueCommand,
  seekPosition,
  speakerQueueError,
  type QueueCommand,
  type QueueEdit,
  type QueueTrackAction,
} from '../core/speaker-queue';
import { useAPI } from '../lib/session';
import { color } from '../lib/theme';
import { Button, IconButton, Txt } from './ui';

type TrackIntent = { action: QueueTrackAction; trackId: string };
type NativeClearCommand = { target: { roomIds: string[] }; requestId: string };

export function SpeakerQueue({
  destination,
  track,
  bottom,
  onSending,
  onChangeDestination,
  onDone,
}: {
  destination: PlaybackDestination;
  track?: TrackIntent;
  bottom?: number;
  onSending: (sending: boolean) => void;
  onChangeDestination: () => void;
  onDone: () => void;
}) {
  const api = useAPI();
  const { address, kind, name, locationName } = destination;
  const legacy = kind === 'speaker';
  const nativeTarget =
    !track && kind === 'room' && address.target?.roomIds.length === 1 ? address.target : undefined;
  const subject = kind === 'synced' ? 'synced rooms' : kind;
  const queueName = kind === 'synced' ? 'Synced queue' : legacy ? 'Speaker queue' : 'Room queue';
  const queueLabel = queueName.toLowerCase();
  const [queue, setQueue] = useState<DeviceQueue>();
  const [attempt, setAttempt] = useState(0);
  const [loading, setLoading] = useState(true);
  const [sendingOperation, setSending] = useState<'wavelength' | 'native'>();
  const sending = !!sendingOperation;
  const [loadError, setLoadError] = useState('');
  const [notice, setNotice] = useState('');
  const [retry, setRetry] = useState<QueueCommand>();
  const [confirm, setConfirm] = useState<'clear' | 'replace' | 'native'>();
  const [nativeNotice, setNativeNotice] = useState('');
  const [nativeUnconfirmed, setNativeUnconfirmed] = useState(false);
  const [nativeRetry, setNativeRetry] = useState<NativeClearCommand>();
  const [submitted, setSubmitted] = useState(false);
  const [copies, setCopies] = useState(1);
  const [seconds, setSeconds] = useState('');
  const pending = useRef(false);
  const reading = useRef(true);

  useEffect(() => {
    const abort = new AbortController();
    reading.current = true;
    void api.devicePlayback
      .getDeviceQueue(address, { signal: abort.signal, timeoutMs: 10000 })
      .then((result) => {
        if (!abort.signal.aborted) setQueue(result);
      })
      .catch((error: unknown) => {
        if (!abort.signal.aborted) setLoadError(speakerQueueError(error, false, kind).message);
      })
      .finally(() => {
        if (!abort.signal.aborted) {
          reading.current = false;
          setLoading(false);
        }
      });
    return () => abort.abort();
  }, [api, attempt, address, kind]);

  function reload(message = '') {
    reading.current = true;
    setQueue(undefined);
    setLoading(true);
    setLoadError('');
    setRetry(undefined);
    setConfirm(undefined);
    setNotice(message);
    setAttempt((n) => n + 1);
  }

  async function send(edit?: QueueEdit) {
    if (pending.current || reading.current || !queue?.revision || submitted || (retry && edit))
      return;
    pending.current = true;
    setSending('wavelength');
    onSending(true);
    setNotice('');
    setConfirm(undefined);
    let command = retry;
    try {
      if (!command && edit) {
        command = queueCommand(destination, queue.revision, Crypto.randomUUID(), edit);
      }
      if (!command) return;
      const snapshot = await api.devicePlayback.updateDeviceQueue(command, { timeoutMs: 30000 });
      setQueue(snapshot);
      setRetry(undefined);
      setSeconds('');
      if (track) {
        setSubmitted(true);
        setNotice(
          track.action === 'replace'
            ? `Pending queue replaced on ${name}.`
            : `${copies === 1 ? '1 copy' : `${copies} copies`} added to the queue on ${name}.`,
        );
      }
    } catch (error) {
      const failure = speakerQueueError(error, true, kind);
      if (failure.refresh) reload(failure.message);
      else {
        setRetry(failure.retry ? command : undefined);
        setNotice(failure.message);
      }
    } finally {
      pending.current = false;
      setSending(undefined);
      onSending(false);
    }
  }

  async function clearNative(retryCommand?: NativeClearCommand) {
    if (!nativeTarget || pending.current || nativeUnconfirmed || retry) return;
    if (!retryCommand && (confirm !== 'native' || nativeRetry)) return;
    pending.current = true;
    setSending('native');
    onSending(true);
    setConfirm(undefined);
    setNativeNotice('Sending Sonos queue clear request…');
    let command = retryCommand;
    try {
      command ??= { target: nativeTarget, requestId: Crypto.randomUUID() };
      const { status } = await api.devicePlayback.clearNativeQueue(command, { timeoutMs: 30000 });
      const result = nativeQueueClearResult(status, name);
      setNativeNotice(result.message);
      setNativeUnconfirmed(!!result.unconfirmed);
      setNativeRetry(undefined);
    } catch (error) {
      const failure = nativeQueueClearError(error);
      setNativeNotice(
        failure.retry && !command
          ? 'Could not prepare the Sonos queue clear request.'
          : failure.message,
      );
      setNativeRetry(failure.retry ? command : undefined);
    } finally {
      pending.current = false;
      setSending(undefined);
      onSending(false);
    }
  }

  const blocked = loading || sending || !!retry || !!confirm || !queue?.revision;
  const current = queue?.items.find((item) => item.id === queue.currentItemId);
  const hasPending = queue?.items.some((item) => item.id !== queue.currentItemId);
  const active = queue?.state === 'playing' || queue?.state === 'paused';
  const position = seekPosition(seconds);
  const trackEdit: QueueEdit | undefined = track && {
    action: track.action,
    tracks: [{ trackId: track.trackId, copies }],
  };
  const trackLabels = {
    append: `Add to ${queueLabel}`,
    insert_next: `Play next on ${subject}`,
    replace: `Replace pending ${queueLabel}`,
  };

  return (
    <ScrollView
      style={{ flexShrink: 1 }}
      contentContainerStyle={{ padding: 16, paddingBottom: bottom ?? 16, gap: 12 }}
      keyboardShouldPersistTaps="handled"
    >
      <Txt accessibilityRole="header" size={20} weight="display">
        {name} · {queueName}
      </Txt>
      <Txt muted size={13}>
        {locationName} · Separate from playback and the queue on this device.
      </Txt>
      {kind === 'synced' && (
        <Txt muted size={13}>
          These rooms play together when you start the synced queue.
        </Txt>
      )}
      <View style={s.controls}>
        <Button
          title={legacy ? 'Change speaker' : 'Change rooms'}
          small
          secondary
          disabled={sending}
          onPress={onChangeDestination}
        />
        <Button
          title={retry ? 'Reload to check queue' : `Refresh ${queueLabel}`}
          small
          secondary
          disabled={loading || sending}
          onPress={() => reload()}
        />
      </View>
      <View aria-live="polite" accessibilityLiveRegion="polite" style={{ gap: 4 }}>
        {!!notice && <Txt>{notice}</Txt>}
        {loading && <Txt muted>Loading {queueLabel}…</Txt>}
        {!!loadError && <Txt>{loadError}</Txt>}
        {sendingOperation === 'wavelength' && <Txt muted>Sending {queueLabel} request…</Txt>}
      </View>
      {retry && <Button title="Retry same request" disabled={sending} onPress={() => send()} />}
      {queue && (
        <>
          <View style={s.card}>
            <Txt weight="bold">
              {queue.state ? `State: ${queue.state.replaceAll('_', ' ')}` : queueName}
              {current ? ` · ${current.title || 'Current song'}` : ''}
            </Txt>
            {!!queue.statusReason && <Txt muted>{queue.statusReason.replaceAll('_', ' ')}</Txt>}
            {!!current && (
              <Txt muted>Last reported position: {clock(Number(queue.positionMs) / 1000)}</Txt>
            )}
            {!queue.items.length && <Txt muted>This {queueLabel} is empty.</Txt>}
          </View>
          {track && trackEdit && !submitted && (
            <View style={s.card}>
              <View style={s.controls}>
                <Txt weight="medium">Copies: {copies}</Txt>
                <IconButton
                  icon={Minus}
                  label="Fewer copies"
                  disabled={blocked || copies <= 1}
                  onPress={() => setCopies(copies - 1)}
                />
                <IconButton
                  icon={Plus}
                  label="More copies"
                  disabled={blocked || copies >= 10}
                  onPress={() => setCopies(copies + 1)}
                />
              </View>
              <Button
                title={trackLabels[track.action]}
                disabled={blocked}
                onPress={() =>
                  track.action === 'replace' ? setConfirm('replace') : send(trackEdit)
                }
              />
            </View>
          )}
          {submitted && <Button title="Done" onPress={onDone} />}
          {!track && (
            <View style={s.card}>
              <View style={s.controls}>
                {queue.state === 'playing' ? (
                  <Button
                    title={`Pause ${subject}`}
                    small
                    secondary
                    disabled={blocked}
                    onPress={() => send({ action: 'pause' })}
                  />
                ) : queue.state === 'paused' ? (
                  <Button
                    title={`Resume ${subject}`}
                    small
                    secondary
                    disabled={blocked}
                    onPress={() => send({ action: 'resume' })}
                  />
                ) : (
                  <Button
                    title={`Start ${queueLabel}`}
                    small
                    secondary
                    disabled={blocked || !queue.items.length}
                    onPress={() => send({ action: 'start' })}
                  />
                )}
                <Button
                  title={`Skip on ${subject}`}
                  small
                  secondary
                  disabled={blocked || !active}
                  onPress={() => send({ action: 'skip' })}
                />
                <Button
                  title={`Stop ${subject}`}
                  small
                  secondary
                  disabled={blocked || !active}
                  onPress={() => send({ action: 'stop' })}
                />
              </View>
              <View style={s.controls}>
                <Button
                  title={`${legacy ? 'Speaker repeat' : 'Repeat'}: ${queue.repeatMode || 'off'}`}
                  small
                  secondary
                  disabled={blocked}
                  onPress={() =>
                    send({
                      action: 'set_repeat',
                      repeatMode: nextRepeatMode(queue.repeatMode),
                    })
                  }
                />
                <Button
                  title={legacy ? 'Clear speaker queue' : 'Clear pending songs'}
                  small
                  secondary
                  disabled={blocked || !(legacy ? queue.items.length : hasPending)}
                  onPress={() => setConfirm('clear')}
                />
              </View>
              {active && (
                <View style={s.controls}>
                  <TextInput
                    accessibilityLabel="Playback position in seconds"
                    placeholder="Seconds"
                    placeholderTextColor={color.muted}
                    keyboardType="number-pad"
                    inputMode="numeric"
                    editable={!blocked}
                    value={seconds}
                    onChangeText={setSeconds}
                    style={s.input}
                  />
                  <Button
                    title={`Seek on ${subject}`}
                    small
                    secondary
                    disabled={blocked || position === undefined}
                    onPress={() => {
                      if (position !== undefined)
                        void send({ action: 'seek', positionMs: position });
                    }}
                  />
                </View>
              )}
            </View>
          )}
          {(confirm === 'clear' || confirm === 'replace') && (
            <View style={s.card}>
              <Txt weight="bold">
                {confirm === 'clear'
                  ? legacy
                    ? 'Clear the speaker queue?'
                    : 'Clear all pending songs?'
                  : 'Replace all pending entries?'}
              </Txt>
              <Txt muted>
                {confirm === 'clear'
                  ? legacy
                    ? `This clears the queue on ${name}, not the queue on this device.`
                    : `This clears the pending songs on ${name}, not the current song.`
                  : `This replaces the pending songs on ${name}, not the current song.`}
              </Txt>
              <View style={s.controls}>
                <Button title="Cancel" small secondary onPress={() => setConfirm(undefined)} />
                <Button
                  title={confirm === 'clear' ? 'Confirm clear' : 'Confirm replace'}
                  small
                  onPress={() => send(confirm === 'clear' ? { action: 'clear' } : trackEdit)}
                />
              </View>
            </View>
          )}
          {queue.items.map((item, index) => {
            const isCurrent = item.id === queue.currentItemId;
            return (
              <View key={item.id} style={s.row}>
                <View style={{ flex: 1, gap: 3 }}>
                  <Txt weight="medium">
                    {index + 1}. {item.title || 'Untitled song'}
                  </Txt>
                  <Txt muted size={12}>
                    {isCurrent ? 'Current · ' : ''}
                    {item.artist || 'Unknown artist'}
                  </Txt>
                </View>
                {!track && !isCurrent && (
                  <View style={s.controls}>
                    <IconButton
                      icon={ArrowUp}
                      label={`Move ${legacy ? 'speaker ' : ''}song ${index + 1} up`}
                      disabled={
                        blocked || index === 0 || queue.items[index - 1].id === queue.currentItemId
                      }
                      onPress={() => send(moveQueueItem(queue, index, -1))}
                    />
                    <IconButton
                      icon={ArrowDown}
                      label={`Move ${legacy ? 'speaker ' : ''}song ${index + 1} down`}
                      disabled={
                        blocked ||
                        index === queue.items.length - 1 ||
                        queue.items[index + 1].id === queue.currentItemId
                      }
                      onPress={() => send(moveQueueItem(queue, index, 1))}
                    />
                    <IconButton
                      icon={Trash2}
                      label={`Remove ${legacy ? 'speaker ' : ''}song ${index + 1}`}
                      disabled={blocked}
                      onPress={() => send({ action: 'remove', itemId: item.id })}
                    />
                  </View>
                )}
              </View>
            );
          })}
        </>
      )}
      {nativeTarget && (
        <View style={s.card}>
          <Txt accessibilityRole="header" weight="bold">
            Sonos queue
          </Txt>
          {confirm === 'native' ? (
            <>
              <Txt accessibilityRole="header" weight="bold">
                Clear the Sonos queue in {name}?
              </Txt>
              <Txt muted>
                This removes every entry from the Sonos queue in {name}, including tracks added
                outside Wavelength. It won’t change the Wavelength queue or Now Playing. The room
                must be idle and ungrouped.
              </Txt>
              <View style={s.controls}>
                <Button title="Cancel" small secondary onPress={() => setConfirm(undefined)} />
                <Button title="Confirm Sonos queue clear" small onPress={() => clearNative()} />
              </View>
            </>
          ) : (
            <View style={s.controls}>
              <Button
                title="Clear Sonos queue"
                small
                secondary
                disabled={sending || !!retry || !!confirm || !!nativeRetry || nativeUnconfirmed}
                onPress={() => setConfirm('native')}
              />
              {nativeRetry && (
                <Button
                  title="Retry same Sonos queue clear"
                  small
                  disabled={sending || !!retry || !!confirm}
                  onPress={() => clearNative(nativeRetry)}
                />
              )}
            </View>
          )}
          <View aria-live="polite" accessibilityLiveRegion="polite">
            {!!nativeNotice && <Txt>{nativeNotice}</Txt>}
          </View>
        </View>
      )}
    </ScrollView>
  );
}

const s = StyleSheet.create({
  card: { backgroundColor: color.raised, borderRadius: 14, padding: 12, gap: 10 },
  controls: { flexDirection: 'row', flexWrap: 'wrap', alignItems: 'center', gap: 6 },
  input: {
    color: color.text,
    backgroundColor: color.bg,
    borderRadius: 10,
    paddingHorizontal: 12,
    minHeight: 44,
    minWidth: 92,
  },
  row: {
    flexDirection: 'row',
    alignItems: 'center',
    borderTopColor: color.line,
    borderTopWidth: 1,
    paddingVertical: 8,
    gap: 4,
  },
});
