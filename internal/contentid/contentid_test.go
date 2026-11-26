package contentid

import (
	"errors"
	"testing"
)

func TestParse(t *testing.T) {
	valid := []struct {
		raw      string
		want     ID
		seriesOK bool
	}{
		{
			raw:  "movie-tmdb-1340206",
			want: ID{Kind: KindMovie, Provider: ProviderTMDB, ProviderID: "1340206"},
		},
		{
			raw:  "movie-imdb-tt1160419",
			want: ID{Kind: KindMovie, Provider: ProviderIMDB, ProviderID: "tt1160419"},
		},
		{
			// The grammar admits any known provider for any kind; whether a
			// movie can be found through a TVDB id is the resolver's problem,
			// not the parser's.
			raw:  "movie-tvdb-296762",
			want: ID{Kind: KindMovie, Provider: ProviderTVDB, ProviderID: "296762"},
		},
		{
			raw:      "series-tvdb-296762",
			want:     ID{Kind: KindSeries, Provider: ProviderTVDB, ProviderID: "296762"},
			seriesOK: true,
		},
		{
			raw:      "season-tvdb-296762-1",
			want:     ID{Kind: KindSeason, Provider: ProviderTVDB, ProviderID: "296762", Season: 1},
			seriesOK: true,
		},
		{
			raw:      "season-tmdb-1399-0",
			want:     ID{Kind: KindSeason, Provider: ProviderTMDB, ProviderID: "1399", Season: 0},
			seriesOK: true,
		},
		{
			raw:      "episode-tvdb-296762-1-5",
			want:     ID{Kind: KindEpisode, Provider: ProviderTVDB, ProviderID: "296762", Season: 1, Episode: 5},
			seriesOK: true,
		},
		{
			raw:      "episode-tmdb-1399-2-0",
			want:     ID{Kind: KindEpisode, Provider: ProviderTMDB, ProviderID: "1399", Season: 2, Episode: 0},
			seriesOK: true,
		},
	}
	for _, tc := range valid {
		got, err := Parse(tc.raw)
		if err != nil {
			t.Fatalf("Parse(%q) returned %v", tc.raw, err)
		}
		want := tc.want
		want.Raw = tc.raw
		if got != want {
			t.Fatalf("Parse(%q) = %+v, want %+v", tc.raw, got, want)
		}
		if got.SeriesLevel() != tc.seriesOK {
			t.Fatalf("Parse(%q).SeriesLevel() = %v, want %v", tc.raw, got.SeriesLevel(), tc.seriesOK)
		}
	}

	invalid := []string{
		"",
		"  movie-tmdb-1",
		"movie-tmdb-1 ",
		"local-9f8e7d6c5b4a39281706f5e4d3c2b1a09f8e7d6c5b4a39281706f5e4d3c2b1a0",
		"movie-tmdb",
		"movie-tmdb-",
		"movie-tmdb-0",
		"movie-tmdb-0123",
		"movie-tmdb-12ab",
		"movie-tmdb-12345678901",
		"movie-imdb-tt",
		"movie-imdb-1160419",
		"movie-imdb-tt116041",
		"movie-imdb-tt1160419x",
		"episode-tmdb-1399-1",
		"episode-tmdb-1399-1-5-9",
		"episode-tmdb-1399-x-5",
		"episode-tmdb-1399--1",
		"season-tmdb-1399",
		"season-tmdb-1399-10000",
		"collection-tmdb-1399",
		"movie-tmdb-1399-extra",
		"MOVIE-tmdb-1399",
		"movie-TMDB-1399",
		"/item/movie-tmdb-1399",
		"movie-tmdb-1399.json",
		"movie-tmdb-１３９９",
	}
	for _, raw := range invalid {
		if _, err := Parse(raw); !errors.Is(err, ErrInvalid) {
			t.Fatalf("Parse(%q) error = %v, want ErrInvalid", raw, err)
		}
	}
}

func TestParseKeepsRaw(t *testing.T) {
	got, err := Parse("episode-tmdb-1399-1-5")
	if err != nil {
		t.Fatal(err)
	}
	if got.Raw != "episode-tmdb-1399-1-5" {
		t.Fatalf("Raw = %q", got.Raw)
	}
}
