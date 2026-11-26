package main

import (
	"strings"
	"testing"
	"time"

	pluginv1 "github.com/Silo-Server/silo-plugin-sdk/pkg/pluginproto/silo/plugin/v1"
	publicmanifest "github.com/Silo-Server/silo-plugin-sdk/pkg/pluginsdk/manifest"
	"google.golang.org/protobuf/types/known/structpb"

	"github.com/Pasithea0/silo-plugin-link-previews/internal/web"
)

func loadManifest(t *testing.T) *pluginv1.PluginManifest {
	t.Helper()
	manifest, err := publicmanifest.Load(manifestJSON)
	if err != nil {
		t.Fatalf("the embedded manifest does not load: %v", err)
	}
	if err := publicmanifest.Validate(manifest); err != nil {
		t.Fatalf("the embedded manifest does not validate: %v", err)
	}
	return manifest
}

func TestManifestDeclaresTheRoutesTheHandlerServes(t *testing.T) {
	manifest := loadManifest(t)

	type route struct {
		method, path, access string
		navigable            bool
	}
	got := make(map[string]route, len(manifest.GetHttpRoutes()))
	for _, r := range manifest.GetHttpRoutes() {
		got[r.GetId()] = route{
			method:    r.GetMethod(),
			path:      r.GetPath(),
			access:    r.GetAccess(),
			navigable: r.GetNavigable(),
		}
	}

	want := map[string]route{
		"preview": {method: "GET", path: web.PreviewRoute, access: "public"},
		"assets":  {method: "GET", path: web.AssetsRoute, access: "public"},
		"card":    {method: "GET", path: web.CardRoute, access: "authenticated"},
		"picker":  {method: "GET", path: web.PickerRoute, access: "authenticated", navigable: true},
	}
	if len(got) != len(want) {
		t.Fatalf("manifest declares %d routes, want %d", len(got), len(want))
	}
	for id, w := range want {
		g, ok := got[id]
		if !ok {
			t.Fatalf("manifest is missing route %q", id)
		}
		if g != w {
			t.Fatalf("route %q = %+v, want %+v", id, g, w)
		}
	}

	// The constants the handler dispatches on have to describe the same paths.
	if !strings.HasPrefix(web.PreviewRoute, web.PreviewPrefix) {
		t.Fatalf("preview route %q does not start with its prefix %q", web.PreviewRoute, web.PreviewPrefix)
	}
	for _, r := range manifest.GetHttpRoutes() {
		if !strings.HasPrefix(r.GetPath(), "/") {
			t.Fatalf("route %q must start with /", r.GetPath())
		}
		if r.GetNavigable() && r.GetAccess() == "public" {
			t.Fatalf("navigable route %q must not be public", r.GetPath())
		}
	}
}

func TestManifestKeepsThePrivacyDefaults(t *testing.T) {
	manifest := loadManifest(t)

	// The public surface is the preview page and the logo it links to, and
	// nothing else: every member-facing route must stay authenticated.
	publicRoutes := map[string]bool{}
	for _, r := range manifest.GetHttpRoutes() {
		if r.GetAccess() == "public" {
			publicRoutes[r.GetPath()] = true
		}
	}
	if len(publicRoutes) != 2 || !publicRoutes[web.PreviewRoute] || !publicRoutes[web.AssetsRoute] {
		t.Fatalf("public routes = %v, want exactly %s and %s", publicRoutes, web.PreviewRoute, web.AssetsRoute)
	}

	// require_library_item must ship off: turning it on is what makes the
	// public route answer differently for held and unheld items.
	var found bool
	for _, schema := range manifest.GetGlobalConfigSchema() {
		if schema.GetKey() != entryPreviews {
			continue
		}
		for _, field := range schema.GetAdminForm().GetFields() {
			if field.GetKey() != "require_library_item" {
				continue
			}
			found = true
			if field.GetDefaultValue().GetBoolValue() {
				t.Fatal("require_library_item must default to off")
			}
			if !strings.Contains(strings.ToLower(field.GetDescription()), "enumerat") {
				t.Fatal("the setting must warn about enumeration")
			}
		}
	}
	if !found {
		t.Fatal("require_library_item is not declared")
	}

	if get := manifest.GetMetadata().GetFields()["configuration_check"]; get == nil || !get.GetBoolValue() {
		t.Fatal("the manifest must declare a configuration check")
	}
}

func TestSettingsFromEntries(t *testing.T) {
	entries := []*pluginv1.ConfigEntry{
		configEntry(t, entryTMDB, map[string]any{
			"api_key":    " v3-key ",
			"read_token": "v4-token",
			"language":   "fr-FR",
		}),
		configEntry(t, entryPreviews, map[string]any{
			"site_name":               "Garrett's Silo",
			"site_description":        "Movies and shows.",
			"site_image_url":          "https://example.test/logo.png",
			"prefer_backdrop":         false,
			"require_library_item":    true,
			"cache_ttl_seconds":       float64(120),
			"max_requests_per_second": float64(2.5),
		}),
	}

	settings := settingsFromEntries(entries)
	if settings.apiKey != "v3-key" {
		t.Fatalf("api key = %q", settings.apiKey)
	}
	if settings.readToken != "v4-token" || settings.language != "fr-FR" {
		t.Fatalf("credentials = %+v", settings)
	}
	if settings.siteName != "Garrett's Silo" || settings.preferBackdrop || !settings.requireLibraryItem {
		t.Fatalf("preview settings = %+v", settings)
	}
	if settings.siteDescription != "Movies and shows." || settings.siteImageURL != "https://example.test/logo.png" {
		t.Fatalf("site card settings = %+v", settings)
	}
	if settings.cacheTTL != 120*time.Second {
		t.Fatalf("cache TTL = %v", settings.cacheTTL)
	}
	if settings.requestsPerSecond != 2.5 {
		t.Fatalf("rate = %v", settings.requestsPerSecond)
	}
}

func TestSettingsDefaultsAndClamping(t *testing.T) {
	settings := settingsFromEntries(nil)
	if settings.siteName != "Silo" || settings.language != "en-US" {
		t.Fatalf("defaults = %+v", settings)
	}
	if settings.siteDescription != "Self-hosted media server." || settings.siteImageURL != "" {
		t.Fatalf("site card defaults = %+v", settings)
	}
	if settings.cacheTTL != time.Hour || !settings.preferBackdrop || settings.requireLibraryItem {
		t.Fatalf("defaults = %+v", settings)
	}
	if settings.requestsPerSecond != 5 {
		t.Fatalf("default rate = %v", settings.requestsPerSecond)
	}

	clamped := settingsFromEntries([]*pluginv1.ConfigEntry{
		configEntry(t, entryPreviews, map[string]any{"cache_ttl_seconds": float64(1)}),
	})
	if clamped.cacheTTL != time.Minute {
		t.Fatalf("short TTL clamped to %v", clamped.cacheTTL)
	}
	clamped = settingsFromEntries([]*pluginv1.ConfigEntry{
		configEntry(t, entryPreviews, map[string]any{"cache_ttl_seconds": float64(99999999)}),
	})
	if clamped.cacheTTL != 7*24*time.Hour {
		t.Fatalf("long TTL clamped to %v", clamped.cacheTTL)
	}
}

func TestSettingsAcceptStringsFromTheForm(t *testing.T) {
	// A number control can arrive as a string on some hosts; neither the TTL
	// nor the rate limit may drop to zero because of it.
	settings := settingsFromEntries([]*pluginv1.ConfigEntry{
		configEntry(t, entryPreviews, map[string]any{
			"cache_ttl_seconds":       "300",
			"max_requests_per_second": "1.5",
		}),
	})
	if settings.cacheTTL != 5*time.Minute {
		t.Fatalf("cache TTL = %v", settings.cacheTTL)
	}
	if settings.requestsPerSecond != 1.5 {
		t.Fatalf("rate = %v", settings.requestsPerSecond)
	}
}

func configEntry(t *testing.T, key string, values map[string]any) *pluginv1.ConfigEntry {
	t.Helper()
	payload, err := structpb.NewStruct(values)
	if err != nil {
		t.Fatal(err)
	}
	return &pluginv1.ConfigEntry{Key: key, Value: payload}
}
