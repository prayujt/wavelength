import { expect, test, type Page } from '@playwright/test';

declare global {
  interface Window {
    testMusicEvent: (event: object) => void;
    testEndMusicStream: () => void;
  }
}

const artwork = '/media/tracks/track-1/artwork';
const track = {
  id: 'track-1',
  artistId: 'artist-1',
  albumId: 'album-1',
  title: 'First Light',
  artist: 'The Morning',
  album: 'Small Hours',
  durationSeconds: 183,
  sizeBytes: '4096',
  artworkPath: artwork,
};
const album = {
  id: 'album-1',
  name: 'Small Hours',
  artist: 'The Morning',
  artistId: 'artist-1',
  trackCount: 1,
  artworkPath: artwork,
};
const artist = {
  id: 'artist-1',
  name: 'The Morning',
  albumCount: 1,
  artworkPath: artwork,
};
const ref = { provider: 'itunes', id: '123' };
const external = {
  ref,
  artistRef: { provider: 'itunes', id: '789' },
  releaseRef: { provider: 'itunes', id: '456' },
  title: 'New Light',
  artist: 'The Morning',
  album: 'Next Chapter',
  durationSeconds: 180,
};
const importedJob = {
  id: 'import-1',
  state: 'completed',
  items: [
    {
      metadataRef: ref,
      metadata: external,
      state: 'completed',
      trackId: track.id,
      albumId: album.id,
      artistId: artist.id,
    },
  ],
};

async function signedIn(page: Page, existing = false) {
  await page.addInitScript(() => {
    const originalFetch = window.fetch.bind(window);
    window.fetch = async (input, init) => {
      const url =
        typeof input === 'string'
          ? input
          : input instanceof URL
            ? input.href
            : input.url;
      if (!url.endsWith('/wavelength.v1.RealtimeService/Subscribe'))
        return originalFetch(input, init);
      const body = new ReadableStream<Uint8Array>({
        start(controller) {
          let closed = false;
          const send = (value: object, flags = 0) => {
            const bytes = new TextEncoder().encode(JSON.stringify(value));
            const frame = new Uint8Array(5 + bytes.length);
            frame[0] = flags;
            new DataView(frame.buffer).setUint32(1, bytes.length);
            frame.set(bytes, 5);
            controller.enqueue(frame);
          };
          window.testMusicEvent = (event) => send(event);
          window.testEndMusicStream = () => {
            send({}, 2);
            closed = true;
            controller.close();
          };
          init?.signal?.addEventListener(
            'abort',
            () => {
              if (!closed) {
                closed = true;
                controller.close();
              }
            },
            {
              once: true,
            },
          );
          send({ ready: {} });
        },
      });
      return new Response(body, {
        headers: { 'Content-Type': 'application/connect+json' },
      });
    };
  });
  await page.context().addCookies([
    {
      name: 'wavelength_session',
      value: 'test-session',
      url: 'http://127.0.0.1:5173',
      httpOnly: true,
      sameSite: 'Lax',
    },
  ]);
  await page.route('**/auth/me', (route) =>
    route.fulfill({
      json: {
        user: { id: 'listener-1', name: 'Jamie', email: 'jamie@example.test' },
        csrf_token: 'test-csrf',
      },
    }),
  );
  await page.route('**/media/tracks/*/artwork', (route) =>
    route.fulfill({
      contentType: 'image/png',
      body: Buffer.from(
        'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+j4K0AAAAASUVORK5CYII=',
        'base64',
      ),
    }),
  );
  const wave = Buffer.alloc(48044);
  wave.write('RIFF');
  wave.writeUInt32LE(48036, 4);
  wave.write('WAVEfmt ', 8);
  wave.writeUInt32LE(16, 16);
  wave.writeUInt16LE(1, 20);
  wave.writeUInt16LE(1, 22);
  wave.writeUInt32LE(8000, 24);
  wave.writeUInt32LE(16000, 28);
  wave.writeUInt16LE(2, 32);
  wave.writeUInt16LE(16, 34);
  wave.write('data', 36);
  wave.writeUInt32LE(48000, 40);
  await page.route('**/media/tracks/track-1', (route) =>
    route.fulfill({
      contentType: 'audio/wav',
      headers: {
        'Accept-Ranges': 'bytes',
        'Content-Length': String(wave.length),
      },
      body: wave,
    }),
  );
  let created = false;
  await page.route(/\/wavelength\.v1\./, async (route) => {
    const request = route.request();
    expect(request.headers()['x-csrf-token']).toBe('test-csrf');
    expect(request.headers()['authorization']).toBeUndefined();
    expect(request.headers()['connect-protocol-version']).toBe('1');
    const method = new URL(request.url()).pathname.split('/').pop()!;
    if (method === 'CreateImport') created = true;
    const responses: Record<string, object> = {
      GetCurrentUser: { user: { id: 'listener-1', name: 'Jamie' } },
      GetQueue: {},
      GetPlayFeed: { items: [], exhausted: true },
      SaveQueue: {},
      RecordPlay: {},
      ListTracks: { tracks: [track], total: 1 },
      GetTrack: { track },
      GetPlaybackInfo: {
        track,
        httpPath: '/media/tracks/track-1',
        supportsRanges: true,
      },
      GetLyrics: { lyrics: '[00:00.00]First line\n[00:02.00]Second line' },
      ListAlbums: { albums: [album], total: 1 },
      ListArtists: { artists: [artist], total: 1 },
      GetAlbum: { album, tracks: [track] },
      GetArtist: { artist, albums: [album] },
      ListPlaylists: {
        playlists: [{ id: 'playlist-1', name: 'Downloads mix', trackIds: [] }],
        total: 1,
      },
      ListImports: {
        imports: created ? [importedJob] : [],
        total: created ? 1 : 0,
      },
      GetImport: importedJob,
      Search: {
        tracks: [external],
        artists: [
          {
            ref: { provider: 'itunes', id: '456' },
            name: 'The Morning',
            artworkUrl: artwork,
          },
        ],
        releases: [
          {
            ref: { provider: 'itunes', id: '789' },
            title: 'Next Chapter',
            artist: 'The Morning',
            artistRef: { provider: 'itunes', id: '456' },
          },
        ],
      },
      GetReleases: {
        releases: [
          {
            ref: { provider: 'itunes', id: '789' },
            title: 'Next Chapter',
            artist: 'The Morning',
            artistRef: { provider: 'itunes', id: '456' },
            tracks: [external],
          },
        ],
      },
      GetRelease: {
        release: {
          ref: { provider: 'itunes', id: '789' },
          title: 'Next Chapter',
          artist: 'The Morning',
          artistRef: { provider: 'itunes', id: '456' },
          tracks: [external],
        },
      },
      FindSources: {
        candidates: [
          {
            ref: { provider: 'youtube', id: 'BaW_jenozKc' },
            title: 'New Light — Official Audio',
            uploader: 'The Morning',
            durationSeconds: 181,
            score: 0.98,
            suitable: true,
          },
        ],
      },
      LookupImports: {
        tracks: existing ? [{ metadataRef: ref, trackId: track.id }] : [],
      },
      CreateImport: importedJob,
    };
    if (request.url().includes('.DiscoveryService/GetArtist'))
      responses.GetArtist = {
        artist: {
          name: 'The Morning',
          ref: { provider: 'itunes', id: '456' },
          releases: [
            {
              ref: { provider: 'itunes', id: '789' },
              title: 'Next Chapter',
              artist: 'The Morning',
            },
          ],
        },
      };
    if (method === 'ListPlaybackRooms') {
      await route.fulfill({ status: 501, json: { code: 'unimplemented' } });
      return;
    }
    await route.fulfill({ json: responses[method] || {} });
  });
}

async function findNewMusic(page: Page) {
  await page.goto('/#discover');
  await page
    .getByRole('textbox', { name: 'Search for new music' })
    .fill('The Morning');
  await page.getByRole('button', { name: 'Search', exact: true }).click();
  await expect(
    page.getByRole('checkbox', { name: 'Select New Light' }),
  ).toBeVisible();
}

test('signed-out users start OIDC login without entering an API token', async ({
  page,
}, info) => {
  await page.route('**/auth/me', (route) =>
    route.fulfill({ status: 401, json: { error: 'unauthorized' } }),
  );
  await page.goto('/');
  await expect(
    page.getByRole('link', { name: 'Sign in', exact: true }),
  ).toHaveAttribute('href', '/auth/login?return_to=%2F');
  await expect(page.getByRole('textbox')).toHaveCount(0);
  await expect(
    page.getByRole('heading', { name: 'Your music library' }),
  ).toBeVisible();
  await page.screenshot({
    path: info.outputPath('sign-in.png'),
    fullPage: true,
  });
});

test('artwork loads and artist/album pages have persistent navigation', async ({
  page,
}, info) => {
  await signedIn(page);
  await page.goto('/');
  await expect(page.locator('.track-title img')).toBeVisible();
  await expect
    .poll(() =>
      page
        .locator('.track-title img')
        .evaluate((img: HTMLImageElement) => img.naturalWidth),
    )
    .toBeGreaterThan(0);
  expect(await page.evaluate(() => document.cookie)).not.toContain(
    'test-session',
  );
  await page.screenshot({
    path: info.outputPath('library.png'),
    fullPage: true,
  });
  await page
    .locator('.tabs')
    .getByRole('link', { name: 'Albums', exact: true })
    .click();
  await page.getByRole('link', { name: /Small Hours.*The Morning/ }).click();
  await expect(page).toHaveURL(/#album\/album-1$/);
  await expect(
    page.getByRole('heading', { name: 'Small Hours', exact: true }),
  ).toBeVisible();
  await page.reload();
  await expect(
    page.getByRole('button', { name: 'First Light', exact: true }),
  ).toBeVisible();
  await page
    .locator('.entity-header')
    .getByRole('link', { name: 'The Morning', exact: true })
    .click();
  await expect(page).toHaveURL(/#artist\/artist-1$/);
  await expect(
    page.getByRole('heading', { name: 'The Morning', exact: true }),
  ).toBeVisible();
  await page.screenshot({
    path: info.outputPath('artist.png'),
    fullPage: true,
  });
});

test('playback animates the sidebar and player waveforms until buffering or pause', async ({
  page,
}) => {
  await signedIn(page);
  await page.emulateMedia({ reducedMotion: 'no-preference' });
  await page.goto('/');
  const sidebarWave = page
    .locator('.workspace-mark')
    .getByTestId('playback-wave');
  const playerWave = page.locator('.now-playing').getByTestId('playback-wave');
  await expect(sidebarWave.locator('path').first()).toHaveCSS(
    'animation-name',
    'none',
  );
  await page.getByRole('button', { name: 'First Light', exact: true }).click();
  await expect(playerWave.locator('path').first()).not.toHaveCSS(
    'animation-name',
    'none',
  );
  await expect(sidebarWave.locator('path').first()).not.toHaveCSS(
    'animation-name',
    'none',
  );
  await page.locator('audio').dispatchEvent('waiting');
  await expect(sidebarWave.locator('path').first()).toHaveCSS(
    'animation-name',
    'none',
  );
  await page.locator('audio').dispatchEvent('playing');
  await expect(sidebarWave.locator('path').first()).not.toHaveCSS(
    'animation-name',
    'none',
  );
  await page.emulateMedia({ reducedMotion: 'reduce' });
  await expect(playerWave.locator('path').first()).toHaveCSS(
    'animation-name',
    'none',
  );
  await page.getByRole('button', { name: 'Pause', exact: true }).click();
  await page.emulateMedia({ reducedMotion: 'no-preference' });
  await expect(sidebarWave.locator('path').first()).toHaveCSS(
    'animation-name',
    'none',
  );
});
test('download review preserves source and playlist choices and opens job progress', async ({
  page,
}, info) => {
  await page.emulateMedia({ colorScheme: 'light', reducedMotion: 'reduce' });
  await signedIn(page);
  await findNewMusic(page);
  await page.getByRole('checkbox', { name: 'Select New Light' }).check();
  await page.getByRole('button', { name: 'Review download' }).click();
  const initialReview = page.getByRole('dialog', { name: 'Review download' });
  await expect(
    initialReview.getByText('Automatic matching', { exact: true }),
  ).toBeVisible();
  await expect(
    initialReview.getByRole('button', {
      name: 'Choose recording for New Light',
    }),
  ).toHaveText('Choose recording');
  await page
    .getByRole('button', { name: 'Choose recording for New Light' })
    .click();
  const sources = page.getByRole('dialog', {
    name: 'Choose a recording for New Light',
  });
  await expect(
    sources.getByRole('link', { name: /Open New Light.*on YouTube/ }),
  ).toHaveAttribute('href', 'https://www.youtube.com/watch?v=BaW_jenozKc');
  await expect(
    sources.getByRole('link', { name: /on YouTube/ }),
  ).toHaveAttribute('target', '_blank');
  await page.getByRole('button', { name: /98.*New Light/ }).click();
  const dialog = page.getByRole('dialog', { name: 'Review download' });
  await expect(dialog).toContainText('New Light — Official Audio');
  await expect(
    dialog.getByRole('button', { name: 'Change recording for New Light' }),
  ).toHaveText('Change recording');
  await dialog.getByRole('button', { name: 'Download 1 song' }).hover();
  await page.screenshot({ path: info.outputPath('review-light.png') });
  await dialog.getByRole('button', { name: 'Back', exact: true }).click();
  await page.getByRole('button', { name: 'Toggle color theme' }).click();
  await page.getByRole('button', { name: 'Review download' }).click();
  await dialog.getByRole('button', { name: 'Download 1 song' }).hover();
  await page.screenshot({ path: info.outputPath('review-dark.png') });
  await dialog.getByRole('combobox', { name: 'Download playlist' }).click();
  await page
    .getByRole('option', { name: 'Downloads mix', exact: true })
    .click();
  const submitted = page.waitForRequest(
    '**/wavelength.v1.IngestionService/CreateImport',
  );
  await dialog.getByRole('button', { name: 'Download 1 song' }).click();
  expect((await submitted).postDataJSON()).toMatchObject({
    requestId: expect.any(String),
    playlistId: 'playlist-1',
    items: [
      {
        metadataRef: ref,
        sourceRef: { provider: 'youtube', id: 'BaW_jenozKc' },
      },
    ],
  });
  await expect(page).toHaveURL(/#imports\/import-1$/);
  await expect(
    page.getByRole('heading', { name: 'Download complete' }),
  ).toBeVisible();
  await expect(
    page.getByRole('button', { name: 'Play downloaded' }),
  ).toBeVisible();
});

test('discovery identifies existing downloads and allows direct playback', async ({
  page,
}) => {
  await signedIn(page, true);
  await findNewMusic(page);
  await expect(
    page.getByRole('checkbox', { name: 'Select New Light' }),
  ).toBeDisabled();
  await expect(page.locator('.discovery-track')).toContainText('In library');
  await page
    .getByRole('button', { name: 'Play New Light', exact: true })
    .click();
  await expect(page.locator('.now-playing')).toContainText('First Light');
});

test('library songs are playable while album results are pending', async ({
  page,
}) => {
  await signedIn(page);
  await page.goto('/');
  await page.keyboard.press('Control+k');
  const dialog = page.getByRole('dialog', { name: 'Search music' });
  let release!: () => void;
  const pending = new Promise<void>((resolve) => {
    release = resolve;
  });
  await page.route(
    '**/wavelength.v1.LibraryService/ListAlbums',
    async (route) => {
      await pending;
      await route.fallback();
    },
  );
  try {
    await dialog.getByRole('combobox').fill('light');
    await dialog.getByRole('combobox').press('Enter');
    await expect(
      dialog.getByRole('option', { name: /First Light.*Play/ }),
    ).toBeVisible();
    await expect(dialog.getByText('Searching your library…')).toBeVisible();
  } finally {
    release();
  }
  await expect(dialog.getByText('Searching your library…')).toBeHidden();
});

test('Cmd/Ctrl+K searches library and external music with different actions', async ({
  page,
}, info) => {
  await signedIn(page);
  await page.goto('/');
  await page.keyboard.press('Control+k');
  const dialog = page.getByRole('dialog', {
    name: 'Search music',
    exact: true,
  });
  const searches: string[] = [];
  page.on('request', (request) => {
    if (request.url().endsWith('/wavelength.v1.DiscoveryService/Search'))
      searches.push(request.postDataJSON().query);
  });
  await page.clock.install();
  await dialog.getByRole('combobox').fill('light');
  await page.clock.runFor(1000);
  await expect(
    dialog.getByRole('option', { name: /First Light.*In library.*Play/ }),
  ).toBeVisible();
  expect(searches).toEqual([]);
  await dialog.getByRole('button', { name: 'Full search' }).click();
  await page.clock.runFor(1000);
  await expect(
    dialog.getByRole('option', {
      name: /New Light.*Not downloaded.*Download/,
    }),
  ).toBeVisible();
  expect(searches).toEqual(['light']);
  await page.screenshot({ path: info.outputPath('search.png') });
  const queued = page.waitForRequest(
    '**/wavelength.v1.IngestionService/CreateImport',
  );
  await dialog
    .getByRole('option', { name: /New Light.*Not downloaded.*Download/ })
    .click();
  expect((await queued).postDataJSON()).toMatchObject({
    items: [{ metadataRef: ref }],
  });
  await expect(
    page.getByRole('dialog', { name: 'Review download' }),
  ).toHaveCount(0);
  await page.keyboard.press('Meta+k');
  await expect(
    dialog.getByRole('button', { name: 'Library only' }),
  ).toHaveAttribute('aria-pressed', 'true');
  await expect(dialog).toBeVisible();
  await dialog.getByRole('combobox').press('ArrowDown');
  await dialog.getByRole('combobox').press('Enter');
  await expect(page).toHaveURL(/#discover$/);
});

test('external artist and release pages preserve selection while browsing', async ({
  page,
}) => {
  await signedIn(page);
  await findNewMusic(page);
  await page.getByRole('checkbox', { name: 'Select New Light' }).check();
  await page.locator('.artist-chip').filter({ hasText: 'The Morning' }).click();
  await expect(page).toHaveURL(/#discover\/artist/);
  await expect(
    page.getByRole('heading', { name: 'The Morning' }),
  ).toBeVisible();
  await page.getByRole('link', { name: 'Next Chapter', exact: true }).click();
  await expect(page).toHaveURL(/#discover\/release/);
  await expect(
    page.getByRole('checkbox', { name: 'Select New Light' }),
  ).toBeChecked();
  await expect(
    page.getByRole('heading', { name: 'Next Chapter' }),
  ).toBeVisible();
});

test('mobile approval stays visible after choosing a recording in a long download', async ({
  page,
}, info) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await signedIn(page);
  const job = {
    id: 'import-1',
    state: 'needs_selection',
    items: [
      {
        metadataRef: ref,
        metadata: external,
        state: 'needs_selection',
        error: 'Choose a recording',
      },
      ...Array.from({ length: 39 }, (_, i) => ({
        state: 'queued',
        metadata: { ...external, title: 'Song ' + (i + 2) },
      })),
    ],
  };
  await page.route('**/wavelength.v1.IngestionService/*', (route) =>
    route.fulfill({
      json: route.request().url().endsWith('ListImports')
        ? { imports: [job], total: 1 }
        : job,
    }),
  );
  await page.goto('/#imports');
  await page
    .getByRole('button', { name: 'Choose recording for New Light' })
    .click();
  await page.getByRole('button', { name: /98.*New Light/ }).click();
  const request = page.waitForRequest(
    '**/wavelength.v1.IngestionService/RetryImport',
  );
  const retry = page.getByRole('button', { name: 'Retry remaining' });
  await expect(retry).toBeInViewport({ ratio: 1 });
  await expect(page.getByText('1 recording selected')).toBeInViewport();
  await page.screenshot({ path: info.outputPath('approval.png') });
  await page.locator('.job-detail').evaluate((el) => (el.scrollTop = 1100));
  await expect(retry).toBeInViewport({ ratio: 1 });
  await retry.click();
  expect((await request).postDataJSON()).toMatchObject({
    id: 'import-1',
    overrides: [{ sourceRef: { provider: 'youtube', id: 'BaW_jenozKc' } }],
  });
});

test('expired RPC credentials return to sign-in', async ({ page }) => {
  await signedIn(page);
  await page.route('**/wavelength.v1.LibraryService/ListTracks', (route) =>
    route.fulfill({
      status: 401,
      json: { code: 'unauthenticated', message: 'Session expired' },
    }),
  );
  await page.goto('/');
  await expect(
    page.getByRole('link', { name: 'Sign in', exact: true }),
  ).toBeVisible();
});

test('mobile library keeps artwork and player controls visible', async ({
  page,
}, info) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await signedIn(page);
  await page.goto('/');
  await expect(page.locator('.track-title img')).toBeVisible();
  expect(
    await page.evaluate(
      () => document.documentElement.scrollWidth <= innerWidth,
    ),
  ).toBe(true);
  await expect(page.getByRole('button', { name: 'Sign out' })).toBeVisible();
  await expect(page.getByRole('button', { name: 'Show lyrics' })).toBeVisible();
  await page.getByRole('button', { name: 'Show queue' }).click();
  await expect(
    page.getByRole('complementary', { name: 'Playback queue' }),
  ).toBeVisible();
  await page.getByRole('button', { name: 'Close queue' }).click();
  await page.screenshot({
    path: info.outputPath('mobile-library.png'),
    fullPage: true,
  });
  await page.getByRole('button', { name: 'Show sidebar' }).click();
  await expect(
    page
      .getByRole('navigation')
      .getByRole('link', { name: 'Discover', exact: true }),
  ).toBeVisible();
  const backdrop = page.getByRole('button', { name: 'Close navigation' });
  await expect(backdrop).toHaveCSS('cursor', 'default');
  await backdrop.click({ position: { x: 340, y: 48 } });
  await expect(
    page.getByRole('button', { name: 'Show sidebar' }),
  ).toBeVisible();
});

test('missing artwork falls back to a cover instead of a broken image', async ({
  page,
}) => {
  await signedIn(page);
  await page.route('**/media/tracks/*/artwork', (route) =>
    route.fulfill({ status: 404 }),
  );
  await page.goto('/');
  await expect(
    page.getByRole('button', { name: 'First Light', exact: true }),
  ).toBeVisible();
  await expect(page.locator('.track-title .cover svg')).toBeVisible();
  await expect(page.locator('.track-title img')).toHaveCount(0);
});

test('Discover restores search, category and selection after artist and album navigation', async ({
  page,
}) => {
  await signedIn(page);
  let searches = 0;
  page.on('request', (request) => {
    if (request.url().endsWith('/wavelength.v1.DiscoveryService/Search'))
      searches++;
  });
  await findNewMusic(page);
  await page.getByRole('checkbox', { name: 'Select New Light' }).check();
  await page.getByRole('button', { name: 'Artists', exact: true }).click();
  const artistResult = page.locator('.artist-chip');
  await expect(artistResult.locator('img')).toBeVisible();
  await expect(artistResult.locator('img')).toHaveJSProperty('naturalWidth', 1);
  await artistResult.click();
  await page.getByRole('link', { name: 'Next Chapter', exact: true }).click();
  await page.locator('.back-link').click();
  await expect(
    page.getByRole('textbox', { name: 'Search for new music' }),
  ).toHaveValue('The Morning');
  await expect(
    page.getByRole('button', { name: 'Artists', exact: true }),
  ).toHaveAttribute('aria-pressed', 'true');
  expect(searches).toBe(1);
  await page.getByRole('button', { name: 'Songs', exact: true }).click();
  await expect(
    page.getByRole('checkbox', { name: 'Select New Light' }),
  ).toBeChecked();
  await page.reload();
  await expect(
    page.getByRole('textbox', { name: 'Search for new music' }),
  ).toHaveValue('The Morning');
  await expect(
    page.getByRole('button', { name: 'Songs', exact: true }),
  ).toHaveAttribute('aria-pressed', 'true');
});

test('streamed publication updates search badges and reconnect refreshes missed changes', async ({
  page,
}) => {
  await signedIn(page);
  await findNewMusic(page);
  await page.evaluate(
    ({ ref, id }) =>
      window.testMusicEvent({
        libraryUpdated: { track: { metadataRef: ref, trackId: id } },
      }),
    { ref, id: track.id },
  );
  await expect(
    page.getByRole('checkbox', { name: 'Select New Light' }),
  ).toBeDisabled();
  await expect(page.locator('.discovery-track')).toContainText('In library');
  await page.reload();
  await expect(
    page.getByRole('checkbox', { name: 'Select New Light' }),
  ).toBeEnabled();
  await page.route('**/wavelength.v1.IngestionService/LookupImports', (route) =>
    route.fulfill({
      json: { tracks: [{ metadataRef: ref, trackId: track.id }] },
    }),
  );
  await page.evaluate(() => window.testEndMusicStream());
  await expect(
    page.getByRole('checkbox', { name: 'Select New Light' }),
  ).toBeDisabled();
});

test('streamed job progress updates without polling and completed songs link to the library', async ({
  page,
}) => {
  await signedIn(page);
  const pending = {
    ...importedJob,
    state: 'running',
    items: [{ ...importedJob.items[0], state: 'downloading', trackId: '' }],
  };
  let reads = 0;
  await page.route('**/wavelength.v1.IngestionService/ListImports', (route) => {
    reads++;
    return route.fulfill({ json: { imports: [pending], total: 1 } });
  });
  await page.goto('/#imports');
  await expect(
    page.getByRole('heading', { name: 'Download progress' }),
  ).toBeVisible();
  const initialReads = reads;
  await page.evaluate(
    (job) => window.testMusicEvent({ importUpdated: job }),
    importedJob,
  );
  await expect(
    page.getByRole('heading', { name: 'Download complete' }),
  ).toBeVisible();
  await page.waitForTimeout(2200);
  expect(reads).toBe(initialReads);
  await expect(
    page.getByRole('link', { name: 'Open New Light in library' }),
  ).toHaveAttribute('href', '#album/album-1');
  await page.locator('.track-link').click();
  await expect(
    page.getByRole('heading', { name: 'Small Hours', exact: true }),
  ).toBeVisible();
});

test('timed lyrics follow playback and allow manual browsing before resuming', async ({
  page,
}, info) => {
  await page.emulateMedia({ reducedMotion: 'reduce', colorScheme: 'dark' });
  await signedIn(page);
  await page.route('**/wavelength.v1.LibraryService/GetLyrics', (route) =>
    route.fulfill({
      json: {
        lyrics: Array.from(
          { length: 60 },
          (_, index) =>
            `[00:${(index * 0.04).toFixed(2)}]Lyric line ${index + 1}`,
        ).join('\n'),
      },
    }),
  );
  await page.goto('/');
  await page.getByRole('button', { name: 'Play First Light' }).click();
  await page.getByRole('button', { name: 'Show lyrics', exact: true }).click();
  await expect
    .poll(() =>
      page
        .locator('audio')
        .evaluate((audio: HTMLAudioElement) => audio.readyState),
    )
    .toBeGreaterThan(0);
  const lyrics = page.getByRole('complementary', { name: 'Lyrics' });
  await expect(
    lyrics.getByRole('button', { name: 'Following lyrics' }),
  ).toHaveAttribute('aria-pressed', 'true');
  await page.locator('audio').evaluate((audio: HTMLAudioElement) => {
    audio.pause();
    audio.currentTime = 2;
    audio.dispatchEvent(new Event('timeupdate'));
  });
  await expect(lyrics.locator('[aria-current="true"]')).toHaveText(
    'Lyric line 51',
  );
  const scroll = lyrics.locator('.lyrics-scroll');
  await expect
    .poll(() => scroll.evaluate((element) => element.scrollTop))
    .toBeGreaterThan(100);
  await scroll.dispatchEvent('wheel', { deltaY: -200 });
  await expect(
    lyrics.getByRole('button', { name: 'Follow lyrics', exact: true }),
  ).toHaveAttribute('aria-pressed', 'false');
  await scroll.evaluate((element) => (element.scrollTop = 0));
  await page.locator('audio').evaluate((audio: HTMLAudioElement) => {
    audio.currentTime = 2.2;
    audio.dispatchEvent(new Event('timeupdate'));
  });
  await expect(lyrics.locator('[aria-current="true"]')).toHaveText(
    'Lyric line 56',
  );
  await expect
    .poll(() => scroll.evaluate((element) => element.scrollTop))
    .toBe(0);
  await lyrics
    .getByRole('button', { name: 'Follow lyrics', exact: true })
    .click();
  await expect
    .poll(() => scroll.evaluate((element) => element.scrollTop))
    .toBeGreaterThan(100);
  await page.screenshot({ path: info.outputPath('lyrics-dark.png') });
});

test('search summaries distinguish a partially saved result set from fully in library', async ({
  page,
}) => {
  await signedIn(page, true);
  const another = {
    ...external,
    ref: { provider: 'itunes', id: '124' },
    title: 'Another Light',
  };
  await page.route('**/wavelength.v1.DiscoveryService/Search', (route) =>
    route.fulfill({ json: { tracks: [external, another] } }),
  );
  await findNewMusic(page);
  await expect(page.locator('.library-summary')).toHaveText(
    '1 of 2 songs in library',
  );
  await page.evaluate(
    (ref) =>
      window.testMusicEvent({
        libraryUpdated: { track: { metadataRef: ref, trackId: 'track-2' } },
      }),
    another.ref,
  );
  await expect(page.locator('.library-summary')).toContainText(
    'Fully in library',
  );
  await page.keyboard.press('Control+k');
  const palette = page.getByRole('dialog', { name: 'Search music' });
  await palette.getByRole('combobox').fill('The Morning');
  await palette.getByRole('button', { name: 'Full search' }).click();
  await expect(palette.locator('.library-summary')).toContainText(
    'Fully in library',
  );
});

test('Cmd/Ctrl+K can open the full Discover search with its query', async ({
  page,
}) => {
  await signedIn(page);
  await page.goto('/');
  await page.keyboard.press('Control+k');
  const palette = page.getByRole('dialog', { name: 'Search music' });
  await palette.getByRole('combobox').fill('The Morning');
  await palette.getByRole('option', { name: /Search in Discover/ }).click();
  await expect(palette).not.toBeVisible();
  await expect(
    page.getByRole('textbox', { name: 'Search for new music' }),
  ).toHaveValue('The Morning');
  await expect(
    page.getByRole('checkbox', { name: 'Select New Light' }),
  ).toBeVisible();
  await expect(page).toHaveURL(/#discover\?q=The\+Morning&category=all$/);
});

test('download history and job details scroll independently without moving the page', async ({
  page,
}, info) => {
  await signedIn(page);
  const manyItems = Array.from({ length: 40 }, (_, index) => ({
    ...importedJob.items[0],
    state: 'needs_selection',
    error:
      'choose a recording with find_audio_sources, then retry this item with its source reference',
    metadata: { ...external, title: `Song ${index + 1}` },
  }));
  const jobs = Array.from({ length: 20 }, (_, index) => ({
    ...importedJob,
    id: `import-${index + 1}`,
    state: 'needs_selection',
    items: manyItems,
  }));
  await page.route('**/wavelength.v1.IngestionService/ListImports', (route) =>
    route.fulfill({ json: { imports: jobs, total: 20 } }),
  );
  await page.goto('/#imports');
  await expect(
    page.getByRole('heading', { name: 'Choose a recording' }),
  ).toBeVisible();
  await expect(page.locator('.job-detail')).not.toContainText(
    'find_audio_sources',
  );
  for (const size of [
    { width: 1440, height: 900 },
    { width: 390, height: 844 },
  ]) {
    await page.setViewportSize(size);
    if (
      size.width < 760 &&
      (await page.getByRole('button', { name: 'Hide sidebar' }).isVisible())
    )
      await page.getByRole('button', { name: 'Hide sidebar' }).click();
    const list = page.locator('.job-list');
    const detail = page.locator('.job-detail');
    await expect
      .poll(() =>
        detail.evaluate(
          (element) => element.scrollHeight > element.clientHeight,
        ),
      )
      .toBe(true);
    await expect
      .poll(() =>
        list.evaluate((element) => element.scrollHeight > element.clientHeight),
      )
      .toBe(true);
    await list.evaluate((element) => (element.scrollTop = 160));
    await detail.evaluate((element) => (element.scrollTop = 300));
    expect(await page.evaluate(() => window.scrollY)).toBe(0);
    expect(
      await page.evaluate(() => document.documentElement.scrollHeight),
    ).toBeLessThanOrEqual(size.height);
    expect(await list.evaluate((element) => element.scrollTop)).toBeGreaterThan(
      0,
    );
    expect(
      await detail.evaluate((element) => element.scrollTop),
    ).toBeGreaterThan(0);
    await page.screenshot({
      path: info.outputPath(`downloads-${size.width}.png`),
    });
  }
});

test('album search checks every song and becomes playable when the last one arrives', async ({
  page,
}, info) => {
  await signedIn(page);
  const second = {
    ...external,
    ref: { provider: 'itunes', id: '124' },
    title: 'Last Light',
  };
  await page.route('**/wavelength.v1.DiscoveryService/GetReleases', (route) =>
    route.fulfill({
      json: {
        releases: [
          {
            ref: { provider: 'itunes', id: '789' },
            title: 'Next Chapter',
            artist: 'The Morning',
            artistRef: { provider: 'itunes', id: '456' },
            tracks: [external, second],
          },
        ],
      },
    }),
  );
  await page.route('**/wavelength.v1.IngestionService/LookupImports', (route) =>
    route.fulfill({
      json: { tracks: [{ metadataRef: ref, trackId: track.id }] },
    }),
  );
  await findNewMusic(page);
  const card = page.locator('.external-release');
  await expect(card).toContainText('1 of 2 songs in library');
  await card.hover();
  const request = page.waitForRequest(
    '**/wavelength.v1.IngestionService/CreateImport',
  );
  await card
    .getByRole('button', { name: 'Download album Next Chapter' })
    .click();
  expect((await request).postDataJSON().items).toEqual([
    { metadataRef: second.ref },
  ]);
  await page.evaluate(
    (metadataRef) =>
      window.testMusicEvent({
        libraryUpdated: { track: { metadataRef, trackId: 'track-2' } },
      }),
    second.ref,
  );
  await expect(card).toContainText('Fully in library');
  await page.route('**/wavelength.v1.LibraryService/GetTrack', (route) =>
    route.fulfill({ json: { track } }),
  );
  await card.getByRole('button', { name: 'Play album Next Chapter' }).click();
  await expect(page.locator('.now-playing')).toContainText('First Light');
  await page.screenshot({ path: info.outputPath('owned-album-search.png') });
  await page.reload();
  await expect(page.locator('.external-release')).toContainText(
    '1 of 2 songs in library',
  );
});

test('global search shows album ownership before opening the album', async ({
  page,
}) => {
  await signedIn(page, true);
  await page.goto('/');
  await page.keyboard.press('Control+k');
  const dialog = page.getByRole('dialog', { name: 'Search music' });
  await dialog.getByRole('combobox').fill('The Morning');
  await dialog.getByRole('button', { name: 'Full search' }).click();
  await expect(
    dialog.getByRole('option', { name: /Next Chapter.*Fully in library/ }),
  ).toBeVisible();
  await dialog.getByRole('button', { name: 'Play Next Chapter' }).click();
  await expect(page.locator('.now-playing')).toContainText('First Light');
});

test('direct download queues automatically and keeps the search in place', async ({
  page,
}) => {
  await signedIn(page);
  await findNewMusic(page);
  const request = page.waitForRequest(
    '**/wavelength.v1.IngestionService/CreateImport',
  );
  await page
    .locator('.discovery-track')
    .getByRole('button', { name: 'Download New Light', exact: true })
    .last()
    .click();
  expect((await request).postDataJSON()).toMatchObject({
    requestId: expect.any(String),
    items: [{ metadataRef: ref }],
  });
  await expect(page).toHaveURL(/#discover\?/);
  await expect(page.getByRole('dialog')).toHaveCount(0);
  await expect(page.locator('.discovery-track')).toContainText('Queued');
});

test('saved songs can queue an explicit replacement through their options menu', async ({
  page,
}) => {
  await signedIn(page, true);
  await page.goto('/');
  await page
    .getByRole('button', { name: 'More options for First Light' })
    .click();
  const lookup = page.waitForRequest(
    '**/wavelength.v1.IngestionService/LookupImports',
  );
  await page
    .getByRole('button', { name: 'Replace audio', exact: true })
    .click();
  expect((await lookup).postDataJSON()).toEqual({ trackIds: [track.id] });
  const picker = page.getByRole('dialog', {
    name: 'Choose a recording for First Light',
  });
  await expect(
    picker.getByRole('link', { name: /on YouTube/ }),
  ).toHaveAttribute('href', 'https://www.youtube.com/watch?v=BaW_jenozKc');
  const request = page.waitForRequest(
    '**/wavelength.v1.IngestionService/CreateImport',
  );
  await picker.getByRole('button', { name: /98.*New Light/ }).click();
  expect((await request).postDataJSON()).toMatchObject({
    items: [
      {
        metadataRef: ref,
        sourceRef: { provider: 'youtube', id: 'BaW_jenozKc' },
        replaceTrackId: track.id,
      },
    ],
  });
  await expect(page).toHaveURL(/#imports\/import-1$/);
});

test('quick download retries reuse the request ID after a network failure', async ({
  page,
}) => {
  await signedIn(page);
  let attempts = 0;
  const keys: string[] = [];
  await page.route(
    '**/wavelength.v1.IngestionService/CreateImport',
    (route) => {
      keys.push(route.request().postDataJSON().requestId);
      attempts++;
      return attempts === 1
        ? route.fulfill({
            status: 503,
            json: { code: 'unavailable', message: 'Please try again' },
          })
        : route.fulfill({ json: importedJob });
    },
  );
  await findNewMusic(page);
  const download = page
    .locator('.discovery-track')
    .getByRole('button', { name: 'Download New Light', exact: true })
    .last();
  await download.click();
  await expect(
    page.getByText('Please try again', { exact: true }),
  ).toBeVisible();
  await download.click();
  await expect(page.locator('.discovery-track')).toContainText('Queued');
  expect(keys).toHaveLength(2);
  expect(keys[0]).toBe(keys[1]);
});

for (const partial of [false, true]) {
  test(`a download awaiting selection can be cancelled${partial ? ' while keeping saved songs' : ''}`, async ({
    page,
  }) => {
    await signedIn(page);
    const pending = {
      ...importedJob.items[0],
      state: 'needs_selection',
      trackId: '',
      metadata: { ...external, title: 'Waiting Song' },
    };
    let job = {
      ...importedJob,
      state: 'needs_selection',
      items: partial ? [importedJob.items[0], pending] : [pending],
    };
    await page.route('**/wavelength.v1.IngestionService/*', (route) => {
      const method = route.request().url().split('/').pop();
      if (method === 'CancelImport')
        job = {
          ...job,
          state: 'cancelled',
          items: job.items.map((item) =>
            item.state === 'completed' ? item : { ...item, state: 'cancelled' },
          ),
        };
      return route.fulfill({
        json: method === 'ListImports' ? { imports: [job], total: 1 } : job,
      });
    });
    await page.goto('/#imports');
    await expect(
      page.getByRole('heading', { name: 'Choose a recording' }),
    ).toBeVisible();
    const request = page.waitForRequest(
      '**/wavelength.v1.IngestionService/CancelImport',
    );
    await page
      .getByRole('button', {
        name: partial ? 'Cancel remaining' : 'Cancel download',
        exact: true,
      })
      .click();
    expect((await request).postDataJSON()).toEqual({ id: importedJob.id });
    await expect(page.locator('.job-card .status')).toHaveText(/^cancelled$/i);
    await expect(
      page.getByRole('button', { name: /Cancel (remaining|download)/ }),
    ).toHaveCount(0);
    if (partial) {
      await expect(
        page.getByRole('button', { name: 'Play downloaded' }),
      ).toBeVisible();
      await expect(page.locator('.track-link')).toContainText(external.title);
    }
    await page.reload();
    await expect(page.locator('.job-card .status')).toHaveText(/^cancelled$/i);
  });
}

test('saved albums reuse search metadata, have a normal Play action and link their artist', async ({
  page,
}) => {
  await signedIn(page, true);
  const reads: string[] = [];
  page.on('request', (request) => {
    if (
      ['/GetRelease', '/LookupImports', '/GetArtist'].some((method) =>
        request.url().endsWith(method),
      )
    )
      reads.push(request.url().split('/').pop()!);
  });
  await findNewMusic(page);
  await expect(page.locator('.external-release')).toContainText(
    'Fully in library',
  );
  const lookups = reads.filter((method) => method === 'LookupImports').length;
  await page
    .locator('.external-release')
    .getByRole('link', { name: 'Next Chapter', exact: true })
    .click();
  const header = page.locator('.entity-header');
  await expect(
    header.getByRole('button', { name: 'Play', exact: true }),
  ).toBeVisible();
  await expect(header).not.toContainText('Select remaining songs');
  await expect(header).not.toContainText('Play saved songs');
  expect(reads.filter((method) => method === 'GetRelease')).toHaveLength(0);
  expect(reads.filter((method) => method === 'LookupImports')).toHaveLength(
    lookups,
  );
  await header.getByRole('button', { name: 'Play', exact: true }).click();
  await expect(page.locator('.now-playing')).toContainText(track.title);
  await header.getByRole('link', { name: 'The Morning' }).click();
  await expect(page).toHaveURL(/#discover\/artist.*id=456/);
  await expect(
    page.getByRole('heading', { name: 'The Morning' }),
  ).toBeVisible();
  await page
    .getByRole('link', { name: 'Discover', exact: true })
    .last()
    .click();
  await page.locator('.artist-chip').filter({ hasText: 'The Morning' }).click();
  await expect(
    page.getByRole('heading', { name: 'The Morning' }),
  ).toBeVisible();
  expect(reads.filter((method) => method === 'GetArtist')).toHaveLength(1);
});

test('large artist discographies check one visible batch instead of every album', async ({
  page,
}) => {
  await signedIn(page);
  const albums = Array.from({ length: 60 }, (_, index) => ({
    ref: { provider: 'itunes', id: String(1000 + index) },
    title: `Album ${index + 1}`,
    artist: 'The Morning',
  }));
  const batches: string[][] = [];
  await page.route('**/wavelength.v1.DiscoveryService/GetArtist', (route) =>
    route.fulfill({
      json: {
        artist: {
          name: 'The Morning',
          ref: { provider: 'itunes', id: '456' },
          releases: albums,
        },
      },
    }),
  );
  await page.route('**/wavelength.v1.DiscoveryService/GetReleases', (route) => {
    const ids = route
      .request()
      .postDataJSON()
      .refs.map((ref: { id: string }) => ref.id);
    batches.push(ids);
    return route.fulfill({
      json: {
        releases: albums
          .filter((album) => ids.includes(album.ref.id))
          .map((album) => ({
            ...album,
            tracks: [
              {
                ...external,
                ref: { provider: 'itunes', id: `${album.ref.id}1` },
              },
            ],
          })),
      },
    });
  });
  await page.goto('/#discover/artist?provider=itunes&id=456');
  await expect(page.locator('.external-release')).toHaveCount(12);
  const more = page.getByRole('button', { name: 'Show more albums' });
  await expect(more).toBeEnabled();
  expect(batches).toEqual([albums.slice(0, 12).map((album) => album.ref.id)]);
  await more.click();
  await expect(page.locator('.external-release')).toHaveCount(24);
  await expect(more).toBeEnabled();
  expect(batches[1]).toEqual(albums.slice(12, 24).map((album) => album.ref.id));
});

test('track hover actions cover the artwork and keep contrast in both themes', async ({
  page,
}, info) => {
  await signedIn(page, true);
  await page.emulateMedia({ reducedMotion: 'reduce', colorScheme: 'light' });
  await findNewMusic(page);
  const artwork = page.locator('.track-artwork');
  const button = artwork.getByRole('button', { name: 'Play New Light' });
  for (const theme of ['light', 'dark']) {
    if (theme === 'dark')
      await page.getByRole('button', { name: 'Toggle color theme' }).click();
    await button.hover();
    const area = await artwork.boundingBox();
    const overlay = await button.boundingBox();
    expect(overlay).toEqual(area);
    const colors = await button.evaluate((element) => ({
      background: getComputedStyle(element).backgroundColor,
      color: getComputedStyle(element).color,
    }));
    expect(colors.color).toBe('rgb(255, 255, 255)');
    await expect
      .poll(() =>
        button.evaluate((element) => getComputedStyle(element).backgroundColor),
      )
      .toBe('rgba(22, 23, 28, 0.91)');
    await page.screenshot({
      path: info.outputPath(`track-hover-${theme}.png`),
    });
  }
});

test('playlist covers use one image, two halves, or four cells with a blank fourth for three songs', async ({
  page,
}, info) => {
  await signedIn(page);
  const colors = ['#c0a887', '#697d69', '#747c9c', '#ae8790'];
  await page.route('**/media/tracks/*/artwork', (route) => {
    const index =
      Number(
        new URL(route.request().url()).pathname.split('/')[3].split('-')[1],
      ) - 1;
    return route.fulfill({
      contentType: 'image/svg+xml',
      body: `<svg xmlns="http://www.w3.org/2000/svg" width="100" height="100"><rect width="100" height="100" fill="${colors[index]}"/></svg>`,
    });
  });
  const lists = Array.from({ length: 5 }, (_, count) => ({
    id: `playlist-${count}`,
    name: `Playlist ${count}`,
    trackIds: Array.from({ length: count }, (_, index) => `track-${index + 1}`),
  }));
  await page.route('**/wavelength.v1.UserDataService/ListPlaylists', (route) =>
    route.fulfill({ json: { playlists: lists, total: lists.length } }),
  );
  await page.goto('/#playlists');
  for (let count = 0; count <= 4; count++) {
    const card = page.getByRole('button', {
      name: new RegExp(`Playlist ${count} ${count} songs?`),
    });
    const mosaic = card.locator('.playlist-cover');
    await expect(mosaic.locator('img')).toHaveCount(count);
    if (count === 2) await expect(mosaic).toHaveClass(/split/);
    if (count >= 3) await expect(mosaic).toHaveClass(/mosaic/);
    if (count === 3) await expect(mosaic.locator('.empty-tile')).toHaveCount(1);
    const images = mosaic.locator('img');
    for (let index = 0; index < count; index++)
      await expect(images.nth(index)).toHaveAttribute(
        'src',
        `/media/tracks/track-${index + 1}/artwork`,
      );
  }
  await page.screenshot({ path: info.outputPath('playlist-covers.png') });
});

test('switching download jobs preserves history scroll without reloading the page', async ({
  page,
}) => {
  await signedIn(page);
  const jobs = Array.from({ length: 20 }, (_, index) => ({
    ...importedJob,
    id: `job-${index}`,
    items: [
      {
        ...importedJob.items[0],
        metadata: { ...external, title: `Saved song ${index}` },
      },
    ],
  }));
  let lists = 0;
  let details = 0;
  await page.route('**/wavelength.v1.IngestionService/*', (route) => {
    const method = route.request().url().split('/').pop();
    if (method === 'ListImports') lists++;
    if (method === 'GetImport') details++;
    return route.fulfill({
      json: method === 'ListImports' ? { imports: jobs, total: 20 } : jobs[0],
    });
  });
  await page.goto('/#imports');
  await expect(page.locator('.job-detail')).toContainText('Saved song 0');
  const before = lists;
  const list = page.locator('.job-list');
  await list.evaluate((element) => (element.scrollTop = 650));
  const position = await list.evaluate((element) => element.scrollTop);
  await list.getByRole('link', { name: /Saved song 9 / }).click();
  await expect(page.locator('.job-detail')).toContainText('Saved song 9');
  expect(await list.evaluate((element) => element.scrollTop)).toBe(position);
  await expect(page.getByText('Loading downloads…')).toHaveCount(0);
  expect(lists).toBe(before);
  expect(details).toBe(0);
});

test('opening lyrics immediately centers the current line while playback is paused', async ({
  page,
}) => {
  await signedIn(page);
  await page.route('**/wavelength.v1.LibraryService/GetLyrics', (route) =>
    route.fulfill({
      json: {
        lyrics: Array.from(
          { length: 60 },
          (_, i) => `[00:${(i * 0.04).toFixed(2)}]Lyric line ${i + 1}`,
        ).join('\n'),
      },
    }),
  );
  await page.goto('/');
  await page
    .getByRole('button', { name: 'Play First Light', exact: true })
    .click();
  await expect
    .poll(() =>
      page
        .locator('audio')
        .evaluate((audio: HTMLAudioElement) => audio.readyState),
    )
    .toBeGreaterThan(0);
  await page.locator('audio').evaluate((audio: HTMLAudioElement) => {
    audio.pause();
    audio.currentTime = 2;
    audio.dispatchEvent(new Event('timeupdate'));
  });
  for (let attempt = 0; attempt < 2; attempt++) {
    await page
      .getByRole('button', { name: 'Show lyrics', exact: true })
      .click();
    const lyrics = page.getByRole('complementary', {
      name: 'Lyrics',
      exact: true,
    });
    await expect(lyrics.locator('[aria-current="true"]')).toHaveText(
      'Lyric line 51',
    );
    await expect
      .poll(
        () =>
          lyrics
            .locator('.lyrics-scroll')
            .evaluate((element) => element.scrollTop),
        { timeout: 1500 },
      )
      .toBeGreaterThan(100);
    await lyrics
      .getByRole('button', { name: 'Close lyrics', exact: true })
      .click();
  }
});

test('background library publications preserve rows, menus and scroll while coalescing updates', async ({
  page,
}) => {
  await signedIn(page);
  let rows = Array.from({ length: 40 }, (_, i) => ({
    ...track,
    id: `saved-${i}`,
    title: `Saved song ${i}`,
    artist: 'The Morning',
  }));
  let calls = 0;
  let blocked: (() => void) | undefined;
  await page.route(
    '**/wavelength.v1.LibraryService/ListTracks',
    async (route) => {
      calls++;
      if (blocked) await new Promise<void>((resolve) => (blocked = resolve));
      await route.fulfill({ json: { tracks: rows, total: rows.length } });
    },
  );
  await page.goto('/');
  await expect(page.locator('.track-row[data-track-id]')).toHaveCount(40);
  // Wait for the initial stream snapshot refresh before testing a publication burst.
  await expect.poll(() => calls).toBeGreaterThanOrEqual(2);
  await page.locator('[data-track-id="saved-15"]').scrollIntoViewIfNeeded();
  const menu = page.getByRole('button', {
    name: 'More options for Saved song 15',
  });
  await menu.click();
  await page.evaluate(() => {
    const row = document.querySelector('[data-track-id="saved-15"]')!;
    (window as any).retainedRow = row;
    (window as any).removedRows = [];
    (window as any).newAnimations = [];
    const animate = Element.prototype.animate;
    Element.prototype.animate = function (
      ...args: Parameters<Element['animate']>
    ) {
      (window as any).newAnimations.push((this as HTMLElement).dataset.trackId);
      return animate.apply(this, args);
    };
    new MutationObserver((changes) => {
      for (const change of changes)
        for (const node of change.removedNodes)
          if (node === row || node.contains(row))
            (window as any).removedRows.push(true);
    }).observe(document.querySelector('.content')!, {
      childList: true,
      subtree: true,
    });
  });
  const before = calls;
  blocked = () => {};
  rows = [
    ...rows.slice(0, 16),
    { ...track, id: 'fresh-song', title: 'Fresh song' },
    ...rows.slice(16),
  ];
  await page.evaluate(() => {
    for (let i = 0; i < 12; i++)
      window.testMusicEvent({
        libraryUpdated: { track: { trackId: `import-${i}` } },
      });
  });
  await expect.poll(() => calls).toBe(before + 1);
  await expect(page.getByText('Loading library…', { exact: true })).toHaveCount(
    0,
  );
  await expect(menu).toHaveAttribute('aria-expanded', 'true');
  await page.evaluate(() =>
    window.testMusicEvent({
      libraryUpdated: { track: { trackId: 'another-import' } },
    }),
  );
  const release = blocked;
  blocked = undefined;
  release!();
  await expect(
    page.getByRole('button', { name: 'Fresh song', exact: true }),
  ).toBeVisible();
  await expect
    .poll(() => page.evaluate(() => (window as any).newAnimations))
    .toContain('fresh-song');
  expect(
    await page.evaluate(
      () =>
        document.querySelector('[data-track-id="saved-15"]') ===
        (window as any).retainedRow,
    ),
  ).toBe(true);
  expect(await page.evaluate(() => (window as any).removedRows)).toEqual([]);
  await expect(menu).toHaveAttribute('aria-expanded', 'true');
  await expect.poll(() => calls).toBe(before + 2);
  expect(await page.evaluate(() => window.scrollY)).toBeGreaterThan(200);
});

test('share expiry uses a styled keyboard menu and defaults to 30 days in both themes', async ({
  page,
}, info) => {
  await signedIn(page);
  let body: any;
  await page.route(
    '**/wavelength.v1.SharingService/CreateShare',
    async (route) => {
      body = route.request().postDataJSON();
      await route.fulfill({
        json: {
          url: 'https://music.example/s/public-token',
          link: {
            id: 'share-1',
            kind: 'share',
            name: track.title,
            expiresAt: new Date(Date.now() + 30 * 86400000).toISOString(),
          },
        },
      });
    },
  );
  await page.goto('/');
  await page
    .getByRole('button', { name: 'More options for First Light' })
    .click();
  await expect(
    page.getByRole('button', { name: 'Playback link', exact: true }),
  ).toHaveCount(0);
  await page.getByRole('button', { name: 'Share song', exact: true }).click();
  const dialog = page.getByRole('dialog', { name: 'Share music' });
  const expiry = dialog.getByRole('combobox', { name: 'Share expiry' });
  await expect(expiry).toHaveText('In 30 days');
  expect(await dialog.locator('select').count()).toBe(0);
  for (const theme of ['light', 'dark']) {
    await page.evaluate(
      (theme) => (document.documentElement.dataset.theme = theme),
      theme,
    );
    await expiry.click();
    await expect(
      page.getByRole('option', { name: 'In 30 days', exact: true }),
    ).toHaveAttribute('aria-selected', 'true');
    await page.screenshot({
      path: info.outputPath(`share-expiry-${theme}.png`),
    });
    await expiry.press('Escape');
    await expect(dialog).toBeVisible();
    await expect(expiry).toBeFocused();
  }
  await expiry.press('Home');
  await expiry.press('Enter');
  await expect(expiry).toHaveText('In 1 day');
  await expiry.click();
  await page.getByRole('option', { name: 'In 30 days', exact: true }).click();
  await dialog
    .getByRole('button', { name: 'Create link', exact: true })
    .click();
  await expect(
    dialog.getByRole('textbox', { name: 'Created link' }),
  ).not.toBeEmpty();
  expect(new Date(body.expiresAt).getTime() - Date.now()).toBeGreaterThan(
    29 * 86400000,
  );
});

test('playlist menus fit beside duration and song credits navigate to their entities', async ({
  page,
}) => {
  await signedIn(page);
  await page.route('**/wavelength.v1.UserDataService/GetPlaylist', (route) =>
    route.fulfill({
      json: {
        playlist: {
          id: 'playlist-1',
          name: 'Downloads mix',
          trackIds: [track.id],
        },
      },
    }),
  );
  await page.goto('/#playlists');
  await page
    .getByRole('button', { name: 'Downloads mix', exact: false })
    .first()
    .click();
  const row = page.locator('.track-row[data-track-id]').first();
  const menu = row.getByRole('button', {
    name: 'More options for First Light',
  });
  const duration = row.locator('.track-duration');
  for (const width of [1280, 390]) {
    await page.setViewportSize({ width, height: 800 });
    if (width === 390)
      await page.getByRole('button', { name: 'Hide sidebar' }).click();
    const menuBox = await menu.boundingBox();
    const durationBox = await duration.boundingBox();
    expect(menuBox!.x).toBeGreaterThanOrEqual(
      durationBox!.x + durationBox!.width,
    );
    expect(menuBox!.x + menuBox!.width).toBeLessThanOrEqual(width);
    await menu.click();
    await expect(
      row.getByRole('button', { name: 'Share song', exact: true }),
    ).toBeVisible();
    await menu.click();
  }
  await page.setViewportSize({ width: 1280, height: 800 });
  await expect(
    row.getByRole('link', { name: track.artist, exact: true }),
  ).toHaveAttribute('href', '#artist/artist-1');
  await expect(
    row.getByRole('link', { name: track.album, exact: true }).first(),
  ).toHaveAttribute('href', '#album/album-1');
  await row.getByRole('link', { name: track.artist, exact: true }).click();
  await expect(page).toHaveURL(/#artist\/artist-1$/);
});

test('Discover song artist and album links retain the current search context', async ({
  page,
}) => {
  await signedIn(page);
  await findNewMusic(page);
  const credits = page.locator('.discovery-track .song-credits').first();
  await expect(
    credits.getByRole('link', { name: 'The Morning', exact: true }),
  ).toHaveAttribute('href', /#discover\/artist\?.*q=The\+Morning.*id=789/);
  await expect(
    credits.getByRole('link', { name: 'Next Chapter', exact: true }),
  ).toHaveAttribute('href', /#discover\/release\?.*id=456/);
  await credits.getByRole('link', { name: 'The Morning', exact: true }).click();
  await expect(
    page.getByRole('heading', { name: 'The Morning', exact: true }),
  ).toBeVisible();
  await page
    .getByRole('link', { name: 'Discover', exact: true })
    .last()
    .click();
  await expect(
    page.getByRole('textbox', { name: 'Search for new music' }),
  ).toHaveValue('The Morning');
});

test('playback reports listening automatically without counting pauses or seek jumps', async ({
  page,
}) => {
  await signedIn(page);
  const second = { ...track, id: 'track-2', title: 'Second Light' };
  await page.route('**/wavelength.v1.LibraryService/ListTracks', (route) =>
    route.fulfill({ json: { tracks: [track, second], total: 2 } }),
  );
  const events: { method: string; body: Record<string, string | boolean> }[] =
    [];
  await page.route('**/wavelength.v1.ListeningService/*', async (route) => {
    const body = route.request().postDataJSON();
    const method = new URL(route.request().url()).pathname.split('/').pop()!;
    events.push({ method, body });
    await route.fulfill({ json: { id: body.requestId || body.sessionId } });
  });
  await page.goto('/');
  await page
    .getByRole('button', { name: 'Play First Light', exact: true })
    .click();
  await expect
    .poll(
      () => events.filter((e) => e.method === 'StartListeningSession').length,
    )
    .toBe(1);
  const id = events.find((e) => e.method === 'StartListeningSession')!.body
    .requestId;
  expect(events[0].body.origin).toBe('direct');
  await page.waitForTimeout(650);
  await page.getByRole('button', { name: 'Pause', exact: true }).click();
  await expect
    .poll(() =>
      events.some(
        (e) => e.method === 'ReportListeningProgress' && !e.body.playing,
      ),
    )
    .toBe(true);
  const paused = events
    .filter((e) => e.method === 'ReportListeningProgress' && !e.body.playing)
    .at(-1)!;
  expect(Number(paused.body.listenedMs)).toBeGreaterThan(350);
  expect(Number(paused.body.listenedMs)).toBeLessThan(1800);
  await page.waitForTimeout(350);
  await page.locator('audio').evaluate((audio: HTMLAudioElement) => {
    audio.currentTime = 2.5;
    audio.dispatchEvent(new Event('seeking'));
    audio.dispatchEvent(new Event('seeked'));
  });
  await page.getByRole('button', { name: 'Play', exact: true }).click();
  await expect
    .poll(
      () => events.filter((e) => e.method === 'StartListeningSession').length,
    )
    .toBe(2);
  const ended = events.find(
    (e) => e.method === 'FinishListeningSession' && e.body.sessionId === id,
  )!;
  expect(ended.body.outcome).toBe('completed');
  expect(Number(ended.body.listenedMs)).toBeGreaterThan(
    Number(paused.body.listenedMs),
  );
  expect(Number(ended.body.listenedMs)).toBeLessThan(
    Number(paused.body.listenedMs) + 1000,
  );
  const queued = events.filter((e) => e.method === 'StartListeningSession')[1];
  expect(queued.body.origin).toBe('queue');
  expect(queued.body.trackId).toBe('track-2');
  await page
    .getByRole('button', { name: 'Play First Light', exact: true })
    .click();
  await expect
    .poll(() =>
      events.some(
        (e) =>
          e.method === 'FinishListeningSession' &&
          e.body.sessionId === queued.body.requestId &&
          e.body.outcome === 'skipped',
      ),
    )
    .toBe(true);
  expect(
    events.filter(
      (e) => e.method === 'StartListeningSession' && e.body.requestId === id,
    ),
  ).toHaveLength(1);
});

test('restored playback begins a session only when resumed and retries a failed start with the same ID', async ({
  page,
}) => {
  await signedIn(page);
  await page.route('**/wavelength.v1.UserDataService/GetQueue', (route) =>
    route.fulfill({
      json: {
        queue: {
          trackIds: [track.id],
          currentTrackId: track.id,
          positionMs: '1000',
        },
      },
    }),
  );
  const starts: Record<string, string>[] = [];
  const reports: Record<string, string>[] = [];
  await page.route('**/wavelength.v1.ListeningService/*', async (route) => {
    const body = route.request().postDataJSON();
    if (route.request().url().endsWith('/StartListeningSession')) {
      starts.push(body);
      if (starts.length === 1) {
        await route.abort('failed');
        return;
      }
    } else reports.push(body);
    await route.fulfill({ json: { id: body.requestId || body.sessionId } });
  });
  await page.goto('/');
  await expect(page.locator('.now-playing')).toContainText('First Light');
  expect(starts).toHaveLength(0);
  await page.getByRole('button', { name: 'Play', exact: true }).click();
  await expect.poll(() => starts.length).toBe(1);
  await page.getByRole('button', { name: 'Pause', exact: true }).click();
  await expect.poll(() => starts.length).toBe(2);
  expect(starts[0].origin).toBe('restored');
  expect(starts[0].requestId).toBe(starts[1].requestId);
  await expect.poll(() => reports.length).toBeGreaterThan(0);
});

test('deleting a local song requires confirmation and refreshes the shared library', async ({
  page,
}) => {
  await signedIn(page);
  let deleted = false;
  let calls = 0;
  await page.route('**/wavelength.v1.LibraryService/ListTracks', (route) =>
    route.fulfill({
      json: { tracks: deleted ? [] : [track], total: deleted ? 0 : 1 },
    }),
  );
  await page.route(
    '**/wavelength.v1.LibraryService/DeleteTrack',
    async (route) => {
      calls++;
      expect(route.request().postDataJSON()).toEqual({
        id: track.id,
        confirm: true,
      });
      expect(route.request().headers()['x-csrf-token']).toBe('test-csrf');
      deleted = true;
      await route.fulfill({ json: {} });
      await page.evaluate(
        (id) =>
          window.testMusicEvent({ libraryUpdated: { deletedTrackId: id } }),
        track.id,
      );
    },
  );
  await page.goto('/');
  const row = page.locator(`[data-track-id="${track.id}"]`);
  await row
    .getByRole('button', { name: `More options for ${track.title}` })
    .click();
  await page
    .getByRole('button', { name: 'Delete from library', exact: true })
    .click();
  const dialog = page.getByRole('dialog', { name: 'Delete song from library' });
  await expect(dialog).toContainText('every listener');
  expect(calls).toBe(0);
  await dialog.getByRole('button', { name: 'Cancel', exact: true }).click();
  expect(calls).toBe(0);
  await expect(row).toBeVisible();
  await row
    .getByRole('button', { name: `More options for ${track.title}` })
    .click();
  await page
    .getByRole('button', { name: 'Delete from library', exact: true })
    .click();
  await dialog
    .getByRole('button', { name: 'Delete song and files', exact: true })
    .click();
  await expect(row).toHaveCount(0);
  expect(calls).toBe(1);
});

for (const location of ['#album/album-1', '#library?track=track-1']) {
  test(`deletion clears a focused view at ${location}`, async ({ page }) => {
    await signedIn(page);
    let deleted = false;
    for (const method of ['GetTrack', 'GetAlbum'])
      await page.route(`**/wavelength.v1.LibraryService/${method}`, (route) =>
        deleted
          ? route.fulfill({
              status: 404,
              json: { code: 'not_found', message: 'Item deleted' },
            })
          : route.fulfill({
              json:
                method === 'GetTrack' ? { track } : { album, tracks: [track] },
            }),
      );
    await page.route(
      '**/wavelength.v1.LibraryService/DeleteTrack',
      async (route) => {
        deleted = true;
        await route.fulfill({ json: {} });
        await page.evaluate(
          (id) =>
            window.testMusicEvent({ libraryUpdated: { deletedTrackId: id } }),
          track.id,
        );
      },
    );
    await page.goto('/' + location);
    const row = page.locator(`[data-track-id="${track.id}"]`);
    await row
      .getByRole('button', { name: `More options for ${track.title}` })
      .click();
    await page
      .getByRole('button', { name: 'Delete from library', exact: true })
      .click();
    await page
      .getByRole('dialog', { name: 'Delete song from library' })
      .getByRole('button', { name: 'Delete song and files', exact: true })
      .click();
    await expect(row).toHaveCount(0);
  });
}

test('play feed is a persistent mode that starts from history and continues in small batches', async ({
  page,
}) => {
  await signedIn(page);
  await page.addInitScript(() => {
    const playing = new WeakSet<HTMLMediaElement>();
    Object.defineProperty(HTMLMediaElement.prototype, 'paused', {
      get() {
        return !playing.has(this);
      },
    });
    HTMLMediaElement.prototype.play = async function () {
      playing.add(this);
      this.dispatchEvent(new Event('play'));
    };
    HTMLMediaElement.prototype.pause = function () {
      if (playing.delete(this)) this.dispatchEvent(new Event('pause'));
    };
  });
  const songs = [
    'History One',
    'History Two',
    'History Three',
    'Next Choice',
    'Another Choice',
  ].map((title, index) => ({ ...track, id: 'history-' + index, title }));
  const requests: Record<string, unknown>[] = [];
  await page.route('**/wavelength.v1.PlayFeedService/GetPlayFeed', (route) => {
    requests.push(route.request().postDataJSON());
    const chosen = requests.length === 1 ? songs.slice(0, 3) : songs.slice(3);
    return route.fulfill({
      json: {
        feedId: 'history-feed',
        items: chosen.map((t) => ({ id: 'item-' + t.id, track: t })),
        nextCursor: 'history-cursor',
        exhausted: requests.length > 1,
      },
    });
  });
  await page.goto('/');
  const homeURL = page.url();
  const toggle = page.getByRole('button', { name: 'Play feed', exact: true });
  await toggle.click();
  await expect(page.getByTestId('play-feed-mode')).toBeVisible();
  await expect(toggle).toHaveAttribute('aria-pressed', 'true');
  expect(page.url()).toBe(homeURL);
  await expect(page.locator('.now-playing strong')).toHaveText('History One');
  await expect(
    page.getByRole('button', { name: 'Pause', exact: true }),
  ).toBeVisible();
  expect(requests).toHaveLength(1);
  expect(requests[0].seedTrackId || '').toBe('');
  expect(requests[0].queuedTrackIds || []).toEqual([]);
  expect(requests[0].pageSize).toBe(3);
  await page
    .getByRole('navigation', { name: 'Main navigation' })
    .getByRole('link', { name: 'Albums', exact: true })
    .click();
  await expect(page.getByTestId('play-feed-mode')).toBeVisible();
  await page.getByRole('button', { name: 'Next track', exact: true }).click();
  await expect.poll(() => requests.length).toBe(2);
  expect(requests[1]).toMatchObject({
    cursor: 'history-cursor',
    seedTrackId: 'history-1',
    pageSize: 2,
  });
  const currentURL = page.url();
  await page
    .getByRole('button', { name: 'Turn off play feed', exact: true })
    .click();
  await expect(page.getByTestId('play-feed-mode')).toHaveCount(0);
  await expect(toggle).toHaveAttribute('aria-pressed', 'false');
  await expect(page.locator('.now-playing strong')).toHaveText('History Two');
  await expect(
    page.getByRole('button', { name: 'Pause', exact: true }),
  ).toBeVisible();
  expect(page.url()).toBe(currentURL);
});

test('feed mode clears old queue on selection, reseeds suggestions and attributes explicit skips', async ({
  page,
}) => {
  await signedIn(page);
  await page.addInitScript(() => {
    const playing = new WeakSet<HTMLMediaElement>();
    Object.defineProperty(HTMLMediaElement.prototype, 'paused', {
      get() {
        return !playing.has(this);
      },
    });
    HTMLMediaElement.prototype.play = async function () {
      playing.add(this);
      this.dispatchEvent(new Event('play'));
    };
    HTMLMediaElement.prototype.pause = function () {
      if (playing.delete(this)) this.dispatchEvent(new Event('pause'));
    };
  });
  const songs = [
    track,
    ...[
      'Old One',
      'Manual Choice',
      'Old Two',
      'Feed One',
      'Feed Two',
      'Feed Three',
    ].map((title, index) => ({ ...track, id: `feed-${index}`, title })),
  ];
  await page.route('**/wavelength.v1.LibraryService/GetTrack', (route) =>
    route.fulfill({
      json: {
        track: songs.find((t) => t.id === route.request().postDataJSON().id),
      },
    }),
  );
  await page.route('**/wavelength.v1.UserDataService/GetQueue', (route) =>
    route.fulfill({
      json: {
        queue: {
          trackIds: [track.id, 'feed-1'],
          currentTrackId: track.id,
          recommendations: [],
          playFeedEnabled: true,
        },
      },
    }),
  );
  const requests: Record<string, unknown>[] = [];
  let chosen = ['feed-3', 'feed-4'];
  await page.route('**/wavelength.v1.PlayFeedService/GetPlayFeed', (route) => {
    requests.push(route.request().postDataJSON());
    return route.fulfill({
      json: {
        feedId: 'feed',
        items: chosen.map((id) => ({
          id: 'item-' + id,
          track: songs.find((t) => t.id === id),
        })),
        nextCursor: 'cursor',
        exhausted: false,
      },
    });
  });
  const listening: { method: string; body: Record<string, unknown> }[] = [];
  await page.route('**/wavelength.v1.ListeningService/*', (route) => {
    const body = route.request().postDataJSON();
    listening.push({ method: route.request().url().split('/').pop()!, body });
    return route.fulfill({ json: { id: body.requestId || body.sessionId } });
  });
  await page.goto('/');
  await page.getByRole('button', { name: 'Show queue' }).click();
  const queue = page.getByRole('complementary', { name: 'Playback queue' });
  await expect(queue.getByText('Recommended', { exact: true })).toHaveCount(2);
  await expect(
    queue.getByRole('button', { name: 'Feed One', exact: true }),
  ).toBeVisible();
  await expect(
    queue.getByRole('button', { name: 'Manual Choice', exact: true }),
  ).toBeVisible();
  await expect(
    queue.getByRole('button', { name: 'Old One', exact: true }),
  ).toHaveCount(0);
  expect(requests[0]).toMatchObject({
    seedTrackId: track.id,
    queuedTrackIds: [track.id, 'feed-1'],
    pageSize: 2,
  });
  chosen = ['feed-5'];
  await queue.getByRole('button', { name: 'Feed One', exact: true }).click();
  await expect
    .poll(
      () =>
        listening.find((e) => e.method === 'StartListeningSession')?.body
          .playFeedItemId,
    )
    .toBe('item-feed-3');
  await expect(
    queue.getByRole('button', { name: 'Feed Three', exact: true }),
  ).toBeVisible();
  await expect(
    queue.getByRole('button', { name: 'Manual Choice', exact: true }),
  ).toHaveCount(0);
  await expect(
    queue.getByRole('button', { name: 'Feed Two', exact: true }),
  ).toHaveCount(0);
  expect(requests.at(-1)).toMatchObject({
    seedTrackId: 'feed-3',
    queuedTrackIds: ['feed-3'],
  });
  expect(requests.at(-1)?.cursor || '').toBe('');
  chosen = ['feed-4'];
  await page.getByRole('button', { name: 'Next track', exact: true }).click();
  await expect
    .poll(
      () =>
        listening.find((e) => e.method === 'FinishListeningSession')?.body
          .changeReason,
    )
    .toBe('next');
  await expect(page.locator('.now-playing strong')).toHaveText('Feed Three');
  await expect
    .poll(() => requests.at(-1))
    .toMatchObject({
      seedTrackId: 'feed-5',
      excludedTrackIds: expect.arrayContaining(['feed-3']),
    });
  await expect(
    queue.getByRole('button', { name: 'Feed Two', exact: true }),
  ).toBeVisible();
  await queue
    .getByRole('button', { name: 'Play feed on', exact: true })
    .click();
  await expect(
    queue.getByRole('button', { name: 'Feed Two', exact: true }),
  ).toHaveCount(0);
  await expect(page.locator('.now-playing strong')).toHaveText('Feed Three');
  await expect(
    queue.getByRole('button', { name: 'Play feed off', exact: true }),
  ).toHaveAttribute('aria-pressed', 'false');
});

test('hands off local library playback once the selected speaker starts', async ({
  page,
}) => {
  await signedIn(page, true);
  await page.route(
    '**/wavelength.v1.DevicePlaybackService/GetDeviceQueue',
    (route) => route.fulfill({ status: 501, json: { code: 'unimplemented' } }),
  );
  const played: unknown[] = [];
  let confirmSpeaker!: () => void;
  const speakerStarted = new Promise<void>((resolve) => {
    confirmSpeaker = resolve;
  });
  await page.route(
    '**/wavelength.v1.DevicePlaybackService/ListPlaybackDevices',
    (route) =>
      route.fulfill({
        json: {
          devices: [
            {
              id: 'bed',
              name: 'Bedroom',
              locationId: 'home',
              locationName: 'Home',
            },
            {
              id: 'desk',
              name: 'Desk',
              locationId: 'office',
              locationName: 'Office',
            },
          ],
        },
      }),
  );
  await page.route(
    '**/wavelength.v1.DevicePlaybackService/PlayOnDevice',
    async (route) => {
      played.push(route.request().postDataJSON());
      await speakerStarted;
      return route.fulfill({
        json: { status: 'playing', sessionId: 'verified-session' },
      });
    },
  );
  await page.goto('/');
  const row = page.locator(`[data-track-id="${track.id}"]`);
  const audio = page.locator('audio');
  await audio.evaluate((element: HTMLAudioElement) => (element.loop = true));
  await row
    .getByRole('button', { name: 'Play First Light', exact: true })
    .click();
  await expect(audio).toHaveJSProperty('paused', false);
  await row
    .getByRole('button', { name: 'More options for First Light' })
    .click();
  await row
    .getByRole('button', { name: 'Play on speaker', exact: true })
    .click();
  const dialog = page.getByRole('dialog', { name: 'Play on speaker' });
  await expect(dialog.getByText('Office', { exact: true })).toBeVisible();
  await dialog.getByRole('radio', { name: 'Desk' }).check();
  await expect(
    dialog.getByText('The speaker queue is not available.'),
  ).toBeVisible();
  expect(played).toHaveLength(0);
  await dialog
    .getByRole('button', { name: 'Play on speaker', exact: true })
    .click();
  await expect(dialog.getByRole('button', { name: 'Sending…' })).toBeDisabled();
  await expect(audio).toHaveJSProperty('paused', false);
  confirmSpeaker();
  await expect(dialog.getByText('Playing on Desk.')).toBeVisible();
  await expect(audio).toHaveJSProperty('paused', true);
  expect(played).toEqual([
    { trackId: track.id, deviceId: 'desk', requestId: expect.any(String) },
  ]);
});

const devicePlayback = '**/wavelength.v1.DevicePlaybackService';
const speakerItem = (id: string, title: string) => ({
  id,
  trackId: track.id,
  title,
  artist: track.artist,
});

async function mockSpeakerList(page: Page) {
  await page.route(`${devicePlayback}/ListPlaybackDevices`, (route) =>
    route.fulfill({
      json: {
        devices: [
          { id: 'desk', name: 'Desk', locationName: 'Office' },
          { id: 'bed', name: 'Bedroom', locationName: 'Home' },
        ],
      },
    }),
  );
}

test('adds copies after choosing a speaker and leaves the browser queue alone', async ({
  page,
}) => {
  await signedIn(page, true);
  await mockSpeakerList(page);
  const writes: Record<string, unknown>[] = [];
  const reads: string[] = [];
  const unexpected: string[] = [];
  page.on('request', (request) => {
    const method = new URL(request.url()).pathname.split('/').pop()!;
    if (['SaveQueue', 'RecordPlay', 'PlayOnDevice'].includes(method))
      unexpected.push(method);
  });
  const existing = speakerItem('existing', 'After Hours');
  const copies = [
    speakerItem('copy-a', track.title),
    speakerItem('copy-b', track.title),
  ];
  const queue = {
    deviceId: 'bed',
    revision: 'v1',
    state: 'idle',
    items: [existing],
  };
  await page.route(`${devicePlayback}/GetDeviceQueue`, (route) => {
    reads.push(route.request().postDataJSON().deviceId);
    return route.fulfill({ json: queue });
  });
  await page.route(`${devicePlayback}/UpdateDeviceQueue`, (route) => {
    const request = route.request().postDataJSON();
    writes.push(request);
    const items =
      request.action === 'insert_next'
        ? [...copies, existing]
        : [...copies, existing, speakerItem('copy-c', track.title)];
    return route.fulfill({
      json: { ...queue, revision: `v${writes.length + 1}`, items },
    });
  });
  await page.goto('/');
  await page
    .getByRole('button', { name: 'More options for First Light' })
    .click();
  await page
    .locator(`[data-track-id="${track.id}"]`)
    .getByRole('button', { name: 'Play on speaker', exact: true })
    .click();
  const dialog = page.getByRole('dialog', { name: 'Play on speaker' });
  expect(reads).toEqual([]);
  await dialog.getByRole('radio', { name: 'Bedroom' }).check();
  const region = dialog.getByRole('region', { name: 'Bedroom speaker queue' });
  await expect(region.getByText('After Hours', { exact: true })).toBeVisible();
  expect(reads).toEqual(['bed']);
  expect(writes).toEqual([]);
  await region.getByLabel('Copies').fill('0');
  await expect(
    region.getByRole('button', { name: 'Play next on speaker' }),
  ).toBeDisabled();
  await region.getByLabel('Copies').fill('2');
  await region.getByRole('button', { name: 'Play next on speaker' }).click();
  await expect(region.getByRole('listitem').locator('strong')).toHaveText([
    track.title,
    track.title,
    'After Hours',
  ]);
  await region.getByLabel('Copies').fill('1');
  await region.getByRole('button', { name: 'Add to speaker queue' }).click();
  await expect(region.getByRole('listitem').locator('strong')).toHaveText([
    track.title,
    track.title,
    'After Hours',
    track.title,
  ]);
  expect(writes).toEqual([
    {
      deviceId: 'bed',
      expectedRevision: 'v1',
      requestId: expect.any(String),
      action: 'insert_next',
      tracks: [{ trackId: track.id, copies: 2 }],
    },
    {
      deviceId: 'bed',
      expectedRevision: 'v2',
      requestId: expect.any(String),
      action: 'append',
      tracks: [{ trackId: track.id, copies: 1 }],
    },
  ]);
  expect(writes[0].requestId).not.toBe(writes[1].requestId);
  await dialog.getByRole('button', { name: 'Close', exact: true }).click();
  await expect(page.locator('.now-playing strong')).toHaveText(
    'Nothing playing yet',
  );
  await page.getByRole('button', { name: 'Show queue' }).click();
  await expect(
    page
      .getByRole('complementary', { name: 'Playback queue' })
      .getByText('Add a song to start your queue.'),
  ).toBeVisible();
  expect(unexpected).toEqual([]);
});

test('reuses uncertain speaker requests but does not replay conflicts', async ({
  page,
}) => {
  await signedIn(page, true);
  await mockSpeakerList(page);
  const writes: Record<string, unknown>[] = [];
  const reads: string[] = [];
  const original = [
    speakerItem('a', 'First copy'),
    speakerItem('b', 'Second copy'),
  ];
  const guest = speakerItem('guest', 'Guest track');
  await page.route(`${devicePlayback}/GetDeviceQueue`, (route) => {
    const { deviceId } = route.request().postDataJSON();
    reads.push(deviceId);
    return route.fulfill({
      json: {
        deviceId,
        revision: writes.length ? 'new' : 'base',
        state: 'idle',
        items:
          deviceId === 'bed'
            ? []
            : writes.length
              ? [...original, guest]
              : original,
      },
    });
  });
  await page.route(`${devicePlayback}/UpdateDeviceQueue`, (route) => {
    writes.push(route.request().postDataJSON());
    if (writes.length === 1)
      return route.fulfill({ status: 503, json: { code: 'unavailable' } });
    if (writes.length === 2)
      return route.fulfill({ status: 409, json: { code: 'aborted' } });
    return route.fulfill({
      json: {
        deviceId: 'desk',
        revision: 'updated',
        state: 'idle',
        items: original,
      },
    });
  });
  await page.goto('/');
  await page.getByRole('button', { name: 'Speakers', exact: true }).click();
  const dialog = page.getByRole('dialog', { name: 'Speakers' });
  await dialog.getByRole('radio', { name: 'Desk' }).check();
  const region = dialog.getByRole('region', { name: 'Desk speaker queue' });
  await region.getByRole('button', { name: 'Move First copy down' }).click();
  await expect(region.getByText(/Could not confirm the change/)).toBeVisible();
  await expect(
    region.getByRole('button', {
      name: 'Remove First copy from speaker queue',
    }),
  ).toBeDisabled();
  await region.getByRole('button', { name: 'Retry change' }).click();
  await expect(region.getByText(/Review the latest queue/)).toBeVisible();
  await expect(region.getByText('Guest track', { exact: true })).toBeVisible();
  expect(writes).toHaveLength(2);
  expect(writes[0]).toEqual({
    deviceId: 'desk',
    expectedRevision: 'base',
    requestId: expect.any(String),
    action: 'move',
    itemId: 'a',
  });
  expect(writes[1]).toEqual(writes[0]);
  expect(reads).toEqual(['desk', 'desk']);
  await region
    .getByRole('button', { name: 'Remove Guest track from speaker queue' })
    .click();
  await expect(region.getByText('Guest track', { exact: true })).toHaveCount(0);
  expect(writes[2]).toEqual({
    deviceId: 'desk',
    expectedRevision: 'new',
    requestId: expect.any(String),
    action: 'remove',
    itemId: 'guest',
  });
  expect(writes[2].requestId).not.toBe(writes[0].requestId);
  await dialog.getByRole('radio', { name: 'Bedroom' }).check();
  await expect(
    dialog
      .getByRole('region', { name: 'Bedroom speaker queue' })
      .getByText('No upcoming tracks.'),
  ).toBeVisible();
  await expect(region).toHaveCount(0);
  expect(reads).toEqual(['desk', 'desk', 'bed']);
});

test('controls remote transport and asks before clearing upcoming tracks', async ({
  page,
}) => {
  await signedIn(page, true);
  await mockSpeakerList(page);
  const queue = {
    deviceId: 'desk',
    revision: '1',
    state: 'playing',
    repeatMode: 'off',
    items: [
      speakerItem('current', 'Remote Song'),
      speakerItem('later', 'Later'),
    ],
    currentItemId: 'current',
    positionMs: '60000',
  };
  const writes: Record<string, unknown>[] = [];
  await page.route(`${devicePlayback}/GetDeviceQueue`, (route) =>
    route.fulfill({ json: queue }),
  );
  await page.route(`${devicePlayback}/UpdateDeviceQueue`, (route) => {
    const request = route.request().postDataJSON();
    writes.push(request);
    queue.revision = `${writes.length + 1}`;
    if (request.action === 'pause') queue.state = 'paused';
    if (request.action === 'resume') queue.state = 'playing';
    if (request.action === 'set_repeat') queue.repeatMode = request.repeatMode;
    if (request.action === 'seek') queue.positionMs = request.positionMs;
    if (request.action === 'clear') queue.items = queue.items.slice(0, 1);
    return route.fulfill({ json: queue });
  });
  await page.goto('/');
  await page.getByRole('button', { name: 'Speakers', exact: true }).click();
  const dialog = page.getByRole('dialog', { name: 'Speakers' });
  await dialog.getByRole('radio', { name: 'Desk' }).check();
  await expect(
    dialog.getByText('Playing · Remote Song · 1:00', { exact: true }),
  ).toBeVisible();
  await dialog.getByRole('button', { name: 'Pause speaker' }).click();
  await dialog.getByRole('button', { name: 'Resume speaker' }).click();
  const repeat = dialog.getByRole('combobox', { name: 'Repeat', exact: true });
  await repeat.selectOption('all');
  await expect(repeat).toHaveValue('all');
  await dialog.getByLabel('Seek to (seconds)').fill('42');
  await dialog.getByRole('button', { name: 'Seek on speaker' }).click();
  await expect(
    dialog.getByText('Playing · Remote Song · 0:42', { exact: true }),
  ).toBeVisible();
  await dialog.getByRole('button', { name: 'Clear upcoming' }).click();
  expect(writes).toHaveLength(4);
  await dialog.getByRole('button', { name: 'Cancel', exact: true }).click();
  await expect(dialog.getByText('Later', { exact: true })).toBeVisible();
  await dialog.getByRole('button', { name: 'Clear upcoming' }).click();
  await dialog.getByRole('button', { name: 'Clear tracks' }).click();
  await expect(
    dialog.getByText('No upcoming tracks.', { exact: true }),
  ).toBeVisible();
  await expect(dialog.getByText('Playing · Remote Song · 0:42')).toBeVisible();
  await expect(
    dialog.getByRole('button', { name: 'Clear Sonos queue' }),
  ).toHaveCount(0);
  expect(
    writes.map(({ requestId, ...request }) => {
      expect(requestId).toEqual(expect.any(String));
      return request;
    }),
  ).toEqual([
    { deviceId: 'desk', expectedRevision: '1', action: 'pause' },
    { deviceId: 'desk', expectedRevision: '2', action: 'resume' },
    {
      deviceId: 'desk',
      expectedRevision: '3',
      action: 'set_repeat',
      repeatMode: 'all',
    },
    {
      deviceId: 'desk',
      expectedRevision: '4',
      action: 'seek',
      positionMs: '42000',
    },
    { deviceId: 'desk', expectedRevision: '5', action: 'clear' },
  ]);
});

async function mockRooms(page: Page) {
  await page.route(`${devicePlayback}/ListPlaybackRooms`, (route) =>
    route.fulfill({
      json: {
        locations: [
          {
            id: 'home',
            name: 'Home',
            rooms: [
              { id: 'kitchen', name: 'Kitchen' },
              { id: 'den', name: 'Den' },
            ],
          },
          {
            id: 'office',
            name: 'Office',
            rooms: [{ id: 'studio', name: 'Studio' }],
          },
        ],
      },
    }),
  );
}

test('clears only the selected room’s Sonos queue after confirmation', async ({
  page,
}) => {
  await signedIn(page, true);
  await mockRooms(page);
  await page.route('**/wavelength.v1.UserDataService/GetQueue', (route) =>
    route.fulfill({
      json: { queue: { trackIds: [track.id], currentTrackId: track.id } },
    }),
  );
  await page.route(`${devicePlayback}/GetDeviceQueue`, (route) =>
    route.fulfill({
      json: {
        deviceId: 'opaque-queue-id',
        revision: 'pending-v1',
        state: 'idle',
        items: [speakerItem('wavelength-entry', 'Saved in Wavelength')],
      },
    }),
  );
  const writes: unknown[] = [];
  let allowResponse!: () => void;
  const responseReady = new Promise<void>(
    (resolve) => (allowResponse = resolve),
  );
  await page.route(`${devicePlayback}/ClearNativeQueue`, async (route) => {
    writes.push(route.request().postDataJSON());
    await responseReady;
    await route.fulfill({
      json: { status: 'NATIVE_QUEUE_CLEAR_STATUS_ACKNOWLEDGED' },
    });
  });

  // Restoring paused playback persists its initial queue before speaker actions.
  const restored = page.waitForResponse(
    '**/wavelength.v1.UserDataService/SaveQueue',
  );
  await page.goto('/');
  await restored;
  await expect(page.locator('.now-playing strong')).toHaveText(track.title);
  const unexpected: string[] = [];
  page.on('request', (request) => {
    const path = new URL(request.url()).pathname;
    if (
      /\/(?:UpdateDeviceQueue|SaveQueue|RecordPlay|PlayOnDevice)$/.test(path) ||
      path.includes('.ListeningService/')
    )
      unexpected.push(path);
  });
  await page.getByRole('button', { name: 'Speakers', exact: true }).click();
  const dialog = page.getByRole('dialog', { name: 'Play on speaker' });
  const kitchen = dialog.getByRole('checkbox', { name: 'Kitchen' });
  const den = dialog.getByRole('checkbox', { name: 'Den' });
  const clear = dialog.getByRole('button', { name: 'Clear Sonos queue' });
  const confirm = dialog.getByRole('button', {
    name: 'Confirm Sonos queue clear',
  });
  await expect(clear).toHaveCount(0);
  await kitchen.check();
  await clear.click();
  await expect(
    dialog.getByText(/Clear the entire Sonos queue for Kitchen \(Home\)\?/),
  ).toContainText(
    'items added in the Sonos app. It won’t change Wavelength queue items or reset Now Playing. The room must be idle and ungrouped.',
  );
  await dialog.getByRole('button', { name: 'Cancel', exact: true }).click();
  await expect(confirm).toHaveCount(0);
  await clear.click();
  await den.check();
  await expect(clear).toHaveCount(0);
  await expect(confirm).toHaveCount(0);
  expect(writes).toEqual([]);

  await den.uncheck();
  await expect(dialog.getByText('Saved in Wavelength')).toBeVisible();
  await clear.click();
  try {
    await confirm.click();
    await expect(dialog.getByText(/Sending Sonos queue clear/)).toBeVisible();
    await expect(den).toBeDisabled();
    await expect(clear).toBeDisabled();
    await expect(
      dialog.getByRole('button', { name: 'Play on speaker', exact: true }),
    ).toBeDisabled();
    await expect(
      dialog.getByRole('button', { name: 'Clear upcoming' }),
    ).toBeDisabled();
  } finally {
    allowResponse();
  }
  await expect(
    dialog.getByRole('region', { name: 'Sonos queue' }).getByRole('status'),
  ).toHaveText(
    'Home Assistant acknowledged the clear request. The Sonos queue contents were not verified.',
  );
  expect(writes).toEqual([
    {
      target: { roomIds: ['kitchen'] },
      requestId: expect.stringMatching(/^[\da-f-]{36}$/),
    },
  ]);
  await expect(dialog.getByText('Saved in Wavelength')).toBeVisible();
  await expect(
    dialog.getByRole('button', { name: 'Clear upcoming' }),
  ).toBeEnabled();

  await dialog.getByRole('button', { name: 'Close', exact: true }).click();
  await expect(page.locator('.now-playing strong')).toHaveText(track.title);
  await expect(
    page.getByRole('button', { name: 'Play', exact: true }),
  ).toBeVisible();
  await page.getByRole('button', { name: 'Show queue' }).click();
  await expect(
    page
      .getByRole('complementary', { name: 'Playback queue' })
      .getByRole('button', { name: track.title, exact: true }),
  ).toBeVisible();
  expect(unexpected).toEqual([]);
});

test('reports rejected and unconfirmed Sonos clears without replaying them automatically', async ({
  page,
}) => {
  await signedIn(page, true);
  await mockRooms(page);
  await page.route(`${devicePlayback}/GetDeviceQueue`, (route) =>
    route.fulfill({ json: { revision: 'empty', state: 'idle', items: [] } }),
  );
  const writes: Record<string, unknown>[] = [];
  await page.route(`${devicePlayback}/ClearNativeQueue`, (route) => {
    writes.push(route.request().postDataJSON());
    if (writes.length === 2)
      return route.fulfill({ status: 503, json: { code: 'unavailable' } });
    return route.fulfill({
      json: {
        status:
          writes.length === 1
            ? 'NATIVE_QUEUE_CLEAR_STATUS_REJECTED'
            : 'NATIVE_QUEUE_CLEAR_STATUS_UNCONFIRMED',
      },
    });
  });
  await page.goto('/');
  await page.getByRole('button', { name: 'Speakers', exact: true }).click();
  const dialog = page.getByRole('dialog', { name: 'Speakers' });
  const studio = dialog.getByRole('checkbox', { name: 'Studio' });
  await studio.check();
  await expect(dialog.getByText('No upcoming tracks.')).toBeVisible();
  await expect(
    dialog.getByRole('button', { name: 'Clear upcoming' }),
  ).toBeDisabled();
  const sonos = dialog.getByRole('region', { name: 'Sonos queue' });
  const clear = sonos.getByRole('button', { name: 'Clear Sonos queue' });
  const confirm = sonos.getByRole('button', {
    name: 'Confirm Sonos queue clear',
  });
  const unconfirmed =
    'Could not confirm the Sonos queue clear. Check the Sonos app before trying again.';
  await clear.click();
  await confirm.click();
  await expect(sonos.getByRole('alert')).toHaveText(
    'The Sonos queue clear was rejected. Make sure the room is idle and ungrouped.',
  );
  expect(writes).toHaveLength(1);

  await clear.click();
  await confirm.click();
  await expect(sonos.getByRole('alert')).toHaveText(unconfirmed);
  expect(writes).toHaveLength(2);
  expect(writes[1].requestId).not.toBe(writes[0].requestId);

  await studio.uncheck();
  await studio.check();
  await clear.click();
  await confirm.click();
  await expect(sonos.getByRole('alert')).toHaveText(unconfirmed);
  expect(writes).toEqual([
    { target: { roomIds: ['studio'] }, requestId: expect.any(String) },
    { target: { roomIds: ['studio'] }, requestId: expect.any(String) },
    writes[1],
  ]);
});

test('room selection is silent and only retries explicit playback for the same target', async ({
  page,
}) => {
  await signedIn(page, true);
  await mockRooms(page);
  const played: Record<string, unknown>[] = [];
  const unexpected: string[] = [];
  page.on('request', (request) => {
    const method = new URL(request.url()).pathname.split('/').pop()!;
    if (
      [
        'ListPlaybackDevices',
        'SaveQueue',
        'RecordPlay',
        'UpdateDeviceQueue',
      ].includes(method)
    )
      unexpected.push(method);
  });
  await page.route(`${devicePlayback}/GetDeviceQueue`, (route) =>
    route.fulfill({ status: 501, json: { code: 'unimplemented' } }),
  );
  await page.route(`${devicePlayback}/PlayOnDevice`, (route) => {
    played.push(route.request().postDataJSON());
    return played.length < 3
      ? route.fulfill({ status: 503, json: { code: 'unavailable' } })
      : route.fulfill({ json: { status: 'playing' } });
  });
  await page.goto('/');
  const row = page.locator(`[data-track-id="${track.id}"]`);
  await row
    .getByRole('button', { name: 'More options for First Light' })
    .click();
  await row
    .getByRole('button', { name: 'Play on speaker', exact: true })
    .click();
  const dialog = page.getByRole('dialog', { name: 'Play on speaker' });
  const play = dialog.getByRole('button', {
    name: 'Play on speaker',
    exact: true,
  });
  const retry = dialog.getByRole('button', { name: 'Retry playback' });
  const kitchen = dialog.getByRole('checkbox', { name: 'Kitchen' });
  const den = dialog.getByRole('checkbox', { name: 'Den' });
  const studio = dialog.getByRole('checkbox', { name: 'Studio' });
  await expect(play).toBeDisabled();
  await kitchen.check();
  await den.check();
  await expect(
    dialog.getByRole('heading', { name: 'Kitchen + Den (Home) queue' }),
  ).toBeVisible();
  expect(played).toEqual([]);
  await play.click();
  await retry.click();
  await expect(
    dialog.getByText(/Could not confirm the playback request/),
  ).toBeVisible();
  expect(played).toEqual([
    {
      trackId: track.id,
      target: { roomIds: ['den', 'kitchen'] },
      requestId: expect.any(String),
    },
    played[0],
  ]);
  await studio.check();
  await expect(kitchen).not.toBeChecked();
  await expect(den).not.toBeChecked();
  await expect(retry).toHaveCount(0);
  await studio.uncheck();
  await expect(play).toBeDisabled();
  await studio.check();
  expect(played).toHaveLength(2);
  await play.click();
  await expect(dialog.getByText('Playing on Studio (Office).')).toBeVisible();
  expect(played[2]).toEqual({
    trackId: track.id,
    target: { roomIds: ['studio'] },
    requestId: expect.any(String),
  });
  expect(played[2].requestId).not.toBe(played[0].requestId);
  expect(unexpected).toEqual([]);
  await expect(page.locator('.now-playing strong')).toHaveText(
    'Nothing playing yet',
  );
});

test('room queues use the selected room set and structured operations across retries', async ({
  page,
}) => {
  await signedIn(page, true);
  await mockRooms(page);
  const writes: Record<string, unknown>[] = [];
  const reads: unknown[] = [];
  const groupTarget = { target: { roomIds: ['den', 'kitchen'] } };
  const queue = {
    // Deliberately not a usable selector. The room target comes from the picker.
    deviceId: 'opaque-group',
    state: 'idle',
    items: [speakerItem('group-entry', 'Group track')],
  };
  await page.route(`${devicePlayback}/GetDeviceQueue`, (route) => {
    const request = route.request().postDataJSON();
    reads.push(request);
    return route.fulfill({
      json:
        request.target.roomIds.length === 1
          ? {
              revision: 'solo',
              state: 'idle',
              items: [speakerItem('solo-entry', 'Solo track')],
            }
          : { ...queue, revision: writes.length ? 'new' : 'base' },
    });
  });
  await page.route(`${devicePlayback}/UpdateDeviceQueue`, (route) => {
    writes.push(route.request().postDataJSON());
    if (writes.length === 1)
      return route.fulfill({ status: 503, json: { code: 'unavailable' } });
    if (writes.length === 2)
      return route.fulfill({ status: 409, json: { code: 'aborted' } });
    return route.fulfill({
      json: { ...queue, revision: 'started', state: 'playing' },
    });
  });
  await page.goto('/');
  await page.getByRole('button', { name: 'Speakers', exact: true }).click();
  const dialog = page.getByRole('dialog', { name: 'Speakers' });
  const kitchen = dialog.getByRole('checkbox', { name: 'Kitchen' });
  const den = dialog.getByRole('checkbox', { name: 'Den' });
  expect(reads).toEqual([]);
  await kitchen.check();
  await expect(dialog.getByText('Solo track')).toBeVisible();
  await den.check();
  await expect(dialog.getByText('Group track')).toBeVisible();
  await expect(dialog.getByText('Solo track')).toHaveCount(0);
  expect(writes).toEqual([]);
  await dialog
    .getByRole('button', { name: 'Remove Group track from speaker queue' })
    .click();
  await dialog.getByRole('button', { name: 'Retry change' }).click();
  await expect(dialog.getByText(/Review the latest queue/)).toBeVisible();
  expect(reads).toEqual([
    { target: { roomIds: ['kitchen'] } },
    groupTarget,
    groupTarget,
  ]);
  expect(writes).toEqual([
    {
      ...groupTarget,
      expectedRevision: 'base',
      requestId: expect.any(String),
      operation: { remove: { itemId: 'group-entry' } },
    },
    writes[0],
  ]);
  await dialog.getByRole('button', { name: 'Start speaker queue' }).click();
  await expect(
    dialog.getByRole('button', { name: 'Pause speaker' }),
  ).toBeVisible();
  expect(writes[2]).toEqual({
    ...groupTarget,
    expectedRevision: 'new',
    requestId: expect.any(String),
    operation: { transport: { action: 'ACTION_START' } },
  });
  expect(writes[2].requestId).not.toBe(writes[0].requestId);
  await kitchen.uncheck();
  await expect(dialog.getByText('Solo track')).toBeVisible();
  await expect(dialog.getByText('Group track')).toHaveCount(0);
  expect(reads.at(-1)).toEqual({ target: { roomIds: ['den'] } });
});

for (const discovery of ['empty', 'denied', 'unavailable'] as const) {
  test(`does not fall back to legacy discovery when room discovery is ${discovery}`, async ({
    page,
  }) => {
    await signedIn(page, true);
    const calls: string[] = [];
    page.on('request', (request) => {
      if (request.url().includes('/wavelength.v1.DevicePlaybackService/'))
        calls.push(request.url().split('/').pop()!);
    });
    const result = {
      empty: { json: { locations: [] } },
      denied: { status: 403, json: { code: 'permission_denied' } },
      unavailable: { status: 503, json: { code: 'unavailable' } },
    }[discovery];
    const message = {
      empty: 'No rooms are available.',
      denied: 'Speaker playback is not available.',
      unavailable: 'Could not load speakers. Try again.',
    }[discovery];
    await page.route(`${devicePlayback}/ListPlaybackRooms`, (route) =>
      route.fulfill(result),
    );
    await page.goto('/');
    await page.getByRole('button', { name: 'Speakers', exact: true }).click();
    await expect(
      page.getByRole('dialog').getByText(message, { exact: true }),
    ).toBeVisible();
    expect(calls).toEqual(['ListPlaybackRooms']);
  });
}
