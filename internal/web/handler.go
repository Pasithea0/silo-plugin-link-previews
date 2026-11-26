// Package web serves the plugin's three HTTP routes.
package web

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	pluginv1 "github.com/Silo-Server/silo-plugin-sdk/pkg/pluginproto/silo/plugin/v1"

	"github.com/Pasithea0/silo-plugin-link-previews/internal/card"
	"github.com/Pasithea0/silo-plugin-link-previews/internal/previews"
)

// Route paths. The host matches these against the descriptor it was given, so
// the constants are the single place they are written down.
const (
	// PreviewPrefix is the public prefix: /p/<content id>.
	PreviewPrefix = "/p/"
	// PreviewRoute is the descriptor's path.
	PreviewRoute = "/p/*"
	// CardRoute is the member-only JSON route the picker page calls.
	CardRoute = "/api/card"
	// PickerRoute is the member-only page that builds share links.
	PickerRoute = "/"
	// AssetsRoute is the public prefix for the bundled preview artwork.
	AssetsRoute = "/assets/*"
	// SiteSlug is the slug that previews the server itself rather than an
	// item. An empty slug means the same thing.
	SiteSlug = "site"
	// SiteAssetPath is where the bundled logo is served.
	SiteAssetPath = "/assets/site.png"

	contentTypeHTML = "text/html; charset=utf-8"
	contentTypeJSON = "application/json; charset=utf-8"
	contentTypeText = "text/plain; charset=utf-8"
)

// BaseURLFunc reports the absolute URL prefix this plugin's routes are
// reachable at, or "" when the host has no public URL configured. Without it a
// preview page still works (chat clients resolve nothing from og:url) but the
// picker can only offer relative links.
type BaseURLFunc func(ctx context.Context) string

// Handler answers the plugin's routes.
type Handler struct {
	Service *previews.Service
	BaseURL BaseURLFunc
}

//go:embed picker.html
var pickerHTML []byte

//go:embed assets/site.png
var siteLogoPNG []byte

// Handle dispatches one proxied browser request.
func (h *Handler) Handle(ctx context.Context, req *pluginv1.HandleHTTPRequest) *pluginv1.HandleHTTPResponse {
	path := req.GetPath()
	method := strings.ToUpper(strings.TrimSpace(req.GetMethod()))
	if method != http.MethodGet && method != http.MethodHead {
		return textResponse(http.StatusMethodNotAllowed, "method not allowed", "no-store")
	}

	switch {
	case strings.HasPrefix(path, PreviewPrefix):
		return h.preview(ctx, strings.TrimPrefix(path, PreviewPrefix))
	case path == SiteAssetPath:
		return &pluginv1.HandleHTTPResponse{
			StatusCode: http.StatusOK,
			Headers:    headers("image/png", "public, max-age=86400"),
			Body:       siteLogoPNG,
		}
	case strings.HasPrefix(path, "/assets/"):
		return textResponse(http.StatusNotFound, "not found", "no-store")
	case path == CardRoute:
		return h.cardJSON(ctx, queryValue(req, "item"))
	case path == PickerRoute || path == "" || path == "/index.html":
		return htmlResponse(http.StatusOK, pickerHTML, "no-store")
	default:
		return textResponse(http.StatusNotFound, "not found", "no-store")
	}
}

// preview serves the public Open Graph page a chat client reads.
func (h *Handler) preview(ctx context.Context, slug string) *pluginv1.HandleHTTPResponse {
	// A trailing slash is a copy-paste artefact, not a different item.
	slug = strings.TrimSuffix(strings.TrimSpace(slug), "/")
	// Anything that is not an item falls back to the server's own card, so a
	// shared link to the home page or a library still previews as something.
	if slug == "" || slug == SiteSlug {
		c := h.Service.SiteCard(h.siteImageURL(ctx))
		cacheControl := "public, max-age=" + strconv.Itoa(int(h.Service.Config().CacheTTL.Seconds()))
		return htmlResponse(http.StatusOK, card.Render(c), cacheControl)
	}
	if !h.Service.Allow() {
		return textResponse(http.StatusTooManyRequests, "too many requests", "no-store")
	}
	c, err := h.Service.Resolve(ctx, slug)
	if err != nil {
		return h.errorResponse(err)
	}
	if base := h.baseURL(ctx); base != "" {
		c.CanonicalURL = base + "/p/" + slug
	}
	cacheControl := "public, max-age=" + strconv.Itoa(int(h.Service.Config().CacheTTL.Seconds()))
	return htmlResponse(http.StatusOK, card.Render(c), cacheControl)
}

// cardJSON answers the picker page with the same card the public route would
// render, so a member can check a link before sending it.
func (h *Handler) cardJSON(ctx context.Context, item string) *pluginv1.HandleHTTPResponse {
	c, err := h.Service.Resolve(ctx, item)
	if err != nil {
		return h.errorResponse(err)
	}
	// share_path is a path, not a URL: the picker composes the link on the host
	// the person pasted, which is the address they actually reach this server
	// at. It is often not server.public_url, so a URL built here would be the
	// wrong one to send.
	payload := map[string]any{
		"ok":          true,
		"title":       c.Title,
		"subtitle":    c.Subtitle,
		"description": card.Truncate(c.Description, 300),
		"image":       c.ImageURL,
		"item_path":   c.RedirectPath,
		"share_path":  "p/" + item,
		"site_name":   c.SiteName,
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return textResponse(http.StatusInternalServerError, "internal error", "no-store")
	}
	return jsonResponse(http.StatusOK, body)
}

// errorResponse maps a sentinel error to a status and a message that says
// what the caller can act on without saying anything about the library. A
// held item and an unheld one are indistinguishable here on purpose.
func (h *Handler) errorResponse(err error) *pluginv1.HandleHTTPResponse {
	switch {
	case errors.Is(err, previews.ErrInvalidID), errors.Is(err, previews.ErrNotFound),
		errors.Is(err, previews.ErrNotInLibrary):
		return textResponse(http.StatusNotFound, "no preview for this item", "no-store")
	case errors.Is(err, previews.ErrUnconfigured):
		return textResponse(http.StatusServiceUnavailable,
			"link previews are not configured on this server", "no-store")
	case errors.Is(err, previews.ErrBusy):
		return textResponse(http.StatusTooManyRequests, "too many requests", "no-store")
	default:
		return textResponse(http.StatusBadGateway, "preview unavailable", "no-store")
	}
}

// siteImageURL is where the bundled logo is reachable, which is the site
// card's default image. Without a public base URL the logo has no address a
// chat client could fetch, so the card is rendered without an image rather
// than with a broken one; an operator image override still applies.
func (h *Handler) siteImageURL(ctx context.Context) string {
	if base := h.baseURL(ctx); base != "" {
		return base + SiteAssetPath
	}
	return ""
}

func (h *Handler) baseURL(ctx context.Context) string {
	if h.BaseURL == nil {
		return ""
	}
	return strings.TrimRight(strings.TrimSpace(h.BaseURL(ctx)), "/")
}

func queryValue(req *pluginv1.HandleHTTPRequest, key string) string {
	query := req.GetQuery()
	if query == nil {
		return ""
	}
	if value := query.GetFields()[key]; value != nil {
		return strings.TrimSpace(value.GetStringValue())
	}
	return ""
}

func htmlResponse(status int, body []byte, cacheControl string) *pluginv1.HandleHTTPResponse {
	return &pluginv1.HandleHTTPResponse{
		StatusCode: int32(status),
		Headers:    headers(contentTypeHTML, cacheControl),
		Body:       body,
	}
}

func jsonResponse(status int, body []byte) *pluginv1.HandleHTTPResponse {
	return &pluginv1.HandleHTTPResponse{
		StatusCode: int32(status),
		Headers:    headers(contentTypeJSON, "no-store"),
		Body:       body,
	}
}

func textResponse(status int, body, cacheControl string) *pluginv1.HandleHTTPResponse {
	return &pluginv1.HandleHTTPResponse{
		StatusCode: int32(status),
		Headers:    headers(contentTypeText, cacheControl),
		Body:       []byte(body + "\n"),
	}
}

// headers builds only what the host relays: content-type, cache-control,
// etag, last-modified and location survive the proxy, anything else is
// dropped on its way back to the browser.
func headers(contentType, cacheControl string) map[string]string {
	out := map[string]string{"Content-Type": contentType}
	if cacheControl != "" {
		out["Cache-Control"] = cacheControl
	}
	return out
}
