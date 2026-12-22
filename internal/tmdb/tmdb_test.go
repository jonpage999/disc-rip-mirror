package tmdb

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func server(t *testing.T) *Client {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok" {
			http.Error(w, "no", http.StatusUnauthorized)
			return
		}
		if r.URL.Query().Get("api_key") != "" {
			t.Errorf("the token went into the URL: %s", r.URL)
		}
		switch r.URL.Path {
		case "/search/movie":
			if r.URL.Query().Get("query") != "Amélie" {
				t.Errorf("query = %q", r.URL.Query().Get("query"))
			}
			w.Write([]byte(`{"results":[{"id":194,"title":"Amélie","release_date":"2001-04-25","original_language":"fr"},{"id":7,"title":"Undated"}]}`))
		case "/search/tv":
			w.Write([]byte(`{"results":[{"id":1399,"name":"Game of Thrones","first_air_date":"2011-04-17","original_language":"en"}]}`))
		case "/tv/1399":
			w.Write([]byte(`{"id":1399,"name":"Game of Thrones","first_air_date":"2011-04-17","original_language":"en"}`))
		case "/tv/1399/season/1":
			w.Write([]byte(`{"episodes":[{"episode_number":1,"name":"Winter Is Coming","runtime":62},{"episode_number":2,"name":"The Kingsroad","runtime":56}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(s.Close)
	c := New("tok")
	c.Base = s.URL
	return c
}

func TestSearchAndDetails(t *testing.T) {
	c := server(t)
	ctx := context.Background()
	got, err := c.Search(ctx, Movie, "Amélie")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0] != (Result{ID: 194, Kind: Movie, Title: "Amélie", Year: 2001, OriginalLang: "fr"}) || got[1].Year != 0 {
		t.Errorf("movie search: %+v", got)
	}
	tv, err := c.Search(ctx, TV, "Game of Thrones")
	if err != nil || len(tv) != 1 || tv[0].Title != "Game of Thrones" || tv[0].Year != 2011 || tv[0].Kind != TV {
		t.Errorf("tv search: %+v %v", tv, err)
	}
	d, err := c.Details(ctx, TV, 1399)
	if err != nil || d.Year != 2011 || d.OriginalLang != "en" {
		t.Errorf("details: %+v %v", d, err)
	}
	eps, err := c.Season(ctx, 1399, 1)
	if err != nil || len(eps) != 2 || eps[1] != (Episode{Number: 2, Name: "The Kingsroad", Runtime: 56}) {
		t.Errorf("season: %+v %v", eps, err)
	}
}

func TestErrors(t *testing.T) {
	c := server(t)
	ctx := context.Background()
	if _, err := c.Search(ctx, "book", "x"); err == nil {
		t.Error("a search for a book was accepted")
	}
	if _, err := c.Details(ctx, Movie, 99); err == nil || !strings.Contains(err.Error(), "404") {
		t.Errorf("a missing film: %v", err)
	}
	c.Token = "wrong"
	if _, err := c.Search(ctx, TV, "x"); err == nil || !strings.Contains(err.Error(), "401") {
		t.Errorf("a wrong token: %v", err)
	}
}
