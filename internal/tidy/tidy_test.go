package tidy

import (
	"strings"
	"testing"
	"testing/fstest"
)

func tree(paths ...string) fstest.MapFS {
	m := fstest.MapFS{}
	for _, p := range paths {
		m[p] = &fstest.MapFile{}
	}
	return m
}

func has(t *testing.T, r *Report, renames [][2]string, checks []string) {
	t.Helper()
	if len(r.Renames) != len(renames) {
		t.Errorf("renames %+v, want %d", r.Renames, len(renames))
	}
	for i, w := range renames {
		if i < len(r.Renames) && (r.Renames[i].From != w[0] || r.Renames[i].To != w[1]) {
			t.Errorf("rename %d: %s -> %s, want %s -> %s", i, r.Renames[i].From, r.Renames[i].To, w[0], w[1])
		}
	}
	if len(r.Checks) != len(checks) {
		t.Errorf("checks %q, want %d", r.Checks, len(checks))
	}
	for i, w := range checks {
		if i < len(r.Checks) && !strings.Contains(r.Checks[i], w) {
			t.Errorf("check %d %q, want %q", i, r.Checks[i], w)
		}
	}
}

// The listings' own shapes (2026-12-22): a colon written " -" or
// dropped, a file named apart from its folder, a folder with no year.
func TestMovies(t *testing.T) {
	r, err := Movies(tree(
		"Alien (1979)/Alien (1979).mkv",
		"Alien (1979)/Alien (1979).nfo",
		"Star Wars: A New Hope (1977)/Star Wars A New Hope.mkv",
		"Star Wars: A New Hope (1977)/Star Wars A New Hope.en.srt",
		"Star Wars: A New Hope (1977)/poster.jpg",
		"Amélie (2001)/amelie.1080p.mkv",
		"Two Cuts (1999)/Two Cuts (1999).mkv",
		"Two Cuts (1999)/Two Cuts (1999) - Director's Cut.mkv",
		"No Year/No Year.mkv",
		"loose.mkv",
		".hidden/x.mkv",
	))
	if err != nil {
		t.Fatal(err)
	}
	has(t, r, [][2]string{
		{"Amélie (2001)/amelie.1080p.mkv", "Amélie (2001)/Amélie (2001).mkv"},
		{"Star Wars: A New Hope (1977)", "Star Wars - A New Hope (1977)"},
		{"Star Wars - A New Hope (1977)/Star Wars A New Hope.mkv", "Star Wars - A New Hope (1977)/Star Wars - A New Hope (1977).mkv"},
		{"Star Wars - A New Hope (1977)/Star Wars A New Hope.en.srt", "Star Wars - A New Hope (1977)/Star Wars - A New Hope (1977).en.srt"},
	}, []string{"loose.mkv: a film not in a folder", "No Year/: no (year)", "Two Cuts (1999)/: 2 videos"})
	if txt := r.Text("Movies"); !strings.HasPrefix(txt, "Movies: 4 rename(s), 3 to check by hand - nothing has been changed") {
		t.Errorf("%s", txt)
	}
}

func TestTV(t *testing.T) {
	r, err := TV(tree(
		"Good (2010)/Season 01/Good (2010) - S01E01 - Pilot.mkv",
		"Battlestar Galactica (2003)/Season 1/Battlestar Galactica - S01E01 - 33.mkv",
		"Battlestar Galactica (2003)/Season 1/Battlestar Galactica - S01E01 - 33.en.srt",
		"Battlestar Galactica (2003)/Season 1/bsg.s01e02e03.Water.mkv",
		"Battlestar Galactica (2003)/Specials/BSG S00E01 Razor.mkv",
		"Battlestar Galactica (2003)/Season 1/S02E01 wrong.mkv",
		"Battlestar Galactica (2003)/Season 1/no code.mkv",
		"Battlestar Galactica (2003)/Extras/x.mkv",
		"Show: Part (2020)/Series 2/Show Part - S02E05 - What? Now.mkv",
		"Yearless/Season 01/x S01E01.mkv",
	))
	if err != nil {
		t.Fatal(err)
	}
	bsg := "Battlestar Galactica (2003)"
	has(t, r, [][2]string{
		{bsg + "/Season 1", bsg + "/Season 01"},
		{bsg + "/Season 01/Battlestar Galactica - S01E01 - 33.mkv", bsg + "/Season 01/" + bsg + " - S01E01 - 33.mkv"},
		{bsg + "/Season 01/Battlestar Galactica - S01E01 - 33.en.srt", bsg + "/Season 01/" + bsg + " - S01E01 - 33.en.srt"},
		{bsg + "/Season 01/bsg.s01e02e03.Water.mkv", bsg + "/Season 01/" + bsg + " - S01E02-E03 - Water.mkv"},
		{bsg + "/Specials", bsg + "/Season 00"},
		{bsg + "/Season 00/BSG S00E01 Razor.mkv", bsg + "/Season 00/" + bsg + " - S00E01 - Razor.mkv"},
		{"Show: Part (2020)", "Show - Part (2020)"},
		{"Show - Part (2020)/Series 2", "Show - Part (2020)/Season 02"},
		{"Show - Part (2020)/Season 02/Show Part - S02E05 - What? Now.mkv", "Show - Part (2020)/Season 02/Show - Part (2020) - S02E05 - What Now.mkv"},
	}, []string{
		bsg + "/Extras/: not a season folder",
		"S02E01 wrong.mkv: season 2's episode in the Season 01 folder",
		"no code.mkv: no SxxEyy",
		"Yearless/: no (year)",
	})
}

// A TMDB id stays: on a film's folder and file, on a show's folder alone.
func TestIDsAreKept(t *testing.T) {
	r, err := Movies(tree(
		"Titanic (1997) {tmdb-597}/Titanic (1997) {tmdb-597}.mkv",
		"Heat (1995) [tmdbid-949]/Heat (1995).mkv",
		"Odd (1990) [imdbid-tt1]/Odd (1990).mkv",
	))
	if err != nil {
		t.Fatal(err)
	}
	has(t, r, [][2]string{
		{"Heat (1995) [tmdbid-949]", "Heat (1995) {tmdb-949}"},
		{"Heat (1995) {tmdb-949}/Heat (1995).mkv", "Heat (1995) {tmdb-949}/Heat (1995) {tmdb-949}.mkv"},
	}, []string{"Odd (1990) [imdbid-tt1]/: no (year)"})
	r, err = TV(tree("NCIS (2003) {tmdb-4614}/Season 01/NCIS (2003) - S01E04 - The Immortals.mkv"))
	if err != nil {
		t.Fatal(err)
	}
	has(t, r, nil, nil)
}
