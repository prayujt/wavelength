import { useEffect, useRef, useState } from 'react';
import { Pressable, ScrollView, View } from 'react-native';
import * as Crypto from 'expo-crypto';
import { Code, ConnectError } from '@connectrpc/connect';
import type { PlaybackDevice } from '../gen/wavelength/v1/deviceplayback_pb';
import type { SpeakerIntent } from '../core/speaker-queue';
import { useAPI } from '../lib/session';
import { SpeakerQueue } from './speaker-queue';
import { Button, Txt } from './ui';

const titles = {
  play: 'Play on speaker',
  append: 'Add to speaker queue',
  insert_next: 'Play next on speaker',
  replace: 'Replace pending speaker queue',
  manage: 'Choose a speaker',
};

export function SpeakerPicker({
  intent,
  bottom,
  onSending,
  onDone,
}: {
  intent: SpeakerIntent;
  bottom?: number;
  onSending: (value: boolean) => void;
  onDone: () => void;
}) {
  const api = useAPI();
  const [devices, setDevices] = useState<PlaybackDevice[]>([]);
  const [selected, setSelected] = useState<PlaybackDevice>();
  const [confirmed, setConfirmed] = useState(false);
  const [loading, setLoading] = useState(true);
  const [attempt, setAttempt] = useState(0);
  const [loadError, setLoadError] = useState('');
  const [playError, setPlayError] = useState('');
  const [outcome, setOutcome] = useState('');
  const [sending, setSending] = useState(false);
  const request = useRef('');
  const pending = useRef(false);

  useEffect(() => {
    const abort = new AbortController();
    void api.devicePlayback
      .listPlaybackDevices({}, { signal: abort.signal, timeoutMs: 10000 })
      .then((response) => {
        if (!abort.signal.aborted) setDevices(response.devices);
      })
      .catch((error: unknown) => {
        if (abort.signal.aborted) return;
        const code = ConnectError.from(error).code;
        setLoadError(
          code === Code.Unimplemented || code === Code.PermissionDenied
            ? 'Speaker playback is not available.'
            : 'Could not load speakers. Check your connection and try again.',
        );
      })
      .finally(() => {
        if (!abort.signal.aborted) setLoading(false);
      });
    return () => abort.abort();
  }, [api, attempt]);

  const locations = new Map<string, PlaybackDevice[]>();
  for (const device of devices) {
    const group = locations.get(device.locationId) ?? [];
    group.push(device);
    locations.set(device.locationId, group);
  }

  async function play() {
    if (intent.action !== 'play' || !selected || pending.current || outcome) return;
    pending.current = true;
    setSending(true);
    onSending(true);
    setPlayError('');
    try {
      request.current ||= Crypto.randomUUID();
      const response = await api.devicePlayback.playOnDevice(
        { trackId: intent.trackId, deviceId: selected.id, requestId: request.current },
        { timeoutMs: 30000 },
      );
      setOutcome(
        response.status === 'playing'
          ? `Playing on ${selected.name}.`
          : `Playback on ${selected.name} could not be confirmed. Check the speaker.`,
      );
    } catch (error) {
      const code = ConnectError.from(error).code;
      setPlayError(
        code === Code.FailedPrecondition
          ? 'That speaker is busy, grouped, or not available.'
          : code === Code.PermissionDenied || code === Code.Unimplemented
            ? 'Speaker playback is not available.'
            : 'Could not confirm the request. Check the speaker or retry the same request.',
      );
    } finally {
      pending.current = false;
      setSending(false);
      onSending(false);
    }
  }

  if (confirmed && selected && intent.action !== 'play') {
    return (
      <SpeakerQueue
        key={selected.id}
        device={selected}
        track={
          intent.action === 'manage'
            ? undefined
            : { action: intent.action, trackId: intent.trackId }
        }
        bottom={bottom}
        onSending={onSending}
        onDone={onDone}
        onChangeSpeaker={() => setConfirmed(false)}
      />
    );
  }

  return (
    <ScrollView
      style={{ flexShrink: 1 }}
      contentContainerStyle={{ padding: 16, paddingBottom: bottom ?? 16, gap: 12 }}
      keyboardShouldPersistTaps="handled"
    >
      <Txt accessibilityRole="header" size={20} weight="display">
        {titles[intent.action]}
      </Txt>
      <Txt muted>Your device’s playback and queue won’t change.</Txt>
      <View aria-live="polite" accessibilityLiveRegion="polite">
        <Txt>
          {loading
            ? 'Loading speakers…'
            : outcome ||
              playError ||
              loadError ||
              (sending
                ? 'Sending playback request…'
                : !devices.length
                  ? 'No speakers are available.'
                  : '')}
        </Txt>
      </View>
      {!outcome && (
        <View accessibilityRole="radiogroup">
          {Array.from(locations, ([id, group]) => (
            <View key={id} style={{ gap: 4, paddingBottom: 12 }}>
              <Txt muted weight="display">
                {group[0].locationName}
              </Txt>
              {group.map((device) => (
                <Pressable
                  key={device.id}
                  accessibilityRole="radio"
                  accessibilityState={{ checked: selected?.id === device.id, disabled: sending }}
                  disabled={sending}
                  onPress={() => {
                    if (selected?.id === device.id) return;
                    setSelected(device);
                    setPlayError('');
                    request.current = '';
                  }}
                  style={{ paddingVertical: 10 }}
                >
                  <Txt>
                    {selected?.id === device.id ? '✓ ' : ''}
                    {device.name}
                  </Txt>
                </Pressable>
              ))}
            </View>
          ))}
        </View>
      )}
      {outcome ? (
        <Button title="Done" onPress={onDone} />
      ) : loadError ? (
        <Button
          title="Reload speakers"
          onPress={() => {
            setLoading(true);
            setLoadError('');
            setAttempt((n) => n + 1);
          }}
        />
      ) : devices.length > 0 ? (
        <Button
          title={
            intent.action !== 'play'
              ? 'View selected speaker queue'
              : sending
                ? 'Sending…'
                : playError
                  ? 'Retry playback'
                  : 'Play on selected speaker'
          }
          disabled={!selected || sending}
          onPress={() => (intent.action === 'play' ? play() : setConfirmed(true))}
        />
      ) : null}
    </ScrollView>
  );
}
