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
	case strings.HasPrefix(line, "makemkvcon -r --cache=1 --minlength=0 info "):
		return s.sample, nil, true
	case strings.HasPrefix(line, "makemkvcon -r --decrypt --cache=16 --minlength=0 backup disc:0 "):
		if !s.noDir {
			os.MkdirAll(filepath.Join(f[len(f)-1], "BDMV"), 0o755)
		}
		return nil, nil, true
	case strings.HasPrefix(line, "makemkvcon -r --cache=16 --minlength=0 mkv file:"):
		os.WriteFile(filepath.Join(f[len(f)-1], fmt.Sprintf("title_t%02s.mkv", f[len(f)-2])), []byte("raw"), 0o644)
		return nil, nil, true
	case strings.HasPrefix(line, "mkvmerge -J ") && strings.HasSuffix(line, "t01.mkv"):
		return jsonTracks(time.Minute+58*time.Second, "video:und", "audio:eng"), nil, true
	case strings.HasPrefix(line, "mkvmerge -J ") && strings.HasSuffix(line, "/titles/title01.mkv"):
		return jsonTracks(time.Minute+58*time.Second, "video:und", "audio:eng:d"), nil, true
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
		Device: "/dev/sr1", Eject: func() error { s.fake.Calls = append(s.fake.Calls, "eject /dev/sr1"); return nil }, Work: s.work, Reserve: 50 * gib,
		Free: func(string) (uint64, error) { return s.free, nil },
		Now:  func() time.Time { return time.Date(2026, 12, 22, 15, 30, 0, 0, time.UTC) },
	})
}

// A Blu-ray end to end: backed up, the tray opened, the film and its
// short trailer ripped and filtered, the summary written,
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
	if len(res.Titles) != 2 || res.Titles[0].Status != "ripped" || res.Titles[1].Status != "ripped" {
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
	order := []string{"info disc:0", "backup disc:0", "eject /dev/sr1", "info file:", "mkv file:", "mkvmerge -J", "mkvmerge -o", "mkvmerge -J", "mkv file:", "mkvmerge -J", "mkvmerge -o", "mkvmerge -J"}
	if len(s.fake.Calls) != len(order) {
		t.Fatalf("calls %q", s.fake.Calls)
	}
	for i, w := range order {
		if !strings.Contains(s.fake.Calls[i], w) {
			t.Errorf("call %d %q, want %q", i, s.fake.Calls[i], w)
		}
	}
	if got := res.Text(); !strings.Contains(got, "A_FRENCH_FILM (Blu-ray disc): 2 ripped, 0 failed") {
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
	if _, err := s.run(); err == nil || !strings.Contains(err.Error(), "has no BDMV") {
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

// dvdInfo is a DVD of two episodes and a silent clip, as MakeMKV says it of
// the NCIS disc: every title's segments numbered from 1.
const dvdInfo = `TCOUNT:3
CINFO:1,6206,"DVD disc"
CINFO:32,0,"NAVY_NCIS"
TINFO:0,9,0,"0:42:27"
TINFO:0,11,0,"1894195200"
TINFO:0,26,0,"1-6"
TINFO:0,27,0,"C1_t00.mkv"
SINFO:0,0,1,6201,"Video"
SINFO:0,1,1,6202,"Audio"
SINFO:0,1,3,0,"eng"
SINFO:0,2,1,6202,"Audio"
SINFO:0,2,3,0,"fre"
TINFO:1,9,0,"0:42:29"
TINFO:1,11,0,"1894195200"
TINFO:1,26,0,"1-6"
TINFO:1,27,0,"C2_t01.mkv"
SINFO:1,0,1,6201,"Video"
SINFO:1,1,1,6202,"Audio"
SINFO:1,1,3,0,"eng"
SINFO:1,2,1,6202,"Audio"
SINFO:1,2,3,0,"fre"
TINFO:2,9,0,"0:00:11"
TINFO:2,11,0,"4000000"
TINFO:2,26,0,"1"
TINFO:2,27,0,"D1_t02.mkv"
SINFO:2,0,1,6201,"Video"
`

func dvdScene(t *testing.T, wrote map[string]time.Duration, ripErr error) *scene {
	s := newScene(t)
	s.sample = []byte(dvdInfo)
	old := s.fake.On
	s.fake.On = func(line string) ([]byte, error, bool) {
		f := strings.Fields(line)
		if strings.HasPrefix(line, "makemkvcon -r --cache=16 --minlength=0 mkv disc:0 all ") {
			for name := range wrote {
				os.WriteFile(filepath.Join(f[len(f)-1], name), []byte("raw"), 0o644)
			}
			return nil, ripErr, true
		}
		if strings.HasPrefix(line, "mkvmerge -J ") {
			name := filepath.Base(f[2])
			if strings.Contains(line, "/titles/") {
				return jsonTracks(map[string]time.Duration{"title00.mkv": wrote["C1_t00.mkv"], "title01.mkv": wrote["C2_t01.mkv"]}[name], "video:und", "audio:eng:d"), nil, true
			}
			if name == "D1_t02.mkv" {
				return jsonTracks(wrote[name], "video:und"), nil, true
			}
			return jsonTracks(wrote[name], "video:und", "audio:eng", "audio:fre"), nil, true
		}
		return old(line)
	}
	return s
}

// A DVD: no backup; every title ripped from the disc in one MakeMKV run,
// however short, none taken for a repeat; a title the track rule can't be
// applied to kept as MakeMKV wrote it; the tray opened at the end.
func TestADVDIsRippedFromTheDisc(t *testing.T) {
	s := dvdScene(t, map[string]time.Duration{"C1_t00.mkv": 42*time.Minute + 27*time.Second, "C2_t01.mkv": 42*time.Minute + 32*time.Second, "D1_t02.mkv": 11 * time.Second}, nil)
	res, err := s.run()
	if err != nil {
		t.Fatal(err)
	}
	if res.Ripped() != 3 || res.Failed() != 0 {
		t.Fatalf("titles %+v", res.Titles)
	}
	for _, tt := range res.Titles {
		if !exists(tt.File) {
			t.Errorf("title %d: no file %q", tt.Index, tt.File)
		}
	}
	if n := res.Titles[1]; n.Plan == nil || n.Note != "" {
		t.Errorf("three seconds over what MakeMKV listed, the track rule still applies: %+v", n)
	}
	if n := res.Titles[2]; n.Plan != nil || !strings.HasPrefix(n.Note, "every track kept: ") {
		t.Errorf("the silent clip: %+v", n)
	}
	if exists(filepath.Join(res.Dir, "raw")) || exists(filepath.Join(res.Dir, "backup")) {
		t.Error("a raw or backup folder is left")
	}
	calls := strings.Join(s.fake.Calls, "\n")
	if !strings.HasPrefix(calls, "makemkvcon -r --cache=1 --minlength=0 info disc:0\nmakemkvcon -r --cache=16 --minlength=0 mkv disc:0 all ") || !strings.HasSuffix(calls, "eject /dev/sr1") {
		t.Errorf("calls:\n%s", calls)
	}
	if back, err := Load(res.Dir); err != nil || len(back.Titles) != 3 {
		t.Errorf("summary: %v %+v", err, back)
	}
}

// MakeMKV stopping part-way: what it finished is kept; a title cut short or
// never written fails, with no file.
func TestADVDStoppedPartWay(t *testing.T) {
	s := dvdScene(t, map[string]time.Duration{"C1_t00.mkv": 42*time.Minute + 27*time.Second, "C2_t01.mkv": 9 * time.Minute}, fmt.Errorf("exit status 1"))
	res, err := s.run()
	if err != nil {
		t.Fatal(err)
	}
	if res.Ripped() != 1 || res.Failed() != 2 || !strings.Contains(res.Titles[1].Status, "9m0s long, the title") || res.Titles[1].File != "" || !strings.Contains(res.Titles[2].Status, "MakeMKV wrote no") {
		t.Errorf("titles %+v", res.Titles)
	}
	if exists(filepath.Join(res.Dir, "titles", "title01.mkv")) {
		t.Error("the short rip is left")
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
