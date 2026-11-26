// Package previews turns a Silo content ID into a link preview card.
//
// The privacy rule this package exists to keep: the preview is built from the
// content ID alone plus public provider metadata. It never reads a library
// row, a file, a watched state or a user's progress, and by default it answers
// the same way whether or not the server holds the item. An operator can
// choose to answer only for items the server holds; see Config.
package previews

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/time/rate"

	"github.com/Pasithea0/silo-plugin-link-previews/internal/card"
	"github.com/Pasithea0/silo-plugin-link-previews/internal/contentid"
	"github.com/Pasithea0/silo-plugin-link-previews/internal/tmdb"
)

// Sentinel errors, each of which a route maps to one status code.
var (
	// ErrInvalidID is a string that is not a previewable content ID.
	ErrInvalidID = errors.New("previews: invalid content id")
	// ErrNotFound is a well-formed ID the provider has nothing for.
	ErrNotFound = errors.New("previews: not found")
	// ErrNotInLibrary is a resolvable item the server does not hold, which is
	// only possible when Config.RequireLibraryItem is on.
	ErrNotInLibrary = errors.New("previews: not in library")
	// ErrUnconfigured is a missing or rejected provider credential.
	ErrUnconfigured = errors.New("previews: provider not configured")
	// ErrBusy is the public route's own rate limit.
	ErrBusy = errors.New("previews: too many requests")
	// ErrUpstream is a provider failure that is not the caller's fault.
	ErrUpstream = errors.New("previews: upstream failure")
)

// Config is the operator's settings.
type Config struct {
	// SiteName is the label chat clients print above the title.
	SiteName string
	// RequireLibraryItem makes a preview answer only for items in the
	// library. It is off by default because answering only for held items
	// turns the public route into an enumeration oracle: a scanner could walk
	// TMDB IDs and learn exactly what the server has.
	RequireLibraryItem bool
	// PreferBackdrop picks landscape artwork for the banner image.
	PreferBackdrop bool
	// CacheTTL is how long the public route asks caches to keep a page.
	CacheTTL time.Duration
	// SiteDescription is the body text of the server's own card: what a
	// non-item page shows when it is shared.
	SiteDescription string
	// SiteImageURL overrides the image on the server's own card. Empty means
	// the plugin serves its bundled logo, which needs a public base URL.
	SiteImageURL string
}

// DefaultConfig returns the settings a fresh installation uses.
func DefaultConfig() Config {
	return Config{
		SiteName:        "Silo",
		SiteDescription: "Self-hosted media server.",
		PreferBackdrop:  true,
		CacheTTL:        time.Hour,
	}
}

// PresenceLookup answers which of a batch of TMDB IDs the host catalog holds.
// The host exposes it as RuntimeHost.CheckMediaPresence; a nil lookup simply
// cannot answer the library question, which only matters when
// Config.RequireLibraryItem is on.
type PresenceLookup interface {
	Presence(ctx context.Context, mediaType tmdb.MediaType, tmdbIDs []string) (map[string]bool, error)
}

// Service resolves content IDs into cards.
type Service struct {
	tmdb     *tmdb.Client
	presence PresenceLookup
	limiter  *rate.Limiter

	mu  sync.RWMutex
	cfg Config
}

// New builds a service. The limiter's rate comes from Configure.
func New(client *tmdb.Client, presence PresenceLookup) *Service {
	return &Service{
		tmdb:     client,
		presence: presence,
		// A permissive default until Configure reports the operator's value:
		// the host may call a route before settings arrive.
		limiter: rate.NewLimiter(rate.Limit(10), 20),
		cfg:     DefaultConfig(),
	}
}

// Configure applies settings. It never rejects a value; bad values fall back
// to their defaults so a typo cannot take the route offline.
func (s *Service) Configure(cfg Config, requestsPerSecond float64) {
	if cfg.SiteName == "" {
		cfg.SiteName = "Silo"
	}
	if cfg.CacheTTL <= 0 {
		cfg.CacheTTL = time.Hour
	}
	s.mu.Lock()
	s.cfg = cfg
	s.mu.Unlock()

	if requestsPerSecond <= 0 {
		requestsPerSecond = 10
	}
	burst := int(requestsPerSecond)
	if burst < 1 {
		burst = 1
	}
	s.limiter.SetLimit(rate.Limit(requestsPerSecond))
	s.limiter.SetBurst(burst)
}

// Config reports the active settings.
func (s *Service) Config() Config {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cfg
}

// SiteCard builds the preview for the server itself, which is what a shared
// link to any page that is not an item falls back to: a library, the home
// page, a settings link. imageURL is resolved by the caller because it depends
// on where the plugin's routes are reachable.
func (s *Service) SiteCard(imageURL string) card.Card {
	cfg := s.Config()
	description := strings.TrimSpace(cfg.SiteDescription)
	if description == "" {
		description = "Self-hosted media server."
	}
	// An operator's own image wins; otherwise the caller's bundled logo does.
	image := strings.TrimSpace(cfg.SiteImageURL)
	if image == "" {
		image = strings.TrimSpace(imageURL)
	}
	return card.Card{
		Title:        cfg.SiteName,
		Description:  description,
		SiteName:     cfg.SiteName,
		ImageURL:     image,
		OGType:       "website",
		RedirectPath: "/",
		Kind:         "site",
	}
}

// Client exposes the provider client so a configuration check can use it.
func (s *Service) Client() *tmdb.Client { return s.tmdb }

// Allow reports whether the public route may spend one request now. The
// picker and settings routes are not limited: they are members-only and their
// volume is a person typing.
func (s *Service) Allow() bool { return s.limiter.Allow() }

// Resolve builds the preview card for one content ID.
func (s *Service) Resolve(ctx context.Context, raw string) (card.Card, error) {
	id, err := contentid.Parse(strings.TrimSpace(raw))
	if err != nil {
		return card.Card{}, ErrInvalidID
	}
	cfg := s.Config()

	media := tmdb.Movie
	if id.SeriesLevel() {
		media = tmdb.Series
	}
	tmdbID, err := s.tmdb.FindTMDBID(ctx, string(id.Provider), id.ProviderID, media)
	if err != nil {
		return card.Card{}, s.mapProviderError(err)
	}
	if cfg.RequireLibraryItem {
		// The check is on the series for a season or an episode: their own
		// external IDs are not what the catalog is indexed by.
		if err := s.requirePresence(ctx, media, tmdbID); err != nil {
			return card.Card{}, err
		}
	}

	var item tmdb.Item
	switch id.Kind {
	case contentid.KindMovie:
		item, err = s.tmdb.Movie(ctx, tmdbID)
	case contentid.KindSeries:
		item, err = s.tmdb.Series(ctx, tmdbID)
	case contentid.KindSeason:
		item, err = s.tmdb.Season(ctx, tmdbID, id.Season)
	case contentid.KindEpisode:
		item, err = s.tmdb.Episode(ctx, tmdbID, id.Season, id.Episode)
	default:
		return card.Card{}, ErrInvalidID
	}
	if err != nil {
		return card.Card{}, s.mapProviderError(err)
	}
	return s.buildCard(id, item, cfg), nil
}

// requirePresence enforces Config.RequireLibraryItem.
func (s *Service) requirePresence(ctx context.Context, media tmdb.MediaType, tmdbID int) error {
	if s.presence == nil {
		// Without a host connection the question cannot be answered, and
		// answering anyway would silently weaken the operator's choice.
		return ErrUnconfigured
	}
	present, err := s.presence.Presence(ctx, media, []string{strconv.Itoa(tmdbID)})
	if err != nil {
		return fmt.Errorf("%w: library lookup: %v", ErrUpstream, err)
	}
	if !present[strconv.Itoa(tmdbID)] {
		return ErrNotInLibrary
	}
	return nil
}

// buildCard composes the card text. Titles follow how a person says the thing
// out loud: "Dune: Part Two (2024)", "Severance — Season 2",
// "Severance — S2E5 "Trojan's Horse"".
func (s *Service) buildCard(id contentid.ID, item tmdb.Item, cfg Config) card.Card {
	show := strings.TrimSpace(item.ShowTitle)
	title := strings.TrimSpace(item.Title)
	if title == "" {
		title = id.Raw
	}

	c := card.Card{
		SiteName:     cfg.SiteName,
		Kind:         string(id.Kind),
		Description:  item.Overview,
		RedirectPath: "/item/" + id.Raw,
	}

	switch id.Kind {
	case contentid.KindMovie:
		c.Title = withSuffix(title, yearSuffix(item.Year))
		c.OGType = "video.movie"
		if c.Description == "" {
			c.Description = "A film in " + cfg.SiteName + "'s library."
		}
	case contentid.KindSeries:
		c.Title = withSuffix(title, yearSuffix(item.Year))
		c.OGType = "video.tv_show"
		if c.Description == "" {
			c.Description = "A series in " + cfg.SiteName + "'s library."
		}
	case contentid.KindSeason:
		name := show
		if name == "" {
			name = title
		}
		c.Title = fmt.Sprintf("%s — Season %d", name, id.Season)
		c.Subtitle = name
		c.OGType = "video.tv_show"
		if c.Description == "" {
			c.Description = fmt.Sprintf("Season %d of %s.", id.Season, name)
		}
	case contentid.KindEpisode:
		name := show
		if name == "" {
			name = title
		}
		label := fmt.Sprintf("S%dE%d", id.Season, id.Episode)
		c.Title = name + " — " + label
		if title != "" && title != name {
			c.Title += " “" + title + "”"
			c.Subtitle = name + " · " + label
		} else {
			c.Subtitle = label
		}
		c.OGType = "video.tv_show"
		if c.Description == "" {
			c.Description = fmt.Sprintf("%s of %s.", label, name)
		}
	}

	if cfg.PreferBackdrop {
		c.ImageURL = item.WideImage()
	} else {
		c.ImageURL = firstNonEmpty(item.PosterURL, item.WideImage())
	}
	return c
}

// mapProviderError turns a provider failure into the sentinel a route answers.
func (s *Service) mapProviderError(err error) error {
	switch {
	case errors.Is(err, tmdb.ErrNotFound):
		return ErrNotFound
	case errors.Is(err, tmdb.ErrUnconfigured):
		return ErrUnconfigured
	case errors.Is(err, tmdb.ErrUnauthorized):
		// A rejected credential is an operator problem, not a missing item;
		// reporting it as "not found" would hide a broken setup behind empty
		// previews.
		return fmt.Errorf("%w: TMDB rejected the configured credential", ErrUnconfigured)
	default:
		return fmt.Errorf("%w: %v", ErrUpstream, err)
	}
}

func withSuffix(base, suffix string) string {
	if suffix == "" {
		return base
	}
	return base + suffix
}

func yearSuffix(year int) string {
	if year <= 0 {
		return ""
	}
	return " (" + strconv.Itoa(year) + ")"
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}
