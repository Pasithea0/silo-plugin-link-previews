// Package contentid parses Silo content IDs.
//
// Silo derives a stable, cross-server content ID for every logical item
// (internal/contentid in the Silo server):
//
//	movie-<provider>-<id>                    e.g. movie-tmdb-228064
//	series-<provider>-<id>                   e.g. series-tvdb-296762
//	season-<provider>-<seriesId>-<seasonNo>  e.g. season-tvdb-296762-1
//	episode-<provider>-<seriesId>-<s>-<e>    e.g. episode-tvdb-296762-1-5
//	local-<hex112>                           unmatched / local fallback
//
// The ID is URL-safe verbatim, so /item/<content id> needs no encoding. This
// package re-derives the parts from the string alone: a link preview must be
// able to answer without reading the catalog, which is what keeps a public
// preview route from disclosing what a server holds.
package contentid

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// Kind is the entity type token that leads a content ID.
type Kind string

const (
	KindMovie   Kind = "movie"
	KindSeries  Kind = "series"
	KindSeason  Kind = "season"
	KindEpisode Kind = "episode"
)

// Provider is the metadata provider namespace an ID is numbered in.
type Provider string

const (
	ProviderTMDB Provider = "tmdb"
	ProviderIMDB Provider = "imdb"
	ProviderTVDB Provider = "tvdb"
)

// ID is a parsed content ID.
type ID struct {
	Raw string

	Kind     Kind
	Provider Provider

	// ProviderID is the ID the item is addressed by: the item's own external
	// ID for a movie or a series, and the parent series' external ID for a
	// season or an episode. That is the ID the content ID embeds, so a
	// season or episode is only ever reachable through its series.
	ProviderID string

	// Season and Episode are set for KindSeason and KindEpisode only. A
	// season 0 is valid: providers number specials as season 0.
	Season  int
	Episode int
}

// ErrInvalid reports a string that is not a previewable Silo content ID.
var ErrInvalid = errors.New("invalid content id")

// Parse splits a content ID into its parts. A local-<hex> ID parses as
// invalid on purpose: it addresses an unmatched item, which has no external
// identity to preview.
func Parse(raw string) (ID, error) {
	id := ID{Raw: raw}
	if raw == "" || raw != strings.TrimSpace(raw) {
		return id, fmt.Errorf("%w: %q", ErrInvalid, raw)
	}
	parts := strings.Split(raw, "-")
	if len(parts) < 3 {
		return id, fmt.Errorf("%w: %q", ErrInvalid, raw)
	}

	switch Kind(parts[0]) {
	case KindMovie, KindSeries:
		if len(parts) != 3 {
			return id, fmt.Errorf("%w: %q", ErrInvalid, raw)
		}
		id.Kind = Kind(parts[0])
	case KindSeason:
		if len(parts) != 4 {
			return id, fmt.Errorf("%w: %q", ErrInvalid, raw)
		}
		id.Kind = KindSeason
	case KindEpisode:
		if len(parts) != 5 {
			return id, fmt.Errorf("%w: %q", ErrInvalid, raw)
		}
		id.Kind = KindEpisode
	default:
		return id, fmt.Errorf("%w: %q", ErrInvalid, raw)
	}

	id.Provider = Provider(parts[1])
	if err := validateProviderID(id.Provider, parts[2]); err != nil {
		return id, fmt.Errorf("%w: %q", ErrInvalid, raw)
	}
	id.ProviderID = parts[2]

	if id.Kind == KindSeason || id.Kind == KindEpisode {
		season, err := strconv.Atoi(parts[3])
		if err != nil || season < 0 || season > 9999 {
			return id, fmt.Errorf("%w: %q", ErrInvalid, raw)
		}
		id.Season = season
	}
	if id.Kind == KindEpisode {
		episode, err := strconv.Atoi(parts[4])
		if err != nil || episode < 0 || episode > 99999 {
			return id, fmt.Errorf("%w: %q", ErrInvalid, raw)
		}
		id.Episode = episode
	}
	return id, nil
}

// validateProviderID holds an external ID to its provider's spelling: a
// positive number for TMDB and TVDB, an IMDb title ID for IMDb. Anything else
// is a malformed link rather than an unknown item, and nothing here reaches a
// provider's API.
func validateProviderID(provider Provider, id string) error {
	switch provider {
	case ProviderTMDB, ProviderTVDB:
		if id == "" || len(id) > 10 {
			return ErrInvalid
		}
		for _, r := range id {
			if r < '0' || r > '9' {
				return ErrInvalid
			}
		}
		if id[0] == '0' {
			return ErrInvalid
		}
		return nil
	case ProviderIMDB:
		if len(id) < 9 || len(id) > 12 || !strings.HasPrefix(id, "tt") {
			return ErrInvalid
		}
		for _, r := range id[2:] {
			if r < '0' || r > '9' {
				return ErrInvalid
			}
		}
		return nil
	default:
		return ErrInvalid
	}
}

// SeriesLevel reports whether the ID names a series itself (or a season or
// episode inside one), so a caller knows which provider lookup applies.
func (id ID) SeriesLevel() bool {
	return id.Kind == KindSeries || id.Kind == KindSeason || id.Kind == KindEpisode
}
