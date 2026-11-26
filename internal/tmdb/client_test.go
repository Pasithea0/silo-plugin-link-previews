package tmdb

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

// stub is a TMDB stand-in that records what the client asked for.
type stub struct {
	mu       sync.Mutex
	requests []*http.Request
	routes   map[string]string
	statuses map[string]int
	server   *httptest.Server
}

func newStub(t *testing.T, routes map[string]string) *stub {
	t.Helper()
	s := &stub{routes: routes, statuses: map[string]int{}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		s.requests = append(s.requests, r.Clone(context.Background()))
		s.mu.Unlock()

		key := r.URL.Path
		if status, ok := s.statuses[key]; ok {
			w.WriteHeader(status)
			_, _ = w.Write([]byte(`{"status_message":"stub"}`))
			return
		}
		body, ok := s.routes[key]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"status_message":"not found"}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)

	s.server = srv
	return s
}

// server is set by newStub after construction.
func (s *stub) clientOptions() []Option {
	return []Option{WithBaseURL(s.server.URL), WithHTTPClient(s.server.Client())}
}

func (s *stub) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.requests)
}

func (s *stub) last() *http.Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.requests) == 0 {
		return nil
	}
	return s.requests[len(s.requests)-1]
}

func TestMovieUsesReadTokenAndLanguage(t *testing.T) {
	stub := newStub(t, map[string]string{
		"/movie/550": `{"id":550,"title":"Fight Club","overview":"An insomniac office worker.",
			"release_date":"1999-10-15","poster_path":"/poster.jpg","backdrop_path":"/back.jpg",
			"vote_average":8.4,"runtime":139}`,
	})
	client := New(Credentials{ReadToken: "abc.def.ghi", MetadataLanguage: "de-DE"}, stub.clientOptions()...)

	item, err := client.Movie(context.Background(), 550)
	if err != nil {
		t.Fatal(err)
	}
	if item.Title != "Fight Club" || item.Year != 1999 || item.RuntimeMinutes != 139 {
		t.Fatalf("unexpected item: %+v", item)
	}
	if item.PosterURL != ImageBaseURL+"/w780/poster.jpg" {
		t.Fatalf("poster URL = %q", item.PosterURL)
	}
	if item.BackdropURL != ImageBaseURL+"/w1280/back.jpg" {
		t.Fatalf("backdrop URL = %q", item.BackdropURL)
	}

	req := stub.last()
	if got := req.Header.Get("Authorization"); got != "Bearer abc.def.ghi" {
		t.Fatalf("Authorization = %q", got)
	}
	if got := req.URL.Query().Get("language"); got != "de-DE" {
		t.Fatalf("language = %q", got)
	}
	if got := req.URL.Query().Get("api_key"); got != "" {
		t.Fatalf("api_key should be absent with a read token, got %q", got)
	}
}

func TestMovieUsesAPIKeyWhenNoToken(t *testing.T) {
	stub := newStub(t, map[string]string{
		"/movie/550": `{"id":550,"title":"Fight Club"}`,
	})
	client := New(Credentials{APIKey: "abc123"}, stub.clientOptions()...)
	if _, err := client.Movie(context.Background(), 550); err != nil {
		t.Fatal(err)
	}
	if got := stub.last().URL.Query().Get("api_key"); got != "abc123" {
		t.Fatalf("api_key = %q", got)
	}
	if got := stub.last().Header.Get("Authorization"); got != "" {
		t.Fatalf("Authorization = %q", got)
	}
	if got := stub.last().URL.Query().Get("language"); got != "en-US" {
		t.Fatalf("default language = %q", got)
	}
}

func TestProviderErrorsMap(t *testing.T) {
	stub := newStub(t, map[string]string{})
	stub.statuses["/movie/1"] = http.StatusNotFound
	stub.statuses["/movie/2"] = http.StatusUnauthorized
	stub.statuses["/movie/3"] = http.StatusInternalServerError
	client := New(Credentials{APIKey: "k"}, stub.clientOptions()...)

	if _, err := client.Movie(context.Background(), 1); !errors.Is(err, ErrNotFound) {
		t.Fatalf("404 mapped to %v", err)
	}
	if _, err := client.Movie(context.Background(), 2); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("401 mapped to %v", err)
	}
	if _, err := client.Movie(context.Background(), 3); err == nil || errors.Is(err, ErrNotFound) {
		t.Fatalf("500 mapped to %v", err)
	}
}

func TestUnconfiguredNeverCallsProvider(t *testing.T) {
	stub := newStub(t, map[string]string{"/movie/550": `{"id":550,"title":"x"}`})
	client := New(Credentials{}, stub.clientOptions()...)
	if _, err := client.Movie(context.Background(), 550); !errors.Is(err, ErrUnconfigured) {
		t.Fatalf("error = %v", err)
	}
	if stub.count() != 0 {
		t.Fatalf("provider was called %d times", stub.count())
	}
}

func TestFindTMDBID(t *testing.T) {
	stub := newStub(t, map[string]string{
		"/find/tt1160419": `{"movie_results":[{"id":438631}],"tv_results":[]}`,
		"/find/296762":    `{"movie_results":[],"tv_results":[{"id":1399}]}`,
	})
	client := New(Credentials{APIKey: "k"}, stub.clientOptions()...)

	id, err := client.FindTMDBID(context.Background(), "imdb", "tt1160419", Movie)
	if err != nil || id != 438631 {
		t.Fatalf("imdb lookup = %d, %v", id, err)
	}
	if got := stub.last().URL.Query().Get("external_source"); got != "imdb_id" {
		t.Fatalf("external_source = %q", got)
	}

	id, err = client.FindTMDBID(context.Background(), "tvdb", "296762", Series)
	if err != nil || id != 1399 {
		t.Fatalf("tvdb lookup = %d, %v", id, err)
	}

	// A TMDB ID is its own answer and costs no request.
	before := stub.count()
	id, err = client.FindTMDBID(context.Background(), "tmdb", "603", Movie)
	if err != nil || id != 603 {
		t.Fatalf("tmdb passthrough = %d, %v", id, err)
	}
	if stub.count() != before {
		t.Fatal("a tmdb id should not reach the provider")
	}
	if _, err := client.FindTMDBID(context.Background(), "tmdb", "0", Movie); !errors.Is(err, ErrNotFound) {
		t.Fatalf("zero id error = %v", err)
	}
}

func TestFindTMDBIDRespectsMediaNamespace(t *testing.T) {
	// IMDb ids can resolve to both a movie and a series; the content ID says
	// which namespace the caller means.
	stub := newStub(t, map[string]string{
		"/find/tt0903747": `{"movie_results":[],"tv_results":[{"id":1396}]}`,
	})
	client := New(Credentials{APIKey: "k"}, stub.clientOptions()...)
	if _, err := client.FindTMDBID(context.Background(), "imdb", "tt0903747", Movie); !errors.Is(err, ErrNotFound) {
		t.Fatalf("movie namespace error = %v", err)
	}
	id, err := client.FindTMDBID(context.Background(), "imdb", "tt0903747", Series)
	if err != nil || id != 1396 {
		t.Fatalf("series namespace = %d, %v", id, err)
	}
}

func TestSeasonAndEpisode(t *testing.T) {
	stub := newStub(t, map[string]string{
		"/tv/1399":                    `{"id":1399,"name":"Game of Thrones","first_air_date":"2011-04-17","backdrop_path":"/show.jpg"}`,
		"/tv/1399/season/2":           `{"name":"Season 2","overview":"The second.","air_date":"2012-04-01","poster_path":"/s2.jpg"}`,
		"/tv/1399/season/2/episode/5": `{"name":"The Ghost of Harrenhal","overview":"Renly.","air_date":"2012-04-29","still_path":"/still.jpg","vote_average":8.8}`,
	})
	client := New(Credentials{APIKey: "k"}, stub.clientOptions()...)

	season, err := client.Season(context.Background(), 1399, 2)
	if err != nil {
		t.Fatal(err)
	}
	if season.ShowTitle != "Game of Thrones" || season.SeasonNumber != 2 || season.BackdropURL == "" {
		t.Fatalf("season = %+v", season)
	}

	episode, err := client.Episode(context.Background(), 1399, 2, 5)
	if err != nil {
		t.Fatal(err)
	}
	if episode.ShowTitle != "Game of Thrones" || episode.SeasonNumber != 2 || episode.EpisodeNumber != 5 {
		t.Fatalf("episode = %+v", episode)
	}
	if episode.StillURL != ImageBaseURL+"/original/still.jpg" {
		t.Fatalf("still URL = %q", episode.StillURL)
	}
}

func TestCacheServesRepeatedLookups(t *testing.T) {
	stub := newStub(t, map[string]string{
		"/movie/550": `{"id":550,"title":"Fight Club"}`,
	})
	client := New(Credentials{APIKey: "k"}, stub.clientOptions()...)
	for i := 0; i < 3; i++ {
		if _, err := client.Movie(context.Background(), 550); err != nil {
			t.Fatal(err)
		}
	}
	if stub.count() != 1 {
		t.Fatalf("provider called %d times, want 1", stub.count())
	}
}

func TestCacheHonoursTTL(t *testing.T) {
	stub := newStub(t, map[string]string{
		"/movie/550": `{"id":550,"title":"Fight Club"}`,
	})
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	options := append(stub.clientOptions(), WithClock(clock), WithCacheTTL(time.Minute))
	client := New(Credentials{APIKey: "k"}, options...)

	if _, err := client.Movie(context.Background(), 550); err != nil {
		t.Fatal(err)
	}
	if _, err := client.Movie(context.Background(), 550); err != nil {
		t.Fatal(err)
	}
	if stub.count() != 1 {
		t.Fatalf("provider called %d times inside the TTL", stub.count())
	}
	now = now.Add(2 * time.Minute)
	if _, err := client.Movie(context.Background(), 550); err != nil {
		t.Fatal(err)
	}
	if stub.count() != 2 {
		t.Fatalf("provider called %d times after the TTL, want 2", stub.count())
	}
}

func TestChangingCredentialsDropsTheCache(t *testing.T) {
	stub := newStub(t, map[string]string{
		"/movie/550": `{"id":550,"title":"Fight Club"}`,
	})
	client := New(Credentials{APIKey: "k", MetadataLanguage: "en-US"}, stub.clientOptions()...)
	if _, err := client.Movie(context.Background(), 550); err != nil {
		t.Fatal(err)
	}
	// A different language must not be answered from an English cache entry.
	client.SetCredentials(Credentials{APIKey: "k", MetadataLanguage: "fr-FR"})
	if _, err := client.Movie(context.Background(), 550); err != nil {
		t.Fatal(err)
	}
	if stub.count() != 2 {
		t.Fatalf("provider called %d times, want 2", stub.count())
	}
	if got := stub.last().URL.Query().Get("language"); got != "fr-FR" {
		t.Fatalf("language = %q", got)
	}
}

func TestCheck(t *testing.T) {
	stub := newStub(t, map[string]string{"/configuration": `{"images":{"secure_base_url":"https://image.tmdb.org/t/p/"}}`})
	client := New(Credentials{}, stub.clientOptions()...)
	if err := client.Check(context.Background()); !errors.Is(err, ErrUnconfigured) {
		t.Fatalf("error = %v", err)
	}
	client.SetCredentials(Credentials{ReadToken: "token"})
	if err := client.Check(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestWideImageFallsBackToPoster(t *testing.T) {
	if got := (Item{PosterURL: "p"}).WideImage(); got != "p" {
		t.Fatalf("poster fallback = %q", got)
	}
	if got := (Item{PosterURL: "p", BackdropURL: "b"}).WideImage(); got != "b" {
		t.Fatalf("backdrop preference = %q", got)
	}
	if got := (Item{}).WideImage(); got != "" {
		t.Fatalf("empty item = %q", got)
	}
}

func TestTrimsTrailingSlashFromBaseURL(t *testing.T) {
	client := New(Credentials{APIKey: "k"}, WithBaseURL("https://example.test/3/"))
	if client.baseURL != "https://example.test/3" {
		t.Fatalf("baseURL = %q", client.baseURL)
	}
}

func TestDecodeToleratesOddYears(t *testing.T) {
	stub := newStub(t, map[string]string{
		"/movie/1": `{"id":1,"title":"No Date","release_date":""}`,
		"/movie/2": `{"id":2,"title":"Bad Date","release_date":"unknown"}`,
	})
	client := New(Credentials{APIKey: "k"}, stub.clientOptions()...)
	for _, id := range []int{1, 2} {
		item, err := client.Movie(context.Background(), id)
		if err != nil {
			t.Fatal(err)
		}
		if item.Year != 0 {
			t.Fatalf("item %d year = %d", id, item.Year)
		}
	}
}
