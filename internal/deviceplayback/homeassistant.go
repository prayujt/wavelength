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

var errRejected = errors.New("playback command rejected")

type observation struct {
	State                  string
	ContentID              string
	Position, Duration     *float64
	PositionAt             time.Time
	Grouped, PlaySupported bool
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
	body, _ := json.Marshal(map[string]string{
		"entity_id": entity, "media_content_id": streamURL, "media_content_type": "music", "enqueue": "play",
	})
	resp, err := h.request(ctx, http.MethodPost, "/api/services/media_player/play_media", body)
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
		Attributes struct {
			Features     uint64    `json:"supported_features"`
			GroupMembers []string  `json:"group_members"`
			ContentID    string    `json:"media_content_id"`
			Position     *float64  `json:"media_position"`
			Duration     *float64  `json:"media_duration"`
			PositionAt   time.Time `json:"media_position_updated_at"`
		} `json:"attributes"`
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxStateBytes+1))
	if err != nil || len(data) > maxStateBytes || json.Unmarshal(data, &payload) != nil || payload.EntityID != entity || payload.State == "" {
		return observation{}, ErrUnavailable
	}
	a := payload.Attributes
	grouped := len(a.GroupMembers) > 1 || len(a.GroupMembers) == 1 && a.GroupMembers[0] != entity
	const playMedia = 1 << 9 // Home Assistant MediaPlayerEntityFeature.PLAY_MEDIA
	return observation{State: payload.State, ContentID: a.ContentID, Position: a.Position, Duration: a.Duration,
		PositionAt: a.PositionAt, Grouped: grouped, PlaySupported: a.Features&playMedia != 0}, nil
}
