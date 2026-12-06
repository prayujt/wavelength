# Play on Home Assistant speakers

Play a library track on a configured speaker from a track menu in Wavelength's web,
mobile or installed PWA, or via MCP. Choose a location and a speaker explicitly.
This does not transfer or change the local player or its queue. Home Assistant
controls the hardware and still owns volume and groups. Wavelength manages its
own queues and sends their transport commands through Home Assistant; it does
not scan for speakers or run a separate Sonos controller.

## Server setup

The feature is disabled when all four variables are unset. An enabled instance
requires the existing OIDC, library and public URL configuration, and all four:

| Variable | Value |
| --- | --- |
| `WAVELENGTH_HOME_ASSISTANT_URL` | Base URL reachable from the Wavelength server; no `/api`. Use verified HTTPS outside a trusted local development network. |
| `WAVELENGTH_HOME_ASSISTANT_TOKEN` | Dedicated Home Assistant access token. Inject via a server-side secret, never client config, Git or logs. Use a non-admin account with the required speaker access. |
| `WAVELENGTH_HOME_ASSISTANT_ALLOWED_USERS` | Comma-separated Wavelength identity IDs prefixed with `oidc:`. Get the ID from the affected user's `GetCurrentUser` or MCP `get_current_user`, not their email or display name. |
| `WAVELENGTH_HOME_ASSISTANT_LOCATIONS` | JSON array of locations and their allowed `media_player` entities. See example below. |

```json
[
  {
    "id": "home",
    "name": "Home",
    "devices": [
      { "id": "bedroom", "name": "Bedroom", "entity_id": "media_player.bedroom_bedroom" },
      { "id": "living-room", "name": "Living Room", "entity_id": "media_player.living_room_living_room" }
    ]
  },
  {
    "id": "office",
    "name": "Office",
    "devices": [
      { "id": "desk", "name": "Desk", "entity_id": "media_player.desk" }
    ]
  }
]
```

Locations are labels under one Home Assistant connection per Wavelength instance;
entities can be on different networks if HA supports and reaches them. Device IDs
must be globally unique and are the only target IDs clients can submit. Update
location membership and ordering through the JSON configuration and restart
Wavelength. Neither entity IDs nor HA credentials are given to apps or MCP.
Ensure each actual speaker can reach `WAVELENGTH_PUBLIC_URL` and supports the
original audio format; Wavelength does not transcode. The allowlist restricts this
application, not the permissions of a compromised or reused HA token.

## API and history

`DevicePlaybackService` serves Connect, gRPC and gRPC-Web. Its
`ListPlaybackDevices` lists configured targets for an eligible user, not live
availability. `PlayOnDevice` takes the track, device and a request ID. MCP exposes
`list_playback_devices` and `play_on_device` when configured. An OAuth caller
needs `wavelength:read`, and additionally `wavelength:write` and
`wavelength:stream` to play. A single-room request refuses an already grouped,
busy or unsupported player; see below for synchronized targets. Retry uncertain
responses with the **same** request ID:
Wavelength deduplicates within a running process for one hour (and while the
request is active). There is no automatic resend after an HA transport error.

Before sending a new track, Wavelength clears the Sonos native queue, verifies
it is empty, then sends `media_player.play_media` with one direct audio URL.
Sonos fetches that file from Wavelength with a short-lived grant. The
response contains status, and the listening session ID when recorded; never the
bearer URL. The worker checks the selected entity's state via bounded polling:
`playing` requires a good match on the issued stream URI, not merely a successful
HA service call. An `unconfirmed` response means the command might still have
played; it does not create history or imply that retrying with a new ID is safe.

Wavelength records a confirmed start for the requesting listener, even if their
app or MCP client disconnects. It credits only credible position changes between
matching observations, not extrapolated time, paused time, or detected seeks.
Some speakers report position infrequently; time and final outcomes may be
incomplete. Monitoring ends on source change, loss of HA state, server restart,
or grant expiry. Uncertain outcomes remain unfinished; a confirmed natural
completion needs a near-end position and an idle transition. No reattachment or
automatic resumption is attempted after a restart.

## Speaker queues

The speaker queue is independent of both the app's local queue and Sonos's own queue.
It is scoped to the authenticated listener and selected room or room set. Use `GetDeviceQueue`
(`get_device_queue` in MCP) for a snapshot, then `UpdateDeviceQueue` (MCP
`update_device_queue`) with its `revision`, an explicit `device_id`, a new
`request_id`, and an action. Copy the revision verbatim. On a conflict, reread
before proposing a new edit; if the result of a send is uncertain, retry only the
same command and request ID. Reading requires `wavelength:read`; mutations also
require `wavelength:write` and `wavelength:stream` because future starts run on
behalf of the listener.

Use `append` for the end, `insert_next` for immediately after the current track,
or `replace` to replace the pending entries. Pass `tracks` as a list of
`{track_id, copies}` objects; zero or omitted `copies` means one, and each copy
gets a distinct item ID. For example, adding three after a playing track takes
one edit with `copies: 3`, not a repeat toggle or three separate play commands.
Use `move` with `item_id` and optional `before_item_id` (omitted means the end),
`remove` with `item_id`, or `clear` for all pending entries. Queue edits don't
start an idle speaker or interrupt an active track. Use `start` explicitly when
ready. `append` and `insert_next` can also pick up immediately after a confirmed
`PlayOnDevice` track on that device, without interrupting it, when the same
listener owns the playback and the queue has no current item. A queue supports
up to 200 pending entries and up to 50 copies per track in one list entry.

MCP placement `replace_and_play` atomically replaces the pending entries and
requests playback of the replacement list. It turns repeat off and skips a
current Wavelength track owned by the same listener, or starts the list on an
idle room. Supply the current queue revision and a request ID, just as for other
mutations. The returned snapshot can show `starting` or `control_pending` while
Wavelength confirms the transport. A busy room playing another source remains
under that source's control.

After Home Assistant becomes reachable again, an explicit skip or
`replace_and_play` can recover a detached current item if Sonos reports it
paused at zero and the live stream grant matches the same listener and track.
Wavelength rechecks the source and room group before sending the new file.

The action vocabulary also includes `pause`, `resume`, `skip`, `stop`, `seek`
(with `position_ms`), and `set_repeat` (with `repeat_mode`). An adapter can
reject unsupported controls. `stop` retains pending entries; `clear` applies
to pending entries only. Avoid attempting transport commands if ownership is
uncertain. When Home Assistant loses the source or the selected topology changes,
Wavelength holds the queue instead of trying to take over. An unknown or held
state is not permission to resend with a new request ID. Use finite copies unless
an explicit ongoing repeat is wanted. `skip` consumes the current entry without
applying repeat and advances; `stop` consumes the current entry without starting
the next one.

The server coordinates playback after the client disconnects. Queue contents,
revisions and recent command receipts persist in SQLite; a retry within one hour
returns the current snapshot without applying the same edit again. The observer
runs in the single Wavelength server process. Each queued item stays `starting`
for up to one minute from dispatch while Wavelength looks for the exact stream
playing. An uncertain HA response does not resend play. A different active
source or changed grouping holds the queue immediately; if no start is verified
in time, the queue becomes `unknown` (`start_unconfirmed`) and retains its
items without creating a listening session. A restart keeps the entries but
does not reclaim the speaker or resume the queue automatically. A natural
handoff needs a confirmed end of the current stream. Home Assistant can report
a stopped Sonos track as paused at zero when it still has a title. Wavelength
accepts that only for the exact stream it sent, with a fresh, timestamped reset
at the expected end of uninterrupted playback or with recent measured near-end
progress. An ordinary pause, ambiguous reset, or change of source does not
advance the queue. Before playing the next entry, Wavelength rechecks the
source, the paused transition if applicable, and the speaker topology.

For speakers that expose a start position and duration but don't update
position continuously, a corroborated end can advance the queue without
crediting estimated listening time. A stale Wavelength URL in a metadata-free
Sonos idle state is accepted only near the expected end of a verified play;
the idle source and topology must still match. Each observed start gets a
separate session for the queue owner.

## Rooms and synchronized playback

Use `ListPlaybackRooms` or MCP `list_playback_rooms` to discover locations and
their rooms. A configured speaker is a room endpoint; the API uses its public
Wavelength ID, never an HA entity ID. For `PlayOnDevice`, `GetDeviceQueue`, and
`UpdateDeviceQueue`, pass one `target` with the IDs of one to eight distinct rooms
in the same location. Room order does not change the queue identity. A one-room
target uses the same queue as the legacy `device_id`; do not send both forms.
For a synchronized selection, keep passing the room list instead of copying
the opaque queue `device_id` back into a request.

The same room set shares one transport and one queue for the signed-in listener.
Listing, selecting and editing do not group any speakers. An explicit play or
queue start can use Home Assistant's native grouping and sends one stream to the
group coordinator, not a simultaneous play command to each speaker. Volume stays
independent of this API. Wavelength does not take over rooms with an active
external source or an incompatible group; it holds the queue if the destination
changes while it is playing. Overlapping targets cannot play independently at
the same time. Stopping Wavelength playback does not undo a Home Assistant
group. To play those rooms independently again, ungroup them in Home Assistant
or Sonos first.

For MCP, read with `get_device_queue` and this input:

```json
{"target":{"room_ids":["bedroom","living-room"]}}
```

To add three copies, use `update_device_queue` with the returned revision:

```json
{
  "target": {"room_ids": ["bedroom", "living-room"]},
  "expected_revision": "0",
  "request_id": "example-add-three",
  "operation": {"place": {"placement": "end", "tracks": [{"track_id": "LOCAL_TRACK_ID", "copies": 3}]}}
}
```

To start that queue, reread and use `"operation":{"transport":{"action":"start"}}`
with a new request ID. Other structured operations are `move`, `remove`,
`repeat`, `clear`, and `seek`; supply exactly one. Connect uses protobuf's
`PlaybackQueueOperation` oneof, with enums for placement, repeat and transport.
The old flat action parameters remain accepted, but cannot be mixed with the
structured form. Retry an uncertain mutation with the identical operation and
request ID; do not interpret acceptance as verified playback.

## Sonos native queue

Wavelength advances its room queue server-side. Before each one-shot play or
queued track, it clears the target's native Sonos queue through
`media_player.clear_playlist`, checks the coordinator's queue with
`sonos.get_queue`, and rechecks the source and grouping. If the clear can't be
verified, playback doesn't start and a room queue keeps its entries with
`native_queue_unconfirmed`. The next command plays a direct file on the
coordinator with `enqueue: replace` using the Sonos integration's direct URI
path. Sonos's Now Playing can show that file while its native queue is empty.
Playback requires the configured Home Assistant Sonos integration to support
both actions. Ordinary edits to a Wavelength queue don't send speaker commands.

Use **Clear Sonos queue** only to remove the entire native queue, including
entries added outside Wavelength. This separate operation uses Home Assistant's
`media_player.clear_playlist`. It requires one configured, idle, ungrouped room
which advertises support; Wavelength refuses a room with active playback or a
Wavelength transport reservation. It does not join rooms, issue a stop, reset
Now Playing, or change the Wavelength room queue. This is not a synchronization
feature or a way to clear both queues with one command.

The app's explicit clear uses the `ClearNativeQueue` Connect RPC. Through MCP,
normal play and queue start handle the native clear automatically.

`acknowledged` means Home Assistant accepted the clear, not that Wavelength
independently read the native queue back. Check the Sonos queue itself when that
distinction matters. If the response is uncertain, retry only with the same
request ID, or check Sonos instead. Do not send a fresh request merely to confirm
the first clear.

## Breaking MCP changes

Use `play_on_device` instead of minting an MCP playback URL and reporting start,
progress, and finish manually. `create_playback_link`, `start_listening_session`,
`report_listening_progress`, and `finish_listening_session` are removed from MCP.
The native playback-link RPC (used by the mobile and PWA player), app listening
RPCs, private streams, public share pages, and recorded history are unchanged.
`list_listening_sessions` remains available in MCP.
