package playfeed

import (
	"math"
	"math/rand/v2"
	"slices"
	"strings"
	"time"

	"github.com/prayujt/wavelength/internal/library"
)

// ExplorationPolicy measures breadth of actual listening, not raw repeat count.
// Replaying one artist many times must not turn a cold-start guess into certainty.
type ExplorationPolicy struct {
	MeaningfulTracks int     `json:"meaningful_tracks"`
	Artists          int     `json:"artists"`
	ListenedMS       int64   `json:"actual_listened_ms"`
	Confidence       float64 `json:"confidence"`
	Fraction         float64 `json:"exploration_fraction"`
}

func ExplorationFor(state Context) ExplorationPolicy {
	p := ExplorationPolicy{}
	artists := map[string]bool{}
	tracks := map[string]bool{}
	for _, pref := range state.Preferences {
		// Tiny skips, seeks and zero-time session reports do not establish taste.
		if !meaningful(pref) {
			continue
		}
		if tracks[pref.Track.ID] {
			continue
		}
		tracks[pref.Track.ID] = true
		p.MeaningfulTracks++
		if artist := artistKey(pref.Track); artist != "" {
			artists[artist] = true
		}
		// Cap repeated plays of one recording at one track's evidence budget.
		p.ListenedMS += min(pref.ListenedMS, 300000)
	}
	p.Artists = len(artists)
	// Broad listening establishes confidence sooner. Focused taste can also become
	// well established, but needs up to twice the distinct tracks/time. Artist
	// breadth is not a permanent ceiling on what a narrow library can learn.
	breadth := min(1, float64(p.Artists)/40)
	evidenceTarget := 2 - breadth
	p.Confidence = min(1, float64(p.MeaningfulTracks)/(200*evidenceTarget), float64(p.ListenedMS)/(float64(10*60*60*1000)*evidenceTarget))
	// A slow quadratic ramp keeps small histories overwhelmingly exploratory.
	progress := max(0, (p.Confidence-.25)/.75)
	p.Fraction = .95 - .75*progress*progress
	if p.MeaningfulTracks == 0 {
		p.Fraction = 1
	}
	return p
}
func meaningful(p Preference) bool {
	return p.ListenedMS >= 30000 && !(p.Sessions > 0 && p.EarlySkips == p.Sessions && p.Completed == 0)
}
func albumKey(t library.Track) string {
	if strings.TrimSpace(t.Album) == "" {
		return ""
	}
	identity := t.AlbumIdentity()
	return normalized(identity.Artist) + "\x00" + normalized(identity.Album)
}
func artistKey(t library.Track) string {
	artist := t.AlbumArtist
	if strings.TrimSpace(artist) == "" || strings.EqualFold(strings.TrimSpace(artist), "Various Artists") {
		artist = t.Artist
	}
	return normalized(artist)
}

func normalized(value string) string {
	return strings.ToLower(strings.Join(strings.Fields(value), " "))
}

func styleKey(t library.Track) string {
	switch genre := normalized(t.Genre); genre {
	case "alternative", "alternative rock", "indie rock", "rock", "classic rock", "hard rock", "punk rock":
		return "rock"
	case "dance", "electronic", "electronica", "edm", "house", "techno", "trance":
		return "electronic"
	case "soundtrack", "original score", "film score", "video game soundtrack", "score":
		return "soundtrack"
	case "folk", "indie folk", "singer/songwriter", "singer-songwriter":
		return "folk"
	case "pop", "indie pop", "french pop":
		return "pop"
	case "holiday", "christmas", "christmas: classic":
		return "holiday"
	case "hip-hop", "hip hop", "hip-hop/rap", "rap":
		return "hip-hop"
	default:
		return genre
	}
}

func matches(a, b string) bool { return a != "" && a == b }

const (
	rotationWindow = 90 * time.Minute
	rotationTracks = 6
)

type trackGroup struct{ artist, album, style string }

func groupTrack(t library.Track) trackGroup {
	return trackGroup{artistKey(t), albumKey(t), styleKey(t)}
}

// Keep the end of the queued sequence closest to the next recommendation,
// then fill in with actual listening. A track can appear in all three inputs.
func rotationSequence(state Context) []trackGroup {
	sequence := make([]trackGroup, 0, rotationTracks)
	seen := map[string]bool{}
	add := func(t library.Track) {
		if t.ID != "" && !seen[t.ID] && len(sequence) < rotationTracks {
			sequence = append(sequence, groupTrack(t))
			seen[t.ID] = true
		}
	}
	for i := len(state.Upcoming) - 1; i >= max(0, len(state.Upcoming)-3); i-- {
		add(state.Upcoming[i])
	}
	add(state.Seed)
	for _, event := range state.Recent {
		if (event.ListenedMS >= 10000 || event.Outcome == "completed") &&
			(state.AsOf.Sub(event.UpdatedAt) < rotationWindow || state.AsOf.Sub(event.StartedAt) < rotationWindow ||
				state.AsOf.Sub(event.EndedAt) < rotationWindow) {
			add(event.Track)
		}
	}
	slices.Reverse(sequence)
	return sequence
}

// Prefer a fresh recommendation, then a change of artist/album and a break
// in a three-track style streak. These still allow refills in a tiny library.
func rotationTier(group, last, previous trackGroup, alreadySuggested bool) int {
	tier := 0
	if matches(group.artist, last.artist) || matches(group.album, last.album) {
		tier += 2
	}
	if matches(group.style, last.style) && matches(last.style, previous.style) {
		tier++
	}
	if alreadySuggested {
		tier += 4
	}
	return tier
}

func exploratorySelection(state Context, tracks []library.Track, scores map[string]float64, n int, issued []library.Track, draw func() float64) []library.Track {
	type candidate struct {
		track library.Track
		group trackGroup
	}
	remaining := make([]candidate, 0, len(tracks))
	out := []library.Track{}
	policy := ExplorationFor(state)
	heardArtists := map[string]bool{}
	heardGenres := map[string]bool{}
	negative := map[string]int{}
	for _, p := range state.Preferences {
		if meaningful(p) {
			heardArtists[artistKey(p.Track)] = true
			if g := styleKey(p.Track); g != "" {
				heardGenres[g] = true
			}
		}
		negative[p.Track.ID] += max(0, p.EarlySkips-p.Completed)
	}
	artistCounts := map[string]int{}
	styleCounts := map[string]int{}
	for _, t := range tracks {
		group := groupTrack(t)
		remaining = append(remaining, candidate{t, group})
		artistCounts[group.artist]++
		styleCounts[group.style]++
	}
	usedArtists := map[string]int{}
	usedAlbums := map[string]int{}
	usedStyles := map[string]int{}
	var last, previous trackGroup
	remember := func(group trackGroup) {
		previous, last = last, group
		if group.artist != "" {
			usedArtists[group.artist]++
		}
		if group.album != "" {
			usedAlbums[group.album]++
		}
		if group.style != "" {
			usedStyles[group.style]++
		}
	}
	shown := map[string]bool{}
	shownStyles := map[string]int{}
	for _, t := range issued {
		if !shown[t.ID] {
			shown[t.ID] = true
			if style := styleKey(t); style != "" {
				shownStyles[style]++
			}
		}
	}
	sequence := rotationSequence(state)
	if len(sequence) == 0 {
		// An unseeded refresh can still use the previous suggestions as
		// a handoff cue. They carry no weight in the listening profile.
		for i := min(2, len(issued)) - 1; i >= 0; i-- {
			sequence = append(sequence, groupTrack(issued[i]))
		}
	}
	for _, group := range sequence {
		remember(group)
	}
	for len(out) < n && len(remaining) > 0 {
		explore := draw() < policy.Fraction
		best := 0
		bestTier := math.MaxInt
		bestValue := math.Inf(-1)
		for i, c := range remaining {
			artist, album, style := c.group.artist, c.group.album, c.group.style
			tier := rotationTier(c.group, last, previous, shown[c.track.ID])
			if tier > bestTier {
				continue
			}
			// Overrepresented styles cool down across requests. A brief
			// connection to the upcoming track can still make a good transition.
			styleUse := float64(usedStyles[style]) + .25*float64(shownStyles[style])
			bridge := len(out) == 0 && matches(last.style, style)
			score := scores[c.track.ID]
			skips := float64(negative[c.track.ID])
			value := score - .22*float64(usedArtists[artist]) - .16*float64(usedAlbums[album]) - .10*styleUse - min(.3, .1*skips)
			if bridge {
				value += .06
			}
			// Weight artists and styles as well as recordings so a large
			// discography cannot dominate the exploratory picks.
			if explore {
				weight := (.9 + .2*score) / float64(artistCounts[artist])
				weight /= math.Sqrt(float64(styleCounts[style]))
				if heardArtists[artist] {
					weight *= .25
				}
				if heardGenres[style] {
					weight *= .6
				}
				weight /= (1 + 3*float64(usedArtists[artist])) * (1 + 2*float64(usedAlbums[album])) * (1 + styleUse)
				if bridge {
					weight *= 1.2
				}
				weight /= 1 + 19*skips
				value = math.Log(max(draw(), math.SmallestNonzeroFloat64)) / weight
			}
			if tier < bestTier || value > bestValue {
				best, bestTier, bestValue = i, tier, value
			}
		}
		selected := remaining[best]
		out = append(out, selected.track)
		remember(selected.group)
		remaining = append(remaining[:best], remaining[best+1:]...)
	}
	return out
}
func selectExploring(state Context, tracks []library.Track, scores map[string]float64, n int, issued []library.Track) []library.Track {
	return exploratorySelection(state, tracks, scores, n, issued, rand.Float64)
}
