package page

import (
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"disc-rip/internal/job"
)

const (
	secondName = "20261222-173000-A_FRENCH_FILM_2"
	oneLength  = time.Hour + 52*time.Minute + 7*time.Second
)

// part is a form that leaves the tracks to the rule.
func part(more url.Values) url.Values {
	v := film(more)
	v.Del("tracks-0")
	return v
}

// twoDiscs is a film over two discs, the first identified. change alters
// the second as it was ripped.
func twoDiscs(t *testing.T, change func(*job.Result)) *scene {
	s := newScene(t, func(d string) *job.Result { return aFilm(t, d) })
	s.joinedAs = 2 * oneLength
	dir := filepath.Join(s.work, secondName)
	os.MkdirAll(filepath.Join(dir, "titles"), 0o755)
	second := aFilm(t, dir)
	second.Disc.Volume = "A_FRENCH_FILM_2"
	if change != nil {
		change(second)
	}
	for _, x := range second.Titles {
		if x.File != "" {
			os.WriteFile(x.File, []byte("part two"), 0o644)
		}
	}
	b, _ := json.Marshal(second)
	os.WriteFile(filepath.Join(dir, "summary.json"), b, 0o644)
	s.post("/job/"+jobName+"/identify", url.Values{"kind": {"movie"}, "title": {"F"}, "year": {"2001"}})
	return s
}

func (s *scene) has(path string, want ...string) {
	s.t.Helper()
	body := s.page(path)
	for _, w := range want {
		if !strings.Contains(body, w) {
			s.t.Errorf("%s doesn't say %q:\n%s", path, w, body)
		}
	}
}

func (s *scene) movie() string {
	b, _ := os.ReadFile(filepath.Join(s.lib.Movies, "F (2001)", "F (2001).mkv"))
	return string(b)
}

// A film over two discs: the second chosen as the first's part two, said on
// both, joined into one file with the first's marks, and both discs closed.
func TestAFilmOverTwoDiscs(t *testing.T) {
	s := twoDiscs(t, nil)
	one, two := "/job/"+jobName, "/job/"+secondName
	s.has(one, `<select name="part-0">`, "A_FRENCH_FILM_2: title 0, 1:52:07")
	if strings.Contains(s.page(one), `value="`+jobName+`/0"`) {
		t.Error("a title offered as its own part")
	}
	s.post(one+"/choose", part(url.Values{"part-0": {secondName + "/0", ""}}))
	s.has(one, "Part 3", `value="`+secondName+`/0" selected`)
	s.has(one+"/review", "0, then title 0 of A_FRENCH_FILM_2", "File them")
	s.has(two, "it goes on the end of title 0 of A_FRENCH_FILM,")
	s.has("/", "joined onto A_FRENCH_FILM, to be filed with it")

	// The second can't be filed away from under the first.
	s.post(two+"/identify", url.Values{"kind": {"movie"}, "title": {"G"}, "year": {"2002"}})
	s.post(two+"/choose", part(nil))
	s.has(two+"/review", "file that disc first")

	s.post(one+"/file", url.Values{})
	s.srv.Wait()
	const kept = "video:und audio:fre:d audio:fre audio:eng audio:eng subtitles:eng subtitles:eng:f subtitles:fre:f"
	if got := s.movie(); got != kept {
		t.Fatalf("filed %q; the page:\n%s", got, s.page(one+"/review"))
	}
	var line string
	for _, c := range s.fake.Calls {
		if strings.HasPrefix(c, "mkvmerge -o ") {
			line = c
		}
	}
	if !strings.Contains(line, " + "+filepath.Join(s.work, secondName, "titles", "cut00.mkv")+" --append-to 1:0:0:0,1:1:0:1,") {
		t.Errorf("joined with %s", line)
	}
	for _, n := range []string{jobName, secondName} {
		f := LoadFiled(filepath.Join(s.work, n))
		if f == nil || len(f.Files) != 1 || f.Files[0].Name != "F (2001)/F (2001).mkv" {
			t.Errorf("%s's record %+v", n, f)
		}
		if _, err := os.Stat(filepath.Join(s.work, n, "titles")); err == nil {
			t.Errorf("%s's rips are left", n)
		}
	}
	s.has(one+"/review", "title 0, then title 0 of A_FRENCH_FILM_2", "part 2 starts at 1:52:07: play the file over that point", "private data does not match")
}

// A second disc with a title of its own left stays for it.
func TestAPartsDiscWithMoreOnIt(t *testing.T) {
	s := twoDiscs(t, func(r *job.Result) {
		r.Titles[1].Status, r.Titles[1].File = "ripped", filepath.Join(r.Dir, "titles", "title01.mkv")
	})
	s.post("/job/"+jobName+"/choose", part(url.Values{"part-0": {secondName + "/0"}}))
	s.post("/job/"+jobName+"/file", url.Values{})
	s.srv.Wait()
	if s.movie() == "" {
		t.Fatal("not filed")
	}
	dir := filepath.Join(s.work, secondName)
	if _, err := os.Stat(filepath.Join(dir, "titles", "title01.mkv")); err != nil || LoadFiled(dir) != nil {
		t.Errorf("the other title: %v, record %+v", err, LoadFiled(dir))
	}
	// Its joined title isn't filed again.
	res := mustLoad(t, dir)
	plan, problems := Plan(res, &Choices{Kind: "movie", Title: "G", Year: 2002, Titles: map[int]TitleChoice{0: {Use: UseMovie}, 1: {Use: UseSkip}}}, s.lib)
	if len(plan) != 0 || len(problems) != 1 || !strings.Contains(problems[0], "no title is marked") {
		t.Errorf("plan %+v, %q", plan, problems)
	}
}

// What can't be joined, each said on the review, which offers no button.
func TestPartsThatCantBe(t *testing.T) {
	good := secondName + "/0"
	for name, c := range map[string]struct {
		change func(*job.Result)
		parts  []string
		second *TitleChoice
		want   string
	}{
		"itself":            {nil, []string{jobName + "/0"}, nil, "joined onto itself"},
		"twice":             {nil, []string{good, good}, nil, "more than once"},
		"gone":              {nil, []string{"20260101-000000-GONE/0"}, nil, "the inbox any more"},
		"not ripped":        {nil, []string{secondName + "/1"}, nil, "it wasn"},
		"parts of its own":  {nil, []string{good}, &TitleChoice{Use: UseMovie, Parts: []Part{{"x", 1}}}, "parts of its own"},
		"fewer tracks":      {nil, []string{good}, &TitleChoice{Tracks: &TrackChoice{Keep: []int{0, 1}, Default: 1}}, "it keeps 2 tracks and the first part 8"},
		"another language":  {func(r *job.Result) { r.Disc.Titles[0].Streams[2].Lang = "ger" }, []string{good}, &TitleChoice{Tracks: &TrackChoice{Keep: []int{0, 1, 2, 3, 4, 6, 8, 9}, Default: 1}}, "kept track 3 is Audio ger"},
		"another format":    {func(r *job.Result) { r.Disc.Titles[0].Streams[0].Codec = "Mpeg2" }, []string{good}, nil, "kept track 1 is Video Mpeg2"},
		"tracks not chosen": {func(r *job.Result) { r.Titles[0].Note = "every track kept: odd" }, []string{good}, nil, "every track kept: odd"},
	} {
		s := twoDiscs(t, c.change)
		if c.second != nil {
			(&Choices{Titles: map[int]TitleChoice{0: *c.second}}).Save(filepath.Join(s.work, secondName))
		}
		s.post("/job/"+jobName+"/choose", part(url.Values{"part-0": c.parts}))
		if body := s.page("/job/" + jobName + "/review"); !strings.Contains(body, c.want) || strings.Contains(body, "File them") {
			t.Errorf("%s: the review doesn't say %q, or offers to file:\n%s", name, c.want, body)
		}
	}
	s := twoDiscs(t, nil)
	for _, bad := range []string{"x", "../x/a", "/1", ".x/1", good + "/2"} {
		if w := s.do("POST", "/job/"+jobName+"/choose", part(url.Values{"part-0": {bad}})); w.Code != http.StatusBadRequest {
			t.Errorf("%q: %d", bad, w.Code)
		}
	}
}

// A joined file of the wrong length is said, and never filed: both rips
// stay, and it is joined again once asked.
func TestAJoinOfTheWrongLength(t *testing.T) {
	s := twoDiscs(t, nil)
	s.joinedAs = oneLength
	s.post("/job/"+jobName+"/choose", part(url.Values{"part-0": {secondName + "/0"}}))
	s.post("/job/"+jobName+"/file", url.Values{})
	s.srv.Wait()
	s.has("/job/"+jobName+"/review", "the joined picture is 1h52m7s long, its parts&#39; 3h44m14s", "File them")
	for _, n := range []string{jobName, secondName} {
		if _, err := os.Stat(filepath.Join(s.work, n, "titles", "title00.mkv")); err != nil || LoadFiled(filepath.Join(s.work, n)) != nil {
			t.Errorf("%s: its rip %v", n, err)
		}
	}
	s.joinedAs = 2 * oneLength
	s.post("/job/"+jobName+"/file", url.Values{})
	s.srv.Wait()
	if s.movie() == "" {
		t.Error("not filed the second time")
	}
}

// Two titles of one disc made one file: the second is no title of its own.
func TestPartsOnOneDisc(t *testing.T) {
	s := newScene(t, aSeries)
	c := &Choices{Kind: "tv", Title: "Show", Year: 2020, Titles: map[int]TitleChoice{
		1: {Use: UseEpisode, Season: 1, First: 1, Parts: []Part{{jobName, 2}}}}}
	c.Suggest(mustLoad(t, s.dir))
	if _, ok := c.Titles[2]; ok {
		t.Errorf("a part suggested as an episode: %+v", c.Titles[2])
	}
	if c.Titles[3].First != 2 {
		t.Errorf("the next episode: %+v", c.Titles[3])
	}
}

// The front page says a disc is being read, before there is a list.
func TestADiscBeingRead(t *testing.T) {
	s := newScene(t, func(d string) *job.Result { return aFilm(t, d) })
	s.srv.Now = time.Now
	b, _ := json.Marshal(job.Reading{Started: time.Now().Add(-3 * time.Minute), What: "Processing titles", Percent: 34})
	os.WriteFile(filepath.Join(s.work, "reading.json"), b, 0o644)
	s.has("/", "a disc is being read, for 0:03:0", "MakeMKV: Processing titles, 34%", `http-equiv="refresh"`, "A_FRENCH_FILM")
	old := time.Now().Add(-time.Hour)
	os.Chtimes(filepath.Join(s.work, "reading.json"), old, old)
	if strings.Contains(s.page("/"), "being read") {
		t.Error("a dead reading still said")
	}
}
