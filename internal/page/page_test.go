package page

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"disc-rip/internal/job"
	"disc-rip/internal/makemkv"
	"disc-rip/internal/run"
	"disc-rip/internal/tmdb"
	"disc-rip/internal/tracks"
)

const jobName = "20261222-153000-A_FRENCH_FILM"

// scene is a work area holding one ripped job, two empty libraries and
// the page over them, with every command faked.
type scene struct {
	t    *testing.T
	work string
	lib  Libraries
	dir  string
	fake *run.Fake
	srv  *Server
	h    http.Handler
}

// aFilm is the French film's disc as MakeMKV read it, its film ripped
// with the first track as the default (the disc set none) and its
// trailer skipped.
func aFilm(t *testing.T, dir string) *job.Result {
	f, err := os.Open("../makemkv/testdata/film-bluray.txt")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	d, err := makemkv.Parse(f)
	if err != nil {
		t.Fatal(err)
	}
	plan := tracks.Choose(d.Titles[0], tracks.NoHint)
	file := filepath.Join(dir, "titles", "title00.mkv")
	return &job.Result{Dir: dir, Disc: d, Titles: []job.Title{
		{Index: 0, Duration: d.Titles[0].Duration, Status: "ripped", File: file, Plan: &plan},
		{Index: 1, Duration: d.Titles[1].Duration, Status: "skipped: shorter than 2m0s"},
	}}
}

// aSeries is a series disc: a "play all" title, four episodes and an
// extra.
func aSeries(dir string) *job.Result {
	lengths := []time.Duration{176 * time.Minute, 44*time.Minute + 10*time.Second, 43*time.Minute + 50*time.Second,
		45 * time.Minute, 44 * time.Minute, 12 * time.Minute}
	d := &makemkv.Disc{Type: "Blu-ray disc", Volume: "SHOW_S1_D1"}
	res := &job.Result{Dir: dir, Disc: d}
	for i, l := range lengths {
		d.Titles = append(d.Titles, makemkv.Title{Index: i, Duration: l, Segments: []string{string(rune('a' + i))}})
		res.Titles = append(res.Titles, job.Title{Index: i, Duration: l, Status: "ripped",
			File: filepath.Join(dir, "titles", "title0"+string(rune('0'+i))+".mkv")})
	}
	return res
}

func newScene(t *testing.T, res func(dir string) *job.Result) *scene {
	s := &scene{t: t, work: t.TempDir()}
	root := t.TempDir()
	s.lib = Libraries{Movies: filepath.Join(root, "Movies"), TV: filepath.Join(root, "TV Shows")}
	s.dir = filepath.Join(s.work, jobName)
	r := res(s.dir)
	for _, d := range []string{"backup/BDMV", "titles"} {
		os.MkdirAll(filepath.Join(s.dir, d), 0o755)
	}
	for _, tt := range r.Titles {
		if tt.File != "" {
			os.WriteFile(tt.File, []byte("film "+tt.File), 0o644)
		}
	}
	b, _ := json.Marshal(r)
	os.WriteFile(filepath.Join(s.dir, "summary.json"), b, 0o644)
	s.fake = &run.Fake{On: s.on}
	s.srv = &Server{Work: s.work, Lib: s.lib, Runner: s.fake, Password: "pw",
		Now: func() time.Time { return time.Date(2026, 12, 22, 18, 0, 0, 0, time.UTC) }}
	s.h = s.srv.Handler()
	return s
}

// on fakes ffmpeg: it writes the file named last.
func (s *scene) on(line string) ([]byte, error, bool) {
	if strings.HasPrefix(line, "ffmpeg ") {
		f := strings.Fields(line)
		os.WriteFile(f[len(f)-1], []byte("picture"), 0o644)
		return nil, nil, true
	}
	return nil, nil, false
}

func (s *scene) do(method, path string, form url.Values, hdr ...string) *httptest.ResponseRecorder {
	s.t.Helper()
	var body *strings.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	} else {
		body = strings.NewReader("")
	}
	req := httptest.NewRequest(method, path, body)
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	req.SetBasicAuth("", "pw")
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	w := httptest.NewRecorder()
	s.h.ServeHTTP(w, req)
	return w
}

func (s *scene) page(path string) string {
	s.t.Helper()
	w := s.do("GET", path, nil)
	if w.Code != http.StatusOK {
		s.t.Fatalf("GET %s: %d %s", path, w.Code, w.Body)
	}
	return w.Body.String()
}

func (s *scene) post(path string, form url.Values) *httptest.ResponseRecorder {
	s.t.Helper()
	w := s.do("POST", path, form)
	if w.Code != http.StatusSeeOther {
		s.t.Fatalf("POST %s: %d %s", path, w.Code, w.Body)
	}
	return w
}

func TestThePasswordAndOtherSitesForms(t *testing.T) {
	s := newScene(t, func(d string) *job.Result { return aFilm(t, d) })
	for _, pw := range []string{"", "wrong"} {
		req := httptest.NewRequest("GET", "/", nil)
		if pw != "" {
			req.SetBasicAuth("x", pw)
		}
		w := httptest.NewRecorder()
		s.h.ServeHTTP(w, req)
		if w.Code != http.StatusUnauthorized || w.Header().Get("WWW-Authenticate") == "" {
			t.Errorf("password %q: %d", pw, w.Code)
		}
	}
	form := url.Values{"kind": {"movie"}, "title": {"X"}, "year": {"2001"}}
	if w := s.do("POST", "/job/"+jobName+"/identify", form, "Sec-Fetch-Site", "cross-site"); w.Code != http.StatusForbidden {
		t.Errorf("a cross-site form: %d", w.Code)
	}
	if w := s.do("POST", "/job/"+jobName+"/identify", form, "Origin", "https://evil.example"); w.Code != http.StatusForbidden {
		t.Errorf("another origin: %d", w.Code)
	}
	if _, err := os.Stat(choicesPath(s.dir)); err == nil {
		t.Error("a refused form saved choices")
	}
	// The router cleans "/job/.." to "/" by a redirect: never a job.
	if w := s.do("GET", "/job/..", nil); w.Code == http.StatusOK {
		t.Errorf("GET /job/..: %d", w.Code)
	}
	for _, p := range []string{"/job/.hidden", "/job/nope", "/job/" + jobName + "/frame/0/9", "/job/" + jobName + "/clip/1"} {
		if w := s.do("GET", p, nil); w.Code != http.StatusNotFound {
			t.Errorf("GET %s: %d", p, w.Code)
		}
	}
}

// A film from the disc to the library: identified by hand, the longest
// title suggested as the film, saved, reviewed and filed; the backup and
// rips gone, the record kept, and filing twice refused.
func TestAFilmFiled(t *testing.T) {
	s := newScene(t, func(d string) *job.Result { return aFilm(t, d) })
	if body := s.page("/"); !strings.Contains(body, "A_FRENCH_FILM") || !strings.Contains(body, "waiting for a choice") {
		t.Errorf("index:\n%s", body)
	}
	if body := s.page("/job/" + jobName); !strings.Contains(body, "WARNING:</b> not identified yet") || strings.Contains(body, "data-series") {
		t.Errorf("unidentified:\n%s", body)
	}
	s.post("/job/"+jobName+"/identify", url.Values{"kind": {"movie"}, "title": {"Un Film: Français"}, "year": {"2001"}})
	body := s.page("/job/" + jobName)
	if !strings.Contains(body, "Un Film: Français (2001)") || !strings.Contains(body, `value="movie" checked`) || !strings.Contains(body, "<b>suggested</b>") {
		t.Errorf("suggestion:\n%s", body)
	}
	if !strings.Contains(body, "the default audio: the first track [default]") || !strings.Contains(body, "/job/"+jobName+"/frame/0/5") {
		t.Errorf("plan or frames:\n%s", body)
	}
	s.post("/job/"+jobName+"/choose", url.Values{"use-0": {"movie"}, "next": {"review"}})
	c, _ := LoadChoices(s.dir)
	if c.Titles[0] != (TitleChoice{Use: UseMovie}) {
		t.Errorf("saved %+v", c.Titles[0])
	}
	review := s.page("/job/" + jobName + "/review")
	if !strings.Contains(review, "Un Film - Français (2001)/Un Film - Français (2001).mkv") || !strings.Contains(review, "File them") {
		t.Errorf("review:\n%s", review)
	}
	s.post("/job/"+jobName+"/file", url.Values{})
	s.srv.Wait()
	to := filepath.Join(s.lib.Movies, "Un Film - Français (2001)", "Un Film - Français (2001).mkv")
	if b, err := os.ReadFile(to); err != nil || !strings.HasPrefix(string(b), "film ") {
		t.Fatalf("filed file: %v %q", err, b)
	}
	for _, gone := range []string{"backup", "titles"} {
		if _, err := os.Stat(filepath.Join(s.dir, gone)); err == nil {
			t.Errorf("%s is left", gone)
		}
	}
	f := LoadFiled(s.dir)
	if f == nil || len(f.Files) != 1 || f.Files[0].To != to {
		t.Errorf("record %+v", f)
	}
	if body := s.page("/job/" + jobName + "/review"); !strings.Contains(body, "ok:</b> filed 2026-12-22T18:00:00Z") {
		t.Errorf("filed review:\n%s", body)
	}
	if body := s.page("/"); !strings.Contains(body, "<td>filed</td>") {
		t.Errorf("index after:\n%s", body)
	}
	if w := s.do("POST", "/job/"+jobName+"/file", url.Values{}); w.Code != http.StatusConflict {
		t.Errorf("filed twice: %d", w.Code)
	}
}

// What stops filing, each said: nothing identified, a name the library
// has, two titles as the film, two titles to one episode, nothing chosen.
func TestPlanProblems(t *testing.T) {
	s := newScene(t, aSeries)
	res, _ := job.Load(s.dir)
	if _, p := Plan(res, &Choices{}, s.lib); len(p) != 1 || !strings.Contains(p[0], "isn't identified") {
		t.Errorf("unidentified: %q", p)
	}
	c := &Choices{Kind: tmdb.TV, Title: "Show", Year: 2020, Titles: map[int]TitleChoice{}}
	if _, p := Plan(res, c, s.lib); len(p) != 1 || !strings.Contains(p[0], "no title is marked") {
		t.Errorf("nothing chosen: %q", p)
	}
	c.Titles[1] = TitleChoice{Use: UseEpisode, Season: 1, First: 1}
	c.Titles[2] = TitleChoice{Use: UseEpisode, Season: 1, First: 1}
	c.Titles[3] = TitleChoice{Use: UseMovie}
	c.Titles[4] = TitleChoice{Use: UseEpisode, Season: 1, First: 3, Last: 4, Name: "Three: Four"}
	existing := filepath.Join(s.lib.TV, "Show (2020)", "Season 01", "Show (2020) - S01E03-E04 - Three - Four.mkv")
	os.MkdirAll(filepath.Dir(existing), 0o755)
	os.WriteFile(existing, nil, 0o644)
	files, p := Plan(res, c, s.lib)
	want := []string{"titles 1 and 2 would both be", `title 3: it is marked "movie" on a series disc`, "title 4: TV Shows already has"}
	if len(p) != len(want) || len(files) != 1 || files[0].Index != 1 {
		t.Fatalf("files %+v problems %q", files, p)
	}
	for i, w := range want {
		if !strings.Contains(p[i], w) {
			t.Errorf("problem %d %q, want %q", i, p[i], w)
		}
	}
	f := &Choices{Kind: tmdb.Movie, Title: "F", Year: 2001, Titles: map[int]TitleChoice{1: {Use: UseMovie}, 2: {Use: UseMovie}}}
	if _, p := Plan(res, f, s.lib); len(p) == 0 || !strings.Contains(p[len(p)-1], "2 titles are marked as the film") {
		t.Errorf("two films: %q", p)
	}
	// The review page says them and offers no button.
	f.Save(s.dir)
	if body := s.page("/job/" + jobName + "/review"); !strings.Contains(body, "FAIL:</b> 2 titles are marked as the film") || strings.Contains(body, "File them") {
		t.Errorf("review:\n%s", body)
	}
	if w := s.do("POST", "/job/"+jobName+"/file", url.Values{}); w.Code != http.StatusSeeOther {
		t.Errorf("file with problems: %d", w.Code)
	}
	s.srv.Wait()
	if LoadFiled(s.dir) != nil {
		t.Error("filed with problems")
	}
}

func tmdbServer(t *testing.T) *tmdb.Client {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/search/tv":
			w.Write([]byte(`{"results":[{"id":5,"name":"The Show","first_air_date":"2020-01-02","original_language":"en"}]}`))
		case "/tv/5":
			w.Write([]byte(`{"id":5,"name":"The Show","first_air_date":"2020-01-02","original_language":"en"}`))
		case "/tv/5/season/1":
			w.Write([]byte(`{"episodes":[{"episode_number":1,"name":"Pilot"},{"episode_number":2,"name":"Two"},{"episode_number":3,"name":"Three"},{"episode_number":4,"name":"Four"},{"episode_number":5,"name":"Five"}]}`))
		case "/tv/5/season/2":
			w.Write([]byte(`{"episodes":[{"episode_number":1,"name":"Back"}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(ts.Close)
	c := tmdb.New("tok")
	c.Base = ts.URL
	return c
}

// A series found on TMDB: the four episode-length titles suggested as
// episodes 1-4 with TMDB's names, the "play all" title and the extra
// skipped; an episode the operator numbers in another season takes that
// season's name.
func TestASeriesFromTMDB(t *testing.T) {
	s := newScene(t, aSeries)
	s.srv.TMDB = tmdbServer(t)
	if body := s.page("/job/" + jobName + "?find=The+Show&kind=tv"); !strings.Contains(body, "The Show</b> (2020)") {
		t.Errorf("search:\n%s", body)
	}
	s.post("/job/"+jobName+"/identify", url.Values{"kind": {"tv"}, "tmdb": {"5"}})
	s.page("/job/" + jobName)
	body := s.page("/job/" + jobName)
	if !strings.Contains(body, "data-series") || !strings.Contains(body, `<script src="/static/order.js" defer>`) {
		t.Errorf("no dragging on a series:\n%s", body)
	}
	if js := s.page("/static/order.js"); !strings.Contains(js, "function renumber()") {
		t.Errorf("order.js: %.80s", js)
	}
	c, _ := LoadChoices(s.dir)
	c.Suggest(mustLoad(t, s.dir))
	want := map[int]TitleChoice{
		0: {Use: UseSkip, Suggested: true},
		1: {Use: UseEpisode, Season: 1, First: 1, Name: "Pilot", Suggested: true},
		2: {Use: UseEpisode, Season: 1, First: 2, Name: "Two", Suggested: true},
		3: {Use: UseEpisode, Season: 1, First: 3, Name: "Three", Suggested: true},
		4: {Use: UseEpisode, Season: 1, First: 4, Name: "Four", Suggested: true},
		5: {Use: UseSkip, Suggested: true},
	}
	for i, w := range want {
		if c.Titles[i] != w {
			t.Errorf("title %d: %+v, want %+v", i, c.Titles[i], w)
		}
	}
	if c.OriginalLang != "en" || c.Year != 2020 {
		t.Errorf("identity %+v", c)
	}
	s.post("/job/"+jobName+"/choose", url.Values{"use-1": {"episode"}, "season-1": {"2"}, "first-1": {"1"},
		"use-2": {"episode"}, "season-2": {"1"}, "first-2": {"2"}, "last-2": {"3"}, "use-0": {"skip"}})
	c, _ = LoadChoices(s.dir)
	if c.Titles[1].Name != "Back" || c.Titles[2].Name != "Two & Three" || c.Titles[2].Last != 3 {
		t.Errorf("names %+v %+v", c.Titles[1], c.Titles[2])
	}
	// Titles 3 and 4 kept their suggestion, now numbered after the
	// operator's last.
	c.Suggest(mustLoad(t, s.dir))
	if c.Titles[3].First != 4 || c.Titles[4].First != 5 || c.Titles[4].Name != "Five" {
		t.Errorf("renumbered %+v %+v", c.Titles[3], c.Titles[4])
	}
}

func mustLoad(t *testing.T, dir string) *job.Result {
	res, err := job.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

// A decoy is flagged; a film whose default audio was only the first
// track, once its original language is known to be another track's, is
// flagged and offered a second rip, and the review refuses to file it.
func TestFlagsAndRerip(t *testing.T) {
	s := newScene(t, aSeries)
	res := mustLoad(t, s.dir)
	res.Disc.Titles[2].Duration = res.Disc.Titles[1].Duration
	res.Disc.Titles[2].Segments = []string{"b2", "b1"}
	fl := Flags(res, &Choices{})
	if len(fl[1]) != 1 || !strings.Contains(fl[1][0], "the same length as title 2") || len(fl[2]) != 1 || len(fl[3]) != 0 {
		t.Errorf("decoys %v", fl)
	}

	f := newScene(t, func(d string) *job.Result { return aFilm(t, d) })
	fres := mustLoad(t, f.dir)
	if NeedsRerip(fres, 0, "") || NeedsRerip(fres, 0, "fr") || NeedsRerip(fres, 1, "en") {
		t.Error("a second rip offered where it changes nothing")
	}
	if !NeedsRerip(fres, 0, "en") {
		t.Fatal("no second rip offered for an English film whose first track is French")
	}
	f.post("/job/"+jobName+"/identify", url.Values{"kind": {"movie"}, "title": {"F"}, "year": {"2001"}, "original_language": {"en"}})
	body := f.page("/job/" + jobName)
	if !strings.Contains(body, "the film&#39;s original language (en) has another track") || !strings.Contains(body, "Rip title 0 again") {
		t.Errorf("job page:\n%s", body)
	}
	f.post("/job/"+jobName+"/choose", url.Values{"use-0": {"movie"}})
	if body := f.page("/job/" + jobName + "/review"); !strings.Contains(body, "rip it again on the disc&#39;s page first") || strings.Contains(body, "File them") {
		t.Errorf("review:\n%s", body)
	}
	// The second rip runs MakeMKV on the backup; the fake refuses it,
	// which the page says, the first file kept.
	f.post("/job/"+jobName+"/rerip/0", url.Values{})
	f.srv.Wait()
	if st := f.srv.stateOf(jobName); !strings.Contains(st.Err, "ripping title 0 again") {
		t.Errorf("state %+v", st)
	}
	if !strings.Contains(strings.Join(f.fake.Calls, "\n"), "makemkvcon -r --cache=16 mkv file:"+filepath.Join(f.dir, "backup")+" 0 ") {
		t.Errorf("calls %q", f.fake.Calls)
	}
	if body := f.page("/job/" + jobName); !strings.Contains(body, "FAIL:</b> ripping title 0 again") {
		t.Errorf("job page after:\n%s", body)
	}
}

// Stills and the clip are made once each, by ffmpeg, and served.
func TestPreviews(t *testing.T) {
	s := newScene(t, func(d string) *job.Result { return aFilm(t, d) })
	for i := 0; i < 2; i++ {
		if body := s.page("/job/" + jobName + "/frame/0/2"); body != "picture" {
			t.Errorf("frame %q", body)
		}
		if body := s.page("/job/" + jobName + "/clip/0"); body != "picture" {
			t.Errorf("clip %q", body)
		}
	}
	if len(s.fake.Calls) != 2 {
		t.Fatalf("calls %q", s.fake.Calls)
	}
	// The third of six stills sits at 3/7 of 1:52:07; the clip a third in.
	if !strings.Contains(s.fake.Calls[0], "-ss 2883.000 ") || !strings.Contains(s.fake.Calls[1], "-ss 2242.333 ") ||
		!strings.Contains(s.fake.Calls[1], "-c:v libx264") {
		t.Errorf("calls %q", s.fake.Calls)
	}
	if _, err := os.Stat(filepath.Join(s.dir, "previews", "title00.mp4")); err != nil {
		t.Error(err)
	}
}

// A copy across mounts (the container's libraries and work area are
// separate binds) lands whole, never over a file already there.
func TestCopyFile(t *testing.T) {
	d := t.TempDir()
	from, to := filepath.Join(d, "a"), filepath.Join(d, "b")
	os.WriteFile(from, []byte("film"), 0o644)
	if err := copyFile(from, to); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(to); string(b) != "film" {
		t.Errorf("%q", b)
	}
	if err := copyFile(from, to); err == nil {
		t.Error("copied over a file")
	}
	if err := move(from, to); err == nil {
		t.Error("moved over a file")
	}
}

// A stop cuts a filing short (the account's systemd gives it 60 seconds):
// the next start removes the half-made copy, and the next filing skips
// the title already moved and files the rest.
func TestAFilingCutShortGoesOn(t *testing.T) {
	s := newScene(t, aSeries)
	res := mustLoad(t, s.dir)
	c := &Choices{Kind: tmdb.TV, Title: "Show", Year: 2020, Titles: map[int]TitleChoice{
		1: {Use: UseEpisode, Season: 1, First: 1}, 2: {Use: UseEpisode, Season: 1, First: 2}}}
	c.Save(s.dir)
	plan, problems := Plan(res, c, s.lib)
	if len(problems) > 0 || len(plan) != 2 {
		t.Fatalf("%+v %q", plan, problems)
	}
	// Title 1 moved, title 2's copy half made when the stop came.
	if err := move(plan[0].From, plan[0].To); err != nil {
		t.Fatal(err)
	}
	half := tmpName(plan[1].To)
	os.MkdirAll(filepath.Dir(half), 0o755)
	os.WriteFile(half, []byte("hal"), 0o644)
	progress{Done: plan[:1], Tmp: half}.save(s.dir)

	var logged []string
	Recover(s.work, func(f string, a ...any) { logged = append(logged, f) })
	if _, err := os.Stat(half); err == nil || len(logged) != 1 {
		t.Errorf("the half copy is left; logged %q", logged)
	}
	again, problems := Plan(res, c, s.lib)
	if len(problems) > 0 || len(again) != 2 {
		t.Fatalf("after the stop: %+v %q", again, problems)
	}
	if err := File(res, again, s.srv.Now(), func(string, ...any) {}); err != nil {
		t.Fatal(err)
	}
	f := LoadFiled(s.dir)
	if f == nil || len(f.Files) != 2 {
		t.Errorf("record %+v", f)
	}
	if _, err := os.Stat(again[1].To); err != nil {
		t.Error(err)
	}
	if _, err := os.Stat(progressPath(s.dir)); err == nil {
		t.Error("filing.json is left")
	}
}

// A second rip cut short: the first file is put back.
func TestRecoverPutsBackTheFirstRip(t *testing.T) {
	s := newScene(t, func(d string) *job.Result { return aFilm(t, d) })
	first := filepath.Join(s.dir, "titles", "title00.mkv")
	os.Rename(first, first+".old")
	os.WriteFile(first, []byte("half"), 0o644)
	os.MkdirAll(filepath.Join(s.dir, "raw"), 0o755)
	Recover(s.work, func(string, ...any) {})
	if b, _ := os.ReadFile(first); !strings.HasPrefix(string(b), "film ") {
		t.Errorf("first file %q", b)
	}
	if _, err := os.Stat(filepath.Join(s.dir, "raw")); err == nil {
		t.Error("raw is left")
	}
}

// The operator's own tracks: what may be chosen, and the page ripping the
// title again with them.
func TestChosenTracks(t *testing.T) {
	s := newScene(t, func(d string) *job.Result { return aFilm(t, d) })
	title := mustLoad(t, s.dir).Disc.Titles[0]
	var video, audio, core, sub = -1, -1, -1, -1
	for _, st := range title.Streams {
		switch {
		case st.Kind == makemkv.Video && video < 0:
			video = st.Index
		case st.Kind == makemkv.Audio && st.Has(makemkv.FlagCoreAudio) && core < 0:
			core = st.Index
		case st.Kind == makemkv.Audio && !st.Has(makemkv.FlagCoreAudio) && audio < 0:
			audio = st.Index
		case st.Kind == makemkv.Subtitles && sub < 0:
			sub = st.Index
		}
	}
	keep := map[int]bool{video: true, audio: true, sub: true}
	p, err := ChosenPlan(title, keep, audio, map[int]bool{sub: true})
	if err != nil || len(p.Keep) != 3 || !p.Keep[1].Default || !p.Keep[2].Forced || p.Keep[0].Why != yourChoice {
		t.Errorf("plan %+v %v", p, err)
	}
	for name, c := range map[string]struct {
		keep   map[int]bool
		def    int
		forced map[int]bool
		want   string
	}{
		"no default":       {keep, -1, nil, "no default audio"},
		"default not kept": {map[int]bool{video: true, sub: true}, audio, nil, "isn't kept"},
		"forced not kept":  {keep, audio, map[int]bool{999: true}, ""},
		"forced audio":     {keep, audio, map[int]bool{audio: true}, "only subtitles are forced"},
		"no video":         {map[int]bool{audio: true}, audio, nil, "no video"},
	} {
		_, err := ChosenPlan(title, c.keep, c.def, c.forced)
		if c.want == "" {
			continue
		}
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if core >= 0 {
		k := map[int]bool{video: true, audio: true, core: true}
		if _, err := ChosenPlan(title, k, core, nil); err == nil || !strings.Contains(err.Error(), "core") {
			t.Errorf("a core as default: %v", err)
		}
	}
	body := s.page("/job/" + jobName)
	if !strings.Contains(body, "Choose other tracks") || !strings.Contains(body, `name="keep-0"`) {
		t.Errorf("job page:\n%s", body)
	}
	form := url.Values{"keep-0": {fmt.Sprint(video), fmt.Sprint(audio)}, "default-0": {fmt.Sprint(audio)}}
	s.post("/job/"+jobName+"/tracks/0", form)
	s.srv.Wait()
	if st := s.srv.stateOf(jobName); !strings.Contains(st.Err, "ripping title 0 again") {
		t.Errorf("state %+v", st)
	}
	if w := s.do("POST", "/job/"+jobName+"/tracks/0", url.Values{"keep-0": {fmt.Sprint(audio)}}); w.Code != http.StatusBadRequest {
		t.Errorf("a plan with no video: %d", w.Code)
	}
}
