<script lang="ts">
  import { onMount, tick, untrack } from 'svelte';
  import {
    ArrowDownToLine,
    ArrowUpRight,
    Check,
    CornerDownLeft,
    Disc3,
    Music2,
    Play,
    Search,
    UserRound,
  } from '@lucide/svelte';
  import type { Album, Artist, Track } from '../gen/wavelength/v1/library_pb';
  import type { SearchMusicResponse } from '../gen/wavelength/v1/ingestion_pb';
  import type { RealtimeState } from '../lib/realtime.svelte';
  import type { PlayerState } from '../lib/player.svelte';
  import { DownloadSelection } from '../lib/downloads.svelte';
  import { api } from '../lib/session.svelte';
  import { errorMessage } from '../lib/api';
  import { go, link } from '../lib/navigation';
  import Cover from './Cover.svelte';
  import Modal from './Modal.svelte';
  import LibraryStatus from './LibraryStatus.svelte';
  let {
    player,
    basket,
    realtime,
    openDiscover,
    close,
  }: {
    player: PlayerState;
    basket: DownloadSelection;
    realtime: RealtimeState;
    openDiscover: (query: string) => void;
    close: () => void;
  } = $props();
  let fullSearch = $state(false);
  let query = $state('');
  let tracks = $state<Track[]>([]);
  let albums = $state<Album[]>([]);
  let artists = $state<Artist[]>([]);
  let external = $state<SearchMusicResponse>();
  let localLoading = $state(false);
  let externalLoading = $state(false);
  let localError = $state('');
  let externalError = $state('');
  let active = $state(0);
  let checkingAlbums = $state(false);
  let input: HTMLInputElement;
  const saved = $derived(
    external?.tracks.filter((track) => basket.localID(track)).length || 0,
  );
  const id = $props.id();
  const pages = [
    { name: 'Your library', page: 'library' },
    { name: 'Discover', page: 'discover' },
    { name: 'Downloads', page: 'imports' },
    { name: 'Playlists', page: 'playlists' },
  ];
  type Result = {
    key: string;
    group: string;
    title: string;
    detail: string;
    action: string;
    artwork?: string;
    kind: 'song' | 'artist' | 'album' | 'page';
    saved?: boolean;
    savedCount?: number;
    total?: number;
    quick?: () => void | Promise<void>;
    quickAction?: string;
    run: () => void | Promise<void>;
  };
  const results = $derived.by<Result[]>(() => {
    const rows: Result[] = [];
    if (!query.trim())
      return pages.map((page) => ({
        key: page.page,
        group: 'Pages',
        title: page.name,
        detail: '',
        action: 'Open',
        kind: 'page' as const,
        run: () => go(page.page),
      }));
    for (const track of tracks)
      rows.push({
        key: `local-${track.id}`,
        group: 'Your library',
        title: track.title,
        detail: `${track.artist} · ${track.album}`,
        action: 'Play',
        artwork: track.artworkPath,
        kind: 'song',
        saved: true,
        quickAction: 'Play',
        run: () => player.play([track]),
      });
    for (const album of albums)
      rows.push({
        key: `album-${album.id}`,
        group: 'Your library',
        title: album.name,
        detail: `${album.artist} · Album`,
        action: 'Open album',
        artwork: album.artworkPath,
        kind: 'album',
        quickAction: 'Play',
        quick: async () => {
          const found = await api.library.getAlbum({ id: album.id });
          await player.play(found.tracks);
        },
        run: () => go(`album/${encodeURIComponent(album.id)}`),
      });
    for (const artist of artists)
      rows.push({
        key: `artist-${artist.id}`,
        group: 'Your library',
        title: artist.name,
        detail: 'Artist',
        action: 'Open artist',
        artwork: artist.artworkPath,
        kind: 'artist',
        run: () => go(`artist/${encodeURIComponent(artist.id)}`),
      });
    for (const track of external?.tracks || []) {
      const localID = basket.localID(track);
      rows.push({
        key: `external-${track.ref?.id}`,
        group: 'Discover',
        title: track.title,
        detail: `${track.artist} · ${track.album}`,
        action: localID ? 'Play' : 'Download',
        quickAction: localID ? 'Play' : 'Download',
        artwork: track.artworkUrl,
        kind: 'song',
        saved: !!localID,
        run: async () => {
          if (localID) {
            const found = await api.library.getTrack({ id: localID });
            if (found.track) await player.play([found.track]);
          } else {
            await basket.download([track]);
          }
        },
      });
    }
    for (const album of external?.releases || []) {
      const release = basket.release(album);
      const savedCount =
        release?.tracks.filter((track) => basket.localID(track)).length || 0;
      const full =
        !!release?.tracks.length && savedCount === release.tracks.length;
      rows.push({
        key: `release-${album.ref?.id}`,
        group: 'Discover',
        title: album.title,
        detail: `${album.artist} · Album`,
        action: 'Browse album',
        artwork: album.artworkUrl,
        kind: 'album',
        saved: full,
        savedCount,
        total: release?.tracks.length,
        quickAction: full ? 'Play' : 'Download',
        quick:
          !checkingAlbums && release
            ? async () => {
                if (full) {
                  const tracks = await Promise.all(
                    release.tracks.map((track) =>
                      api.library.getTrack({ id: basket.localID(track) }),
                    ),
                  );
                  await player.play(
                    tracks.flatMap((result) =>
                      result.track ? [result.track] : [],
                    ),
                  );
                } else await basket.download(release.tracks);
              }
            : undefined,
        run: () => {
          window.location.hash = link('discover/release', {
            q: query.trim(),
            provider: album.ref?.provider || '',
            id: album.ref?.id || '',
          });
        },
      });
    }
    for (const artist of external?.artists || [])
      rows.push({
        key: `external-artist-${artist.ref?.id}`,
        group: 'Discover',
        artwork: artist.artworkUrl,
        title: artist.name,
        detail: 'Artist',
        action: 'Browse albums',
        kind: 'artist',
        run: () => {
          window.location.hash = link('discover/artist', {
            q: query.trim(),
            provider: artist.ref?.provider || '',
            id: artist.ref?.id || '',
          });
        },
      });
    rows.push({
      key: 'discover-search',
      group: 'Search',
      title: 'Search in Discover',
      detail: `Full results for “${query.trim()}”`,
      action: 'Open Discover',
      kind: 'page',
      run: () => openDiscover(query.trim()),
    });
    return rows;
  });
  onMount(() => {
    input.focus();
  });
  $effect(() => {
    const text = query.trim();
    active = 0;
    tracks = [];
    albums = [];
    artists = [];
    localError = '';
    if (!text) {
      localLoading = false;
      return;
    }
    const controller = new AbortController();
    localLoading = true;
    const localTimer = setTimeout(() => {
      const options = { signal: controller.signal };
      // Album and artist listings each build the catalog. Show songs independently.
      const { signal } = options;
      void Promise.allSettled([
        api.library
          .listTracks({ query: text, limit: 6 }, options)
          .then((result) => {
            if (!signal.aborted) tracks = result.tracks;
          }),
        api.library
          .listAlbums({ query: text, limit: 3 }, options)
          .then((result) => {
            if (!signal.aborted) albums = result.albums;
          }),
        api.library
          .listArtists({ query: text, limit: 3 }, options)
          .then((result) => {
            if (!signal.aborted) artists = result.artists;
          }),
      ]).then((responses) => {
        if (signal.aborted) return;
        localLoading = false;
        const failure = responses.find(
          (result) => result.status === 'rejected',
        );
        if (failure) localError = errorMessage(failure.reason);
      });
    }, 150);
    return () => {
      controller.abort();
      clearTimeout(localTimer);
    };
  });
  $effect(() => {
    const text = query.trim();
    external = undefined;
    externalError = '';
    checkingAlbums = false;
    externalLoading = false;
    if (!fullSearch || !text) return;
    const controller = new AbortController();
    externalLoading = true;
    const externalTimer = setTimeout(() => {
      api.discovery
        .search({ query: text, limit: 5 }, { signal: controller.signal })
        .then(async (found) => {
          await basket.lookup(found.tracks, controller.signal);
          if (controller.signal.aborted) return;
          external = found;
          checkingAlbums = true;
          try {
            await basket.lookupReleases(found.releases, controller.signal);
          } finally {
            if (!controller.signal.aborted) checkingAlbums = false;
          }
        })
        .catch((cause) => {
          if (!controller.signal.aborted) externalError = errorMessage(cause);
        })
        .finally(() => {
          if (!controller.signal.aborted) externalLoading = false;
        });
    }, 600);
    return () => {
      controller.abort();
      clearTimeout(externalTimer);
    };
  });
  $effect(() => {
    if (realtime.resetVersion)
      untrack(() => {
        if (external)
          void basket
            .lookup([
              ...external.tracks,
              ...external.releases.flatMap(
                (album) => basket.release(album)?.tracks || [],
              ),
            ])
            .catch((cause) => (externalError = errorMessage(cause)));
      });
  });
  async function choose(result: Result) {
    close();
    try {
      await result.run();
    } catch (cause) {
      player.error = errorMessage(cause);
    }
  }
  async function keydown(event: KeyboardEvent) {
    if (event.key === 'ArrowDown' || event.key === 'ArrowUp') {
      event.preventDefault();
      active =
        (active + (event.key === 'ArrowDown' ? 1 : -1) + results.length) %
        Math.max(1, results.length);
      await tick();
      document
        .getElementById(`${id}-${active}`)
        ?.scrollIntoView({ block: 'nearest' });
    } else if (event.key === 'Enter' && results[active]) {
      event.preventDefault();
      // Enter while typing must not silently promote a library search to Discover.
      if (
        results[active].key === 'discover-search' &&
        (localLoading || externalLoading)
      )
        return;
      void choose(results[active]);
    }
  }
</script>

<Modal label="Search music" {close}>
  <div class="command-input">
    <Search size={18} /><input
      bind:this={input}
      bind:value={query}
      role="combobox"
      aria-label="Search music"
      aria-expanded="true"
      aria-controls={`${id}-results`}
      aria-autocomplete="list"
      aria-activedescendant={results[active] ? `${id}-${active}` : undefined}
      placeholder={fullSearch
        ? 'Search library and new music…'
        : 'Search your library…'}
      onkeydown={keydown}
      autocomplete="off"
    /><kbd>esc</kbd>
  </div>
  <div class="tabs command-scope" role="group" aria-label="Search scope">
    {#each [false, true] as includeExternal}
      <button
        class:active={fullSearch === includeExternal}
        aria-pressed={fullSearch === includeExternal}
        onclick={() => {
          fullSearch = includeExternal;
          active = 0;
          input.focus();
        }}>{includeExternal ? 'Full search' : 'Library only'}</button
      >
    {/each}
  </div>
  <div
    class="command-results"
    role="listbox"
    id={`${id}-results`}
    aria-label="Search results"
  >
    {#each results as result, index (result.key)}{#if index === 0 || results[index - 1].group !== result.group}<div
          class="command-group"
          aria-hidden="true"
        >
          {result.group}<span
            >{result.group === 'Discover'
              ? 'External music catalog'
              : result.group === 'Your library'
                ? 'Ready to play'
                : ''}</span
          >
        </div>{/if}
      <div class="command-row">
        <button
          role="option"
          id={`${id}-${index}`}
          tabindex="-1"
          aria-selected={active === index}
          class:active={active === index}
          onpointermove={() => (active = index)}
          onpointerdown={(event) => event.preventDefault()}
          onclick={() => choose(result)}
          >{#if result.kind === 'song' || result.artwork}<Cover
              name={result.title}
              artwork={result.artwork}
              small
            />{:else if result.kind === 'artist'}<UserRound
              size={18}
            />{:else if result.kind === 'album'}<Disc3
              size={18}
            />{:else}<ArrowUpRight size={18} />{/if}<span
            class="command-result-label"
            ><strong>{result.title}</strong><small>{result.detail}</small></span
          ><span class="command-result-action"
            >{#if result.total}<LibraryStatus
                saved={result.savedCount || 0}
                total={result.total}
                checking={checkingAlbums}
              />{:else if result.saved}<span class="library-badge"
                ><Check size={11} /> In library</span
              >{:else if result.kind === 'song'}<span class="muted"
                ><ArrowDownToLine size={12} /> Not downloaded</span
              >{/if}<span>{result.action}</span></span
          >{#if index === active}<CornerDownLeft size={13} />{/if}</button
        >{#if result.quick || (result.quickAction && result.kind === 'song')}<button
            class="icon-button command-quick"
            aria-label={`${result.quickAction} ${result.title}`}
            title={result.quickAction}
            onclick={async () => {
              try {
                await (result.quick || result.run)();
              } catch (cause) {
                externalError = errorMessage(cause);
              }
            }}
            >{#if result.quickAction === 'Play'}<Play
                size={16}
                fill="currentColor"
              />{:else}<ArrowDownToLine size={16} />{/if}</button
          >{/if}
      </div>{/each}
    {#if localLoading}<p class="command-message" role="status">
        Searching your library…
      </p>{/if}{#if externalLoading}<p class="command-message" role="status">
        Searching external music…
      </p>{/if}{#if localError}<p class="command-message error-text">
        Library: {localError}
      </p>{/if}{#if externalError}<p class="command-message error-text">
        Discovery: {externalError}
      </p>{/if}{#if query.trim() && results[0]?.key === 'discover-search' && !localLoading && !externalLoading && !localError && !externalError}<div
        class="command-empty"
      >
        <Music2 size={24} /><strong
          >No {fullSearch ? '' : 'library '}results for “{query}”</strong
        ><span
          >{fullSearch
            ? 'Try another artist, album, or song.'
            : 'Choose Full search to include new music.'}</span
        >
      </div>{/if}
  </div>
  <div class="command-footer">
    <span><kbd>↑</kbd><kbd>↓</kbd> Navigate</span><span
      ><kbd>↵</kbd> Select</span
    ><span
      >{#if external?.tracks.length}<LibraryStatus
          {saved}
          total={external.tracks.length}
        />{:else}{fullSearch ? 'Library + Discover' : 'Library only'}{/if}</span
    >
  </div>
</Modal>
