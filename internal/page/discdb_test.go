package page

import (
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"disc-rip/internal/discdb"
	"disc-rip/internal/job"
	"disc-rip/internal/tmdb"
)

// streams gives the job's backup a BDMV/STREAM of these sizes, and
// returns its content hash.
func (s *scene) streams(sizes ...int64) string {
	s.t.Helper()
	dir := filepath.Join(s.dir, "backup", "BDMV", "STREAM")
	os.MkdirAll(dir, 0o755)
	var files []discdb.File
	for i, n := range sizes {
		name := filepath.Join(dir, "0000"+string(rune('0'+i))+".m2ts")
		f, err := os.Create(name)
		if err != nil {
			s.t.Fatal(err)
		}
		f.Truncate(n)
		f.Close()
		files = append(files, discdb.File{Path: "BDMV/STREAM/" + filepath.Base(name), Size: n})
	}
	return discdb.ContentHash(files)
}

// withCopy gives the page a TheDiscDB copy holding these discs.
func (s *scene) withCopy(discs map[string][]discdb.Disc) string {
	s.t.Helper()
	dir := s.t.TempDir()
	idx := &discdb.Index{Version: discdb.IndexVersion, Built: time.Date(2026, 12, 20, 3, 0, 0, 0, time.UTC), Discs: discs}
	if err := idx.Save(filepath.Join(dir, discdb.IndexFile)); err != nil {
		s.t.Fatal(err)
	}
	s.srv.DiscDB = dir
	return dir
}

var aFilmRecord = discdb.Disc{Kind: discdb.Movie, Title: "Un Film Français", Year: 2001, TMDB: 77, Release: "Blu-ray (2005)",
	Disc: 1, Format: "Blu-ray", Locale: "fr-fr", Path: "data/movie/Un Film Français (2001)/blu-ray/disc01.json",
	Titles: []discdb.Title{
		{Source: "00800.mpls", Segments: "12,13", Type: "MainMovie", Name: "Un Film Français"},
		{Source: "00900.mpls", Segments: "40", Type: "Trailer", Name: "Bande-annonce"},
	}}

// The page without a copy, never fetched: said once, and everything else
// as it was.
func TestTheDiscDBNeverFetched(t *testing.T) {
	s := newScene(t, func(dir string) *job.Result { return aFilm(t, dir) })
	s.srv.DiscDB = filepath.Join(t.TempDir(), "thediscdb")
	body := s.page("/job/" + jobName)
	if !strings.Contains(body, "TheDiscDB: not fetched yet - the page goes without it") || strings.Contains(body, `action="/job/`+jobName+`/thediscdb"`) {
		t.Errorf("never fetched:\n%s", body)
	}
	s.post("/job/"+jobName+"/identify", url.Values{"kind": {"movie"}, "title": {"Un Film"}, "year": {"2001"}})
	if w := s.do("POST", "/job/"+jobName+"/thediscdb", url.Values{"path": {aFilmRecord.Path}}); w.Code != http.StatusConflict {
		t.Errorf("a match used with no copy: %d", w.Code)
	}
	// A page run without TheDiscDB at all says nothing of it.
	s.srv.DiscDB = ""
	if body := s.page("/job/" + jobName); strings.Contains(body, "TheDiscDB") {
		t.Errorf("a page without TheDiscDB mentions it:\n%s", body)
	}
}

// A disc in the copy: offered with a Use button; using it identifies the
// film and marks its titles matched, a mark kept while the operator keeps
// the answer; then it files as any other.
func TestTheDiscDBMatchUsed(t *testing.T) {
	s := newScene(t, func(dir string) *job.Result { return aFilm(t, dir) })
	h := s.streams(1000, 2000)
	s.withCopy(map[string][]discdb.Disc{h: {aFilmRecord}})
	body := s.page("/job/" + jobName)
	for _, want := range []string{
		"<b>TheDiscDB:</b> Un Film Français (2001), Blu-ray (2005), disc 1 (Blu-ray) - fr-fr",
		"1 of the ripped titles found in its record.",
		"TheDiscDB: MainMovie - Un Film Français",
		"TheDiscDB: Trailer - Bande-annonce",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("no %q in:\n%s", want, body)
		}
	}
	if strings.Contains(body, "not fetched") {
		t.Error("a good copy said to be missing")
	}
	s.post("/job/"+jobName+"/thediscdb", url.Values{"path": {aFilmRecord.Path}})
	c, _ := LoadChoices(s.dir)
	if c.Kind != tmdb.Movie || c.Title != "Un Film Français" || c.Year != 2001 || c.TMDB != 77 ||
		c.Titles[0] != (TitleChoice{Use: UseMovie, Matched: true}) {
		t.Fatalf("choices %+v", c)
	}
	if body := s.page("/job/" + jobName); !strings.Contains(body, "Use it as <b>matched</b>") {
		t.Errorf("no matched mark:\n%s", body)
	}
	s.post("/job/"+jobName+"/choose", url.Values{"use-0": {"movie"}})
	if c, _ := LoadChoices(s.dir); !c.Titles[0].Matched {
		t.Error("the mark went when the answer was kept")
	}
	files, problems := Plan(mustLoad(t, s.dir), c, s.lib)
	if len(problems) != 0 || len(files) != 1 || files[0].Name != "Un Film Français (2001)/Un Film Français (2001).mkv" {
		t.Errorf("plan %+v %v", files, problems)
	}
	s.post("/job/"+jobName+"/choose", url.Values{"use-0": {"skip"}})
	if c, _ := LoadChoices(s.dir); c.Titles[0].Matched {
		t.Error("the mark stayed on a changed answer")
	}
	// A record no longer in the copy is refused, not half-applied.
	if w := s.do("POST", "/job/"+jobName+"/thediscdb", url.Values{"path": {"data/movie/Other/disc01.json"}}); w.Code != http.StatusConflict {
		t.Errorf("a stale record: %d", w.Code)
	}
}

// A failed refresh: the warning is said, and the copy it kept still
// matches. A disc not in the copy says so, with its hash.
func TestTheDiscDBWarningAndNoMatch(t *testing.T) {
	s := newScene(t, func(dir string) *job.Result { return aFilm(t, dir) })
	h := s.streams(1000, 2000)
	dir := s.withCopy(map[string][]discdb.Disc{h: {aFilmRecord}})
	line := "TheDiscDB: the refresh at 2026-12-27T03:00:00Z (Sun) failed (fetching x: exit status 128) - the page uses the copy of 2026-12-20T03:00:00Z (Sun)"
	os.WriteFile(filepath.Join(dir, discdb.WarningFile), []byte(line+"\n"), 0o644)
	body := s.page("/job/" + jobName)
	if !strings.Contains(body, line) || !strings.Contains(body, "<b>TheDiscDB:</b> Un Film Français") {
		t.Errorf("warning and match:\n%s", body)
	}
	os.Remove(filepath.Join(dir, discdb.WarningFile))
	s.withCopy(map[string][]discdb.Disc{"0123": {aFilmRecord}})
	if body := s.page("/job/" + jobName); !strings.Contains(body, "TheDiscDB: not in its data (content hash "+h+")") {
		t.Errorf("no match:\n%s", body)
	}
	os.RemoveAll(filepath.Join(s.dir, "backup"))
	if body := s.page("/job/" + jobName); !strings.Contains(body, "TheDiscDB: no content hash for this disc") {
		t.Errorf("no backup:\n%s", body)
	}
}

// A series disc matched: each episode its number from the record, its
// name TMDB's - or the record's where TMDB has none - and the rest
// skipped; DVD-like titles with no source file pair by length and size.
func TestTheDiscDBSeries(t *testing.T) {
	s := newScene(t, aSeries)
	s.srv.TMDB = tmdbServer(t)
	h := s.streams(5)
	rec := discdb.Disc{Kind: discdb.Series, Title: "The Show", Year: 2020, TMDB: 5, Release: "Season 1", Disc: 1,
		Path: "data/series/The Show (2020)/season-1/disc01.json", Titles: []discdb.Title{
			{Seconds: 176 * 60, Type: "Extra", Name: "Play all"},
			{Seconds: 44*60 + 10, Type: "Episode", Name: "Pilot (disc)", Season: 1, Episode: 1},
			{Seconds: 43*60 + 50, Type: "Episode", Name: "Two (disc)", Season: 1, Episode: 2},
			{Seconds: 45 * 60, Type: "Episode", Name: "Nine (disc)", Season: 1, Episode: 9},
		}}
	s.withCopy(map[string][]discdb.Disc{h: {rec}})
	s.post("/job/"+jobName+"/thediscdb", url.Values{"path": {rec.Path}})
	c, _ := LoadChoices(s.dir)
	if c.Kind != tmdb.TV || c.OriginalLang != "en" {
		t.Fatalf("identity %+v", c)
	}
	want := map[int]TitleChoice{
		0: {Use: UseSkip, Matched: true},
		1: {Use: UseEpisode, Season: 1, First: 1, Name: "Pilot", Matched: true},
		2: {Use: UseEpisode, Season: 1, First: 2, Name: "Two", Matched: true},
		3: {Use: UseEpisode, Season: 1, First: 9, Name: "Nine (disc)", Matched: true},
	}
	for i, w := range want {
		if c.Titles[i] != w {
			t.Errorf("title %d: %+v, want %+v", i, c.Titles[i], w)
		}
	}
	if _, ok := c.Titles[4]; ok {
		t.Errorf("an unpaired title answered: %+v", c.Titles[4])
	}
}
