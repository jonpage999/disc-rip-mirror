package job

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"disc-rip/internal/run"
	"disc-rip/internal/tracks"
)

func jsonTracks(dur time.Duration, specs ...string) []byte {
	var ts []string
	for i, s := range specs {
		p := strings.Split(s, ":")
		ts = append(ts, fmt.Sprintf(`{"id":%d,"type":%q,"properties":{"language":%q,"default_track":%v,"forced_track":%v}}`,
			i, p[0], p[1], strings.Contains(s, ":d"), strings.Contains(s, ":f")))
	}
	return []byte(fmt.Sprintf(`{"container":{"recognized":true,"properties":{"duration":%d}},"tracks":[%s]}`, dur, strings.Join(ts, ",")))
}

const filmLength = time.Hour + 52*time.Minute + 7*time.Second

var raw = []string{"video:und", "audio:fre", "audio:fre", "audio:eng", "audio:eng", "audio:ger",
	"subtitles:eng", "subtitles:fre", "subtitles:eng", "subtitles:fre", "subtitles:ger"}
var filtered = []string{"video:und", "audio:fre:d", "audio:fre", "audio:eng", "audio:eng",
	"subtitles:eng", "subtitles:eng:f", "subtitles:fre:f"}

type scene struct {
	t      *testing.T
	work   string
	sample []byte
	fake   *run.Fake
	free   uint64
	rawJ   []byte // what mkvmerge -J says of the raw rip
	noDir  bool   // the backup writes no BDMV
}

func newScene(t *testing.T) *scene {
	s := &scene{t: t, work: t.TempDir(), free: 500 * gib, rawJ: jsonTracks(filmLength, raw...)}
	s.sample, _ = os.ReadFile("../makemkv/testdata/film-bluray.txt")
	s.fake = &run.Fake{On: s.on}
	return s
}

func (s *scene) on(line string) ([]byte, error, bool) {
	f := strings.Fields(line)
	switch {
	case strings.HasPrefix(line, "makemkvcon -r --cache=1 info "):
		return s.sample, nil, true
	case strings.HasPrefix(line, "makemkvcon -r --decrypt --cache=16 backup dev:/dev/sr1 "):
		if !s.noDir {
			os.MkdirAll(filepath.Join(f[len(f)-1], "BDMV"), 0o755)
		}
		return nil, nil, true
	case line == "eject /dev/sr1":
		return nil, nil, true
	case strings.HasPrefix(line, "makemkvcon -r --cache=16 mkv file:"):
		os.WriteFile(filepath.Join(f[len(f)-1], fmt.Sprintf("title_t%02s.mkv", f[len(f)-2])), []byte("raw"), 0o644)
		return nil, nil, true
	case strings.HasPrefix(line, "mkvmerge -J ") && strings.Contains(line, "/raw/"):
		return s.rawJ, nil, true
	case strings.HasPrefix(line, "mkvmerge -J ") && strings.Contains(line, "/titles/"):
		return jsonTracks(filmLength, filtered...), nil, true
	case strings.HasPrefix(line, "mkvmerge -o "):
		os.WriteFile(f[2], []byte("filtered"), 0o644)
		return nil, nil, true
	}
	return nil, nil, false
}

func (s *scene) run() (*Result, error) {
	return Run(context.Background(), s.fake, Config{
		Device: "/dev/sr1", Work: s.work, MinLength: 2 * time.Minute, Reserve: 50 * gib,
		Free: func(string) (uint64, error) { return s.free, nil },
		Now:  func() time.Time { return time.Date(2026, 12, 22, 15, 30, 0, 0, time.UTC) },
	})
}

// A disc end to end: backed up, the tray opened, the film ripped and
// filtered, the trailer under two minutes skipped, the summary written,
// the raw rip and its folder gone.
func TestAJobEndToEnd(t *testing.T) {
	s := newScene(t)
	res, err := s.run()
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(s.work, "20261222-153000-A_FRENCH_FILM")
	if res.Dir != dir {
		t.Errorf("dir %s", res.Dir)
	}
	if len(res.Titles) != 2 || res.Titles[0].Status != "ripped" || res.Titles[1].Status != "skipped: shorter than 2m0s" {
		t.Fatalf("titles %+v", res.Titles)
	}
	if res.Titles[0].File != filepath.Join(dir, "titles", "title00.mkv") || !exists(res.Titles[0].File) {
		t.Errorf("file %q", res.Titles[0].File)
	}
	if exists(filepath.Join(dir, "raw")) {
		t.Error("the raw folder is left")
	}
	var back Result
	b, err := os.ReadFile(filepath.Join(dir, "summary.json"))
	if err != nil || json.Unmarshal(b, &back) != nil || len(back.Titles) != 2 {
		t.Errorf("summary %v %s", err, b)
	}
	order := []string{"info dev:/dev/sr1", "backup dev:/dev/sr1", "eject /dev/sr1", "info file:", "mkv file:", "mkvmerge -J", "mkvmerge -o", "mkvmerge -J"}
	if len(s.fake.Calls) != len(order) {
		t.Fatalf("calls %q", s.fake.Calls)
	}
	for i, w := range order {
		if !strings.Contains(s.fake.Calls[i], w) {
			t.Errorf("call %d %q, want %q", i, s.fake.Calls[i], w)
		}
	}
	if got := res.Text(); !strings.Contains(got, "A_FRENCH_FILM (Blu-ray disc): 1 ripped, 0 failed") || !strings.Contains(got, "skipped: shorter than 2m0s") {
		t.Errorf("text:\n%s", got)
	}
}

// Too little room: refused before anything is written, the disc left in.
func TestRefusedWithoutRoom(t *testing.T) {
	s := newScene(t)
	s.free = 100 * gib // 50 disc + 29.3 film x2 + 50 kept free > 100
	_, err := s.run()
	if err == nil || !strings.Contains(err.Error(), "GiB free") {
		t.Fatalf("err %v", err)
	}
	if len(s.fake.Calls) != 1 {
		t.Errorf("went on: %q", s.fake.Calls)
	}
	if entries, _ := os.ReadDir(s.work); len(entries) != 0 {
		t.Errorf("wrote %v", entries)
	}
}

func TestABackupWithoutADiscStructureStops(t *testing.T) {
	s := newScene(t)
	s.noDir = true
	if _, err := s.run(); err == nil || !strings.Contains(err.Error(), "no VIDEO_TS or BDMV") {
		t.Fatalf("err %v", err)
	}
	for _, c := range s.fake.Calls {
		if strings.HasPrefix(c, "eject") {
			t.Error("ejected a failed backup")
		}
	}
}

// A rip that doesn't line up with its title fails that title alone, said,
// with no file left.
func TestAMismatchedRipFailsTheTitle(t *testing.T) {
	s := newScene(t)
	s.rawJ = jsonTracks(filmLength, raw[:5]...)
	res, err := s.run()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(res.Titles[0].Status, "FAIL: the rip has 5 tracks") || res.Titles[0].File != "" || res.Failed() != 1 {
		t.Errorf("%+v", res.Titles[0])
	}
	if exists(filepath.Join(res.Dir, "titles", "title00.mkv")) {
		t.Error("a file is left")
	}
}

// Two titles playing the same segments: the second isn't ripped again.
func TestTheSameSegmentsAreRippedOnce(t *testing.T) {
	s := newScene(t)
	s.sample = []byte(strings.ReplaceAll(string(s.sample), `TINFO:1,26,0,"40"`, `TINFO:1,26,0,"12,13"`))
	s.sample = []byte(strings.ReplaceAll(string(s.sample), `TINFO:1,9,0,"0:01:58"`, `TINFO:1,9,0,"1:52:07"`))
	res, err := s.run()
	if err != nil {
		t.Fatal(err)
	}
	if res.Titles[1].Status != "skipped: the same as title 0" {
		t.Errorf("%+v", res.Titles[1])
	}
}

// A title ripped again from the backup: the summary takes its new plan;
// a failed second rip leaves the first file where it was.
func TestRerip(t *testing.T) {
	s := newScene(t)
	res, err := s.run()
	if err != nil {
		t.Fatal(err)
	}
	loaded, err := Load(res.Dir)
	if err != nil || len(loaded.Titles) != 2 || loaded.Disc == nil {
		t.Fatalf("load %v %+v", err, loaded)
	}
	cfg := Config{Now: time.Now}
	s.fake.Calls = nil
	if err := Rerip(context.Background(), s.fake, cfg, loaded, 0, tracks.Choose(loaded.Disc.Titles[0], tracks.Hint{DiscRank: -1, OriginalLang: "fr"})); err != nil {
		t.Fatal(err)
	}
	if len(s.fake.Calls) != 4 || !strings.Contains(s.fake.Calls[0], "mkv file:"+filepath.Join(res.Dir, "backup")) {
		t.Errorf("calls %q", s.fake.Calls)
	}
	again, _ := Load(res.Dir)
	if again.Titles[0].Plan == nil || !strings.Contains(again.Titles[0].Plan.Keep[1].Why, "original language") {
		t.Errorf("plan %+v", again.Titles[0].Plan)
	}
	if exists(loaded.Titles[0].File+".old") || exists(filepath.Join(res.Dir, "raw")) {
		t.Error("left a .old file or the raw folder")
	}

	s.rawJ = jsonTracks(filmLength, raw[:5]...)
	if err := Rerip(context.Background(), s.fake, cfg, again, 0, tracks.Choose(again.Disc.Titles[0], tracks.NoHint)); err == nil {
		t.Fatal("a mismatched second rip passed")
	}
	if b, _ := os.ReadFile(again.Titles[0].File); string(b) != "filtered" {
		t.Errorf("the first file is gone: %q", b)
	}
	if err := Rerip(context.Background(), s.fake, cfg, again, 9, tracks.Plan{}); err == nil {
		t.Error("a title the job hasn't was accepted")
	}
	os.RemoveAll(filepath.Join(res.Dir, "backup"))
	if err := Rerip(context.Background(), s.fake, cfg, again, 0, tracks.Choose(again.Disc.Titles[0], tracks.NoHint)); err == nil || !strings.Contains(err.Error(), "backup is gone") {
		t.Errorf("no backup: %v", err)
	}
}
