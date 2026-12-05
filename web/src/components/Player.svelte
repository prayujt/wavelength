<script lang="ts">
  import { onMount } from 'svelte';
  import {
    ListMusic,
    Mic2,
    Pause,
    Play,
    SkipBack,
    SkipForward,
    Speaker,
    Sparkles,
    Volume2,
    X,
  } from '@lucide/svelte';
  import type { PlayerState } from '../lib/player.svelte';
  import type { Track } from '../gen/wavelength/v1/library_pb';
  import { duration } from '../lib/format';
  import { observeAudioActivity } from '../lib/audio-activity';
  import SongCredits from './SongCredits.svelte';
  import Cover from './Cover.svelte';
  import Notice from './Notice.svelte';
  import Lyrics from './Lyrics.svelte';
  import PlaybackWave from './PlaybackWave.svelte';
  import SpeakerPicker from './SpeakerPicker.svelte';
  let { player }: { player: PlayerState } = $props();
  let audio: HTMLAudioElement;
  let showQueue = $state(false);
  let showLyrics = $state(false);
  let showSpeakers = $state(false);
  let speakerTrack = $state<Track>();
  let volume = $state(0.8);
  onMount(() => {
    player.audio = audio;
    void player.restore();
    return () => player.dispose();
  });
</script>

<!-- Audio uses the range-capable media URL returned by GetPlaybackInfo. -->
<audio
  bind:this={audio}
  use:observeAudioActivity={(active) => (player.audioActive = active)}
  preload="metadata"
  bind:volume
  onloadedmetadata={() => player.loaded()}
  onplay={() => player.started()}
  onpause={() => player.paused()}
  onseeking={() => player.seeking()}
  onseeked={() => player.seeking()}
  ontimeupdate={() => player.update()}
  onended={() => player.next(true)}
  onerror={() => {
    if (player.track && audio.hasAttribute('src'))
      player.error =
        'This track could not be played. Its file may be unavailable or unsupported by your browser.';
  }}
></audio>

{#if player.error}<div class="player-notice">
    <Notice message={player.error} dismiss={() => (player.error = '')} />
  </div>{/if}
{#if showQueue}
  <aside class="queue-panel" aria-label="Playback queue">
    <div class="section-heading">
      <h2>Up next <span class="count">{player.tracks.length}</span></h2>
      <button
        class="icon-button"
        aria-label="Close queue"
        onclick={() => (showQueue = false)}><X size={19} /></button
      >
    </div>
    <div class="queue-feed-controls">
      <button
        class="button secondary"
        aria-pressed={player.playFeedEnabled}
        onclick={() => player.togglePlayFeed()}
        ><Sparkles size={14} /> Play feed {player.playFeedEnabled
          ? 'on'
          : 'off'}</button
      >
      <span class="muted" role="status"
        >{player.playFeedLoading
          ? 'Updating recommendations…'
          : player.playFeedError
            ? 'Recommendations will retry when available.'
            : 'Pick a song to steer what plays next.'}</span
      >
    </div>
    {#if !player.tracks.length}<p class="muted">
        Add a song to start your queue.
      </p>{/if}
    {#each player.tracks as track, index (`${track.id}-${index}`)}<div
        class:active={index === player.index}
        class="queue-item"
      >
        <Cover
          name={track.album || track.title}
          artwork={track.artworkPath}
          small
        /><span
          ><button class="text-button" onclick={() => player.select(index)}
            ><strong>{track.title}</strong></button
          ><SongCredits {track} />{#if player.recommendation(track)}<small
              class="muted">Recommended</small
            >{/if}</span
        >{#if index === player.index}<PlaybackWave
            size={16}
            playing={player.audioActive}
          />{:else if index > player.index}<button
            class="icon-button"
            aria-label={`Remove queued ${track.title}`}
            onclick={() => player.remove(index)}><X size={15} /></button
          >{/if}
      </div>{/each}
  </aside>
{/if}
{#if showLyrics}<Lyrics {player} close={() => (showLyrics = false)} />{/if}
{#if showSpeakers}<SpeakerPicker
    {player}
    trackId={speakerTrack?.id}
    title={speakerTrack?.title}
    close={() => (showSpeakers = false)}
  />{/if}
<footer class="player">
  <div class="now-playing">
    <Cover
      name={player.track?.album || 'Wavelength'}
      artwork={player.track?.artworkPath}
      small
    />
    <div>
      <div class="now-playing-title">
        {#if player.track}<PlaybackWave
            size={14}
            playing={player.audioActive}
          />{/if}
        <strong>{player.track?.title || 'Nothing playing yet'}</strong>
      </div>
      {#if player.track}<SongCredits track={player.track} />{:else}<span
          >Find your next favorite</span
        >{/if}
    </div>
  </div>
  <div class="player-center">
    <div class="playback-buttons">
      <button
        class="icon-button"
        aria-label="Previous track"
        disabled={!player.track}
        onclick={() => player.previous()}
        ><SkipBack size={18} fill="currentColor" /></button
      ><button
        class="play-button"
        aria-label={player.playing ? 'Pause' : 'Play'}
        disabled={!player.track || player.loading}
        onclick={() => player.toggle()}
        >{#if player.playing}<Pause size={18} fill="currentColor" />{:else}<Play
            size={18}
            fill="currentColor"
          />{/if}</button
      ><button
        class="icon-button"
        aria-label="Next track"
        disabled={!player.track ||
          (!player.playFeedEnabled && player.index + 1 >= player.tracks.length)}
        onclick={() => player.next()}
        ><SkipForward size={18} fill="currentColor" /></button
      >
    </div>
    <div class="progress">
      <span>{duration(player.position)}</span><input
        aria-label="Playback position"
        type="range"
        min="0"
        max={player.length || 1}
        step="0.1"
        value={player.position}
        disabled={!player.track}
        onchange={(event) => player.seek(Number(event.currentTarget.value))}
      /><span>{duration(player.length)}</span>
    </div>
  </div>
  <div class="player-tools">
    <button
      class="icon-button"
      aria-label="Speakers"
      aria-haspopup="dialog"
      title="Speakers"
      onclick={() => {
        speakerTrack = player.track;
        showSpeakers = true;
      }}><Speaker size={18} /></button
    >
    <button
      class="icon-button"
      class:active={showLyrics}
      aria-label="Show lyrics"
      aria-expanded={showLyrics}
      title="Lyrics"
      disabled={!player.track}
      onclick={() => {
        showLyrics = !showLyrics;
        showQueue = false;
      }}><Mic2 size={18} /></button
    >
    <button
      class:active={showQueue}
      class="icon-button"
      aria-label="Show queue"
      aria-expanded={showQueue}
      onclick={() => {
        showQueue = !showQueue;
        showLyrics = false;
      }}><ListMusic size={20} /></button
    ><Volume2 size={18} /><input
      aria-label="Volume"
      type="range"
      min="0"
      max="1"
      step="0.01"
      bind:value={volume}
      oninput={() => player.refreshRecommendations()}
    />
  </div>
</footer>
