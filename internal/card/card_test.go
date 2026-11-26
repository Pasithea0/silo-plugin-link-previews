package card

import (
	"strings"
	"testing"
)

func TestRenderCarriesCrawlerTags(t *testing.T) {
	html := string(Render(Card{
		Title:        "Dune: Part Two (2024)",
		Description:  "Paul Atreides unites with the Fremen.",
		SiteName:     "My Server",
		ImageURL:     "https://image.tmdb.org/t/p/w1280/backdrop.jpg",
		OGType:       "video.movie",
		CanonicalURL: "https://silo.example/p/movie-tmdb-693134",
		RedirectPath: "/item/movie-tmdb-693134",
	}))

	wanted := []string{
		`<meta property="og:title" content="Dune: Part Two (2024)">`,
		`<meta property="og:type" content="video.movie">`,
		`<meta property="og:site_name" content="My Server">`,
		`<meta property="og:image" content="https://image.tmdb.org/t/p/w1280/backdrop.jpg">`,
		`<meta property="og:url" content="https://silo.example/p/movie-tmdb-693134">`,
		`<meta name="twitter:card" content="summary_large_image">`,
		`<meta name="twitter:image" content="https://image.tmdb.org/t/p/w1280/backdrop.jpg">`,
		`<title>Dune: Part Two (2024)</title>`,
		`<meta name="robots" content="noindex, nofollow, noarchive">`,
		`location.replace("/item/movie-tmdb-693134")`,
	}
	for _, want := range wanted {
		if !strings.Contains(html, want) {
			t.Fatalf("missing %s in:\n%s", want, html)
		}
	}
	// The preview page must not pull a script, a font or a stylesheet from
	// anywhere: a crawler is not going to run it, and a browser is leaving
	// immediately anyway.
	if strings.Contains(html, "<link") || strings.Contains(html, "src=") {
		t.Fatalf("page references an external resource:\n%s", html)
	}
}

func TestRenderEscapesEverythingFromTheProvider(t *testing.T) {
	html := string(Render(Card{
		Title:       `Bad "Title" <script>alert(1)</script>`,
		Description: `Ampersand & <b>bold</b>`,
		SiteName:    `Site "name"`,
		ImageURL:    `https://image.tmdb.org/t/p/w780/x.jpg" onload="alert(1)`,
	}))

	for _, dangerous := range []string{"<script>", "<b>bold</b>", `" onload="`} {
		if strings.Contains(html, dangerous) {
			t.Fatalf("unescaped %q in:\n%s", dangerous, html)
		}
	}
	if !strings.Contains(html, "&lt;script&gt;") {
		t.Fatalf("expected escaped script tag in:\n%s", html)
	}
}

func TestRenderWithoutImageUsesSummaryCard(t *testing.T) {
	html := string(Render(Card{Title: "Some Film"}))
	if strings.Contains(html, "og:image") {
		t.Fatalf("unexpected image tag:\n%s", html)
	}
	if !strings.Contains(html, `<meta name="twitter:card" content="summary">`) {
		t.Fatalf("expected a summary card:\n%s", html)
	}
}

func TestRenderFallsBackToTheTitleAsDescription(t *testing.T) {
	html := string(Render(Card{Title: "Some Film", Description: "   "}))
	if !strings.Contains(html, `<meta property="og:description" content="Some Film">`) {
		t.Fatalf("expected the title as description:\n%s", html)
	}
}

func TestRenderSkipsRedirectWhenThereIsNoItem(t *testing.T) {
	html := string(Render(Card{Title: "Some Film"}))
	if strings.Contains(html, "location.replace") {
		t.Fatalf("unexpected redirect:\n%s", html)
	}
}

func TestRenderDefaultsSiteName(t *testing.T) {
	html := string(Render(Card{Title: "Some Film"}))
	if !strings.Contains(html, `<meta property="og:site_name" content="Silo">`) {
		t.Fatalf("expected the default site name:\n%s", html)
	}
}

func TestRenderTruncatesLongOverviews(t *testing.T) {
	long := strings.Repeat("word ", 200)
	html := string(Render(Card{Title: "T", Description: long}))

	const marker = `<meta property="og:description" content="`
	start := strings.Index(html, marker)
	if start < 0 {
		t.Fatalf("no description tag in:\n%s", html)
	}
	rest := html[start+len(marker):]
	description := rest[:strings.Index(rest, `">`)]

	if words := strings.Count(description, "word"); words > 60 {
		t.Fatalf("description kept %d words, want it truncated", words)
	}
	if !strings.HasSuffix(description, "…") {
		t.Fatalf("expected an ellipsis, got %q", description)
	}
	if runes := len([]rune(description)); runes > 301 {
		t.Fatalf("description is %d runes, want at most 300 plus the ellipsis", runes)
	}
}

func TestTruncate(t *testing.T) {
	cases := []struct {
		in   string
		n    int
		want string
	}{
		{"", 10, ""},
		{"short", 10, "short"},
		{"  padded \n text ", 20, "padded text"},
		{"one two three four", 10, "one two…"},
		{"exactlyten", 10, "exactlyten"},
		{"éééééé", 3, "ééé…"},
		{"no boundary here at all", 5, "no bo…"},
	}
	for _, tc := range cases {
		if got := Truncate(tc.in, tc.n); got != tc.want {
			t.Fatalf("Truncate(%q, %d) = %q, want %q", tc.in, tc.n, got, tc.want)
		}
	}
}
