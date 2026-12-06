package deviceplayback

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"
)

// A player adapter sends one play command and reads transport observations. It
// never reports a successful command as an observed start.
type player interface {
	play(context.Context, string, string) error
	state(context.Context, string) (observation, error)
}

// Implemented only by adapters with explicit transport controls.
type transportPlayer interface {
	control(context.Context, string, string, int64) error
}

type nativeQueuePlayer interface {
	clearNativeQueue(context.Context, string) error
}

type playbackPreparer interface {
	preparePlayback(context.Context, string) error
}

// Home Assistant MediaPlayerEntityFeature values.
const (
	featurePause         = 1 << 0
	featureSeek          = 1 << 1
	featurePlayMedia     = 1 << 9
	featureStop          = 1 << 12
	featureClearPlaylist = 1 << 13
	featurePlay          = 1 << 14
	featureGrouping      = 1 << 19
)

var errRejected = errors.New("playback command rejected")

type observation struct {
	State                  string
	ContentID              string
	Position, Duration     *float64
	PositionAt             time.Time
	StateSince             time.Time
	HasMediaMetadata       bool
	Grouped, PlaySupported bool
	GroupMembers           []string // Sonos lists the coordinator first
	Features               uint64
}

func (o observation) available() bool {
	return o.State != "" && o.State != "unknown" && o.State != "unavailable"
}

func (o observation) hasContent(streamURL string) bool {
	if o.ContentID == streamURL {
		return true
	}
	// Some Sonos sources expose a transport URI instead of the original scheme.
	// Require the full authority and path, including the unique grant, not metadata.
	if rest, ok := strings.CutPrefix(o.ContentID, "x-rincon-mp3radio://"); ok {
		_, suffix, _ := strings.Cut(streamURL, "://")
		return rest == streamURL || rest == suffix
	}
	return false
}

const maxStateBytes = 1 << 20

type homeAssistant struct {
	base, token string
	client      *http.Client
}

func newHomeAssistant(base, token string) *homeAssistant {
	return &homeAssistant{base: base, token: token, client: &http.Client{
		Timeout:       5 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

func (h *homeAssistant) request(ctx context.Context, method, path string, body []byte) (*http.Response, error) {
	r, err := http.NewRequestWithContext(ctx, method, h.base+path, bytes.NewReader(body))
	if err != nil {
		return nil, ErrUnavailable
	}
	r.Header.Set("Authorization", "Bearer "+h.token)
	if body != nil {
		r.Header.Set("Content-Type", "application/json")
	}
	resp, err := h.client.Do(r)
	if err != nil {
		return nil, ErrUnavailable // Never surface URLs, HA bodies or transport errors.
	}
	return resp, nil
}

func (h *homeAssistant) play(ctx context.Context, entity, streamURL string) error {
	// For Sonos and media type music, replace plays a direct URI. The play
	// enqueue mode inserts the URI into the native queue and plays that entry.
	body, _ := json.Marshal(map[string]string{
		"entity_id": entity, "media_content_id": streamURL, "media_content_type": "music", "enqueue": "replace",
	})
	return h.command(ctx, "play_media", body)
}

func (h *homeAssistant) join(ctx context.Context, coordinator string, members []string) error {
	body, _ := json.Marshal(map[string]any{"entity_id": coordinator, "group_members": members})
	return h.command(ctx, "join", body)
}

func (h *homeAssistant) clearNativeQueue(ctx context.Context, entity string) error {
	body, _ := json.Marshal(map[string]string{"entity_id": entity})
	return h.command(ctx, "clear_playlist", body)
}

func (h *homeAssistant) preparePlayback(ctx context.Context, entity string) error {
	if err := h.clearNativeQueue(ctx, entity); err != nil {
		return ErrNativeQueueUnconfirmed
	}
	body, _ := json.Marshal(map[string]string{"entity_id": entity})
	resp, err := h.request(ctx, http.MethodPost, "/api/services/sonos/get_queue?return_response", body)
	if err != nil {
		return ErrNativeQueueUnconfirmed
	}
	defer resp.Body.Close()
	var payload struct {
		ServiceResponse map[string][]json.RawMessage `json:"service_response"`
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxStateBytes+1))
	if resp.StatusCode != http.StatusOK || err != nil || len(data) > maxStateBytes ||
		json.Unmarshal(data, &payload) != nil {
		return ErrNativeQueueUnconfirmed
	}
	queue := payload.ServiceResponse[entity]
	if queue == nil || len(queue) != 0 {
		return ErrNativeQueueUnconfirmed
	}
	return nil
}

func (h *homeAssistant) control(ctx context.Context, entity, action string, positionMS int64) error {
	var service string
	switch action {
	case "pause":
		service = "media_pause"
	case "resume":
		service = "media_play"
	case "skip", "stop":
		service = "media_stop"
	case "seek":
		service = "media_seek"
	default:
		return errRejected
	}
	params := map[string]any{"entity_id": entity}
	if action == "seek" {
		params["seek_position"] = float64(positionMS) / 1000
	}
	body, _ := json.Marshal(params)
	return h.command(ctx, service, body)
}

func (h *homeAssistant) command(ctx context.Context, service string, body []byte) error {
	resp, err := h.request(ctx, http.MethodPost, "/api/services/media_player/"+service, body)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	// HA's 2xx body is not a playback observation.
	switch {
	case resp.StatusCode >= 200 && resp.StatusCode < 300:
		return nil
	case resp.StatusCode == 400 || resp.StatusCode == 401 || resp.StatusCode == 403 || resp.StatusCode == 404 || resp.StatusCode == 422:
		return errRejected
	default:
		return ErrUnavailable // The command may already have reached the player.
	}
}

func (h *homeAssistant) state(ctx context.Context, entity string) (observation, error) {
	resp, err := h.request(ctx, http.MethodGet, "/api/states/"+entity, nil)
	if err != nil {
		return observation{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return observation{}, ErrUnavailable
	}
	var payload struct {
		EntityID   string `json:"entity_id"`
		State      string `json:"state"`
		StateSince string `json:"last_changed"`
		Attributes struct {
			Features     uint64    `json:"supported_features"`
			GroupMembers []string  `json:"group_members"`
			ContentID    string    `json:"media_content_id"`
			Position     *float64  `json:"media_position"`
			Duration     *float64  `json:"media_duration"`
			PositionAt   time.Time `json:"media_position_updated_at"`
			Title        string    `json:"media_title"`
			Artist       string    `json:"media_artist"`
			Album        string    `json:"media_album_name"`
			Channel      string    `json:"media_channel"`
			Playlist     string    `json:"media_playlist"`
		} `json:"attributes"`
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxStateBytes+1))
	if err != nil || len(data) > maxStateBytes || json.Unmarshal(data, &payload) != nil || payload.EntityID != entity || payload.State == "" {
		return observation{}, ErrUnavailable
	}
	a := payload.Attributes
	stateSince, _ := time.Parse(time.RFC3339Nano, payload.StateSince)
	grouped := len(a.GroupMembers) > 1 || len(a.GroupMembers) == 1 && a.GroupMembers[0] != entity
	return observation{State: payload.State, StateSince: stateSince, ContentID: a.ContentID, Position: a.Position, Duration: a.Duration,
		HasMediaMetadata: a.Title != "" || a.Artist != "" || a.Album != "" || a.Channel != "" || a.Playlist != "",
		PositionAt:       a.PositionAt, Grouped: grouped, GroupMembers: a.GroupMembers, PlaySupported: a.Features&featurePlayMedia != 0, Features: a.Features}, nil
}
