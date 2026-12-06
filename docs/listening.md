# Listening history

`ListeningService` is available over Connect, gRPC and gRPC-Web. MCP exposes read-only queries against the same service:

| RPC | MCP tool |
| --- | --- |
| `StartListeningSession` | Not exposed through MCP |
| `ReportListeningProgress` | Not exposed through MCP |
| `FinishListeningSession` | Not exposed through MCP |
| `ListListeningSessions` | `list_listening_sessions(track_id?, artist_id?, album_id?, since?, until?, origin?, outcome?, limit?, offset?)` |

These calls record activity; audio still travels through the media endpoint.
The web player reports automatically when playback starts, every 15 seconds while
its media clock updates, on pause, on seeks made through the player, and on track
changes. Pausing and resuming retain the same session. Listening time excludes
pauses, buffering and seek jumps. Origin is `direct` for a selection, `queue` for
subsequent queued tracks, or `restored` when resuming the saved queue. Outcome is
`completed` at the end, `skipped` when changing tracks, or `stopped` on player
teardown. An interrupted client can leave an unfinished session; no skip or
completion is inferred. Reporting is best effort, so abrupt tab closure can lose
the last interval. Failed starts retry on the next report with the same ID.

Each SQLite record contains the track's metadata snapshot, artist and album IDs,
timestamps, cumulative listened milliseconds, last position, origin and
outcome. Metadata survives subsequent library changes. List queries combine
supplied filters, ordered newest first with an ID tie breaker; defaults are 100
rows with a maximum of 500. `since` is inclusive and `until` exclusive, both based
on session start time. RPC timestamps use protobuf Timestamp; MCP uses RFC3339.
Artist/album filters use local catalog IDs returned by library browsing, including
its album-artist grouping. Origin and outcome filters accept the values above.

Reusing a request ID with the same track and origin returns the original session.
A different input with that ID conflicts. Cumulative time cannot decrease;
finished sessions cannot be reopened or assigned a different outcome. Sessions are
isolated by authenticated owner and library root. Reading requires a named OIDC
identity and `wavelength:read`; reporting also requires `wavelength:write`.
Browser sessions use their usual CSRF protection. Static development tokens do
not represent a listener.

Anonymous share visitors and raw audio requests are not added to the owner's
personal history. External players using direct URLs must report their activity
through RPC if they want this detail captured. Wavelength records its own
[Home Assistant speaker playback](device-playback.md) automatically. Legacy scrobbles and the
existing `RecordPlay`/`get_history` aggregate counts remain available separately;
they cannot reconstruct duration or skips from old playback.

The installed Expo PWA keeps durable local listening checkpoints and replays them
after validating the account when connectivity returns. RPC requests accept
optional `occurred_at` timestamps, preserving the original start/progress/end time
instead of assigning reconnection time. Omission keeps server-time behavior.
Timestamps must be valid, nonnegative, no more than five minutes in the future,
and progress cannot precede its session start.

An RPC start may set `count_play: true` to increment aggregate play history in the
same SQLite transaction as the first insertion of its request ID. Such clients
must not also send a counting `RecordPlay`; they may use `now_playing_only` for
the live indicator. Replaying the same start cannot increment the count twice.
Existing Svelte, native and MCP callers retain their previous behavior by
omitting this flag. PWA outboxes are isolated by server and stable account ID;
auth/network failures remain pending, while unavailable/deleted-track or invalid
events are retained separately as failed records. Abrupt OS termination can
still lose the interval since the last durable checkpoint.

## Personalized play feeds

`PlayFeedService.GetPlayFeed` is available over Connect, gRPC and gRPC-Web, using
the same named identity and `wavelength:read` authorization as personal history.
There is no MCP feed tool. It returns playable tracks already in the catalog;
it neither downloads music nor changes a saved queue. See
[playfeed.proto](../proto/wavelength/v1/playfeed.proto) for the wire contract.

Start with a unique `request_id`, optional `seed_track_id`, ordered
`queued_track_ids` (current and manual upcoming tracks), and temporary
`excluded_track_ids`. The default requested size is 10 and the maximum is 25.
New pages contain up to three picks. Each exclusion list has at most 1,000 IDs.
Use `next_cursor` for subsequent pages and stop when
`exhausted` is true. Requests are idempotent for 24 hours; reuse with different
input conflicts. Cursors are opaque, bound to the owner and library, and expire
after an hour without use. A feed retains at most 100 pages, with at most 128
active feeds per listener. Invalid/expired cursors return `failed_precondition`;
start a fresh feed with a new request ID. New work is limited to a burst of four,
then one request per second per listener (`resource_exhausted`); retries of saved
requests do not rerank. Issued pages are stable, except that deleted tracks are
removed. Unissued pages read current listening history and queue context.

The ranker uses lifetime track preferences and the latest 20 listening events.
Completion and substantial listening are positive signals. In those recent
events, an explicit Next within 10 seconds and 10% of the track withholds the
recording for two hours. Actual playback withholds a recording for 15 minutes,
including a session that was stopped. Other track changes are weaker context.

Selection carries a short sequence of recently heard and queued tracks across
refills, and considers up to 12 suggestions issued for the same listener in the
past 90 minutes. Fresh suggestions take priority. With alternatives available,
the picker avoids adjacent artists and albums and breaks a run of two tracks in
the same style. Related tags such as Alternative and Rock or Original Score and
Soundtrack share that style. A small preference for a related transition can
help the first track lead out of the current queue. Small catalogs can reuse
recent suggestions once the alternatives are exhausted.

With the existing backend-only `WAVELENGTH_JEV_API_KEY`, Jev ranks a bounded
pool of up to 120 eligible catalog candidates using musical metadata, current/manual
queue context, and listening preferences. Account IDs, file paths,
credentials and media URLs are excluded. This is separate from recording-match
ranking for downloads. A provider call has a three-second budget within the
12-second request bound. The picker blends model scores with local preferences
and uses local scores when the provider response is unavailable or invalid.
The service exposes `wavelength_play_feed_requests_total`,
`wavelength_play_feed_duration_seconds` and `wavelength_play_feed_items` (histogram),
with bounded source/outcome labels and no user/track IDs.

The web, native app and installed PWA refresh only unplayed generated queue
entries in the background after playback or queue actions, coalescing rapid
operations. Current and manually queued entries stay in place. Their queue view
labels recommendations and provides an Autoplay toggle; turning it off removes
future generated entries. Explicitly moving a recommendation makes it manual.
Repeat modes retain their explicit behavior and suspend feed work. Generated
entry IDs and the toggle persist with the saved queue, including offline PWA
storage. Offline playback retains its queue; on reconnection, durable listening
reports sync before a recommendation request. Stale responses cannot replace a
new selection or another account's queue.

For attribution, pass a returned item's `id` as `play_feed_item_id` on
`StartListeningSession`. Receipts are valid for 30 days and must belong to the
same owner, library and track. Unknown, expired or foreign attribution is cleared
without discarding the listening report, so delayed offline sync still works.
`FinishListeningSession.change_reason` is `next`, `previous`, `selection`,
`ended`, or `stop`; clients may omit it for legacy behavior. Only `next` qualifies
as an intentional early skip. The first finished outcome/reason is immutable.

### Sparse-history exploration

Autoplay treats a small listening sample as weak evidence, not an established taste
profile. Empty histories explore entirely; small histories use approximately 95%
weighted-random exploration, with only a light Jev/personal-preference nudge. The
95% exploration floor remains until confidence passes 25%; then the
exploration rate tapers quadratically with distinct tracks and capped actual listening
evidence, retaining 20% exploration at maturity. Broad profiles (40 artists) need 200
tracks and 10 hours; focused profiles need up to twice that evidence, so a small
artist catalog does not permanently prevent personalization. Repeat plays alone cannot
move a tiny history out of cold start; sub-30-second totals and tracks with only
intentional early skips do not establish taste. Exploration retains a bounded Jev
score nudge. Empty, unseeded histories start without a model request; later ranking
has a three-second budget and falls back to local evidence on provider timeouts.

Candidate sampling balances artists across the catalog. Once confidence reaches
50%, up to a quarter of candidates are reserved for familiar artists. Exploratory
selection favors unfamiliar artists and styles while using the same rotation as
personalized picks. Recent suggestions affect that rotation only. Listening
events establish the preference profile.

Request and cursor replay semantics are unchanged: an issued page stays stable on
retry; only newly generated pages sample fresh exploration. Existing queued tracks
are not rewritten by this policy change.

The mobile/PWA player prepares one upcoming scoped source while the current song
plays. Queue edits and sign-out release unused grants; preparation does not count
as a play or persist a music download. The PWA keeps one HTML audio element across
tracks and processes `ended` directly, avoiding background timer/React dependence.
It requests a browser playback audio session when available, resumes temporary
system interruptions only after audio focus returns, and respects explicit pause.
