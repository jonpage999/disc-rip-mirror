// Package tmdb reads what the page needs from The Movie Database: a search
// for a film or a series, a film's or series' title, year and original
// language, and a season's episodes. It uses TMDB's API read access token,
// sent as a bearer header so it never sits in a URL or a log line.
package tmdb

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

// Client is TMDB's API. Base is https://api.themoviedb.org/3 unless a test
// points it elsewhere.
type Client struct {
	Token string
	Base  string
	HTTP  *http.Client
}

// New is a client for the real API.
func New(token string) *Client {
	return &Client{Token: token, Base: "https://api.themoviedb.org/3", HTTP: &http.Client{Timeout: 15 * time.Second}}
}

// Kinds.
const (
	Movie = "movie"
	TV    = "tv"
)

// Result is one search hit, a film or a series.
type Result struct {
	ID           int    `json:"id"`
	Kind         string `json:"kind"`
	Title        string `json:"title"`
	Year         int    `json:"year"`
	OriginalLang string `json:"original_language"`
	Overview     string `json:"overview"`
}

// Episode is one episode of a season.
type Episode struct {
	Number  int    `json:"episode_number"`
	Name    string `json:"name"`
	Runtime int    `json:"runtime"` // minutes, 0 when TMDB has none
}

func (c *Client) get(ctx context.Context, path string, q url.Values, into any) error {
	u := c.Base + path
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	req.Header.Set("Accept", "application/json")
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return fmt.Errorf("TMDB: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("TMDB answered %s for %s", resp.Status, path)
	}
	return json.NewDecoder(resp.Body).Decode(into)
}

// year is the year of a TMDB date, 0 for none.
func year(date string) int {
	if len(date) < 4 {
		return 0
	}
	y, _ := strconv.Atoi(date[:4])
	return y
}

type hit struct {
	ID           int    `json:"id"`
	Title        string `json:"title"`
	Name         string `json:"name"`
	ReleaseDate  string `json:"release_date"`
	FirstAirDate string `json:"first_air_date"`
	OriginalLang string `json:"original_language"`
	Overview     string `json:"overview"`
}

func (h hit) result(kind string) Result {
	r := Result{ID: h.ID, Kind: kind, OriginalLang: h.OriginalLang, Overview: h.Overview}
	if kind == Movie {
		r.Title, r.Year = h.Title, year(h.ReleaseDate)
	} else {
		r.Title, r.Year = h.Name, year(h.FirstAirDate)
	}
	return r
}

// Search finds films (kind Movie) or series (kind TV) by name.
func (c *Client) Search(ctx context.Context, kind, query string) ([]Result, error) {
	if kind != Movie && kind != TV {
		return nil, fmt.Errorf("a search is for %q or %q, not %q", Movie, TV, kind)
	}
	var page struct {
		Results []hit `json:"results"`
	}
	if err := c.get(ctx, "/search/"+kind, url.Values{"query": {query}, "include_adult": {"false"}}, &page); err != nil {
		return nil, err
	}
	out := make([]Result, 0, len(page.Results))
	for _, h := range page.Results {
		out = append(out, h.result(kind))
	}
	return out, nil
}

// Details is one film or series by its TMDB id.
func (c *Client) Details(ctx context.Context, kind string, id int) (Result, error) {
	if kind != Movie && kind != TV {
		return Result{}, fmt.Errorf("details are for %q or %q, not %q", Movie, TV, kind)
	}
	var h hit
	if err := c.get(ctx, fmt.Sprintf("/%s/%d", kind, id), nil, &h); err != nil {
		return Result{}, err
	}
	return h.result(kind), nil
}

// Season is a series' season's episodes, in order.
func (c *Client) Season(ctx context.Context, id, season int) ([]Episode, error) {
	var s struct {
		Episodes []Episode `json:"episodes"`
	}
	if err := c.get(ctx, fmt.Sprintf("/tv/%d/season/%d", id, season), nil, &s); err != nil {
		return nil, err
	}
	return s.Episodes, nil
}
