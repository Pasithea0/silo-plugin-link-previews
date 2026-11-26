package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/structpb"

	pluginv1 "github.com/Silo-Server/silo-plugin-sdk/pkg/pluginproto/silo/plugin/v1"

	"github.com/Pasithea0/silo-plugin-link-previews/internal/previews"
	"github.com/Pasithea0/silo-plugin-link-previews/internal/tmdb"
)

const testBase = "https://silo.example/api/v2/plugin-content/plugins/3"

func newHandler(t *testing.T, base string) *Handler {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, ok := map[string]string{
			"/movie/693134": `{"id":693134,"title":"Dune: Part Two","overview":"Paul Atreides unites with Chani.",
				"release_date":"2024-02-27","poster_path":"/p.jpg","backdrop_path":"/b.jpg"}`,
		}[r.URL.Path]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(server.Close)

	client := tmdb.New(tmdb.Credentials{APIKey: "k"},
		tmdb.WithBaseURL(server.URL), tmdb.WithHTTPClient(server.Client()))
	service := previews.New(client, nil)
	service.Configure(previews.Config{SiteName: "Silo", PreferBackdrop: true, CacheTTL: time.Hour}, 50)

	return &Handler{
		Service: service,
		BaseURL: func(context.Context) string { return base },
	}
}

func request(t *testing.T, h *Handler, method, path string, query map[string]string) *pluginv1.HandleHTTPResponse {
	t.Helper()
	req := &pluginv1.HandleHTTPRequest{Method: method, Path: path}
	if len(query) > 0 {
		fields := make(map[string]any, len(query))
		for key, value := range query {
			fields[key] = value
		}
		payload, err := structpb.NewStruct(fields)
		if err != nil {
			t.Fatal(err)
		}
		req.Query = payload
	}
	return h.Handle(context.Background(), req)
}

func TestPreviewPage(t *testing.T) {
	h := newHandler(t, testBase)
	resp := request(t, h, http.MethodGet, "/p/movie-tmdb-693134", nil)

	if resp.GetStatusCode() != http.StatusOK {
		t.Fatalf("status = %d, body = %s", resp.GetStatusCode(), resp.GetBody())
	}
	if got := resp.GetHeaders()["Content-Type"]; got != contentTypeHTML {
		t.Fatalf("content type = %q", got)
	}
	if got := resp.GetHeaders()["Cache-Control"]; got != "public, max-age=3600" {
		t.Fatalf("cache-control = %q", got)
	}
	body := string(resp.GetBody())
	for _, want := range []string{
		`<meta property="og:title" content="Dune: Part Two (2024)">`,
		`<meta property="og:image" content="https://image.tmdb.org/t/p/w1280/b.jpg">`,
		`<meta property="og:url" content="` + testBase + `/p/movie-tmdb-693134">`,
		`location.replace("/item/movie-tmdb-693134")`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("missing %q in:\n%s", want, body)
		}
	}
}

func TestPreviewPageOmitsCanonicalURLWithoutAPublicBase(t *testing.T) {
	h := newHandler(t, "")
	resp := request(t, h, http.MethodGet, "/p/movie-tmdb-693134", nil)
	if strings.Contains(string(resp.GetBody()), "og:url") {
		t.Fatalf("unexpected og:url without a public base:\n%s", resp.GetBody())
	}
}

func TestPreviewPageToleratesTrailingSlash(t *testing.T) {
	h := newHandler(t, testBase)
	resp := request(t, h, http.MethodGet, "/p/movie-tmdb-693134/", nil)
	if resp.GetStatusCode() != http.StatusOK {
		t.Fatalf("status = %d", resp.GetStatusCode())
	}
}

func TestPreviewPageFailures(t *testing.T) {
	h := newHandler(t, testBase)

	cases := []struct {
		name   string
		path   string
		status int32
	}{
		{"malformed id", "/p/hello", http.StatusNotFound},
		{"unknown item", "/p/movie-tmdb-999999", http.StatusNotFound},
		{"directory", "/p/", http.StatusNotFound},
	}
	for _, tc := range cases {
		resp := request(t, h, http.MethodGet, tc.path, nil)
		if resp.GetStatusCode() != tc.status {
			t.Fatalf("%s: status = %d, want %d", tc.name, resp.GetStatusCode(), tc.status)
		}
		if got := resp.GetHeaders()["Cache-Control"]; got != "no-store" {
			t.Fatalf("%s: a failure must not be cached, cache-control = %q", tc.name, got)
		}
		// The answer must be identical for an item that exists and one that
		// does not, so a scanner learns nothing from it.
		if body := string(resp.GetBody()); !strings.Contains(body, "no preview for this item") {
			t.Fatalf("%s: unexpected body %q", tc.name, body)
		}
	}
}

func TestPreviewPageUnconfigured(t *testing.T) {
	client := tmdb.New(tmdb.Credentials{})
	service := previews.New(client, nil)
	h := &Handler{Service: service}

	resp := request(t, h, http.MethodGet, "/p/movie-tmdb-693134", nil)
	if resp.GetStatusCode() != http.StatusServiceUnavailable {
		t.Fatalf("status = %d", resp.GetStatusCode())
	}
	if !strings.Contains(string(resp.GetBody()), "not configured") {
		t.Fatalf("body = %q", resp.GetBody())
	}
}

func TestCardJSON(t *testing.T) {
	h := newHandler(t, testBase)
	resp := request(t, h, http.MethodGet, "/api/card", map[string]string{"item": "movie-tmdb-693134"})
	if resp.GetStatusCode() != http.StatusOK {
		t.Fatalf("status = %d, body = %s", resp.GetStatusCode(), resp.GetBody())
	}
	if got := resp.GetHeaders()["Content-Type"]; got != contentTypeJSON {
		t.Fatalf("content type = %q", got)
	}

	var payload map[string]any
	if err := json.Unmarshal(resp.GetBody(), &payload); err != nil {
		t.Fatal(err)
	}
	if payload["title"] != "Dune: Part Two (2024)" {
		t.Fatalf("title = %v", payload["title"])
	}
	if payload["share_url"] != testBase+"/p/movie-tmdb-693134" {
		t.Fatalf("share_url = %v", payload["share_url"])
	}
	if payload["share_path"] != "p/movie-tmdb-693134" {
		t.Fatalf("share_path = %v", payload["share_path"])
	}
	if payload["item_path"] != "/item/movie-tmdb-693134" {
		t.Fatalf("item_path = %v", payload["item_path"])
	}
}

func TestCardJSONWithoutAPublicBaseStillGivesAPath(t *testing.T) {
	h := newHandler(t, "")
	resp := request(t, h, http.MethodGet, "/api/card", map[string]string{"item": "movie-tmdb-693134"})
	var payload map[string]any
	if err := json.Unmarshal(resp.GetBody(), &payload); err != nil {
		t.Fatal(err)
	}
	if _, present := payload["share_url"]; present {
		t.Fatal("share_url should be absent without a public base")
	}
	if payload["share_path"] != "p/movie-tmdb-693134" {
		t.Fatalf("share_path = %v", payload["share_path"])
	}
}

func TestPickerPage(t *testing.T) {
	h := newHandler(t, testBase)
	resp := request(t, h, http.MethodGet, "/", nil)
	if resp.GetStatusCode() != http.StatusOK {
		t.Fatalf("status = %d", resp.GetStatusCode())
	}
	body := string(resp.GetBody())
	if !strings.Contains(body, "Link previews") || !strings.Contains(body, "api/card") {
		t.Fatalf("unexpected picker page:\n%s", body)
	}
	// The plugin page is a full-page navigation outside the app shell, so it
	// needs its own way back into Silo.
	if !strings.Contains(body, `<a href="/">`) {
		t.Fatalf("the picker page has no way back to Silo:\n%s", body)
	}
	if got := resp.GetHeaders()["Cache-Control"]; got != "no-store" {
		t.Fatalf("cache-control = %q", got)
	}
}

func TestUnknownPathAndMethod(t *testing.T) {
	h := newHandler(t, testBase)
	if resp := request(t, h, http.MethodGet, "/nope", nil); resp.GetStatusCode() != http.StatusNotFound {
		t.Fatalf("status = %d", resp.GetStatusCode())
	}
	if resp := request(t, h, http.MethodPost, "/p/movie-tmdb-693134", nil); resp.GetStatusCode() != http.StatusMethodNotAllowed {
		t.Fatalf("status = %d", resp.GetStatusCode())
	}
}

func TestPreviewRouteIsRateLimited(t *testing.T) {
	h := newHandler(t, testBase)
	h.Service.Configure(previews.Config{SiteName: "Silo", PreferBackdrop: true, CacheTTL: time.Hour}, 1)

	first := request(t, h, http.MethodGet, "/p/movie-tmdb-693134", nil)
	if first.GetStatusCode() != http.StatusOK {
		t.Fatalf("first status = %d", first.GetStatusCode())
	}
	second := request(t, h, http.MethodGet, "/p/movie-tmdb-693134", nil)
	if second.GetStatusCode() != http.StatusTooManyRequests {
		t.Fatalf("second status = %d", second.GetStatusCode())
	}
	// The member-facing routes share no budget with the public one.
	if resp := request(t, h, http.MethodGet, "/api/card", map[string]string{"item": "movie-tmdb-693134"}); resp.GetStatusCode() != http.StatusOK {
		t.Fatalf("card status = %d", resp.GetStatusCode())
	}
}
