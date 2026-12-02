# Play on Home Assistant speakers

Play a library track on a configured speaker from a track menu in Wavelength's web,
mobile or installed PWA, or via MCP. Choose a location and a speaker explicitly.
This does not transfer or change the local player or its queue. Home Assistant
still owns volume, groups, and transport controls. Wavelength does not scan for
speakers or run a separate Sonos controller.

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
`wavelength:stream` to play. A new playback request refuses a grouped, busy or
unsupported player. Retry uncertain responses with the **same** request ID:
Wavelength deduplicates within a running process for one hour (and while the
request is active). There is no automatic resend after an HA transport error.

Wavelength uses `media_player.play_media` and hands HA a short-lived audio grant
for that track. Sonos then fetches audio from Wavelength, not through HA. The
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

## Breaking MCP changes

Use `play_on_device` instead of minting an MCP playback URL and reporting start,
progress, and finish manually. `create_playback_link`, `start_listening_session`,
`report_listening_progress`, and `finish_listening_session` are removed from MCP.
The native playback-link RPC (used by the mobile and PWA player), app listening
RPCs, private streams, public share pages, and recorded history are unchanged.
`list_listening_sessions` remains available in MCP.
