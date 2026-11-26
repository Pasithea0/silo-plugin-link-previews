// Package card renders the Open Graph page a chat client reads.
//
// The page is intentionally tiny and self-contained: crawlers do not run
// JavaScript, and a preview must not depend on anything inside Silo. A person
// who opens the same URL is sent straight to the item, so a shared link works
// for both audiences.
package card

import (
	"bytes"
	"html/template"
	"strings"
)

// Card is one rendered preview.
type Card struct {
	// Title is the headline a chat client shows, e.g. "Dune: Part Two (2024)".
	Title string
	// Subtitle is an optional second line, e.g. `S2E5 · Severance`.
	Subtitle string
	// Description is the body text. It is truncated by the renderer.
	Description string
	// SiteName is what the client prints above the title.
	SiteName string
	// ImageURL is absolute; it points at the provider's CDN, never at this
	// server.
	ImageURL string
	// OGType is an Open Graph object type: video.movie or video.tv_show.
	OGType string
	// CanonicalURL is the absolute URL of this preview page, when the host
	// reports a public base URL.
	CanonicalURL string
	// RedirectPath is where a browser is sent: the item's page in Silo.
	RedirectPath string
	// Kind repeats the entity type for clients that do not read og:type.
	Kind string
}

// maxDescriptionRunes bounds the body text. Chat clients clamp it themselves,
// but a bounded value keeps the page small and makes the truncation point
// predictable rather than whatever the client decided.
const maxDescriptionRunes = 300

// Render produces the HTML page. Every field is escaped by html/template.
func Render(c Card) []byte {
	view := c
	view.Description = Truncate(c.Description, maxDescriptionRunes)
	if view.Description == "" {
		view.Description = view.Title
	}
	if view.SiteName == "" {
		view.SiteName = "Silo"
	}
	if view.OGType == "" {
		view.OGType = "website"
	}
	data := struct {
		Card
		TwitterCard string
		ImageAlt    string
	}{Card: view, TwitterCard: "summary", ImageAlt: view.Title}
	if view.ImageURL != "" {
		data.TwitterCard = "summary_large_image"
	}

	var buf bytes.Buffer
	if err := pageTemplate.Execute(&buf, data); err != nil {
		// The template is a constant with no runtime data dependency beyond
		// scalar fields, so this cannot fail in practice; an empty page is a
		// better answer than a panic inside a request.
		return nil
	}
	return buf.Bytes()
}

// Truncate shortens s to at most n runes on a word boundary, appending an
// ellipsis when it cut something. It counts runes so a multi-byte overview is
// not sliced mid-character.
func Truncate(s string, n int) string {
	s = strings.TrimSpace(strings.Join(strings.Fields(s), " "))
	if n <= 0 || s == "" {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= n {
		return s
	}
	cut := string(runes[:n])
	if idx := strings.LastIndex(cut, " "); idx > n/2 {
		cut = cut[:idx]
	}
	return strings.TrimRight(strings.TrimRight(cut, ",.;:"), " ") + "…"
}

var pageTemplate = template.Must(template.New("preview").Parse(`<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="robots" content="noindex, nofollow, noarchive">
<title>{{.Title}}</title>
<meta name="theme-color" content="#0b0d12">
<meta property="og:site_name" content="{{.SiteName}}">
<meta property="og:title" content="{{.Title}}">
<meta property="og:description" content="{{.Description}}">
<meta property="og:type" content="{{.OGType}}">
{{with .ImageURL}}<meta property="og:image" content="{{.}}">
<meta property="og:image:alt" content="{{$.ImageAlt}}">
{{end}}{{with .CanonicalURL}}<meta property="og:url" content="{{.}}">
{{end}}<meta name="twitter:card" content="{{.TwitterCard}}">
<meta name="twitter:title" content="{{.Title}}">
<meta name="twitter:description" content="{{.Description}}">
{{with .ImageURL}}<meta name="twitter:image" content="{{.}}">
{{end}}{{if .RedirectPath}}<script>location.replace({{.RedirectPath}})</script>
{{end}}</head>
<body>
<p><a href="{{.RedirectPath}}">{{.Title}}</a>{{with .Subtitle}} — {{.}}{{end}}</p>
</body>
</html>
`))
