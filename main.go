// Command plugin serves Silo link previews.
//
// It answers three routes: a public Open Graph page per item, a member-only
// JSON lookup, and a member-only page that builds share links. The public page
// is built from the content ID in the URL and public TMDB metadata only, so it
// can be fetched by a chat client's crawler without that crawler ever touching
// a private library.
package main

import (
	"context"
	_ "embed"
	"errors"
	"strconv"
	"strings"
	"sync"
	"time"

	pluginv1 "github.com/Silo-Server/silo-plugin-sdk/pkg/pluginproto/silo/plugin/v1"
	"github.com/Silo-Server/silo-plugin-sdk/pkg/pluginsdk/runtime"

	"github.com/Pasithea0/silo-plugin-link-previews/internal/previews"
	"github.com/Pasithea0/silo-plugin-link-previews/internal/tmdb"
	"github.com/Pasithea0/silo-plugin-link-previews/internal/web"
)

var version string

//go:embed manifest.json
var manifestJSON []byte

// Config entry keys, matched to manifest.json's global_config_schema.
const (
	entryTMDB     = "tmdb"
	entryPreviews = "previews"
)

func main() {
	p := newPlugin()
	runtime.ServeManifestWithOptions(
		manifestJSON,
		version,
		runtime.CapabilityServers{HttpRoutes: &httpRoutesServer{plugin: p}},
		runtime.WithConfigure(p.configure),
		runtime.WithConfigurationChecks(&configurationChecks{plugin: p}),
	)
}

type plugin struct {
	client  *tmdb.Client
	service *previews.Service

	baseMu      sync.Mutex
	baseURL     string
	baseFetched time.Time
}

func newPlugin() *plugin {
	client := tmdb.New(tmdb.Credentials{})
	return &plugin{
		client:  client,
		service: previews.New(client, hostPresence{}),
	}
}

// handler builds the route handler on demand so it always reads the current
// settings.
func (p *plugin) handler() *web.Handler {
	return &web.Handler{Service: p.service, BaseURL: p.publicBaseURL}
}

// configure applies the operator's settings. A value that cannot be used falls
// back to its default instead of failing: the host calls Configure on every
// start and after every settings save, and refusing here would take the routes
// offline over a typo.
func (p *plugin) configure(_ context.Context, entries []*pluginv1.ConfigEntry) error {
	settings := settingsFromEntries(entries)

	credentials := tmdb.Credentials{
		APIKey:           settings.apiKey,
		ReadToken:        settings.readToken,
		MetadataLanguage: settings.language,
	}
	p.client.SetCredentials(credentials)
	p.client.SetCacheTTL(settings.cacheTTL)
	p.service.Configure(previews.Config{
		SiteName:           settings.siteName,
		SiteDescription:    settings.siteDescription,
		SiteImageURL:       settings.siteImageURL,
		RequireLibraryItem: settings.requireLibraryItem,
		PreferBackdrop:     settings.preferBackdrop,
		CacheTTL:           settings.cacheTTL,
	}, settings.requestsPerSecond)
	return nil
}

// publicBaseURL reports where this plugin's routes are reachable, cached for a
// minute: it is used to build og:url and share links, and asking the host on
// every preview would add a round trip to each crawl.
func (p *plugin) publicBaseURL(ctx context.Context) string {
	p.baseMu.Lock()
	cached, fetched := p.baseURL, p.baseFetched
	p.baseMu.Unlock()
	if cached != "" && time.Since(fetched) < time.Minute {
		return cached
	}

	host := runtime.Host()
	if host == nil {
		return cached
	}
	info, err := host.GetHostInfo(ctx)
	if err != nil {
		return cached
	}
	base := strings.TrimRight(info.PluginProxyBaseURL, "/")

	p.baseMu.Lock()
	p.baseURL, p.baseFetched = base, time.Now()
	p.baseMu.Unlock()
	return base
}

// httpRoutesServer answers the routes the host proxies.
type httpRoutesServer struct {
	pluginv1.UnimplementedHttpRoutesServer
	plugin *plugin
}

func (s *httpRoutesServer) Handle(ctx context.Context, req *pluginv1.HandleHTTPRequest) (*pluginv1.HandleHTTPResponse, error) {
	return s.plugin.handler().Handle(ctx, req), nil
}

// configurationChecks answers the admin "Test" button. It tests the staged
// settings in the request rather than the running ones, so an operator can
// check a key before saving it.
type configurationChecks struct {
	pluginv1.UnimplementedConfigurationChecksServer
	plugin *plugin
}

func (c *configurationChecks) TestConfiguration(ctx context.Context, req *pluginv1.TestConfigurationRequest) (*pluginv1.TestConfigurationResponse, error) {
	settings := settingsFromEntries(req.GetConfig())
	credentials := tmdb.Credentials{
		APIKey:           settings.apiKey,
		ReadToken:        settings.readToken,
		MetadataLanguage: settings.language,
	}
	if !credentials.Configured() {
		return &pluginv1.TestConfigurationResponse{
			Ok:      false,
			Message: "Add a TMDB credential: either the v4 read access token or the v3 API key from your TMDB account's API settings.",
		}, nil
	}

	probe := tmdb.New(credentials)
	probeCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := probe.Check(probeCtx); err != nil {
		switch {
		case errors.Is(err, tmdb.ErrUnauthorized):
			return &pluginv1.TestConfigurationResponse{
				Ok:      false,
				Message: "TMDB rejected that credential. A v4 read access token is a long JWT; a v3 API key is a 32-character hex string.",
			}, nil
		case errors.Is(err, tmdb.ErrUnconfigured):
			return &pluginv1.TestConfigurationResponse{
				Ok:      false,
				Message: "Add a TMDB credential before testing.",
			}, nil
		default:
			return &pluginv1.TestConfigurationResponse{
				Ok:      false,
				Message: "Could not reach TMDB: " + err.Error(),
			}, nil
		}
	}
	return &pluginv1.TestConfigurationResponse{
		Ok:      true,
		Message: "TMDB credentials work.",
	}, nil
}

// hostPresence answers library questions through the host's catalog. It is
// only consulted when an operator turns on require_library_item.
type hostPresence struct{}

func (hostPresence) Presence(ctx context.Context, media tmdb.MediaType, tmdbIDs []string) (map[string]bool, error) {
	host := runtime.Host()
	if host == nil {
		return nil, errors.New("host connection is not available")
	}
	mediaType := "movie"
	if media == tmdb.Series {
		mediaType = "tv"
	}
	present, err := host.CheckMediaPresence(ctx, "tmdb", mediaType, tmdbIDs)
	if err != nil {
		return nil, err
	}
	out := make(map[string]bool, len(present))
	for id := range present {
		out[id] = true
	}
	return out, nil
}

// settings is the resolved form of every global config entry.
type settings struct {
	apiKey             string
	readToken          string
	language           string
	siteName           string
	siteDescription    string
	siteImageURL       string
	cacheTTL           time.Duration
	preferBackdrop     bool
	requireLibraryItem bool
	requestsPerSecond  float64
}

func settingsFromEntries(entries []*pluginv1.ConfigEntry) settings {
	out := settings{
		siteName:          "Silo",
		siteDescription:   "Self-hosted media server.",
		language:          "en-US",
		cacheTTL:          time.Hour,
		preferBackdrop:    true,
		requestsPerSecond: 5,
	}
	for _, entry := range entries {
		if entry == nil || entry.GetValue() == nil {
			continue
		}
		values := entry.GetValue().AsMap()
		switch entry.GetKey() {
		case entryTMDB:
			out.apiKey = stringValue(values, "api_key")
			out.readToken = stringValue(values, "read_token")
			if language := stringValue(values, "language"); language != "" {
				out.language = language
			}
		case entryPreviews:
			if name := stringValue(values, "site_name"); name != "" {
				out.siteName = name
			}
			if description := stringValue(values, "site_description"); description != "" {
				out.siteDescription = description
			}
			out.siteImageURL = stringValue(values, "site_image_url")
			out.preferBackdrop = boolValue(values, "prefer_backdrop", out.preferBackdrop)
			out.requireLibraryItem = boolValue(values, "require_library_item", false)
			if ttl := intValue(values, "cache_ttl_seconds"); ttl > 0 {
				out.cacheTTL = clampDuration(time.Duration(ttl)*time.Second, 60*time.Second, 7*24*time.Hour)
			}
			if rps := floatValue(values, "max_requests_per_second"); rps > 0 {
				out.requestsPerSecond = rps
			}
		}
	}
	return out
}

func stringValue(values map[string]any, key string) string {
	if raw, ok := values[key].(string); ok {
		return strings.TrimSpace(raw)
	}
	return ""
}

func boolValue(values map[string]any, key string, fallback bool) bool {
	if raw, ok := values[key].(bool); ok {
		return raw
	}
	return fallback
}

func intValue(values map[string]any, key string) int {
	switch raw := values[key].(type) {
	case float64:
		return int(raw)
	case string:
		parsed, err := strconv.Atoi(strings.TrimSpace(raw))
		if err == nil {
			return parsed
		}
	}
	return 0
}

func floatValue(values map[string]any, key string) float64 {
	switch raw := values[key].(type) {
	case float64:
		return raw
	case string:
		parsed, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
		if err == nil {
			return parsed
		}
	}
	return 0
}

func clampDuration(value, low, high time.Duration) time.Duration {
	if value < low {
		return low
	}
	if value > high {
		return high
	}
	return value
}

// Compile-time proof that both servers satisfy the SDK's service contracts.
var _ pluginv1.HttpRoutesServer = (*httpRoutesServer)(nil)
var _ pluginv1.ConfigurationChecksServer = (*configurationChecks)(nil)
