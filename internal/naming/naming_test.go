package naming

import "testing"

func TestClean(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		// From the library: a colon as " - ".
		{"101 Dalmatians II: Patch's London Adventure", "101 Dalmatians II - Patch's London Adventure"},
		{"Battlestar Galactica: The Miniseries", "Battlestar Galactica - The Miniseries"},
		{"Star Wars: Episode IV - A New Hope", "Star Wars - Episode IV - A New Hope"},
		{"Mission: Impossible", "Mission - Impossible"},
		{"Title : Spaced", "Title - Spaced"},
		{"Title:", "Title"},
		// Windows' forbidden characters dropped.
		{`What If...?`, "What If"},
		{`AC/DC: Live`, "ACDC - Live"},
		{`"Quoted" <x> a|b * c\d`, "Quoted x ab cd"},
		// Kept as the title has it.
		{"Amélie", "Amélie"},
		{"Bill & Ted's Excellent Adventure", "Bill & Ted's Excellent Adventure"},
		// A trailing dot or space removed.
		{"Monsters, Inc.", "Monsters, Inc"},
		{"  spaced  out  ", "spaced out"},
		{"tab\there", "tabhere"},
		{"???", ""},
	} {
		if got := Clean(c.in); got != c.want {
			t.Errorf("Clean(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestMovie(t *testing.T) {
	got, err := Movie("101 Dalmatians", 1961, 0)
	if err != nil || got != "101 Dalmatians (1961)/101 Dalmatians (1961).mkv" {
		t.Errorf("%q %v", got, err)
	}
	for _, bad := range []struct {
		title string
		year  int
	}{{"", 2000}, {"???", 2000}, {"Film", 0}} {
		if _, err := Movie(bad.title, bad.year, 0); err == nil {
			t.Errorf("Movie(%q, %d) accepted", bad.title, bad.year)
		}
	}
}

// The id on a film's folder and file; on a show's folder and never its
// episodes' files.
func TestTheTMDBID(t *testing.T) {
	if got, err := Movie("Titanic", 1997, 597); err != nil || got != "Titanic (1997) {tmdb-597}/Titanic (1997) {tmdb-597}.mkv" {
		t.Errorf("%q %v", got, err)
	}
	e := Episode{Show: "NCIS", Year: 2003, TMDB: 4614, Season: 1, First: 4, Title: "The Immortals"}
	if got, err := e.Path(); err != nil || got != "NCIS (2003) {tmdb-4614}/Season 01/NCIS (2003) - S01E04 - The Immortals.mkv" {
		t.Errorf("%q %v", got, err)
	}
}

func TestEpisode(t *testing.T) {
	for _, c := range []struct {
		e    Episode
		want string
	}{
		{Episode{"Battlestar Galactica", 2003, 0, 1, 1, 2, "Battlestar Galactica: The Miniseries"},
			"Battlestar Galactica (2003)/Season 01/Battlestar Galactica (2003) - S01E01-E02 - Battlestar Galactica - The Miniseries.mkv"},
		{Episode{"Battlestar Galactica", 2003, 0, 0, 4, 5, "Razor"},
			"Battlestar Galactica (2003)/Season 00/Battlestar Galactica (2003) - S00E04-E05 - Razor.mkv"},
		{Episode{"NCIS", 2003, 0, 3, 7, 0, "Probie"}, "NCIS (2003)/Season 03/NCIS (2003) - S03E07 - Probie.mkv"},
		{Episode{"NCIS", 2003, 0, 3, 7, 7, ""}, "NCIS (2003)/Season 03/NCIS (2003) - S03E07.mkv"},
		{Episode{"Show", 2010, 0, 12, 105, 0, "x"}, "Show (2010)/Season 12/Show (2010) - S12E105 - x.mkv"},
	} {
		got, err := c.e.Path()
		if err != nil || got != c.want {
			t.Errorf("%+v:\n got %q %v\nwant %q", c.e, got, err, c.want)
		}
	}
	for _, bad := range []Episode{{Show: "", Year: 2003, Season: 1, First: 1}, {Show: "S", Year: 2003, Season: 1, First: 0},
		{Show: "S", Year: 2003, Season: -1, First: 1}, {Show: "S", Year: 2003, Season: 1, First: 3, Last: 2}, {Show: "S", Season: 1, First: 1}} {
		if _, err := bad.Path(); err == nil {
			t.Errorf("%+v accepted", bad)
		}
	}
}
