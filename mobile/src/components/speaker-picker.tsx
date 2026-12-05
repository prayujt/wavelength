import { useEffect, useRef, useState } from 'react';
import { Pressable, ScrollView, StyleSheet, View } from 'react-native';
import * as Crypto from 'expo-crypto';
import { Code, ConnectError } from '@connectrpc/connect';
import {
  loadPlaybackCatalog,
  playbackDestination,
  type PlaybackCatalog,
  type PlaybackDestination,
} from '../core/playback-destination';
import type { SpeakerIntent } from '../core/speaker-queue';
import { usePlayer } from '../lib/player';
import { useAPI } from '../lib/session';
import { color } from '../lib/theme';
import { SpeakerQueue } from './speaker-queue';
import { Button, Txt } from './ui';

const legacyTitles = {
  play: 'Play on speaker',
  append: 'Add to speaker queue',
  insert_next: 'Play next on speaker',
  replace: 'Replace pending speaker queue',
  manage: 'Choose a speaker',
};
const roomTitles = {
  play: 'Play in rooms',
  append: 'Add to a room queue',
  insert_next: 'Play next in rooms',
  replace: 'Replace pending songs in rooms',
  manage: 'Choose rooms',
};
type Selection = { locationId: string; ids: string[] };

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
  const { pauseForSpeaker } = usePlayer();
  const [catalog, setCatalog] = useState<PlaybackCatalog>();
  const [selection, setSelection] = useState<Selection>();
  const [confirmed, setConfirmed] = useState<PlaybackDestination>();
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
    void loadPlaybackCatalog(api.devicePlayback, abort.signal)
      .then((result) => {
        if (!abort.signal.aborted) setCatalog(result);
      })
      .catch((error: unknown) => {
        if (abort.signal.aborted) return;
        const code = ConnectError.from(error).code;
        setLoadError(
          code === Code.Unimplemented ||
            code === Code.PermissionDenied ||
            code === Code.Unauthenticated
            ? 'Remote playback is not available for this account or server.'
            : 'Could not load playback destinations. Check your connection and try again.',
        );
      })
      .finally(() => {
        if (!abort.signal.aborted) setLoading(false);
      });
    return () => abort.abort();
  }, [api, attempt]);

  const legacy = catalog?.mode === 'legacy';
  const location = catalog?.locations.find(({ id }) => id === selection?.locationId);
  const selected =
    catalog && location && selection
      ? playbackDestination(catalog.mode, location, selection.ids)
      : undefined;

  function select(locationId: string, id: string) {
    if (pending.current) return;
    if (legacy && selection?.locationId === locationId && selection.ids[0] === id) return;
    if (!legacy && selection && selection.locationId !== locationId) return;
    const ids =
      !legacy && selection
        ? selection.ids.includes(id)
          ? selection.ids.filter((member) => member !== id)
          : [...selection.ids, id]
        : [id];
    setSelection(ids.length ? { locationId, ids } : undefined);
    setPlayError('');
    request.current = '';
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
        { trackId: intent.trackId, ...selected.address, requestId: request.current },
        { timeoutMs: 70000 },
      );
      if (response.status === 'playing') pauseForSpeaker();
      setOutcome(
        response.status === 'playing'
          ? `Playing on ${selected.name}.`
          : `Playback on ${selected.name} could not be confirmed. ${legacy ? 'Check the speaker.' : 'Check the selected rooms.'}`,
      );
    } catch (error) {
      const code = ConnectError.from(error).code;
      setPlayError(
        code === Code.FailedPrecondition
          ? legacy
            ? 'That speaker is busy, grouped, or not available.'
            : 'The selected rooms are busy, already grouped, or not available.'
          : code === Code.PermissionDenied ||
              code === Code.Unimplemented ||
              code === Code.Unauthenticated
            ? 'Remote playback is not available for this account or server.'
            : code === Code.NotFound
              ? 'The song or playback destination is no longer available.'
              : `Could not confirm the request. ${legacy ? 'Check the speaker' : 'Check the selected rooms'} or retry the same request.`,
      );
    } finally {
      pending.current = false;
      setSending(false);
      onSending(false);
    }
  }

  if (confirmed && intent.action !== 'play') {
    return (
      <SpeakerQueue
        destination={confirmed}
        track={
          intent.action === 'manage'
            ? undefined
            : { action: intent.action, trackId: intent.trackId }
        }
        bottom={bottom}
        onSending={onSending}
        onDone={onDone}
        onChangeDestination={() => setConfirmed(undefined)}
      />
    );
  }

  const hasDestinations = !!catalog?.locations.length;
  return (
    <ScrollView
      style={{ flexShrink: 1 }}
      contentContainerStyle={{ padding: 16, paddingBottom: bottom ?? 16, gap: 12 }}
      keyboardShouldPersistTaps="handled"
    >
      <Txt accessibilityRole="header" size={20} weight="display">
        {(legacy ? legacyTitles : roomTitles)[intent.action]}
      </Txt>
      {catalog?.mode === 'rooms' && hasDestinations && !outcome && (
        <Txt muted size={13}>
          Choose one room or select multiple rooms in the same location to play in sync.
          {selection && catalog.locations.length > 1
            ? ' Deselect all rooms to switch locations.'
            : ''}
        </Txt>
      )}
      <View aria-live="polite" accessibilityLiveRegion="polite">
        <Txt>
          {loading
            ? 'Loading playback destinations…'
            : outcome ||
              playError ||
              loadError ||
              (sending
                ? 'Sending playback request…'
                : !hasDestinations
                  ? legacy
                    ? 'No speakers are available.'
                    : 'No rooms are available.'
                  : '')}
        </Txt>
      </View>
      {!outcome && !loading && !loadError && (
        <View accessibilityRole={legacy ? 'radiogroup' : undefined}>
          {catalog?.locations.map(({ id, name, members }) => (
            <View key={id} style={styles.location}>
              <Txt accessibilityRole="header" muted weight="display">
                {name}
              </Txt>
              {members.map((member) => {
                const checked = selection?.locationId === id && selection.ids.includes(member.id);
                const disabled = sending || (!legacy && !!selection && selection.locationId !== id);
                return (
                  <Pressable
                    key={member.id}
                    accessibilityRole={legacy ? 'radio' : 'checkbox'}
                    accessibilityLabel={member.name}
                    accessibilityState={{ checked, disabled }}
                    disabled={disabled}
                    onPress={() => select(id, member.id)}
                    style={[styles.member, disabled && styles.disabled]}
                  >
                    <Txt weight={checked ? 'bold' : 'medium'}>
                      {checked ? '✓  ' : ''}
                      {member.name}
                    </Txt>
                  </Pressable>
                );
              })}
            </View>
          ))}
        </View>
      )}
      {!outcome && !legacy && selected && (
        <View aria-live="polite" accessibilityLiveRegion="polite">
          <Txt weight="bold">
            {selected.kind === 'synced' ? 'Synced rooms' : 'Room'}: {selected.name}
          </Txt>
        </View>
      )}
      {outcome ? (
        <Button title="Done" onPress={onDone} />
      ) : loadError ? (
        <Button
          title="Reload playback destinations"
          onPress={() => {
            setLoading(true);
            setLoadError('');
            setAttempt((n) => n + 1);
          }}
        />
      ) : !loading && hasDestinations ? (
        <Button
          title={
            intent.action !== 'play'
              ? legacy
                ? 'View selected speaker queue'
                : selected?.kind === 'synced'
                  ? 'View synced queue'
                  : 'View room queue'
              : sending
                ? 'Sending…'
                : playError
                  ? 'Retry playback'
                  : legacy
                    ? 'Play on selected speaker'
                    : selected?.kind === 'synced'
                      ? 'Play in sync'
                      : 'Play in selected room'
          }
          disabled={!selected || sending}
          onPress={() => (intent.action === 'play' ? play() : setConfirmed(selected))}
        />
      ) : null}
    </ScrollView>
  );
}

const styles = StyleSheet.create({
  location: { gap: 4, paddingBottom: 12 },
  member: {
    justifyContent: 'center',
    minHeight: 44,
    backgroundColor: color.raised,
    borderRadius: 10,
    paddingHorizontal: 12,
    paddingVertical: 8,
  },
  disabled: { opacity: 0.5 },
});
