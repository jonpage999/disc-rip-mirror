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
	"disc-rip/internal/makemkv"
)

// waiting makes the scene's disc one video-rip has read and is waiting
// on, as job.Run leaves it.
func waiting(t *testing.T, res func(string) *job.Result) *scene {
	s := newScene(t, res)
	r := mustLoad(t, s.dir)
	r.Titles = nil
	b, _ := json.Marshal(r)
	os.Remove(filepath.Join(s.dir, "summary.json"))
	os.WriteFile(filepath.Join(s.dir, "disc.json"), b, 0o644)
	s.rip(job.Progress{Waiting: true, Title: -1}, 0)
	return s
}

// rip sets how far the rip says it is, and how long ago it said so.
func (s *scene) rip(p job.Progress, ago time.Duration) {
	b, _ := json.Marshal(p)
	path := filepath.Join(s.dir, "progress.json")
	os.WriteFile(path, b, 0o644)
	at := s.srv.Now().Add(-ago)
	os.Chtimes(path, at, at)
}

func film3(dir string) *job.Result {
	seg := func(x ...string) []string { return x }
	d := &makemkv.Disc{Type: "Blu-ray disc", Volume: "A_FILM"}
	for i, t := range []makemkv.Title{
		{SourceFile: "00800.mpls", Duration: 2 * time.Hour, Segments: seg("1", "10", "2-4")},
		{SourceFile: "00801.mpls", Duration: 2*time.Hour + time.Second, Segments: seg("1", "11", "2-4")},
		{SourceFile: "00900.mpls", Duration: 3 * time.Minute, Segments: seg("40")},
		{SourceFile: "00802.mpls", Duration: 2 * time.Hour, Segments: seg("1", "12", "2-4"),
			Streams: []makemkv.Stream{{Kind: makemkv.Audio, Lang: "eng", Attrs: []makemkv.Attr{{ID: 13, Value: "640 Kb/s"}}}},
			Attrs:   []makemkv.Attr{{ID: 33, Value: "99"}}},
	} {
		t.Index = i
		d.Titles = append(d.Titles, t)
	}
	return &job.Result{Dir: dir, Disc: d}
}

func (s *scene) picks() ([]int, bool) {
	p, ok, _ := job.LoadPicks(s.dir)
	return p.Titles, ok
}

// A disc waiting: listed as such, its titles shown, the versions of one
// film together, everything MakeMKV says there; those ticked are left for
// video-rip, and its progress shown.
func TestPickingTitles(t *testing.T) {
	s := waiting(t, film3)
	if body := s.page("/"); !strings.Contains(body, "waiting for you to pick its titles") {
		t.Errorf("index:\n%s", body)
	}
	// The list refreshes itself, so a disc shows as it is read.
	if body := s.page("/"); !strings.Contains(body, `http-equiv="refresh"`) {
		t.Errorf("the list doesn't refresh:\n%s", body)
	}
	body := s.page("/job/" + jobName)
	for _, want := range []string{
		"the disc is in the drive until you pick", "Rip the ticked titles",
		"Video only in this version: 10, of its 5 pieces.", "Video only in this version: 12, of its 5 pieces.",
		"<td>OrderWeight</td><td>99</td>", "<td>Bitrate</td><td>640 Kb/s</td>", "<p>Audio eng</p>",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("no %q in:\n%s", want, body)
		}
	}
	if n := strings.Count(body, "Versions of the same film"); n != 1 {
		t.Errorf("%d groups of versions", n)
	}
	if strings.Contains(body, "checked") {
		t.Error("a title ticked with nothing known of the disc")
	}

	pick := "/job/" + jobName + "/pick"
	for _, bad := range []url.Values{{"do": {"rip"}}, {"do": {"rip"}, "title": {"7"}}, {"do": {"rip"}, "title": {"x"}}, {"do": {"rip"}, "title": {"1", "1"}}} {
		if w := s.do("POST", pick, bad); w.Code != http.StatusBadRequest {
			t.Errorf("%v: %d", bad, w.Code)
		}
		if _, ok := s.picks(); ok {
			t.Fatalf("%v: picks left for video-rip", bad)
		}
	}
	s.post(pick, url.Values{"do": {"rip"}, "title": {"3"}})
	if got, ok := s.picks(); !ok || !reflect.DeepEqual(got, []int{3}) {
		t.Fatalf("picks %v %v", got, ok)
	}
	// Answered once: a second answer changes nothing.
	s.post(pick, url.Values{"do": {"rip"}, "title": {"0"}})
	if got, _ := s.picks(); !reflect.DeepEqual(got, []int{3}) {
		t.Errorf("picks changed to %v", got)
	}
	if body := s.page("/job/" + jobName); !strings.Contains(body, "picked - video-rip takes it") || strings.Contains(body, "Rip the ticked") || !strings.Contains(body, `value="3" checked disabled`) {
		t.Errorf("picked:\n%s", body)
	}
	s.rip(job.Progress{Title: 3, N: 1, Of: 1}, 0)
	if body := s.page("/job/" + jobName); !strings.Contains(body, "ripping title 3, 1 of 1") || !strings.Contains(body, `http-equiv="refresh"`) {
		t.Errorf("ripping:\n%s", body)
	}
	if body := s.page("/"); !strings.Contains(body, "ripping title 3, 1 of 1") {
		t.Errorf("index:\n%s", body)
	}
	s.rip(job.Progress{Title: 3, N: 1, Of: 1, Started: s.srv.Now().Add(-6 * time.Minute), What: "Saving to MKV file", Percent: 43}, 0)
	for _, at := range []string{"/", "/job/" + jobName} {
		s.has(at, "ripping title 3, 1 of 1, for 0:06:00 so far - MakeMKV: Saving to MKV file, 43%")
	}
	if w := s.do("POST", "/job/"+jobName+"/forget", url.Values{}); w.Code != http.StatusConflict {
		t.Errorf("a disc being ripped forgotten: %d", w.Code)
	}
}

func TestPickingNone(t *testing.T) {
	s := waiting(t, film3)
	s.post("/job/"+jobName+"/pick", url.Values{"do": {"none"}, "title": {"1"}})
	if got, ok := s.picks(); !ok || len(got) != 0 {
		t.Errorf("picks %v %v", got, ok)
	}
}

// A disc TheDiscDB knows: its film ticked, its trailer not.
func TestPickingAMatchedDisc(t *testing.T) {
	s := waiting(t, func(d string) *job.Result {
		r := aFilm(t, d)
		r.Hash = "ABC"
		return r
	})
	s.withCopy(map[string][]discdb.Disc{"ABC": {aFilmRecord}})
	body := s.page("/job/" + jobName)
	if !strings.Contains(body, `value="0" checked`) || strings.Contains(body, `value="1" checked`) ||
		!strings.Contains(body, "Un Film Français (2001), Blu-ray (2005), disc 1") || !strings.Contains(body, "TheDiscDB: Trailer - Bande-annonce") {
		t.Errorf("%s", body)
	}
}

// A rip that died says so, takes no picks, and can be forgotten.
func TestPickingFromADeadRip(t *testing.T) {
	s := waiting(t, film3)
	s.rip(job.Progress{Waiting: true, Title: -1}, 3*time.Minute)
	if body := s.page("/job/" + jobName); !strings.Contains(body, "video-rip stopped before this disc was ripped") || strings.Contains(body, "Rip the ticked") {
		t.Errorf("%s", body)
	}
	s.post("/job/"+jobName+"/pick", url.Values{"do": {"rip"}, "title": {"0"}})
	if _, ok := s.picks(); ok {
		t.Error("picks left for a dead rip")
	}
	s.post("/job/"+jobName+"/forget", url.Values{})
	if _, err := os.Stat(s.dir); err == nil {
		t.Error("the folder is left")
	}
}

// Neither a ripped disc nor a stranger's folder is one to pick from or
// forget.
func TestPickingOnlyADiscWaiting(t *testing.T) {
	s := newScene(t, aSeries)
	for _, what := range []string{"pick", "forget"} {
		if w := s.do("POST", "/job/"+jobName+"/"+what, url.Values{"do": {"none"}}); w.Code != http.StatusNotFound {
			t.Errorf("%s a ripped disc: %d", what, w.Code)
		}
	}
	if _, err := os.Stat(s.dir); err != nil {
		t.Error("a ripped disc removed")
	}
}

func TestVersions(t *testing.T) {
	bd := func(d time.Duration, segs ...string) makemkv.Title {
		return makemkv.Title{SourceFile: "x.mpls", Duration: d, Segments: segs}
	}
	h := time.Hour
	for _, c := range []struct {
		what string
		a, b makemkv.Title
		want bool
	}{
		{"one scene changed", bd(2*h, "1", "2", "3"), bd(2*h, "1", "9", "3"), true},
		{"other episodes", bd(h, "1"), bd(h, "2"), false},
		{"an episode and play-all", bd(h, "1"), bd(3*h, "1", "2", "3"), false},
		{"a longer cut", bd(2*h, "1", "2", "3"), bd(2*h+10*time.Minute, "1", "2", "3", "4"), true},
		{"DVD titles, numbered from 1 each", makemkv.Title{Duration: h, Segments: []string{"1-6"}}, makemkv.Title{Duration: h, Segments: []string{"1-6"}}, false},
	} {
		if got := versions(c.a, c.b); got != c.want || versions(c.b, c.a) != c.want {
			t.Errorf("%s: %v", c.what, got)
		}
	}
}

// Forgetting a rip that stopped keeps the titles it had finished.
func TestForgettingKeepsFinishedTitles(t *testing.T) {
	s := waiting(t, film3)
	res, err := job.LoadListed(s.dir)
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(s.dir, "titles", "title00.mkv")
	os.MkdirAll(filepath.Dir(file), 0o755)
	os.WriteFile(file, []byte("a film"), 0o644)
	res.Titles = []job.Title{{Index: 0, Status: "ripped", File: file}}
	b, _ := json.Marshal(res)
	os.WriteFile(filepath.Join(s.dir, "partial.json"), b, 0o644)
	s.srv.Now = func() time.Time { return time.Now().Add(time.Hour) }
	s.post("/job/"+jobName+"/forget", url.Values{})
	if back, err := job.Load(s.dir); err != nil || back.Ripped() != 1 {
		t.Errorf("%v %+v", err, back)
	}
	if _, err := os.Stat(file); err != nil {
		t.Error(err)
	}
}
