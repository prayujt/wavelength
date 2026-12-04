package deviceplayback

import (
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"regexp"
	"strings"
	"unicode"
)

// Config is server-owned. None of these values are supplied by playback clients.
// If all are empty, device playback is disabled.
type Config struct {
	URL, Token, LocationsJSON, AllowedUsers string
}

type Device struct {
	ID, Name, LocationID, LocationName string
}

type target struct {
	Device
	entity  string   // single-room target
	members []string // grouped target, in canonical public room ID order
}

var (
	publicID  = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,128}$`)
	entityID  = regexp.MustCompile(`^media_player\.[a-z0-9_]{1,128}$`)
	requestID = regexp.MustCompile(`^[a-zA-Z0-9_-]{8,128}$`)
)

func parseConfig(c Config) (string, []target, map[string]struct{}, error) {
	base, err := url.Parse(strings.TrimSpace(c.URL))
	if err != nil || (base.Scheme != "http" && base.Scheme != "https") || base.Hostname() == "" || base.User != nil || base.ForceQuery || base.RawQuery != "" || base.Fragment != "" || strings.Contains(c.URL, "#") {
		return "", nil, nil, fmt.Errorf("%w: invalid Home Assistant URL", ErrInvalid)
	}
	if c.Token == "" || strings.IndexFunc(c.Token, func(r rune) bool { return r < 33 || r > 126 }) >= 0 {
		return "", nil, nil, fmt.Errorf("%w: missing or invalid Home Assistant token", ErrInvalid)
	}

	owners := make(map[string]struct{})
	for _, value := range strings.Split(c.AllowedUsers, ",") {
		owner := strings.TrimSpace(value)
		if owner == "" || strings.IndexFunc(owner, unicode.IsControl) >= 0 {
			return "", nil, nil, fmt.Errorf("%w: missing or invalid allowed user", ErrInvalid)
		}
		owners[owner] = struct{}{}
	}

	var locations []struct {
		ID, Name string
		Devices  []struct {
			ID, Name string
			EntityID string `json:"entity_id"`
		}
	}
	decoder := json.NewDecoder(strings.NewReader(c.LocationsJSON))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&locations) != nil || decoder.Decode(new(any)) != io.EOF || len(locations) == 0 {
		return "", nil, nil, fmt.Errorf("%w: invalid Home Assistant locations JSON", ErrInvalid)
	}
	seenLocations, seenDevices, seenEntities := map[string]bool{}, map[string]bool{}, map[string]bool{}
	var targets []target
	for _, location := range locations {
		name := strings.TrimSpace(location.Name)
		if !publicID.MatchString(location.ID) || name == "" || len(location.Devices) == 0 || seenLocations[location.ID] {
			return "", nil, nil, fmt.Errorf("%w: invalid or duplicate playback location", ErrInvalid)
		}
		seenLocations[location.ID] = true
		for _, device := range location.Devices {
			deviceName := strings.TrimSpace(device.Name)
			if !publicID.MatchString(device.ID) || deviceName == "" || !entityID.MatchString(device.EntityID) || seenDevices[device.ID] || seenEntities[device.EntityID] {
				return "", nil, nil, fmt.Errorf("%w: invalid or duplicate playback device", ErrInvalid)
			}
			seenDevices[device.ID], seenEntities[device.EntityID] = true, true
			targets = append(targets, target{Device: Device{ID: device.ID, Name: deviceName, LocationID: location.ID, LocationName: name}, entity: device.EntityID})
		}
	}
	return strings.TrimRight(base.String(), "/"), targets, owners, nil
}
