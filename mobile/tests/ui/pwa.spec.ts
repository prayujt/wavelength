import { test, expect, chromium, type BrowserContext, type Page } from '@playwright/test';
import { readFileSync } from 'node:fs';
import { mkdtemp, rm } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { createPreviewFetch } from '../../src/preview/store';

test.describe.configure({ mode: 'serial' });
test.beforeEach(({ page }) => {
  page.on('pageerror', (error) => {
    throw error;
  });
});
const origin = 'http://127.0.0.1:4174';
const audio = readFileSync('assets/preview.wav');
const artwork = readFileSync('assets/icon.png');
const dataOffset = audio.indexOf(Buffer.from('data'));
const shortLength = Math.round(audio.readUInt32LE(28) * 1.5);
const shortAudio = Buffer.from(audio.subarray(0, dataOffset + 8 + shortLength));
shortAudio.writeUInt32LE(shortAudio.length - 8, 4);
shortAudio.writeUInt32LE(shortLength, dataOffset + 4);
async function standalone(context: BrowserContext) {
  await context.addInitScript(() => {
    const AudioClass = window.Audio;
    window.Audio = new Proxy(AudioClass, {
      construct(target, args) {
        const audio = new target(...args);
        (window as Window & { pwaAudio?: HTMLAudioElement }).pwaAudio = audio;
        return audio;
      },
    });
    const match = window.matchMedia.bind(window);
    window.matchMedia = (query) =>
      query === '(display-mode: standalone)' ? { ...match(query), matches: true } : match(query);
  });
}
async function phoneInsets(context: BrowserContext, top = 59) {
  await context.addInitScript((top) => {
    const computed = window.getComputedStyle.bind(window);
    window.getComputedStyle = (element, pseudo) => {
      const style = computed(element, pseudo);
      if ((element as HTMLElement).style?.paddingBottom.includes('safe-area-inset-bottom'))
        return new Proxy(style, {
          get: (target, key) =>
            key === 'paddingBottom'
              ? '34px'
              : key === 'paddingTop'
                ? `${top}px`
                : Reflect.get(target, key, target),
        });
      return style;
    };
  }, top);
}
async function service(
  context: BrowserContext,
  options: {
    partial?: boolean;
    revoked?: boolean;
    offline?: boolean;
    user?: string;
    handoff?: boolean;
    largePlaylist?: boolean;
    slowRemainder?: boolean;
    shortAudio?: boolean;
  } = {},
) {
  const mediaBytes = options.shortAudio ? shortAudio : audio;
  const preview = createPreviewFetch(),
    reports: { method: string; body: Record<string, unknown> }[] = [];
  if (options.largePlaylist)
    await preview(
      'https://preview.wavelength.invalid/wavelength.v1.UserDataService/UpdatePlaylist',
      {
        method: 'POST',
        body: JSON.stringify({
          id: 'playlist-1',
          replaceTracks: {
            ids: Array.from({ length: 40 }, (_, n) => `track-${Math.floor(n / 5)}-${n % 5}`),
          },
        }),
      },
    );
  let refreshes = 0,
    callbackURL = '';
  const artworkRequests: string[] = [];
  const feedRequests: Record<string, unknown>[] = [];
  const playbackLinks: string[] = [];
  await context.route(origin + '/oauth/**', async (route) => {
    const url = new URL(route.request().url());
    if (options.offline) return route.abort('internetdisconnected');
    if (url.pathname === '/oauth/register')
      return route.fulfill({ json: { client_id: 'pwa-test-client' } });
    if (url.pathname === '/oauth/authorize') {
      const target = new URL(url.searchParams.get('redirect_uri')!);
      target.search = new URLSearchParams({
        code: 'test-code',
        state: url.searchParams.get('state')!,
        iss: origin,
      }).toString();
      callbackURL = target.href;
      if (options.handoff)
        return route.fulfill({ contentType: 'text/html', body: 'Continue in Wavelength.' });
      // Playwright's WebKit route API cannot fulfill a redirect status. The
      // fixture authorization page navigates to the same callback instead.
      if (context.browser()?.browserType().name() === 'webkit')
        return route.fulfill({
          contentType: 'text/html',
          body: `<script>location.replace(${JSON.stringify(target.href)})</script>`,
        });
      return route.fulfill({ status: 302, headers: { Location: target.href } });
    }
    if (url.pathname === '/oauth/token') {
      if (route.request().postData()?.includes('refresh_token')) {
        refreshes++;
        if (options.revoked)
          return route.fulfill({ status: 400, json: { error: 'invalid_grant' } });
        await new Promise((resolve) => setTimeout(resolve, 100));
      }
      return route.fulfill({
        json: {
          access_token: 'test-access-' + refreshes,
          refresh_token: 'test-refresh-' + refreshes,
          expires_in: 3600,
          token_type: 'Bearer',
          scope: 'wavelength:read wavelength:write wavelength:stream wavelength:ingest',
        },
      });
    }
    return route.fulfill({ status: 200, json: {} });
  });
  await context.route(origin + '/wavelength.v1.*/**', async (route) => {
    const request = route.request(),
      method = request.url().split('/').pop()!;
    if (method === 'Subscribe')
      return route.fulfill({
        status: 503,
        json: { code: 'unavailable', message: 'Fixture has no stream' },
      });
    const body = request.postDataJSON();
    if (method === 'GetPlayFeed') feedRequests.push(body);
    if (method === 'CreatePlaybackLink') playbackLinks.push(body.trackId);
    if (
      options.slowRemainder &&
      method === 'GetTrack' &&
      !String(body.id).startsWith('track-0-') &&
      !String(body.id).startsWith('track-1-')
    )
      await new Promise((resolve) => setTimeout(resolve, 1800));
    if (method.includes('Listening')) reports.push({ method, body });
    const response = await preview(
      'https://preview.wavelength.invalid' + new URL(request.url()).pathname,
      {
        method: 'POST',
        headers: request.headers(),
        body: request.postData(),
      },
    );
    const json = await response.json();
    if (method === 'CreatePlaybackLink')
      json.url = origin + '/preview-audio' + (options.shortAudio ? '/' + body.trackId : '');
    function tracks(value: unknown) {
      if (!value || typeof value !== 'object') return;
      const row = value as Record<string, unknown>;
      if (typeof row.title === 'string' && 'durationSeconds' in row) {
        row.sizeBytes = String(mediaBytes.length);
        row.contentType = 'audio/wav';
        row.artworkPath = `/media/tracks/${row.id}/artwork`;
      }
      for (const child of Object.values(row)) tracks(child);
    }
    tracks(json);
    if (method === 'GetCurrentUser' && options.user) json.user.id = options.user;
    return route.fulfill({ status: response.status, json });
  });
  await context.route(/\/preview-audio(?:\/[^/]+)?$/, (route) =>
    route.fulfill({
      status: options.partial ? 206 : 200,
      contentType: 'audio/wav',
      body: mediaBytes,
      headers: { 'Content-Length': String(mediaBytes.length), ETag: 'fixture-v1' },
    }),
  );
  await context.route(origin + '/media/**/artwork', (route) => {
    artworkRequests.push(route.request().url());
    return route.fulfill({ contentType: 'image/png', body: artwork });
  });
  return {
    reports,
    artworkRequests,
    feedRequests,
    playbackLinks,
    refreshes: () => refreshes,
    callback: () => callbackURL,
    offline(value: boolean) {
      options.offline = value;
    },
    user(value: string) {
      options.user = value;
    },
  };
}
async function connect(page: Page) {
  await page.goto('/app/');
  if (page.context().browser()?.browserType().name() !== 'webkit') {
    await expect
      .poll(() => page.evaluate(async () => (await navigator.serviceWorker.ready).active?.state))
      .toBe('activated');
    await page.waitForFunction(() => !!navigator.serviceWorker.controller);
  }
  await page.getByRole('button', { name: 'Sign in', exact: true }).click();
  await expect(page.getByRole('heading', { name: 'Home' })).toBeVisible();
  // Home can render optimistically after the code exchange. Expiry/race tests
  // must start after identity binding and the local profile are durable, so a
  // reload does not cancel the initial login's writes or refresh requests.
  await expect
    .poll(() =>
      page.evaluate(async () => {
        const database = await new Promise<IDBDatabase>((resolve) => {
          const open = indexedDB.open('wavelength-device-v1');
          open.onsuccess = () => resolve(open.result);
        });
        const read = <T>(key: string) =>
          new Promise<T | undefined>((resolve) => {
            const request = database.transaction('state').objectStore('state').get(key);
            request.onsuccess = () => resolve(request.result);
          });
        const [grant, account] = await Promise.all([
          read<string>('credential:wavelength.oauth.grant.v1'),
          read<{ user: { id: string } }>('active-account'),
        ]);
        database.close();
        return !!account && JSON.parse(grant || '{}').accountId === account.user.id;
      }),
    )
    .toBe(true);
}
function legacySpeakerDirectory(context: BrowserContext) {
  return context.route('**/wavelength.v1.DevicePlaybackService/ListPlaybackRooms', (route) =>
    route.fulfill({ status: 501, json: { code: 'unimplemented' } }),
  );
}

async function roomDirectory(context: BrowserContext) {
  let legacyCalls = 0;
  await context.route('**/wavelength.v1.DevicePlaybackService/ListPlaybackDevices', (route) => {
    legacyCalls++;
    return route.fulfill({ json: {} });
  });
  await context.route('**/wavelength.v1.DevicePlaybackService/ListPlaybackRooms', (route) =>
    route.fulfill({
      json: {
        locations: [
          {
            id: 'home',
            name: 'Home',
            rooms: [
              { id: 'bed', name: 'Bedroom' },
              { id: 'den', name: 'Den' },
            ],
          },
          { id: 'office', name: 'Office', rooms: [{ id: 'studio', name: 'Studio' }] },
        ],
      },
    }),
  );
  return () => legacyCalls;
}

async function localQueue(page: Page) {
  return page.evaluate(async () => {
    const database = await new Promise<IDBDatabase>((resolve) => {
      const request = indexedDB.open('wavelength-device-v1');
      request.onsuccess = () => resolve(request.result);
    });
    const read = <T>(key: string) =>
      new Promise<T | undefined>((resolve) => {
        const request = database.transaction('state').objectStore('state').get(key);
        request.onsuccess = () => resolve(request.result);
      });
    const account = await read<{ key: string }>('active-account');
    if (!account) throw new Error('Expected a connected local account');
    const result = await read(`account:${account.key}:queue`);
    database.close();
    // Initial hydration may persist the default empty queue while the test is
    // running. An absent record and an empty object represent the same queue.
    return result ?? {};
  });
}

test('installed app explicitly plays a single room or a same-location set', async ({
  page,
  context,
}) => {
  await standalone(context);
  const { playbackLinks, reports } = await service(context);
  const legacyCalls = await roomDirectory(context);
  const plays: Record<string, unknown>[] = [];
  await context.route('**/wavelength.v1.DevicePlaybackService/PlayOnDevice', (route) => {
    plays.push(route.request().postDataJSON());
    if (plays.length === 1) return route.fulfill({ status: 503, json: { code: 'unavailable' } });
    return route.fulfill({ json: { status: 'playing' } });
  });
  await connect(page);
  const before = await localQueue(page);
  await page.getByRole('tab', { name: 'Library', exact: true }).click();
  const open = async () => {
    await page.getByRole('button', { name: 'More options for Weightless', exact: true }).click();
    await page.getByRole('button', { name: 'Play on speaker', exact: true }).click();
  };
  await open();
  await expect(page.getByRole('button', { name: 'Play in selected room' })).toBeDisabled();
  await page.getByRole('checkbox', { name: 'Den', exact: true }).click();
  await expect(page.getByRole('checkbox', { name: 'Studio' })).toBeDisabled();
  await page.getByRole('checkbox', { name: 'Bedroom' }).click();
  await expect(page.getByText('Synced rooms: Bedroom + Den')).toBeVisible();
  expect(plays).toHaveLength(0);
  await page.getByRole('button', { name: 'Play in sync' }).click();
  await page.getByRole('button', { name: 'Retry playback' }).click();
  await expect(page.getByText('Playing on Bedroom + Den.')).toBeVisible();
  expect(plays).toEqual([
    {
      trackId: expect.any(String),
      target: { roomIds: ['bed', 'den'] },
      requestId: expect.any(String),
    },
    plays[0],
  ]);
  await page.getByRole('button', { name: 'Done', exact: true }).click();
  await open();
  await page.getByRole('checkbox', { name: 'Den', exact: true }).click();
  await page.getByRole('checkbox', { name: 'Den', exact: true }).click();
  await page.getByRole('checkbox', { name: 'Studio' }).click();
  await page.getByRole('button', { name: 'Play in selected room' }).click();
  await expect(page.getByText('Playing on Studio.')).toBeVisible();
  expect(plays[2]).toEqual({
    trackId: plays[0].trackId,
    target: { roomIds: ['studio'] },
    requestId: expect.any(String),
  });
  expect(plays[2].requestId).not.toBe(plays[0].requestId);
  expect(legacyCalls()).toBe(0);
  expect(playbackLinks).toEqual([]);
  expect(reports.filter(({ method }) => !method.startsWith('List'))).toEqual([]);
  expect(await localQueue(page)).toEqual(before);
});

for (const status of ['playing', 'unconfirmed']) {
  test(`installed app handles a ${status} speaker handoff`, async ({ page, context }) => {
    await standalone(context);
    await service(context);
    await legacySpeakerDirectory(context);
    const plays: { trackId: string; deviceId: string; requestId: string }[] = [];
    await context.route('**/wavelength.v1.DevicePlaybackService/ListPlaybackDevices', (route) =>
      route.fulfill({
        json: {
          devices: [{ id: 'bed', name: 'Bedroom', locationId: 'home', locationName: 'Home' }],
        },
      }),
    );
    await context.route('**/wavelength.v1.DevicePlaybackService/PlayOnDevice', (route) => {
      plays.push(route.request().postDataJSON());
      return route.fulfill({ json: { status } });
    });
    await connect(page);
    await page.getByRole('tab', { name: 'Library', exact: true }).click();
    await page.getByRole('button', { name: 'Play Weightless', exact: true }).click();
    const paused = () =>
      page.evaluate(() => (window as Window & { pwaAudio?: HTMLAudioElement }).pwaAudio?.paused);
    await expect.poll(paused).toBe(false);
    await page.getByRole('button', { name: 'More options for Weightless', exact: true }).click();
    await page.getByRole('button', { name: 'Play on speaker', exact: true }).click();
    await expect(page.getByText('Home', { exact: true }).last()).toBeVisible();
    await page.getByRole('radio', { name: 'Bedroom', exact: true }).click();
    expect(plays).toHaveLength(0);
    await page.getByRole('button', { name: 'Play on selected speaker', exact: true }).click();
    await expect(
      page.getByText(
        status === 'playing'
          ? 'Playing on Bedroom.'
          : 'Playback on Bedroom could not be confirmed. Check the speaker.',
      ),
    ).toBeVisible();
    await expect.poll(paused).toBe(status === 'playing');
    expect(plays).toEqual([
      { trackId: expect.any(String), deviceId: 'bed', requestId: expect.any(String) },
    ]);
  });
}

const speaker = { id: 'bed', name: 'Bedroom', locationId: 'home', locationName: 'Home' };

test('installed app adds copies, refreshes on conflict, and retries the exact queue edit', async ({
  page,
  context,
}) => {
  await standalone(context);
  const { playbackLinks, reports } = await service(context);
  const legacyCalls = await roomDirectory(context);
  const target = { roomIds: ['bed', 'den'] };
  const updates: Record<string, unknown>[] = [];
  const reads: Record<string, unknown>[] = [];
  let revision = 'r1';
  await context.route('**/wavelength.v1.DevicePlaybackService/GetDeviceQueue', (route) => {
    reads.push(route.request().postDataJSON());
    return route.fulfill({ json: { deviceId: 'group', revision, state: 'idle' } });
  });
  await context.route('**/wavelength.v1.DevicePlaybackService/UpdateDeviceQueue', (route) => {
    const command = route.request().postDataJSON();
    updates.push(command);
    if (updates.length === 1) {
      revision = 'r2';
      return route.fulfill({ status: 409, json: { code: 'aborted' } });
    }
    if (updates.length === 2) return route.fulfill({ status: 503, json: { code: 'unavailable' } });
    return route.fulfill({
      json: {
        deviceId: 'group',
        revision: 'r3',
        state: 'idle',
        items: ['one', 'two'].map((id) => ({
          id,
          trackId: command.operation.place.tracks[0].trackId,
          title: 'Weightless',
        })),
      },
    });
  });

  await connect(page);
  const before = await localQueue(page);
  await page.getByRole('tab', { name: 'Library', exact: true }).click();
  await page.getByRole('button', { name: 'More options for Weightless', exact: true }).click();
  await page.getByRole('button', { name: 'Add to speaker queue', exact: true }).click();
  const append = page.getByRole('button', { name: 'Add to synced queue', exact: true });
  expect(reads).toHaveLength(0);
  await page.getByRole('checkbox', { name: 'Bedroom' }).click();
  await page.getByRole('checkbox', { name: 'Den' }).click();
  expect(updates).toHaveLength(0);
  await page.getByRole('button', { name: 'View synced queue' }).click();
  await page.getByRole('button', { name: 'More copies' }).click();
  await expect(page.getByText('Copies: 2')).toBeVisible();
  await append.click();
  await expect(page.getByText(/queue changed/)).toBeVisible();
  await expect(append).toBeEnabled();
  expect(reads).toEqual([{ target }, { target }]);
  expect(updates).toEqual([
    {
      target,
      expectedRevision: 'r1',
      requestId: expect.any(String),
      operation: {
        place: { placement: 'PLACEMENT_END', tracks: [{ trackId: expect.any(String), copies: 2 }] },
      },
    },
  ]);
  await append.click();
  await expect(page.getByText(/could not be confirmed/)).toBeVisible();
  await expect(page.getByRole('button', { name: 'More copies' })).toBeDisabled();
  await page.getByRole('button', { name: 'Retry same request' }).click();
  await expect(page.getByText('2 copies added to the queue on Bedroom + Den.')).toBeVisible();
  expect(updates[1]).toMatchObject({
    target,
    expectedRevision: 'r2',
    operation: updates[0].operation,
  });
  expect(updates[1].requestId).not.toBe(updates[0].requestId);
  expect(updates[2]).toEqual(updates[1]);
  await expect(page.getByText('1. Weightless', { exact: true })).toBeVisible();
  await expect(page.getByText('2. Weightless', { exact: true })).toBeVisible();
  expect(legacyCalls()).toBe(0);
  expect(playbackLinks).toEqual([]);
  expect(reports.filter(({ method }) => !method.startsWith('List'))).toEqual([]);
  expect(await localQueue(page)).toEqual(before);
});

test('installed app manages duplicate entries by item ID and never sends or replays an offline edit', async ({
  page,
  context,
}) => {
  await standalone(context);
  await service(context);
  await legacySpeakerDirectory(context);
  const updates: Record<string, unknown>[] = [];
  const items = ['one', 'two', 'three'].map((id) => ({ id, trackId: 'same', title: 'Same song' }));
  let snapshot = { deviceId: 'bed', revision: 'r1', state: 'idle', items };
  await context.route('**/wavelength.v1.DevicePlaybackService/ListPlaybackDevices', (route) =>
    route.fulfill({ json: { devices: [speaker] } }),
  );
  await context.route('**/wavelength.v1.DevicePlaybackService/GetDeviceQueue', (route) =>
    route.fulfill({ json: snapshot }),
  );
  await context.route('**/wavelength.v1.DevicePlaybackService/UpdateDeviceQueue', (route) => {
    updates.push(route.request().postDataJSON());
    snapshot = { ...snapshot, revision: 'r2', items: [items[0], items[2], items[1]] };
    return route.fulfill({ json: snapshot });
  });

  await connect(page);
  await page.getByRole('button', { name: 'Open settings' }).click();
  await page.getByRole('button', { name: 'Speaker queues', exact: true }).click();
  await page.getByRole('radio', { name: 'Bedroom', exact: true }).click();
  await page.getByRole('button', { name: 'View selected speaker queue' }).click();
  await expect(page.getByRole('button', { name: 'Clear Sonos queue', exact: true })).toHaveCount(0);
  await page.getByRole('button', { name: 'Move speaker song 2 down' }).click();
  await expect.poll(() => updates.length).toBe(1);
  expect(updates[0]).toEqual({
    deviceId: 'bed',
    expectedRevision: 'r1',
    requestId: expect.any(String),
    action: 'move',
    itemId: 'two',
  });
  await page.getByRole('button', { name: 'Clear speaker queue' }).click();
  await expect(page.getByText('Clear the speaker queue?')).toBeVisible();
  await page.getByRole('button', { name: 'Cancel', exact: true }).click();
  expect(updates).toHaveLength(1);

  await context.setOffline(true);
  await page.getByRole('button', { name: 'Remove speaker song 3' }).click();
  await expect(page.getByRole('button', { name: 'Retry same request' })).toBeVisible();
  expect(updates).toHaveLength(1);
  await context.setOffline(false);
  await page.getByRole('button', { name: 'Reload to check queue' }).click();
  await expect(page.getByRole('button', { name: 'Remove speaker song 3' })).toBeEnabled();
  expect(updates).toHaveLength(1);
});

test('installed app starts a synced queue only after an explicit action in Settings', async ({
  page,
  context,
}) => {
  await standalone(context);
  await service(context);
  const legacyCalls = await roomDirectory(context);
  const reads: unknown[] = [];
  const updates: unknown[] = [];
  const snapshot = {
    revision: 'r1',
    state: 'idle',
    items: [{ id: 'entry', trackId: 'song', title: 'Queued song' }],
  };
  await context.route('**/wavelength.v1.DevicePlaybackService/GetDeviceQueue', (route) => {
    reads.push(route.request().postDataJSON());
    return route.fulfill({ json: snapshot });
  });
  await context.route('**/wavelength.v1.DevicePlaybackService/UpdateDeviceQueue', (route) => {
    updates.push(route.request().postDataJSON());
    return route.fulfill({
      json: { ...snapshot, revision: 'r2', state: 'playing', currentItemId: 'entry' },
    });
  });

  await connect(page);
  await page.getByRole('button', { name: 'Open settings' }).click();
  await page.getByRole('button', { name: 'Speaker queues', exact: true }).click();
  await page.getByRole('checkbox', { name: 'Bedroom' }).click();
  await page.getByRole('checkbox', { name: 'Den' }).click();
  expect(reads).toEqual([]);
  await page.getByRole('button', { name: 'View synced queue' }).click();
  await expect(page.getByRole('heading', { name: 'Bedroom + Den · Synced queue' })).toBeVisible();
  const start = page.getByRole('button', { name: 'Start synced queue' });
  await expect(start).toBeEnabled();
  await expect(page.getByRole('button', { name: 'Clear Sonos queue', exact: true })).toHaveCount(0);
  const target = { roomIds: ['bed', 'den'] };
  expect(reads).toEqual([{ target }]);
  expect(updates).toEqual([]);
  await start.click();
  await expect(page.getByRole('button', { name: 'Pause synced rooms' })).toBeEnabled();
  expect(updates).toEqual([
    {
      target,
      expectedRevision: 'r1',
      requestId: expect.any(String),
      operation: { transport: { action: 'ACTION_START' } },
    },
  ]);
  expect(legacyCalls()).toBe(0);
});

test('installed app confirms a separate Sonos queue clear for only the selected room', async ({
  page,
  context,
}) => {
  await standalone(context);
  const { playbackLinks, reports } = await service(context);
  const legacyCalls = await roomDirectory(context);
  const clears: unknown[] = [];
  const queueEdits: unknown[] = [];
  await context.route('**/wavelength.v1.DevicePlaybackService/GetDeviceQueue', (route) =>
    route.fulfill({
      json: {
        deviceId: 'opaque-queue-id',
        revision: 'r1',
        state: 'idle',
        items: [{ id: 'entry', trackId: 'song', title: 'Saved room song' }],
      },
    }),
  );
  await context.route('**/wavelength.v1.DevicePlaybackService/UpdateDeviceQueue', (route) => {
    queueEdits.push(route.request().postDataJSON());
    return route.fulfill({ json: {} });
  });
  await context.route('**/wavelength.v1.DevicePlaybackService/ClearNativeQueue', (route) => {
    clears.push(route.request().postDataJSON());
    return route.fulfill({ json: { status: 'NATIVE_QUEUE_CLEAR_STATUS_ACKNOWLEDGED' } });
  });

  await connect(page);
  const before = await localQueue(page);
  await openBedroomQueue(page);
  const clear = page.getByRole('button', { name: 'Clear Sonos queue', exact: true });
  const confirm = page.getByRole('button', { name: 'Confirm Sonos queue clear' });
  await clear.click();
  await expect(
    page.getByRole('heading', { name: 'Clear the Sonos queue in Bedroom?' }),
  ).toBeVisible();
  await expect(page.getByText(/including tracks added outside Wavelength/)).toBeVisible();
  await expect(page.getByText(/won’t change the Wavelength queue or Now Playing/)).toBeVisible();
  await page.getByRole('button', { name: 'Cancel', exact: true }).click();
  await expect(confirm).toHaveCount(0);
  expect(clears).toEqual([]);
  await clear.click();
  await confirm.click();
  await expect(page.getByText(/acknowledged the Sonos queue clear for Bedroom/)).toBeVisible();
  await expect(page.getByText(/queue contents were not verified/)).toBeVisible();
  await expect(page.getByText('1. Saved room song', { exact: true })).toBeVisible();
  await expect(page.getByRole('button', { name: 'Clear pending songs' })).toBeEnabled();
  expect(clears).toEqual([{ target: { roomIds: ['bed'] }, requestId: expect.any(String) }]);
  expect(queueEdits).toEqual([]);
  expect(legacyCalls()).toBe(0);
  expect(playbackLinks).toEqual([]);
  expect(reports.filter(({ method }) => !method.startsWith('List'))).toEqual([]);
  expect(await localQueue(page)).toEqual(before);
});

test('installed app does not replay an offline Sonos clear and retries only the same request', async ({
  page,
  context,
}) => {
  await standalone(context);
  await service(context);
  await roomDirectory(context);
  const clears: unknown[] = [];
  await context.route('**/wavelength.v1.DevicePlaybackService/GetDeviceQueue', (route) =>
    route.fulfill({ json: { revision: 'empty', state: 'idle' } }),
  );
  await context.route('**/wavelength.v1.DevicePlaybackService/ClearNativeQueue', (route) => {
    clears.push(route.request().postDataJSON());
    if (clears.length === 1) return route.fulfill({ status: 503, json: { code: 'unavailable' } });
    return route.fulfill({ json: { status: 'NATIVE_QUEUE_CLEAR_STATUS_UNCONFIRMED' } });
  });

  await connect(page);
  await openBedroomQueue(page);
  await expect(page.getByText('This room queue is empty.')).toBeVisible();
  await expect(page.getByRole('button', { name: 'Clear pending songs' })).toBeDisabled();
  const clear = page.getByRole('button', { name: 'Clear Sonos queue', exact: true });
  const retry = page.getByRole('button', { name: 'Retry same Sonos queue clear' });
  await context.setOffline(true);
  await clear.click();
  await page.getByRole('button', { name: 'Confirm Sonos queue clear' }).click();
  await expect(retry).toBeEnabled();
  expect(clears).toEqual([]);

  await context.setOffline(false);
  await page.getByRole('button', { name: 'Refresh room queue' }).click();
  await expect(page.getByText('This room queue is empty.')).toBeVisible();
  expect(clears).toEqual([]);
  await expect(clear).toBeDisabled();
  await retry.click();
  await expect(retry).toBeEnabled();
  expect(clears).toHaveLength(1);
  await retry.click();
  await expect(
    page.getByText(/could not be confirmed. Check the queue in the Sonos app/),
  ).toBeVisible();
  await expect(clear).toBeDisabled();
  await expect(retry).toHaveCount(0);
  expect(clears).toEqual([
    { target: { roomIds: ['bed'] }, requestId: expect.any(String) },
    clears[0],
  ]);
});

async function openBedroomQueue(page: Page) {
  await page.getByRole('button', { name: 'Open settings' }).click();
  await page.getByRole('button', { name: 'Speaker queues', exact: true }).click();
  await page.getByRole('checkbox', { name: 'Bedroom', exact: true }).click();
  await page.getByRole('button', { name: 'View room queue', exact: true }).click();
}

async function downloadSong(page: Page) {
  await page.getByRole('tab', { name: 'Library', exact: true }).click();
  await page.getByRole('button', { name: 'More options for Weightless', exact: true }).click();
  await page.getByRole('button', { name: 'Download to device', exact: true }).click();
  await expect(page.getByRole('button', { name: 'On this device · 1 song' })).toBeVisible();
}
async function expire(page: Page) {
  await page.evaluate(async () => {
    const database = await new Promise<IDBDatabase>((resolve) => {
      const request = indexedDB.open('wavelength-device-v1');
      request.onsuccess = () => resolve(request.result);
    });
    await new Promise<void>((resolve) => {
      const transaction = database.transaction('state', 'readwrite'),
        store = transaction.objectStore('state');
      const request = store.get('credential:wavelength.oauth.grant.v1');
      request.onsuccess = () => {
        const grant = JSON.parse(request.result);
        grant.expiresAt = 0;
        store.put(JSON.stringify(grant), 'credential:wavelength.oauth.grant.v1');
      };
      // The first release persisted protobuf runtime metadata in this record.
      // Keep the old shape here to verify that an update reads it without re-login.
      const profile = store.get('active-account');
      profile.onsuccess = () => {
        if (profile.result) {
          profile.result.user.$typeName = 'wavelength.v1.User';
          store.put(profile.result, 'active-account');
        }
      };
      transaction.oncomplete = () => resolve();
    });
    database.close();
  });
}
test('ordinary mobile browser tabs hide device downloads', async ({ page, context }) => {
  await service(context);
  await connect(page);
  await page.getByRole('tab', { name: 'Library', exact: true }).click();
  await expect(page.getByRole('button', { name: /On this device/ })).toHaveCount(0);
  await page.getByRole('button', { name: 'More options for Weightless', exact: true }).click();
  await expect(page.getByRole('button', { name: 'Download to device', exact: true })).toHaveCount(
    0,
  );
});

test.describe('Mobile polish', () => {
  for (const phone of [
    { width: 402, height: 874, short: 812 },
    { width: 352, height: 765, short: 711 },
  ]) {
    test(`fills the iPhone screen when all CSS viewport heights are shortened (${phone.width})`, async ({
      page,
      context,
    }) => {
      await page.setViewportSize({ width: phone.width, height: phone.height });
      await standalone(context);
      await phoneInsets(context, 62);
      await context.addInitScript(({ short }) => {
        Object.defineProperty(window.screen, 'width', { get: () => 402 });
        Object.defineProperty(window.screen, 'height', { get: () => 874 });
        Object.defineProperty(window, 'innerHeight', { get: () => short });
        Object.defineProperty(window.visualViewport!, 'height', { get: () => short });
        document.addEventListener('DOMContentLoaded', () => {
          const style = document.createElement('style');
          style.textContent = `html,body,#root{height:var(--app-height,var(--test-viewport-height,${short}px))!important} [data-app-viewport-probe]{height:var(--test-viewport-height,${short}px)!important}`;
          document.head.appendChild(style);
        });
      }, phone);
      await service(context);
      await connect(page);
      const bar = page.getByTestId('bottom-navigation');
      await expect
        .poll(async () => {
          const r = (await bar.boundingBox())!;
          return Math.round(r.y + r.height);
        })
        .toBe(phone.height);

      expect(
        await page.locator('html').evaluate((el) => Math.round(el.getBoundingClientRect().height)),
      ).toBe(phone.height);
      expect(
        await page.locator('body').evaluate((el) => Math.round(el.getBoundingClientRect().height)),
      ).toBe(phone.height);
      // iOS can change its reported viewport after resuming. Both measurements
      // must converge on the same screen height without an oscillating override.
      await page.evaluate((height) => {
        document.documentElement.style.setProperty('--test-viewport-height', `${height}px`);
        document.dispatchEvent(new Event('visibilitychange'));
      }, phone.height);
      await expect
        .poll(async () => {
          const r = (await bar.boundingBox())!;
          return Math.round(r.y + r.height);
        })
        .toBe(phone.height);
      await page.evaluate((height) => {
        document.documentElement.style.setProperty('--test-viewport-height', `${height}px`);
        document.dispatchEvent(new Event('visibilitychange'));
      }, phone.short);
      await expect
        .poll(async () => {
          const r = (await bar.boundingBox())!;
          return Math.round(r.y + r.height);
        })
        .toBe(phone.height);
      await page.getByRole('button', { name: 'Start play feed', exact: true }).click();
      await expect(
        page.getByRole('button', { name: 'Turn off play feed from Home', exact: true }),
      ).toBeVisible();
      await page.getByRole('button', { name: 'Open album The quiet between', exact: true }).click();
      await page.getByRole('button', { name: 'Play', exact: true }).click();
      await page.getByRole('button', { name: 'Open now playing', exact: true }).click();
      await expect(page.getByTestId('full-player')).toBeVisible();
      for (const label of ['Previous song', 'Next song', 'Open lyrics', 'Open play queue']) {
        const control = page.getByRole('button', { name: label, exact: true });
        const box = (await control.boundingBox())!;
        expect(box.y).toBeGreaterThanOrEqual(62);
        await expect
          .poll(async () => {
            const b = await control.boundingBox();
            return b ? Math.round(b.y + b.height) : Infinity;
          })
          .toBeLessThanOrEqual(phone.height - 34);
      }
      expect(await page.getByTestId('player-scroll').evaluate((el) => el.scrollTop)).toBe(0);
    });
  }
  test('tab labels stay readable inside the visible iPhone viewport', async ({ page, context }) => {
    await page.setViewportSize({ width: 390, height: 844 });
    await standalone(context);
    await phoneInsets(context);
    // Reproduce iOS standalone innerHeight omitting safe areas from a full-screen CSS viewport.
    await context.addInitScript(() =>
      Object.defineProperty(window, 'innerHeight', { configurable: true, get: () => 780 }),
    );
    await service(context);
    await connect(page);
    const bar = await page.getByTestId('bottom-navigation').boundingBox();
    expect(Math.round(bar!.y + bar!.height)).toBe(844);
    for (const name of ['Home', 'Playlists', 'Library', 'Search']) {
      const label = page.getByRole('tab', { name, exact: true }).getByText(name, { exact: true });
      const rect = await label.boundingBox();
      expect(rect!.height).toBeGreaterThanOrEqual(18);
      expect(rect!.y + rect!.height).toBeLessThanOrEqual(bar!.y + bar!.height - 34);
      expect(await label.evaluate((el) => el.scrollWidth <= el.clientWidth)).toBe(true);
    }
  });

  test('update notices and feedback stay below the Dynamic Island without overlapping', async ({
    page,
    context,
  }) => {
    await standalone(context);
    await phoneInsets(context);
    await context.addInitScript(() => {
      const registration = {
        waiting: {},
        active: { state: 'activated' },
        addEventListener() {},
        async update() {},
      };
      Object.defineProperty(navigator, 'serviceWorker', {
        configurable: true,
        value: {
          controller: {},
          ready: Promise.resolve(registration),
          async register() {
            return registration;
          },
          async getRegistration() {
            return registration;
          },
        },
      });
    });
    await service(context);
    await connect(page);
    const notice = page.getByTestId('app-update-notice');
    await expect(notice.getByText('An update is ready.', { exact: true })).toBeVisible();
    expect((await notice.boundingBox())!.y).toBeGreaterThanOrEqual(59);
    await page.getByRole('tab', { name: 'Playlists', exact: true }).click();
    await page.getByRole('button', { name: 'Create playlist', exact: true }).click();
    await page.getByRole('textbox', { name: 'Playlist name' }).fill('Safe area check');
    await page.getByRole('button', { name: 'Create playlist', exact: true }).click();
    const toast = page.getByText('Your playlist is ready', { exact: true });
    await expect(toast).toBeVisible();
    await expect
      .poll(async () => {
        const update = await notice.boundingBox(),
          feedback = await toast.boundingBox();
        return !!update && !!feedback && feedback.y >= update.y + update.height;
      })
      .toBe(true);
  });

  test('page edges allow native bounce and the viewport recovers after keyboard dismissal', async ({
    page,
    context,
  }) => {
    await page.setViewportSize({ width: 390, height: 844 });
    await standalone(context);
    await phoneInsets(context);
    await service(context);
    await connect(page);
    const home = page.getByTestId('page-scroll').first();
    expect(await home.evaluate((el) => getComputedStyle(el).overscrollBehaviorY)).toBe('contain');
    await page.getByRole('tab', { name: 'Playlists', exact: true }).click();
    const input = page.getByRole('textbox', { name: 'Find a playlist', exact: true });
    await input.focus();
    await page.evaluate(() => {
      Object.defineProperty(window.visualViewport!, 'height', {
        configurable: true,
        get: () => 430,
      });
      window.visualViewport!.dispatchEvent(new Event('resize'));
    });
    const bar = page.getByTestId('bottom-navigation');
    await expect
      .poll(async () => {
        const rect = (await bar.boundingBox())!;
        return Math.round(rect.y + rect.height);
      })
      .toBe(430);
    await input.blur();
    await expect
      .poll(async () => {
        const rect = (await bar.boundingBox())!;
        return Math.round(rect.y + rect.height);
      })
      .toBe(844);
    expect(
      await page
        .getByTestId('playlists-scroll')
        .evaluate((el) => getComputedStyle(el).overscrollBehaviorY),
    ).toBe('contain');
    expect(await page.evaluate(() => document.scrollingElement!.scrollTop)).toBe(0);
  });

  test('page ends reserve only the space used by the visible player', async ({ page, context }) => {
    await page.setViewportSize({ width: 390, height: 844 });
    await standalone(context);
    await phoneInsets(context);
    await service(context);
    await connect(page);
    await page.getByRole('tab', { name: 'Playlists', exact: true }).click();
    const shortList = page.getByTestId('playlists-scroll');
    await shortList.evaluate((el) => {
      el.scrollTop = 100000;
    });
    expect(await shortList.evaluate((el) => el.scrollTop)).toBe(0);
    await page.getByRole('tab', { name: 'Library', exact: true }).click();
    const list = page.getByTestId('catalog-scroll');
    await expect(page.getByText('40 songs', { exact: true })).toBeVisible();
    const last = list.getByRole('button', { name: /^More options for / }).last();
    await expect
      .poll(async () => {
        await list.evaluate((el) => {
          el.scrollTop = el.scrollHeight;
        });
        const frame = (await list.boundingBox())!,
          row = (await last.boundingBox())!;
        return Math.abs(frame.y + frame.height - (row.y + row.height));
      })
      .toBeLessThanOrEqual(40);
    await list.evaluate((el) => {
      el.scrollTop = 0;
    });
    await page.getByRole('button', { name: 'Play Weightless', exact: true }).click();
    const dock = page.getByRole('button', { name: 'Open now playing', exact: true });
    await expect(dock).toBeVisible();
    await expect
      .poll(async () => {
        await list.evaluate((el) => {
          el.scrollTop = el.scrollHeight;
        });
        const player = (await dock.boundingBox())!,
          row = (await last.boundingBox())!;
        return Math.abs(player.y - (row.y + row.height));
      })
      .toBeLessThanOrEqual(52);
  });

  test('the waveform moves with playback and stays still with reduced motion', async ({
    page,
    context,
  }) => {
    await page.emulateMedia({ reducedMotion: 'no-preference' });
    await standalone(context);
    await service(context);
    await connect(page);
    await page.getByRole('button', { name: 'Open album The quiet between', exact: true }).click();
    await page.getByRole('button', { name: 'Play', exact: true }).click();
    await page.getByRole('button', { name: 'Go back', exact: true }).last().click();
    const bar = page
      .getByRole('button', { name: 'Open now playing', exact: true })
      .getByTestId('playback-wave')
      .locator('div')
      .first();
    const scale = () => bar.evaluate((element) => getComputedStyle(element).transform);
    const first = await scale();
    await expect.poll(scale).not.toBe(first);

    await page.getByRole('button', { name: 'Pause playback', exact: true }).click();
    await expect(page.getByRole('button', { name: 'Resume playback', exact: true })).toBeVisible();
    const rest = await scale();
    await page.emulateMedia({ reducedMotion: 'reduce' });
    await page.getByRole('button', { name: 'Resume playback', exact: true }).click();
    await expect(page.getByRole('button', { name: 'Pause playback', exact: true })).toBeVisible();
    expect(
      await bar.evaluate(async (element) => {
        await new Promise((resolve) => requestAnimationFrame(() => requestAnimationFrame(resolve)));
        return getComputedStyle(element).transform;
      }),
    ).toBe(rest);
  });

  test('song selection stays bright and in place while the audio request is pending', async ({
    page,
    context,
  }) => {
    await standalone(context);
    await service(context);
    await connect(page);
    const source = Promise.withResolvers<void>();
    await page.route('**/CreatePlaybackLink', async (route) => {
      await source.promise;
      await route.fallback();
    });
    await page.getByRole('tab', { name: 'Library', exact: true }).click();
    const song = page.getByRole('button', { name: 'Play Weightless', exact: true });
    const title = song.getByText('Weightless', { exact: true });
    try {
      const x = (await title.boundingBox())!.x;
      await song.click();
      await expect(title).toHaveCSS('color', 'rgb(183, 200, 255)');
      await expect(song.locator('..')).toHaveCSS('opacity', '1');
      expect((await title.boundingBox())!.x).toBe(x);
      await expect(song.getByTestId('playback-wave')).toBeVisible();
      await expect(page.getByRole('button', { name: 'Pause playback', exact: true })).toHaveCount(
        0,
      );
    } finally {
      source.resolve();
    }
    await expect(page.getByRole('button', { name: 'Pause playback', exact: true })).toBeVisible();
  });

  test('now playing slides up and follows a downward swipe back to the previous screen', async ({
    page,
    context,
  }) => {
    await page.emulateMedia({ reducedMotion: 'no-preference' });
    await standalone(context);
    await service(context);
    await connect(page);
    await page.getByRole('button', { name: 'Open album The quiet between', exact: true }).click();
    await page.getByRole('button', { name: 'Play', exact: true }).click();
    await expect(page.getByRole('button', { name: 'Pause playback', exact: true })).toBeVisible();
    const album = page.url();
    const opening = page.waitForFunction(() => {
      const player = document.querySelector('[data-testid="full-player"]');
      if (!player) return false;
      const translation = new DOMMatrixReadOnly(getComputedStyle(player).transform).m42;
      return translation > 24 && translation < player.clientHeight - 24;
    });
    await page.getByRole('button', { name: 'Open now playing', exact: true }).click();
    await opening;
    const player = page.getByTestId('full-player');
    const translation = () =>
      player.evaluate((el) => new DOMMatrixReadOnly(getComputedStyle(el).transform).m42);
    await expect.poll(translation).toBe(0);

    const swipe = (surface: ReturnType<Page['locator']>, type: string, distance: number) =>
      surface.evaluate(
        (element, { type, distance }) => {
          const area = element.getBoundingClientRect();
          const x = area.left + area.width / 2;
          const start =
            type === 'touchstart'
              ? area.top + area.height / 2
              : Number(element.getAttribute('data-start-y'));
          element.setAttribute('data-start-y', String(start));
          const target = document.elementFromPoint(x, start) ?? element;
          const touch = {
            identifier: 1,
            target,
            clientX: x,
            clientY: start + distance,
            pageX: x,
            pageY: start + distance,
          };
          const active = type === 'touchend' ? [] : [touch];
          // WebKit's test runner exposes Touch without a public constructor.
          const event = new Event(type, { bubbles: true, cancelable: true });
          target.dispatchEvent(Object.assign(event, { touches: active, changedTouches: [touch] }));
          return event.defaultPrevented;
        },
        { type, distance },
      );
    const slider = player.getByRole('slider', { name: 'Seek playback' });
    await swipe(slider, 'touchstart', 0);
    expect(await swipe(slider, 'touchmove', 42)).toBe(false);
    await swipe(slider, 'touchend', 42);
    const cover = player.getByLabel('The quiet between artwork', { exact: true });
    await swipe(cover, 'touchstart', 0);
    expect(await swipe(cover, 'touchmove', -24)).toBe(false);
    await swipe(cover, 'touchend', -24);
    for (const surface of [cover, player.getByText('Weightless', { exact: true })]) {
      await swipe(surface, 'touchstart', 0);
      await swipe(surface, 'touchmove', 24);
      await swipe(surface, 'touchmove', 165);
      await expect.poll(translation).toBeGreaterThan(80);
      await swipe(surface, 'touchend', 165);
      await expect(page).toHaveURL(album);
      if (surface === cover) {
        await page.getByRole('button', { name: 'Open now playing', exact: true }).click();
        await expect.poll(translation).toBe(0);
      }
    }
    await expect(page.getByRole('button', { name: 'Pause playback', exact: true })).toBeVisible();
  });

  test('the song menu keeps its contents through the reverse slide', async ({ page, context }) => {
    await page.emulateMedia({ reducedMotion: 'no-preference' });
    await standalone(context);
    await service(context);
    await connect(page);
    await page.getByRole('tab', { name: 'Library', exact: true }).click();
    await page.getByRole('button', { name: 'More options for Weightless', exact: true }).click();
    const sheet = page.getByTestId('song-menu-sheet');
    const close = page.getByRole('button', { name: 'Close menu', exact: true });
    const start = await sheet.evaluate(
      (el) =>
        new Promise<number>((resolve) => {
          const sample = () => {
            const translate = new DOMMatrixReadOnly(getComputedStyle(el).transform).m42;
            if (translate === 0) resolve(el.getBoundingClientRect().top);
            else requestAnimationFrame(sample);
          };
          sample();
        }),
    );
    const sliding = page.waitForFunction((y) => {
      const menu = document.querySelector('[data-testid="song-menu-sheet"]');
      return (
        menu && menu.getBoundingClientRect().top > y + 8 && menu.textContent?.includes('Weightless')
      );
    }, start);
    await close.click();
    await sliding;
    await expect(sheet).toHaveCount(0);
  });

  test('play feed stays active in place and direct selections replace the old queue', async ({
    page,
    context,
  }) => {
    await standalone(context);
    const backend = await service(context);
    await connect(page);
    const home = page.url();
    await page.getByRole('button', { name: 'Start play feed', exact: true }).click();
    await expect(
      page.getByRole('button', { name: 'Turn off play feed from Home', exact: true }),
    ).toBeVisible();
    await expect
      .poll(() =>
        page.evaluate(
          () => (window as Window & { pwaAudio?: HTMLAudioElement }).pwaAudio?.currentTime || 0,
        ),
      )
      .toBeGreaterThan(0.05);
    expect(page.url()).toBe(home);
    expect(backend.feedRequests).toHaveLength(1);
    expect(backend.feedRequests[0].seedTrackId || '').toBe('');
    await page.getByRole('tab', { name: 'Library', exact: true }).click();
    const dock = page.getByRole('button', { name: 'Open now playing', exact: true });
    await expect(dock.getByTestId('playback-wave')).toBeVisible();
    await expect(page.getByRole('button', { name: 'Turn off play feed', exact: true })).toHaveCount(
      0,
    );
    await page.getByRole('button', { name: 'Albums', exact: true }).click();
    await page.getByRole('button', { name: 'Open album Blue hour', exact: true }).click();
    await page.getByRole('button', { name: 'Play', exact: true }).click();
    await expect.poll(() => backend.feedRequests.at(-1)?.seedTrackId).toBe('track-1-0');
    expect(backend.feedRequests.at(-1)?.queuedTrackIds).toEqual(['track-1-0']);
    expect(backend.feedRequests.at(-1)?.cursor || '').toBe('');
    const source = await page.evaluate(
      () => (window as Window & { pwaAudio?: HTMLAudioElement }).pwaAudio?.src,
    );
    await dock.click();
    await expect(page.getByTestId('full-player')).toBeVisible();
    const address = page.url();
    await page.getByRole('button', { name: 'Turn off play feed', exact: true }).click();
    await expect(page.getByRole('button', { name: 'Turn off play feed', exact: true })).toHaveCount(
      0,
    );
    const feedToggle = page.getByRole('button', { name: 'Turn on play feed', exact: true });
    await expect(feedToggle).toBeVisible();
    expect(page.url()).toBe(address);
    expect(
      await page.evaluate(() => (window as Window & { pwaAudio?: HTMLAudioElement }).pwaAudio?.src),
    ).toBe(source);
    expect(
      await page.evaluate(
        () => (window as Window & { pwaAudio?: HTMLAudioElement }).pwaAudio?.paused,
      ),
    ).toBe(false);
    await feedToggle.click();
    await expect(
      page.getByRole('button', { name: 'Turn off play feed', exact: true }),
    ).toBeVisible();
  });
  test('compact tabs fill the viewport and keep home-indicator padding inside the bar', async ({
    page,
    context,
  }, info) => {
    await page.setViewportSize({ width: 390, height: 844 });
    await standalone(context);
    // Model a notched iPhone's safe-area values; desktop WebKit has no OS notch.
    await context.addInitScript(() => {
      const computed = window.getComputedStyle.bind(window);
      window.getComputedStyle = (element, pseudo) => {
        const style = computed(element, pseudo);
        if ((element as HTMLElement).style?.paddingBottom.includes('safe-area-inset-bottom'))
          return new Proxy(style, {
            get: (target, key) =>
              key === 'paddingBottom'
                ? '34px'
                : key === 'paddingTop'
                  ? '59px'
                  : Reflect.get(target, key, target),
          });
        return style;
      };
    });
    await service(context);
    await connect(page);
    await page.getByRole('tab', { name: 'Library', exact: true }).click();
    await expect(page.getByRole('heading', { name: 'Your library', exact: true })).toBeVisible();
    await expect(page.getByRole('textbox', { name: 'Search your songs' })).toBeVisible();
    await expect(page.getByRole('tab')).toHaveCount(4);
    const background = page.getByRole('tablist').locator('..');
    const bar = await background.boundingBox();
    expect(bar).not.toBeNull();
    expect(Math.abs(bar!.y + bar!.height - 844)).toBeLessThanOrEqual(1);
    expect(bar!.height).toBeLessThanOrEqual(86);
    expect(await background.evaluate((el) => getComputedStyle(el).paddingBottom)).toBe('34px');
    await page.waitForTimeout(350);
    await page.screenshot({ path: info.outputPath('library.png') });
    await page.setViewportSize({ width: 320, height: 740 });
    const search = page.getByRole('textbox', { name: 'Search your songs' });
    const downloads = page.getByRole('button', { name: 'On this device · No downloads' });
    const downloadBox = (await downloads.boundingBox())!;
    const searchBox = (await search.boundingBox())!;
    for (const name of ['Songs', 'Albums', 'Artists', 'Playlists']) {
      const chip = (await page.getByRole('button', { name, exact: true }).boundingBox())!;
      expect(chip.y).toBeGreaterThan(searchBox.y + searchBox.height);
      expect(chip.y + chip.height).toBeLessThan(downloadBox.y);
      expect(chip.x + chip.width).toBeLessThan(320);
    }
    await page.screenshot({ path: info.outputPath('library-narrow.png') });
    await downloads.click();
    await expect(page.getByRole('heading', { name: 'On this device' })).toBeVisible();
    await page.getByRole('button', { name: 'Go back', exact: true }).click();
    await page.setViewportSize({ width: 844, height: 390 });
    await expect
      .poll(async () => {
        const rect = await background.boundingBox();
        return Math.round(rect!.y + rect!.height);
      })
      .toBe(390);
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(
      true,
    );
    await page.getByRole('tab', { name: 'Playlists', exact: true }).click();
    const cover = page
      .getByRole('button', { name: 'Open playlist The slow hours', exact: true })
      .locator('[aria-label="The slow hours artwork"]');
    await expect(cover.locator('img[src]')).toHaveCount(4);
    const tiles = await cover.locator('img').evaluateAll((images) =>
      images.map((image) => {
        const { x, y, width, height } = image.getBoundingClientRect();
        return { x: Math.round(x), y: Math.round(y), width, height };
      }),
    );
    expect(tiles.map(({ width, height }) => [width, height])).toEqual(Array(4).fill([25, 25]));
    expect(new Set(tiles.map(({ x }) => x)).size).toBe(2);
    expect(new Set(tiles.map(({ y }) => y)).size).toBe(2);
  });

  for (const feed of [false, true]) {
    test(`background ${feed ? 'feed' : 'queue'} advances on ended without a final timeupdate or reopening`, async ({
      page,
      context,
    }) => {
      await standalone(context);
      await context.addInitScript(() => {
        const createURL = URL.createObjectURL;
        const bufferedAudio: string[] = [];
        Object.assign(window, { bufferedAudio });
        URL.createObjectURL = (object) => {
          const url = createURL(object);
          if (object instanceof Blob && object.type.startsWith('audio/')) bufferedAudio.push(url);
          return url;
        };
      });
      const backend = await service(context, { shortAudio: true });
      await connect(page);
      if (feed) await page.getByRole('button', { name: 'Start play feed', exact: true }).click();
      else {
        await page
          .getByRole('button', { name: 'Open album The quiet between', exact: true })
          .click();
        await page.getByRole('button', { name: 'Play', exact: true }).click();
      }
      await expect
        .poll(() => backend.reports.filter((r) => r.method === 'StartListeningSession').length)
        .toBe(1);
      await expect.poll(() => backend.playbackLinks.length).toBeGreaterThanOrEqual(2);
      await expect
        .poll(() =>
          page.evaluate(
            () => (window as Window & { pwaAudio?: HTMLAudioElement }).pwaAudio?.currentTime || 0,
          ),
        )
        .toBeGreaterThan(0.1);
      const bufferedURL = await page.evaluate(async () => {
        const w = window as Window & { bufferedAudio?: string[] };
        while (!w.bufferedAudio?.length) await new Promise((resolve) => setTimeout(resolve, 10));
        return w.bufferedAudio[0];
      });
      const first = backend.reports.find((r) => r.method === 'StartListeningSession')!.body.trackId;
      // Simulate iOS deferring a new media request while the PWA is hidden.
      await page.route('**/preview-audio/**', (route) => route.abort());
      await page.evaluate(() => {
        const w = window as Window & {
          pwaAudio?: HTMLAudioElement;
          originalAudio?: HTMLAudioElement;
        };
        w.originalAudio = w.pwaAudio;
        Object.defineProperty(document, 'visibilityState', {
          configurable: true,
          get: () => 'hidden',
        });
        Object.defineProperty(document, 'hidden', { configurable: true, get: () => true });
        document.dispatchEvent(new Event('visibilitychange'));
        // Reproduce the missing/throttled timeupdate at the end of a background song.
        w.pwaAudio!.addEventListener('timeupdate', (event) => event.stopImmediatePropagation(), {
          capture: true,
        });
      });
      await expect
        .poll(
          () =>
            backend.reports.filter((r) => r.method === 'StartListeningSession').at(-1)?.body
              .trackId,
        )
        .not.toBe(first);
      await expect
        .poll(() =>
          page.evaluate((buffered) => {
            const w = window as Window & {
              pwaAudio?: HTMLAudioElement;
              originalAudio?: HTMLAudioElement;
            };
            return (
              w.pwaAudio === w.originalAudio &&
              w.pwaAudio?.src === buffered &&
              !w.pwaAudio.paused &&
              w.pwaAudio.currentTime > 0
            );
          }, bufferedURL),
        )
        .toBe(true);
      await expect
        .poll(
          () =>
            backend.reports.find((r) => r.method === 'FinishListeningSession')?.body.changeReason,
        )
        .toBe('ended');
    });
  }

  test('temporary audio focus loss resumes when allowed while explicit pause stays paused', async ({
    page,
    context,
  }) => {
    await standalone(context);
    await context.addInitScript(() => {
      const session = Object.assign(new EventTarget(), { type: 'auto', state: 'active' });
      Object.defineProperty(navigator, 'audioSession', { configurable: true, value: session });
      (window as Window & { audioFocus?: (state: string) => void }).audioFocus = (state) => {
        session.state = state;
        session.dispatchEvent(new Event('statechange'));
      };
    });
    await service(context);
    await connect(page);
    await page.getByRole('button', { name: 'Open album The quiet between', exact: true }).click();
    await page.getByRole('button', { name: 'Play', exact: true }).click();
    await expect
      .poll(() =>
        page.evaluate(
          () => (window as Window & { pwaAudio?: HTMLAudioElement }).pwaAudio?.currentTime || 0,
        ),
      )
      .toBeGreaterThan(0.1);
    await page.evaluate(() => {
      const w = window as Window & {
        pwaAudio?: HTMLAudioElement;
        audioFocus?: (state: string) => void;
      };
      w.audioFocus!('interrupted');
      w.pwaAudio!.pause();
    });
    await expect(page.getByRole('button', { name: 'Resume playback', exact: true })).toBeVisible();
    await page.evaluate(() =>
      (window as Window & { audioFocus?: (state: string) => void }).audioFocus!('active'),
    );
    await expect(page.getByRole('button', { name: 'Pause playback', exact: true })).toBeVisible();
    await page.getByRole('button', { name: 'Pause playback', exact: true }).click();
    await page.evaluate(() => {
      const w = window as Window & { audioFocus?: (state: string) => void };
      w.audioFocus!('interrupted');
      w.audioFocus!('active');
    });
    await expect(page.getByRole('button', { name: 'Resume playback', exact: true })).toBeVisible();
    expect(
      await page.evaluate(
        () => (window as Window & { pwaAudio?: HTMLAudioElement }).pwaAudio!.paused,
      ),
    ).toBe(true);
  });

  test('stream starts directly and artwork stays stable across playback ticks', async ({
    page,
    context,
  }) => {
    await standalone(context);
    const backend = await service(context);
    await connect(page);
    await page.getByRole('button', { name: 'Open album The quiet between', exact: true }).click();
    const start = Date.now();
    await page.getByRole('button', { name: 'Play', exact: true }).click();
    await expect
      .poll(
        () =>
          page.evaluate(
            () => (window as Window & { pwaAudio?: HTMLAudioElement }).pwaAudio?.currentTime || 0,
          ),
        { timeout: 2500 },
      )
      .toBeGreaterThan(0.1);
    expect(Date.now() - start).toBeLessThan(2500);
    expect(
      await page.evaluate(() => (window as Window & { pwaAudio?: HTMLAudioElement }).pwaAudio?.src),
    ).toBe(origin + '/preview-audio');
    await page.getByRole('button', { name: 'Open now playing' }).click();
    const image = page
      .getByLabel('The quiet between artwork', { exact: true })
      .filter({ visible: true })
      .last()
      .locator('img');
    await expect(image).toHaveAttribute('src', /^blob:/);
    const source = await image.getAttribute('src'),
      requests = backend.artworkRequests.length;
    await expect
      .poll(() =>
        page.evaluate(
          () => (window as Window & { pwaAudio?: HTMLAudioElement }).pwaAudio?.currentTime || 0,
        ),
      )
      .toBeGreaterThan(3);
    expect(await image.getAttribute('src')).toBe(source);
    expect(backend.artworkRequests.length).toBe(requests);
  });

  test('lock-screen metadata includes readable artwork and follows the playing song', async ({
    page,
    context,
  }) => {
    await standalone(context);
    await service(context);
    await connect(page);
    await page.getByRole('button', { name: 'Open album The quiet between', exact: true }).click();
    await page.getByRole('button', { name: 'Play', exact: true }).click();
    await expect
      .poll(() => page.evaluate(() => navigator.mediaSession.metadata?.artwork.length))
      .toBe(1);
    const first = await page.evaluate(async () => {
      const metadata = navigator.mediaSession.metadata!;
      const image = new Image();
      const loaded = new Promise<void>((resolve, reject) => {
        image.onload = () => resolve();
        image.onerror = () => reject(new Error('Lock-screen artwork is not readable'));
      });
      image.src = metadata.artwork[0].src;
      await loaded;
      return {
        title: metadata.title,
        artist: metadata.artist,
        album: metadata.album,
        width: image.naturalWidth,
        src: metadata.artwork[0].src,
      };
    });
    expect(first).toMatchObject({
      title: 'Weightless',
      artist: 'Rowan Hale',
      album: 'The quiet between',
    });
    expect(first.width).toBeGreaterThan(0);
    await page.getByRole('button', { name: 'Next song', exact: true }).click();
    await expect
      .poll(() => page.evaluate(() => navigator.mediaSession.metadata?.title))
      .toBe('A little further');
    await expect
      .poll(() => page.evaluate(() => navigator.mediaSession.metadata?.artwork.length))
      .toBe(1);
    expect(await page.evaluate(() => navigator.mediaSession.metadata?.artwork[0].src)).not.toBe(
      first.src,
    );
    const audioState = () =>
      page.evaluate(() => ({
        state: navigator.mediaSession.playbackState,
        title: navigator.mediaSession.metadata?.title || null,
        hasSource: !!(window as Window & { pwaAudio?: HTMLAudioElement }).pwaAudio?.hasAttribute(
          'src',
        ),
      }));
    await page.evaluate(() => {
      Object.defineProperty(document, 'visibilityState', { configurable: true, value: 'hidden' });
      document.dispatchEvent(new Event('visibilitychange'));
    });
    await expect
      .poll(audioState)
      .toEqual({ state: 'playing', title: 'A little further', hasSource: true });
    await page.evaluate(() =>
      window.dispatchEvent(new PageTransitionEvent('pagehide', { persisted: true })),
    );
    await expect.poll(audioState).toEqual({ state: 'none', title: null, hasSource: false });
    await page.evaluate(() => {
      Reflect.deleteProperty(document, 'visibilityState');
      window.dispatchEvent(new PageTransitionEvent('pageshow', { persisted: true }));
      document.dispatchEvent(new Event('visibilitychange'));
    });
    await page.getByRole('button', { name: 'Resume playback', exact: true }).click();
    await expect
      .poll(audioState)
      .toEqual({ state: 'playing', title: 'A little further', hasSource: true });
  });

  test('large playlists start before remaining metadata arrives and keep the full queue', async ({
    page,
    context,
  }) => {
    await standalone(context);
    await service(context, { largePlaylist: true, slowRemainder: true });
    await connect(page);
    await page.getByRole('tab', { name: 'Playlists', exact: true }).click();
    await page.getByRole('button', { name: 'Open playlist The slow hours', exact: true }).click();
    await expect(page.getByText('Loading the rest of your playlist…')).toBeVisible();
    await page.getByRole('button', { name: 'Play', exact: true }).click();
    await expect
      .poll(
        () =>
          page.evaluate(
            () => (window as Window & { pwaAudio?: HTMLAudioElement }).pwaAudio?.currentTime || 0,
          ),
        { timeout: 2500 },
      )
      .toBeGreaterThan(0.1);
    await page.getByRole('button', { name: 'Open now playing' }).click();
    await page.getByRole('button', { name: 'Open play queue' }).click();
    await expect(
      page.getByTestId('queue-scroll').getByText('40 songs', { exact: true }),
    ).toBeVisible();
  });

  test('editing a long playlist preserves scroll while moving and removing songs', async ({
    page,
    context,
  }) => {
    await standalone(context);
    await service(context, { largePlaylist: true });
    await connect(page);
    await page.getByRole('tab', { name: 'Playlists', exact: true }).click();
    await page.getByRole('button', { name: 'Open playlist The slow hours', exact: true }).click();
    await page.getByRole('button', { name: 'Edit playlist', exact: true }).click();
    const move = page.getByRole('button', { name: 'Move song 20 down', exact: true });
    await move.scrollIntoViewIfNeeded();
    const before = await move.boundingBox();
    await move.click();
    await expect(
      page.getByRole('button', { name: 'Move song 20 down', exact: true }),
    ).toBeVisible();
    const after = await page
      .getByRole('button', { name: 'Move song 20 down', exact: true })
      .boundingBox();
    expect(Math.abs(after!.y - before!.y)).toBeLessThan(4);
    await page.getByRole('button', { name: 'Remove song 20', exact: true }).click();
    await expect(
      page.getByRole('button', { name: 'Move song 20 down', exact: true }),
    ).toBeVisible();
    const removed = await page
      .getByRole('button', { name: 'Move song 20 down', exact: true })
      .boundingBox();
    expect(Math.abs(removed!.y - before!.y)).toBeLessThan(4);
    await page.getByRole('button', { name: 'Save changes', exact: true }).click();
    await expect(page.getByText('39 songs ·', { exact: false }).last()).toBeVisible();
  });

  test('tab taps keep the navigation in place and swipes stay on the current page', async ({
    page,
    context,
  }) => {
    await standalone(context);
    await service(context);
    await connect(page);
    const surface = page.getByTestId('page-scroll').filter({ visible: true });
    const bar = page.getByTestId('bottom-navigation');
    const initial = await bar.boundingBox();
    async function swipe(x: number, y: number, endX: number, endY: number) {
      await surface.dispatchEvent('touchstart', {
        touches: [{ identifier: 0, pageX: x, pageY: y, clientX: x, clientY: y }],
        changedTouches: [{ identifier: 0, pageX: x, pageY: y, clientX: x, clientY: y }],
      });
      await surface.dispatchEvent('touchend', {
        touches: [],
        changedTouches: [{ identifier: 0, pageX: endX, pageY: endY, clientX: endX, clientY: endY }],
      });
    }
    await swipe(300, 180, 100, 180);
    await expect(page.getByRole('heading', { name: 'Home', exact: true })).toBeVisible();
    await swipe(10, 180, 200, 180);
    await expect(page.getByRole('heading', { name: 'Home', exact: true })).toBeVisible();
    await page.getByRole('button', { name: 'Browse albums', exact: true }).click();
    await expect(page.getByRole('heading', { name: 'Your library', exact: true })).toBeVisible();
    await expect(
      page.getByRole('button', { name: 'Open album Blue hour', exact: true }),
    ).toBeVisible();
    expect(await bar.boundingBox()).toEqual(initial);
  });
});

test('OAuth return in a new app window uses its durable per-state PKCE record', async ({
  page,
  context,
}) => {
  await standalone(context);
  const backend = await service(context, { handoff: true });
  await page.goto('/app/');
  await page.getByRole('button', { name: 'Sign in', exact: true }).click();
  await expect.poll(backend.callback).not.toBe('');
  const returned = await context.newPage();
  await returned.goto(backend.callback());
  await expect(returned.getByRole('heading', { name: 'Home' })).toBeVisible();
  await expect(returned).not.toHaveURL(/code=/);
});
test('OAuth return supports online listening when writing the browser credential stalls', async ({
  page,
  context,
}) => {
  await standalone(context);
  const backend = await service(context, { handoff: true });
  await page.addInitScript(() => {
    const close = IDBDatabase.prototype.close;
    IDBDatabase.prototype.close = function () {
      if (this.name === 'wavelength-device-v1') sessionStorage.setItem('storage-closed', 'yes');
      return close.call(this);
    };
  });
  await page.goto('/app/');
  await page.getByRole('button', { name: 'Sign in', exact: true }).click();
  await expect.poll(backend.callback).not.toBe('');
  await expect(page.getByText('Continue in Wavelength.')).toBeVisible();
  expect(await page.evaluate(() => sessionStorage.getItem('storage-closed'))).toBe('yes');
  const returned = await context.newPage();
  await returned.clock.install();
  await returned.addInitScript(() => {
    if (!location.pathname.endsWith('/oauth/callback')) return;
    const put = IDBObjectStore.prototype.put;
    IDBObjectStore.prototype.put = function (value, key) {
      const request = put.call(this, value, key);
      if (key === 'credential:wavelength.oauth.grant.v1') {
        // Keep a real transaction open until the app aborts it.
        const keepOpen = () => {
          this.get(key).onsuccess = keepOpen;
        };
        request.onsuccess = keepOpen;
        this.transaction.addEventListener('abort', () => {
          document.documentElement.dataset.storageAborted = 'true';
        });
        document.documentElement.dataset.storageStalled = 'true';
      }
      return request;
    };
  });
  await returned.goto(backend.callback());
  await returned.waitForFunction(() => document.documentElement.dataset.storageStalled === 'true');
  const userLookup = returned.waitForRequest('**/wavelength.v1.UserDataService/GetCurrentUser');
  await returned.clock.fastForward(11000);
  await returned.waitForFunction(() => document.documentElement.dataset.storageAborted === 'true');
  expect((await userLookup).headers().authorization).toBe('Bearer test-access-0');
  await expect(
    returned.getByText('Device storage is unavailable. You’re signed in for online listening.'),
  ).toBeVisible();
  await expect(returned.getByRole('heading', { name: 'Home' })).toBeVisible();
  await expect(returned).not.toHaveURL(/code=/);
  await returned.goto('/app/');
  await expect(returned.getByRole('button', { name: 'Sign in', exact: true })).toBeVisible();
});
test('OAuth return can use the originating tab when device storage is unavailable', async ({
  page,
  context,
}) => {
  await standalone(context);
  await service(context);
  await page.addInitScript(() => {
    if (!location.pathname.endsWith('/oauth/callback')) return;
    IDBFactory.prototype.open = () => {
      throw new DOMException('Storage unavailable after redirect', 'InvalidStateError');
    };
  });
  await page.goto('/app/');
  await page.getByRole('button', { name: 'Sign in', exact: true }).click();
  await expect(page.getByRole('heading', { name: 'Home' })).toBeVisible();
  await expect(
    page.getByText('Device storage is unavailable. You’re signed in for online listening.'),
  ).toBeVisible();
  await expect(page).not.toHaveURL(/code=/);
});
test('complete download cold-starts offline with expired credentials, plays and seeks with artwork and lyrics', async ({
  page,
  context,
}) => {
  await standalone(context);
  const backend = await service(context);
  await connect(page);
  await downloadSong(page);
  backend.offline(true);
  await expire(page);
  await context.setOffline(true);
  await page.close();
  page = await context.newPage();
  await page.goto('/app/settings');
  await expect(page.getByText('Alex Morgan', { exact: true })).toBeVisible();
  await page.goto('/app/on-device');
  await expect(page.getByRole('heading', { name: 'On this device' })).toBeVisible();
  await expect(page.getByText('1 complete songs', { exact: false })).toBeVisible();
  await page.getByRole('button', { name: 'Play downloaded music', exact: true }).click();
  await page.getByRole('button', { name: 'Open now playing' }).click();
  await expect(page.getByRole('button', { name: 'Pause song', exact: true })).toBeVisible();
  await expect
    .poll(() =>
      page.evaluate(
        () => (window as Window & { pwaAudio?: HTMLAudioElement }).pwaAudio?.currentTime || 0,
      ),
    )
    .toBeGreaterThan(0);
  await page.getByRole('button', { name: 'Open lyrics' }).click();
  await page.getByRole('button', { name: 'Seek to lyric: Somewhere we begin again' }).click();
  await expect
    .poll(() =>
      page.evaluate(
        () => (window as Window & { pwaAudio?: HTMLAudioElement }).pwaAudio?.currentTime || 0,
      ),
    )
    .toBeGreaterThan(12);
  expect(backend.refreshes()).toBe(0);
  backend.offline(false);
  await context.setOffline(false);
  await expect
    .poll(() => backend.reports.filter((event) => event.method === 'StartListeningSession').length)
    .toBeGreaterThan(0);
  expect(
    backend.reports.find((event) => event.method === 'StartListeningSession')?.body,
  ).toMatchObject({ countPlay: true, occurredAt: expect.any(String) });
});
test('partial media never becomes a completed download', async ({ page, context }) => {
  await standalone(context);
  await service(context, { partial: true });
  await connect(page);
  await page.getByRole('tab', { name: 'Library', exact: true }).click();
  await page.getByRole('button', { name: 'More options for Weightless', exact: true }).click();
  await page.getByRole('button', { name: 'Download to device', exact: true }).click();
  await expect(page.getByRole('alert')).toContainText('complete audio file');
  await expect(page.getByRole('button', { name: 'On this device · No downloads' })).toBeVisible();
});
test('browser quota errors leave no completed song', async ({ page, context }) => {
  await standalone(context);
  await service(context);
  await connect(page);
  await page.evaluate(() => {
    const put = Cache.prototype.put;
    Cache.prototype.put = function (request, response) {
      if (String(request).includes('/app/_local/'))
        return Promise.reject(new DOMException('Quota exceeded', 'QuotaExceededError'));
      return put.call(this, request, response);
    };
  });
  await page.getByRole('tab', { name: 'Library', exact: true }).click();
  await page.getByRole('button', { name: 'More options for Weightless', exact: true }).click();
  await page.getByRole('button', { name: 'Download to device', exact: true }).click();
  await expect(page.getByRole('button', { name: 'On this device · No downloads' })).toBeVisible();
  await expect(page.getByRole('alert')).toBeVisible();
});
test('durable refresh is serialized across windows', async ({ page, context }) => {
  await standalone(context);
  const backend = await service(context);
  await connect(page);
  await expire(page);
  const other = await context.newPage();
  await Promise.all([page.reload(), other.goto('/app/library')]);
  await expect(other.getByRole('heading', { name: 'Your library', exact: true })).toBeVisible();
  await expect(page.getByRole('heading', { name: 'Home' })).toBeVisible();
  await expect.poll(backend.refreshes).toBe(1);
});

test('revoked online authorization keeps downloaded music accessible and asks to reconnect', async ({
  page,
  context,
}) => {
  await standalone(context);
  await service(context, { revoked: true });
  await connect(page);
  await downloadSong(page);
  await expire(page);
  await page.close();
  page = await context.newPage();
  await page.goto('/app/on-device');
  await expect(
    page.getByRole('button', { name: 'Reconnect your account', exact: true }),
  ).toBeVisible();
  await expect(page.getByText('1 complete songs', { exact: false })).toBeVisible();
  await page.getByRole('button', { name: 'Play downloaded music', exact: true }).click();
  await page.getByRole('button', { name: 'Open now playing' }).click();
  await expect(page.getByRole('button', { name: 'Pause song', exact: true })).toBeVisible();
});

test('album downloads save every song and desktop installed mode exposes the same controls', async ({
  page,
  context,
}) => {
  await page.setViewportSize({ width: 1280, height: 900 });
  await standalone(context);
  await service(context);
  await connect(page);
  await page.getByRole('button', { name: 'Open album The quiet between', exact: true }).click();
  await page.getByRole('button', { name: 'Download collection to device', exact: true }).click();
  await expect(
    page.getByRole('button', { name: 'Saved on this device', exact: true }),
  ).toBeVisible();
  await page.goto('/app/on-device');
  await expect(page.getByText('5 complete songs', { exact: false })).toBeVisible();
});

test('a new worker waits during playback and preserves credentials, queue and downloads on restart', async ({
  page,
  context,
}) => {
  await standalone(context);
  await service(context);
  await connect(page);
  await downloadSong(page);
  await page.getByRole('button', { name: 'Play Weightless', exact: true }).click();
  await expect(page.getByRole('button', { name: 'Open now playing' })).toBeVisible();
  await expect
    .poll(() =>
      page.evaluate(
        () => (window as Window & { pwaAudio?: HTMLAudioElement }).pwaAudio?.currentTime || 0,
      ),
    )
    .toBeGreaterThan(1);
  await page.request.post('/__test/update');
  await page.evaluate(async () => {
    await (await navigator.serviceWorker.getRegistration('/app/'))?.update();
  });
  await expect(page.getByText('An update is ready.', { exact: false })).toBeVisible();
  expect(
    await page.evaluate(
      () => !(window as Window & { pwaAudio?: HTMLAudioElement }).pwaAudio?.paused,
    ),
  ).toBe(true);
  await page.close();
  page = await context.newPage();
  await page.goto('/app/on-device');
  await expect(page.getByText('1 complete songs', { exact: false })).toBeVisible();
  await expect(page.getByRole('button', { name: 'Open now playing' })).toBeVisible();
  await expect(page.getByRole('button', { name: 'Sign in', exact: true })).toHaveCount(0);
});

test('switching accounts isolates downloads; explicit offline sign-out clears local credentials and data', async ({
  page,
  context,
}) => {
  await standalone(context);
  const backend = await service(context);
  await connect(page);
  await downloadSong(page);
  backend.user('different-listener');
  await page.goto('/app/settings');
  await page.getByRole('button', { name: 'Reconnect account', exact: true }).click();
  await expect(page.getByRole('heading', { name: 'Home' })).toBeVisible();
  await page.getByRole('tab', { name: 'Library', exact: true }).click();
  await expect(page.getByRole('button', { name: 'On this device · No downloads' })).toBeVisible();
  backend.user('preview-user');
  await page.goto('/app/settings');
  await page.getByRole('button', { name: 'Reconnect account', exact: true }).click();
  await expect(page.getByRole('heading', { name: 'Home' })).toBeVisible();
  // The original profile's ID comes from the fixture, rather than an email or token.
  await page.goto('/app/on-device');
  await expect(page.getByText('1 complete songs', { exact: false })).toBeVisible();
  backend.offline(true);
  await context.setOffline(true);
  await page.goto('/app/settings');
  await page.getByRole('button', { name: 'Sign out', exact: true }).click();
  await expect(page.getByRole('button', { name: 'Sign in', exact: true })).toBeVisible();
  await page.reload();
  await expect(page.getByRole('button', { name: 'Sign in', exact: true })).toBeVisible();
});

test('a legacy redirected shell survives an update and full browser shutdown offline', async ({
  request,
}) => {
  const profile = await mkdtemp(join(tmpdir(), 'wavelength-pwa-upgrade-'));
  let browser: BrowserContext | undefined;
  try {
    await request.post(origin + '/__test/legacy');
    browser = await chromium.launchPersistentContext(profile, { headless: true });
    let page = await browser.newPage();
    await page.goto(origin + '/app/');
    await page.waitForFunction(() => !!navigator.serviceWorker.controller);
    const legacyKey = await page.evaluate(async () => {
      const key = (await caches.keys()).find((key) => key.startsWith('wavelength-app-shell-'))!;
      if (!(await (await caches.open(key)).match('/app/index.html'))?.redirected)
        throw new Error('The fixture must reproduce the redirected legacy response');
      await (
        await caches.open('wavelength-device-music-v1')
      ).put('/app/_local/upgrade-probe', new Response('saved music'));
      const database = await new Promise<IDBDatabase>((resolve) => {
        const open = indexedDB.open('wavelength-device-v1');
        open.onsuccess = () => resolve(open.result);
      });
      await new Promise<void>((resolve) => {
        const transaction = database.transaction('state', 'readwrite');
        transaction.objectStore('state').put('saved session', 'upgrade-probe');
        transaction.oncomplete = () => resolve();
      });
      database.close();
      return key;
    });
    await request.post(origin + '/__test/update');
    await page.evaluate(async () => {
      await (await navigator.serviceWorker.getRegistration('/app/'))!.update();
    });
    await expect
      .poll(() =>
        page.evaluate(
          async () => (await navigator.serviceWorker.getRegistration())?.waiting?.state,
        ),
      )
      .toBe('installed');
    expect(
      await page.evaluate(async (key) => {
        return (await (await caches.open(key)).match('/app/index.html'))?.redirected;
      }, legacyKey),
    ).toBe(false);
    await browser.close();
    browser = await chromium.launchPersistentContext(profile, { headless: true });
    await browser.setOffline(true);
    page = await browser.newPage();
    await page.goto(origin + '/app/');
    await expect(page.getByRole('button', { name: 'Sign in', exact: true })).toBeVisible();
    expect(
      await page.evaluate(async () => {
        const music = await (
          await caches.open('wavelength-device-music-v1')
        ).match('/app/_local/upgrade-probe');
        const database = await new Promise<IDBDatabase>((resolve) => {
          const open = indexedDB.open('wavelength-device-v1');
          open.onsuccess = () => resolve(open.result);
        });
        const session = await new Promise<string>((resolve) => {
          const read = database.transaction('state').objectStore('state').get('upgrade-probe');
          read.onsuccess = () => resolve(read.result);
        });
        database.close();
        return { music: await music?.text(), session };
      }),
    ).toEqual({ music: 'saved music', session: 'saved session' });
  } finally {
    await browser?.close();
    await request.post(origin + '/__test/update');
    await rm(profile, { recursive: true, force: true });
  }
});
