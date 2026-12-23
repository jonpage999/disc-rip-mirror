package page

import (
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"disc-rip/internal/discdb"
	"disc-rip/internal/job"
	"disc-rip/internal/tmdb"
)

// hashed gives the job a content hash, as its rip read it, and returns it.
func (s *scene) hashed() string {
	s.t.Helper()
	const h = "0A1B2C3D4E5F60718293A4B5C6D7E8F9"
	s.rewrite(func(r *job.Result) { r.Hash = h })
	return h
}

func (s *scene) rewrite(f func(*job.Result)) {
	s.t.Helper()
	res := mustLoad(s.t, s.dir)
	f(res)
	b, _ := json.Marshal(res)
	if err := os.WriteFile(filepath.Join(s.dir, "summary.json"), b, 0o644); err != nil {
		s.t.Fatal(err)
	}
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
	h := s.hashed()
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
		!reflect.DeepEqual(c.Titles[0], TitleChoice{Use: UseMovie, Matched: true}) {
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
	if len(problems) != 0 || len(files) != 1 || files[0].Name != "Un Film Français (2001) {tmdb-77}/Un Film Français (2001) {tmdb-77}.mkv" {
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
	h := s.hashed()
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
	s.rewrite(func(r *job.Result) { r.Hash, r.HashErr = "", "the disc's file list can't be read: 7z" })
	if body := s.page("/job/" + jobName); !strings.Contains(body, "TheDiscDB: no content hash for this disc (the disc") {
		t.Errorf("no hash:\n%s", body)
	}
}

// A series disc matched: each episode its number from the record, its
// name TMDB's - or the record's where TMDB has none - and the rest
// skipped; DVD-like titles with no source file pair by length and size.
func TestTheDiscDBSeries(t *testing.T) {
	s := newScene(t, aSeries)
	s.srv.TMDB = tmdbServer(t)
	h := s.hashed()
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
		if !reflect.DeepEqual(c.Titles[i], w) {
			t.Errorf("title %d: %+v, want %+v", i, c.Titles[i], w)
		}
	}
	if _, ok := c.Titles[4]; ok {
		t.Errorf("an unpaired title answered: %+v", c.Titles[4])
	}
}
