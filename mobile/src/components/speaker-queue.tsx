import { useEffect, useRef, useState } from 'react';
import { ScrollView, StyleSheet, TextInput, View } from 'react-native';
import * as Crypto from 'expo-crypto';
import { ArrowDown, ArrowUp, Minus, Plus, Trash2 } from 'lucide-react-native';
import type { DeviceQueue, PlaybackDevice } from '../gen/wavelength/v1/deviceplayback_pb';
import { clock } from '../core/queue';
import {
  moveQueueItem,
  seekPosition,
  speakerQueueError,
  type QueueEdit,
  type QueueTrackAction,
} from '../core/speaker-queue';
import { useAPI } from '../lib/session';
import { color } from '../lib/theme';
import { Button, IconButton, Txt } from './ui';

type TrackIntent = { action: QueueTrackAction; trackId: string };
type QueueCommand = QueueEdit & { deviceId: string; expectedRevision: string; requestId: string };

const trackLabels = {
  append: 'Add to speaker queue',
  insert_next: 'Play next on speaker',
  replace: 'Replace pending speaker queue',
};
const repeatOptions = ['off', 'one', 'all'];

export function SpeakerQueue({
  device,
  track,
  bottom,
  onSending,
  onChangeSpeaker,
  onDone,
}: {
  device: PlaybackDevice;
  track?: TrackIntent;
  bottom?: number;
  onSending: (sending: boolean) => void;
  onChangeSpeaker: () => void;
  onDone: () => void;
}) {
  const api = useAPI();
  const [queue, setQueue] = useState<DeviceQueue>();
  const [attempt, setAttempt] = useState(0);
  const [loading, setLoading] = useState(true);
  const [sending, setSending] = useState(false);
  const [loadError, setLoadError] = useState('');
  const [notice, setNotice] = useState('');
  const [retry, setRetry] = useState<QueueCommand>();
  const [confirm, setConfirm] = useState<'clear' | 'replace'>();
  const [submitted, setSubmitted] = useState(false);
  const [copies, setCopies] = useState(1);
  const [seconds, setSeconds] = useState('');
  const pending = useRef(false);
  const reading = useRef(true);

  useEffect(() => {
    const abort = new AbortController();
    reading.current = true;
    void api.devicePlayback
      .getDeviceQueue({ deviceId: device.id }, { signal: abort.signal, timeoutMs: 10000 })
      .then((result) => {
        if (!abort.signal.aborted) setQueue(result);
      })
      .catch((error: unknown) => {
        if (!abort.signal.aborted) setLoadError(speakerQueueError(error).message);
      })
      .finally(() => {
        if (!abort.signal.aborted) {
          reading.current = false;
          setLoading(false);
        }
      });
    return () => abort.abort();
  }, [api, attempt, device.id]);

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
    setSending(true);
    onSending(true);
    setNotice('');
    setConfirm(undefined);
    let command = retry;
    try {
      if (!command && edit) {
        command = {
          tracks: [],
          itemId: '',
          beforeItemId: '',
          repeatMode: '',
          positionMs: 0n,
          ...edit,
          deviceId: device.id,
          expectedRevision: queue.revision,
          requestId: Crypto.randomUUID(),
        };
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
            ? `Pending queue replaced on ${device.name}.`
            : `${copies === 1 ? '1 copy' : `${copies} copies`} added to the queue on ${device.name}.`,
        );
      }
    } catch (error) {
      const failure = speakerQueueError(error, true);
      if (failure.refresh) reload(failure.message);
      else {
        setRetry(failure.retry ? command : undefined);
        setNotice(failure.message);
      }
    } finally {
      pending.current = false;
      setSending(false);
      onSending(false);
    }
  }

  const blocked = loading || sending || !!retry || !!confirm || !queue?.revision;
  const current = queue?.items.find((item) => item.id === queue.currentItemId);
  const active = queue?.state === 'playing' || queue?.state === 'paused';
  const position = seekPosition(seconds);
  const trackEdit = track && { action: track.action, tracks: [{ trackId: track.trackId, copies }] };

  return (
    <ScrollView
      style={{ flexShrink: 1 }}
      contentContainerStyle={{ padding: 16, paddingBottom: bottom ?? 16, gap: 12 }}
      keyboardShouldPersistTaps="handled"
    >
      <Txt accessibilityRole="header" size={20} weight="display">
        {device.name} · Speaker queue
      </Txt>
      <Txt muted size={13}>
        {device.locationName} · Separate from playback and the queue on this device.
      </Txt>
      <View style={s.controls}>
        <Button
          title="Change speaker"
          small
          secondary
          disabled={sending}
          onPress={onChangeSpeaker}
        />
        <Button
          title={retry ? 'Reload to check queue' : 'Refresh speaker queue'}
          small
          secondary
          disabled={loading || sending}
          onPress={() => reload()}
        />
      </View>
      <View aria-live="polite" accessibilityLiveRegion="polite" style={{ gap: 4 }}>
        {!!notice && <Txt>{notice}</Txt>}
        {loading && <Txt muted>Loading speaker queue…</Txt>}
        {!!loadError && <Txt>{loadError}</Txt>}
        {sending && <Txt muted>Sending speaker queue request…</Txt>}
      </View>
      {retry && <Button title="Retry same request" disabled={sending} onPress={() => send()} />}
      {queue && (
        <>
          <View style={s.card}>
            <Txt weight="bold">
              {queue.state ? `State: ${queue.state.replaceAll('_', ' ')}` : 'Speaker queue'}
              {current ? ` · ${current.title || 'Current song'}` : ''}
            </Txt>
            {!!queue.statusReason && <Txt muted>{queue.statusReason.replaceAll('_', ' ')}</Txt>}
            {!!current && (
              <Txt muted>Last reported position: {clock(Number(queue.positionMs) / 1000)}</Txt>
            )}
            {!queue.items.length && <Txt muted>This speaker queue is empty.</Txt>}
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
                    title="Pause speaker"
                    small
                    secondary
                    disabled={blocked}
                    onPress={() => send({ action: 'pause' })}
                  />
                ) : queue.state === 'paused' ? (
                  <Button
                    title="Resume speaker"
                    small
                    secondary
                    disabled={blocked}
                    onPress={() => send({ action: 'resume' })}
                  />
                ) : (
                  <Button
                    title="Start speaker queue"
                    small
                    secondary
                    disabled={blocked || !queue.items.length}
                    onPress={() => send({ action: 'start' })}
                  />
                )}
                <Button
                  title="Skip on speaker"
                  small
                  secondary
                  disabled={blocked || !active}
                  onPress={() => send({ action: 'skip' })}
                />
                <Button
                  title="Stop speaker"
                  small
                  secondary
                  disabled={blocked || !active}
                  onPress={() => send({ action: 'stop' })}
                />
              </View>
              <View style={s.controls}>
                <Button
                  title={`Speaker repeat: ${queue.repeatMode || 'off'}`}
                  small
                  secondary
                  disabled={blocked}
                  onPress={() =>
                    send({
                      action: 'set_repeat',
                      repeatMode:
                        repeatOptions[
                          (repeatOptions.indexOf(queue.repeatMode) + 1) % repeatOptions.length
                        ],
                    })
                  }
                />
                <Button
                  title="Clear speaker queue"
                  small
                  secondary
                  disabled={blocked || !queue.items.length}
                  onPress={() => setConfirm('clear')}
                />
              </View>
              {active && (
                <View style={s.controls}>
                  <TextInput
                    accessibilityLabel="Speaker position in seconds"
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
                    title="Seek on speaker"
                    small
                    secondary
                    disabled={blocked || position === undefined}
                    onPress={() => send({ action: 'seek', positionMs: position })}
                  />
                </View>
              )}
            </View>
          )}
          {confirm && (
            <View style={s.card}>
              <Txt weight="bold">
                {confirm === 'clear' ? 'Clear the speaker queue?' : 'Replace all pending entries?'}
              </Txt>
              <Txt muted>
                {confirm === 'clear'
                  ? `This clears the queue on ${device.name}, not the queue on this device.`
                  : `This replaces the pending songs on ${device.name}, not the current song.`}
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
                      label={`Move speaker song ${index + 1} up`}
                      disabled={
                        blocked || index === 0 || queue.items[index - 1].id === queue.currentItemId
                      }
                      onPress={() => send(moveQueueItem(queue, index, -1))}
                    />
                    <IconButton
                      icon={ArrowDown}
                      label={`Move speaker song ${index + 1} down`}
                      disabled={
                        blocked ||
                        index === queue.items.length - 1 ||
                        queue.items[index + 1].id === queue.currentItemId
                      }
                      onPress={() => send(moveQueueItem(queue, index, 1))}
                    />
                    <IconButton
                      icon={Trash2}
                      label={`Remove speaker song ${index + 1}`}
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
