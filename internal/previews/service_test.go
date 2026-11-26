package previews

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Pasithea0/silo-plugin-link-previews/internal/tmdb"
)

// fakeTMDB serves canned TMDB responses keyed by path and records the paths it
// answered, so a test can prove what the resolver did not ask for.
type fakeTMDB struct {
	routes map[string]string
	seen   []string
}

func newFakeTMDB(t *testing.T, routes map[string]string) (*tmdb.Client, *fakeTMDB) {
	t.Helper()
	fake := &fakeTMDB{routes: routes}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fake.seen = append(fake.seen, r.URL.Path)
		body, ok := fake.routes[r.URL.Path]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(server.Close)
	client := tmdb.New(tmdb.Credentials{APIKey: "test"},
		tmdb.WithBaseURL(server.URL), tmdb.WithHTTPClient(server.Client()))
	return client, fake
}

type fakePresence struct {
	present map[string]bool
	err     error
	calls   int
	lastID  string
}

func (f *fakePresence) Presence(_ context.Context, _ tmdb.MediaType, ids []string) (map[string]bool, error) {
	f.calls++
	if len(ids) > 0 {
		f.lastID = ids[0]
	}
	if f.err != nil {
		return nil, f.err
	}
	return f.present, nil
}

func movieRoutes() map[string]string {
	return map[string]string{
		"/movie/693134": `{"id":693134,"title":"Dune: Part Two","overview":"Paul Atreides unites with Chani.",
			"release_date":"2024-02-27","poster_path":"/p.jpg","backdrop_path":"/b.jpg","vote_average":8.2}`,
	}
}

func TestResolveMovie(t *testing.T) {
	client, _ := newFakeTMDB(t, movieRoutes())
	service := New(client, nil)

	c, err := service.Resolve(context.Background(), "movie-tmdb-693134")
	if err != nil {
		t.Fatal(err)
	}
	if c.Title != "Dune: Part Two (2024)" {
		t.Fatalf("title = %q", c.Title)
	}
	if c.OGType != "video.movie" || c.Kind != "movie" {
		t.Fatalf("card = %+v", c)
	}
	if c.RedirectPath != "/item/movie-tmdb-693134" {
		t.Fatalf("redirect = %q", c.RedirectPath)
	}
	if !strings.HasSuffix(c.ImageURL, "/w1280/b.jpg") {
		t.Fatalf("image = %q", c.ImageURL)
	}
	if c.SiteName != "Silo" {
		t.Fatalf("site name = %q", c.SiteName)
	}
}

func TestResolveWithoutPresenceNeverAsksTheHost(t *testing.T) {
	client, _ := newFakeTMDB(t, movieRoutes())
	presence := &fakePresence{present: map[string]bool{}}
	service := New(client, presence)

	// RequireLibraryItem is off by default: an item the server does not hold
	// still previews, which is what keeps the route from disclosing a library.
	if _, err := service.Resolve(context.Background(), "movie-tmdb-693134"); err != nil {
		t.Fatal(err)
	}
	if presence.calls != 0 {
		t.Fatalf("presence was consulted %d times", presence.calls)
	}
}

func TestRequireLibraryItem(t *testing.T) {
	client, _ := newFakeTMDB(t, movieRoutes())
	presence := &fakePresence{present: map[string]bool{"693134": true}}
	service := New(client, presence)
	service.Configure(Config{SiteName: "S", RequireLibraryItem: true, CacheTTL: time.Hour}, 5)

	if _, err := service.Resolve(context.Background(), "movie-tmdb-693134"); err != nil {
		t.Fatal(err)
	}
	if presence.calls != 1 || presence.lastID != "693134" {
		t.Fatalf("presence calls = %d, last id = %q", presence.calls, presence.lastID)
	}

	presence.present = map[string]bool{}
	if _, err := service.Resolve(context.Background(), "movie-tmdb-693134"); !errors.Is(err, ErrNotInLibrary) {
		t.Fatalf("error = %v, want ErrNotInLibrary", err)
	}

	presence.err = errors.New("host down")
	if _, err := service.Resolve(context.Background(), "movie-tmdb-693134"); !errors.Is(err, ErrUpstream) {
		t.Fatalf("error = %v, want ErrUpstream", err)
	}
}

func TestRequireLibraryItemWithoutHostConnection(t *testing.T) {
	client, _ := newFakeTMDB(t, movieRoutes())
	service := New(client, nil)
	service.Configure(Config{SiteName: "S", RequireLibraryItem: true, CacheTTL: time.Hour}, 5)
	if _, err := service.Resolve(context.Background(), "movie-tmdb-693134"); !errors.Is(err, ErrUnconfigured) {
		t.Fatalf("error = %v, want ErrUnconfigured", err)
	}
}

func TestResolveEpisode(t *testing.T) {
	client, _ := newFakeTMDB(t, map[string]string{
		"/tv/1399":                    `{"id":1399,"name":"Game of Thrones","first_air_date":"2011-04-17","backdrop_path":"/show.jpg"}`,
		"/tv/1399/season/2/episode/5": `{"name":"The Ghost of Harrenhal","overview":"Renly dies.","still_path":"/still.jpg"}`,
	})
	service := New(client, nil)

	c, err := service.Resolve(context.Background(), "episode-tmdb-1399-2-5")
	if err != nil {
		t.Fatal(err)
	}
	if c.Title != "Game of Thrones — S2E5 “The Ghost of Harrenhal”" {
		t.Fatalf("title = %q", c.Title)
	}
	if c.Subtitle != "Game of Thrones · S2E5" {
		t.Fatalf("subtitle = %q", c.Subtitle)
	}
	if !strings.HasSuffix(c.ImageURL, "/original/still.jpg") {
		t.Fatalf("image = %q", c.ImageURL)
	}
	if c.RedirectPath != "/item/episode-tmdb-1399-2-5" {
		t.Fatalf("redirect = %q", c.RedirectPath)
	}
}

func TestResolveSeasonAndSeries(t *testing.T) {
	client, _ := newFakeTMDB(t, map[string]string{
		"/tv/1399":          `{"id":1399,"name":"Game of Thrones","first_air_date":"2011-04-17","backdrop_path":"/show.jpg","overview":"Noble families."}`,
		"/tv/1399/season/2": `{"name":"Season 2","overview":"The war continues.","poster_path":"/s2.jpg"}`,
	})
	service := New(client, nil)

	series, err := service.Resolve(context.Background(), "series-tmdb-1399")
	if err != nil {
		t.Fatal(err)
	}
	if series.Title != "Game of Thrones (2011)" || series.OGType != "video.tv_show" {
		t.Fatalf("series card = %+v", series)
	}

	season, err := service.Resolve(context.Background(), "season-tmdb-1399-2")
	if err != nil {
		t.Fatal(err)
	}
	if season.Title != "Game of Thrones — Season 2" {
		t.Fatalf("season title = %q", season.Title)
	}
}

func TestResolveIMDbAndTVDBLookups(t *testing.T) {
	client, _ := newFakeTMDB(t, map[string]string{
		"/find/tt15239678": `{"movie_results":[{"id":693134}],"tv_results":[]}`,
		"/find/296762":     `{"movie_results":[],"tv_results":[{"id":1399}]}`,
		"/movie/693134":    `{"id":693134,"title":"Dune: Part Two","release_date":"2024-02-27"}`,
		"/tv/1399":         `{"id":1399,"name":"Game of Thrones","first_air_date":"2011-04-17"}`,
	})
	service := New(client, nil)

	if _, err := service.Resolve(context.Background(), "movie-imdb-tt15239678"); err != nil {
		t.Fatal(err)
	}
	if _, err := service.Resolve(context.Background(), "series-tvdb-296762"); err != nil {
		t.Fatal(err)
	}
}

func TestResolveErrors(t *testing.T) {
	client, _ := newFakeTMDB(t, movieRoutes())
	service := New(client, nil)

	if _, err := service.Resolve(context.Background(), "not-a-real-id"); !errors.Is(err, ErrInvalidID) {
		t.Fatalf("invalid id error = %v", err)
	}
	if _, err := service.Resolve(context.Background(), "movie-tmdb-999999"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing item error = %v", err)
	}

	unauthorized := tmdb.New(tmdb.Credentials{}, tmdb.WithBaseURL("http://127.0.0.1:1"))
	unconfigured := New(unauthorized, nil)
	if _, err := unconfigured.Resolve(context.Background(), "movie-tmdb-693134"); !errors.Is(err, ErrUnconfigured) {
		t.Fatalf("unconfigured error = %v", err)
	}
}

func TestDescriptionFallbacks(t *testing.T) {
	client, _ := newFakeTMDB(t, map[string]string{
		"/movie/1": `{"id":1,"title":"No Overview"}`,
		"/tv/2":    `{"id":2,"name":"No Overview Show"}`,
	})
	service := New(client, nil)
	service.Configure(Config{SiteName: "My Server", PreferBackdrop: true, CacheTTL: time.Hour}, 5)

	movie, err := service.Resolve(context.Background(), "movie-tmdb-1")
	if err != nil {
		t.Fatal(err)
	}
	if movie.Description != "A film in My Server's library." {
		t.Fatalf("movie description = %q", movie.Description)
	}
	series, err := service.Resolve(context.Background(), "series-tmdb-2")
	if err != nil {
		t.Fatal(err)
	}
	if series.Description != "A series in My Server's library." {
		t.Fatalf("series description = %q", series.Description)
	}
}

func TestPosterPreference(t *testing.T) {
	client, _ := newFakeTMDB(t, map[string]string{
		"/movie/1": `{"id":1,"title":"X","poster_path":"/p.jpg","backdrop_path":"/b.jpg"}`,
	})
	service := New(client, nil)
	service.Configure(Config{SiteName: "S", PreferBackdrop: false, CacheTTL: time.Hour}, 5)
	c, err := service.Resolve(context.Background(), "movie-tmdb-1")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(c.ImageURL, "/w780/p.jpg") {
		t.Fatalf("image = %q, want the poster", c.ImageURL)
	}
}

func TestAllowDrainsTheLimiter(t *testing.T) {
	client, _ := newFakeTMDB(t, nil)
	service := New(client, nil)
	service.Configure(Config{SiteName: "S", CacheTTL: time.Hour}, 1)

	if !service.Allow() {
		t.Fatal("the first request should be allowed")
	}
	if service.Allow() {
		t.Fatal("a burst of one should refuse the second request")
	}
}

func TestConfigureFallsBackOnBadValues(t *testing.T) {
	client, _ := newFakeTMDB(t, nil)
	service := New(client, nil)
	service.Configure(Config{}, 0)
	cfg := service.Config()
	if cfg.SiteName != "Silo" || cfg.CacheTTL <= 0 {
		t.Fatalf("config = %+v", cfg)
	}
}
