// Package tmdb is a small TMDB client for link previews.
//
// It reads only public catalog data: a title's name, overview, year, rating
// and artwork URLs. Nothing in this package touches a Silo library, so a
// preview rendered from it discloses nothing about what a server holds.
package tmdb

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// DefaultBaseURL is TMDB's public API.
const DefaultBaseURL = "https://api.themoviedb.org/3"

// ImageBaseURL is TMDB's public artwork CDN. Previews point at it directly, so
// a crawler fetching the image never touches the Silo server at all.
const ImageBaseURL = "https://image.tmdb.org/t/p"

// Poster size, backdrop size and still size requested for previews. A preview
// image is read by chat clients at roughly 400px wide, so these are chosen to
// look sharp there without moving multi-megabyte originals.
const (
	PosterSize   = "w780"
	BackdropSize = "w1280"
	StillSize    = "original"
)

// Sentinel errors a caller maps to a response.
var (
	// ErrNotFound means the provider has no such item.
	ErrNotFound = errors.New("tmdb: not found")
	// ErrUnauthorized means the configured credential was rejected.
	ErrUnauthorized = errors.New("tmdb: credential rejected")
	// ErrUnconfigured means no credential is set yet.
	ErrUnconfigured = errors.New("tmdb: no credential configured")
)

// Credentials configure authentication. Either a v4 read access token (a JWT
// sent as a bearer token) or a v3 API key (sent as a query parameter) is
// accepted; the token wins when both are set.
type Credentials struct {
	APIKey    string
	ReadToken string
	// MetadataLanguage is a TMDB language tag such as en-US.
	MetadataLanguage string
}

// Configured reports whether a credential is present.
func (c Credentials) Configured() bool {
	return strings.TrimSpace(c.ReadToken) != "" || strings.TrimSpace(c.APIKey) != ""
}

// Language returns the configured metadata language, defaulting to English.
func (c Credentials) Language() string {
	if language := strings.TrimSpace(c.MetadataLanguage); language != "" {
		return language
	}
	return "en-US"
}

// MediaType is TMDB's top-level namespace: a movie or a series.
type MediaType string

const (
	Movie  MediaType = "movie"
	Series MediaType = "tv"
)

// Item is the public metadata a preview needs.
type Item struct {
	TMDBID    int
	MediaType MediaType

	Title    string
	Overview string
	Year     int
	Rating   float64

	PosterURL   string
	BackdropURL string
	StillURL    string

	// ShowTitle is the parent series' name, set for seasons and episodes.
	ShowTitle string
	// RuntimeMinutes is set for movies only.
	RuntimeMinutes int

	SeasonNumber  int
	EpisodeNumber int
}

// WideImage returns the best landscape artwork for a link preview, falling
// back to portrait poster art when no landscape image exists. Chat clients
// render OG images as a wide banner, so a landscape image is preferred.
func (i Item) WideImage() string {
	for _, candidate := range []string{i.StillURL, i.BackdropURL, i.PosterURL} {
		if candidate != "" {
			return candidate
		}
	}
	return ""
}

// Client talks to TMDB and caches answered lookups in memory.
type Client struct {
	http     *http.Client
	baseURL  string
	cacheTTL time.Duration
	now      func() time.Time

	mu    sync.RWMutex
	creds Credentials

	cache *cache
}

// Option adjusts a Client at construction.
type Option func(*Client)

// WithHTTPClient replaces the HTTP client (tests point it at a stub server).
func WithHTTPClient(client *http.Client) Option {
	return func(c *Client) {
		if client != nil {
			c.http = client
		}
	}
}

// WithBaseURL replaces the API base URL.
func WithBaseURL(baseURL string) Option {
	return func(c *Client) { c.baseURL = strings.TrimRight(baseURL, "/") }
}

// WithCacheTTL sets how long a lookup answer is reused.
func WithCacheTTL(ttl time.Duration) Option {
	return func(c *Client) {
		if ttl > 0 {
			c.cacheTTL = ttl
		}
		c.cache.ttl = c.cacheTTL
	}
}

// WithClock replaces the clock (tests). The cache reads the same clock, so a
// test can move time past a TTL without sleeping.
func WithClock(now func() time.Time) Option {
	return func(c *Client) {
		if now == nil {
			return
		}
		c.now = now
		if c.cache != nil {
			c.cache.now = now
		}
	}
}

// New builds a client. Credentials may be empty; Configure can arrive later.
func New(creds Credentials, options ...Option) *Client {
	c := &Client{
		http: &http.Client{
			Timeout: 10 * time.Second,
			// TMDB does not redirect API calls. Not following keeps a
			// proxy that answers with a login page from looking like data.
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
		baseURL:  DefaultBaseURL,
		cacheTTL: 24 * time.Hour,
		now:      time.Now,
		creds:    creds,
	}
	c.cache = newCache(4096, c.cacheTTL, c.now)
	for _, option := range options {
		if option != nil {
			option(c)
		}
	}
	return c
}

// SetCredentials replaces the credentials and drops cached answers, which may
// have been resolved in a different language.
func (c *Client) SetCredentials(creds Credentials) {
	c.mu.Lock()
	changed := c.creds != creds
	c.creds = creds
	c.mu.Unlock()
	if changed {
		c.cache.clear()
	}
}

// SetCacheTTL changes how long a lookup answer is reused. Answers already
// cached keep the lifetime they were stored with.
func (c *Client) SetCacheTTL(ttl time.Duration) {
	if ttl <= 0 {
		return
	}
	c.mu.Lock()
	c.cacheTTL = ttl
	c.cache.ttl = ttl
	c.mu.Unlock()
}

// Credentials reports the credentials in use.
func (c *Client) Credentials() Credentials {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.creds
}

// Check answers whether the configured credential works, so an operator can
// test their settings from the admin page.
func (c *Client) Check(ctx context.Context) error {
	creds := c.Credentials()
	if !creds.Configured() {
		return ErrUnconfigured
	}
	var config struct {
		Images struct {
			BaseURL string `json:"secure_base_url"`
		} `json:"images"`
	}
	return c.get(ctx, "/configuration", nil, &config)
}

// FindTMDBID maps an external ID to a TMDB ID.
func (c *Client) FindTMDBID(ctx context.Context, provider, externalID string, media MediaType) (int, error) {
	externalID = strings.TrimSpace(externalID)
	switch provider {
	case "tmdb":
		id, err := strconv.Atoi(externalID)
		if err != nil || id <= 0 {
			return 0, fmt.Errorf("%w: %q is not a TMDB id", ErrNotFound, externalID)
		}
		return id, nil
	case "imdb", "tvdb", "tvrage", "wikidata":
	default:
		return 0, fmt.Errorf("%w: provider %q has no TMDB mapping", ErrNotFound, provider)
	}

	key := "find:" + provider + ":" + externalID + ":" + string(media) + ":" + c.Credentials().Language()
	if cached, ok := c.cache.get(key); ok {
		if id, ok := cached.(int); ok {
			return id, nil
		}
	}

	var found struct {
		MovieResults []struct {
			ID int `json:"id"`
		} `json:"movie_results"`
		TVResults []struct {
			ID int `json:"id"`
		} `json:"tv_results"`
	}
	query := url.Values{"external_source": {provider + "_id"}}
	if err := c.get(ctx, "/find/"+url.PathEscape(externalID), query, &found); err != nil {
		return 0, err
	}
	results := found.TVResults
	if media == Movie {
		results = found.MovieResults
	}
	if len(results) == 0 || results[0].ID <= 0 {
		return 0, fmt.Errorf("%w: no TMDB %s for %s id %q", ErrNotFound, media, provider, externalID)
	}
	c.cache.set(key, results[0].ID)
	return results[0].ID, nil
}

// Movie returns a movie's public metadata.
func (c *Client) Movie(ctx context.Context, id int) (Item, error) {
	key := "movie:" + strconv.Itoa(id) + ":" + c.Credentials().Language()
	if item, ok := c.cachedItem(key); ok {
		return item, nil
	}
	var raw struct {
		ID          int     `json:"id"`
		Title       string  `json:"title"`
		Overview    string  `json:"overview"`
		ReleaseDate string  `json:"release_date"`
		PosterPath  string  `json:"poster_path"`
		Backdrop    string  `json:"backdrop_path"`
		VoteAverage float64 `json:"vote_average"`
		Runtime     int     `json:"runtime"`
	}
	if err := c.get(ctx, "/movie/"+strconv.Itoa(id), nil, &raw); err != nil {
		return Item{}, err
	}
	item := Item{
		TMDBID:         id,
		MediaType:      Movie,
		Title:          raw.Title,
		Overview:       raw.Overview,
		Year:           yearOf(raw.ReleaseDate),
		Rating:         raw.VoteAverage,
		PosterURL:      imageURL(PosterSize, raw.PosterPath),
		BackdropURL:    imageURL(BackdropSize, raw.Backdrop),
		RuntimeMinutes: raw.Runtime,
	}
	c.cache.set(key, item)
	return item, nil
}

// Series returns a series' public metadata.
func (c *Client) Series(ctx context.Context, id int) (Item, error) {
	key := "tv:" + strconv.Itoa(id) + ":" + c.Credentials().Language()
	if item, ok := c.cachedItem(key); ok {
		return item, nil
	}
	var raw struct {
		ID           int     `json:"id"`
		Name         string  `json:"name"`
		Overview     string  `json:"overview"`
		FirstAirDate string  `json:"first_air_date"`
		PosterPath   string  `json:"poster_path"`
		Backdrop     string  `json:"backdrop_path"`
		VoteAverage  float64 `json:"vote_average"`
	}
	if err := c.get(ctx, "/tv/"+strconv.Itoa(id), nil, &raw); err != nil {
		return Item{}, err
	}
	item := Item{
		TMDBID:      id,
		MediaType:   Series,
		Title:       raw.Name,
		Overview:    raw.Overview,
		Year:        yearOf(raw.FirstAirDate),
		Rating:      raw.VoteAverage,
		PosterURL:   imageURL(PosterSize, raw.PosterPath),
		BackdropURL: imageURL(BackdropSize, raw.Backdrop),
	}
	c.cache.set(key, item)
	return item, nil
}

// Season returns one season of a series.
func (c *Client) Season(ctx context.Context, seriesID, season int) (Item, error) {
	key := "season:" + strconv.Itoa(seriesID) + ":" + strconv.Itoa(season) + ":" + c.Credentials().Language()
	if item, ok := c.cachedItem(key); ok {
		return item, nil
	}
	var raw struct {
		Name       string `json:"name"`
		Overview   string `json:"overview"`
		PosterPath string `json:"poster_path"`
		AirDate    string `json:"air_date"`
	}
	path := "/tv/" + strconv.Itoa(seriesID) + "/season/" + strconv.Itoa(season)
	if err := c.get(ctx, path, nil, &raw); err != nil {
		return Item{}, err
	}
	item := Item{
		TMDBID:       seriesID,
		MediaType:    Series,
		Title:        raw.Name,
		Overview:     raw.Overview,
		Year:         yearOf(raw.AirDate),
		PosterURL:    imageURL(PosterSize, raw.PosterPath),
		SeasonNumber: season,
	}
	// The show's own backdrop is better banner art than a portrait season
	// poster, so borrow it when the series lookup is cheap (it is cached).
	if show, err := c.Series(ctx, seriesID); err == nil {
		item.ShowTitle = show.Title
		item.BackdropURL = show.BackdropURL
	}
	c.cache.set(key, item)
	return item, nil
}

// Episode returns one episode of a series.
func (c *Client) Episode(ctx context.Context, seriesID, season, episode int) (Item, error) {
	key := "episode:" + strconv.Itoa(seriesID) + ":" + strconv.Itoa(season) + ":" +
		strconv.Itoa(episode) + ":" + c.Credentials().Language()
	if item, ok := c.cachedItem(key); ok {
		return item, nil
	}
	var raw struct {
		Name        string  `json:"name"`
		Overview    string  `json:"overview"`
		AirDate     string  `json:"air_date"`
		StillPath   string  `json:"still_path"`
		VoteAverage float64 `json:"vote_average"`
	}
	path := "/tv/" + strconv.Itoa(seriesID) + "/season/" + strconv.Itoa(season) +
		"/episode/" + strconv.Itoa(episode)
	if err := c.get(ctx, path, nil, &raw); err != nil {
		return Item{}, err
	}
	item := Item{
		TMDBID:        seriesID,
		MediaType:     Series,
		Title:         raw.Name,
		Overview:      raw.Overview,
		Year:          yearOf(raw.AirDate),
		Rating:        raw.VoteAverage,
		StillURL:      imageURL(StillSize, raw.StillPath),
		SeasonNumber:  season,
		EpisodeNumber: episode,
	}
	if show, err := c.Series(ctx, seriesID); err == nil {
		item.ShowTitle = show.Title
		item.BackdropURL = show.BackdropURL
	}
	c.cache.set(key, item)
	return item, nil
}

func (c *Client) cachedItem(key string) (Item, bool) {
	if cached, ok := c.cache.get(key); ok {
		if item, ok := cached.(Item); ok {
			return item, true
		}
	}
	return Item{}, false
}

// get performs one authenticated GET and decodes a JSON object into out.
func (c *Client) get(ctx context.Context, path string, query url.Values, out any) error {
	creds := c.Credentials()
	if !creds.Configured() {
		return ErrUnconfigured
	}
	if query == nil {
		query = url.Values{}
	}
	language := creds.Language()
	if language != "" {
		query.Set("language", language)
	}
	if strings.TrimSpace(creds.ReadToken) == "" {
		query.Set("api_key", strings.TrimSpace(creds.APIKey))
	}

	endpoint := c.baseURL + path
	if encoded := query.Encode(); encoded != "" {
		endpoint += "?" + encoded
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return fmt.Errorf("tmdb: build request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	if token := strings.TrimSpace(creds.ReadToken); token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}

	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("tmdb: request failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusNotFound:
		return ErrNotFound
	case http.StatusUnauthorized, http.StatusForbidden:
		return ErrUnauthorized
	default:
		return fmt.Errorf("tmdb: %s answered %d", path, resp.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return fmt.Errorf("tmdb: read response: %w", err)
	}
	if err := json.Unmarshal(body, out); err != nil {
		return fmt.Errorf("tmdb: decode response: %w", err)
	}
	return nil
}

// imageURL builds an absolute CDN URL. An empty path means the item has no
// artwork of that kind, so the URL is empty too.
func imageURL(size, path string) string {
	path = strings.TrimSpace(path)
	if path == "" {
		return ""
	}
	return ImageBaseURL + "/" + size + path
}

// yearOf reads the year out of "2024-02-29", tolerating TMDB's empty strings.
func yearOf(date string) int {
	if len(date) < 4 {
		return 0
	}
	year, err := strconv.Atoi(date[:4])
	if err != nil || year <= 0 {
		return 0
	}
	return year
}
