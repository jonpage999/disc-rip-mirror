package job

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"disc-rip/internal/discdb"
	"disc-rip/internal/run"
)

func jsonTracks(dur time.Duration, specs ...string) []byte {
	var ts []string
	for i, s := range specs {
		p := strings.Split(s, ":")
		ts = append(ts, fmt.Sprintf(`{"id":%d,"type":%q,"properties":{"language":%q,"default_track":%v,"forced_track":%v,"number":%d}}`,
			i, p[0], p[1], strings.Contains(s, ":d"), strings.Contains(s, ":f"), i+1))
	}
	return []byte(fmt.Sprintf(`{"container":{"recognized":true,"properties":{"duration":%d}},"tracks":[%s]}`, dur, strings.Join(ts, ",")))
}

const filmLength = time.Hour + 52*time.Minute + 7*time.Second

var raw = []string{"video:und", "audio:fre", "audio:fre", "audio:eng", "audio:eng", "audio:ger",
	"subtitles:eng", "subtitles:fre", "subtitles:eng", "subtitles:fre", "subtitles:ger"}

// listing is 7-Zip's of a Blu-ray with two streams.
const listing = `7-Zip 25.01 (x64)

Listing archive: /dev/sr1

--
Path = /dev/sr1
Type = Udf
Size = 99

----------
Path = BDMV
Size = 
Path = BDMV/MovieObject.bdmv
Size = 512
Path = BDMV/STREAM/00012.m2ts
Size = 1000
Path = BDMV/STREAM/00040.m2ts
Size = 2000
`

type scene struct {
	t      *testing.T
	work   string
	sample []byte
	fake   *run.Fake
	free   uint64
	rawJ   []byte // what mkvmerge -J says of the raw rip
	files  string // 7-Zip's listing of the disc
	udf    string // udfls's, of a Blu-ray
	movie  []byte // a Blu-ray's MovieObject.bdmv
	noList error  // neither can read the disc
	// reading is what the page could say while MakeMKV read the disc.
	reading    Reading
	wasReading bool
	c          Config // All, Armed, Event and Poll
}

func newScene(t *testing.T) *scene {
	s := &scene{t: t, work: t.TempDir(), free: 500 * gib, rawJ: jsonTracks(filmLength, raw...), files: listing, udf: udfListing, c: Config{All: true}}
	s.sample, _ = os.ReadFile("../makemkv/testdata/film-bluray.txt")
	s.fake = &run.Fake{On: s.on}
	return s
}

func (s *scene) on(line string) ([]byte, error, bool) {
	f := strings.Fields(line)
	switch {
	case strings.HasPrefix(line, "makemkvcon -r --cache=1 --minlength=0 --progress="+filepath.Join(s.work, "reading.log")+" info "):
		s.reading, s.wasReading = LoadReading(s.work, time.Now())
		return s.sample, nil, true
	case line == "udfls /dev/sr1" && bytes.Contains(s.sample, []byte("Blu-ray")):
		return []byte(s.udf), s.noList, true
	case line == "udfcat /dev/sr1 /BDMV/MovieObject.bdmv":
		return s.movie, s.noList, true
	case line == "7z l -slt -tudf /dev/sr1" && !bytes.Contains(s.sample, []byte("Blu-ray")):
		return []byte(s.files), s.noList, true
	case strings.HasPrefix(line, "7z x -y -tudf -o"):
		return nil, s.noList, true
	case strings.HasPrefix(line, "makemkvcon -r --cache=16 --minlength=0 --progress="+filepath.Join(s.work, "")) && strings.Contains(line, "/rip.log mkv disc:0 "):
		which := []string{f[len(f)-2]}
		if which[0] == "all" {
			which = []string{"0", "1"}
		}
		for _, n := range which {
			os.WriteFile(filepath.Join(f[len(f)-1], fmt.Sprintf("title_t%02s.mkv", n)), []byte("raw"), 0o644)
		}
		return nil, nil, true
	case strings.HasPrefix(line, "mkvmerge -J ") && strings.HasSuffix(line, "t01.mkv"):
		return jsonTracks(time.Minute+58*time.Second, "video:und", "audio:eng"), nil, true
	case strings.HasPrefix(line, "mkvmerge -J ") && strings.Contains(line, "/raw/"):
		return s.rawJ, nil, true
	}
	return nil, nil, false
}

func (s *scene) run() (*Result, error) {
	return Run(context.Background(), s.fake, Config{
		Device: "/dev/sr1", Eject: func() error { s.fake.Calls = append(s.fake.Calls, "eject /dev/sr1"); return nil }, Work: s.work, Reserve: 50 * gib,
		Free: func(string) (uint64, error) { return s.free, nil },
		Now:  func() time.Time { return time.Date(2026, 12, 22, 15, 30, 0, 0, time.UTC) },
		All:  s.c.All, Armed: s.c.Armed, Event: s.c.Event, Poll: 5 * time.Millisecond,
	})
}

// A Blu-ray end to end, every title asked for: read, the film and its
// short trailer ripped with every track, the summary written with what the
// disc says of itself, the tray opened, the raw folder gone.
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
	if !s.wasReading || !s.reading.Started.Equal(res.Started) {
		t.Errorf("while it was read: %v %+v", s.wasReading, s.reading)
	}
	if _, ok := LoadReading(s.work, time.Now()); ok || exists(filepath.Join(s.work, "reading.log")) {
		t.Error("still said to be read")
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
	if err != nil || json.Unmarshal(b, &back) != nil || len(back.Titles) != 2 || back.Titles[0].Hint == nil || back.Titles[0].Hint.DiscRank != -1 {
		t.Errorf("summary %v %s", err, b)
	}
	if back.Hash != discdb.ContentHash([]discdb.File{{Path: "BDMV/STREAM/00012.m2ts", Size: 1000}, {Path: "BDMV/STREAM/00040.m2ts", Size: 2000}}) {
		t.Errorf("hash %q %q", back.Hash, back.HashErr)
	}
	if exists(filepath.Join(dir, "progress.json")) {
		t.Error("the progress is left")
	}
	order := []string{"info disc:0", "udfls /dev/sr1", "udfcat /dev/sr1 /BDMV/MovieObject.bdmv", "mkv disc:0 all", "mkvmerge -J", "mkvmerge -J", "eject /dev/sr1"}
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

// udfListing is udfls's of the same two streams.
const udfListing = "Volume ID: A_FRENCH_FILM\n\t\t /BDMV\n\t\t /BDMV/STREAM\n" +
	"            1000 /BDMV/STREAM/00012.m2ts\n            2000 /BDMV/STREAM/00040.m2ts\n"

// A real Blu-ray's listing, TRON: Legacy's as udfls 1.1.2 gave it on
// 2026-12-30 (Wed): every stream, and the hash over them.
func TestARealBluraysFiles(t *testing.T) {
	b, err := os.ReadFile("testdata/tron-files.txt")
	if err != nil {
		t.Fatal(err)
	}
	files := parseUDF(string(b))
	streams, movie := 0, int64(0)
	for _, f := range files {
		if strings.HasPrefix(f.Path, "BDMV/STREAM/") && strings.HasSuffix(f.Path, ".m2ts") {
			streams++
		}
		if f.Path == "BDMV/MovieObject.bdmv" {
			movie = f.Size
		}
	}
	if streams != 60 || movie != 50034 {
		t.Errorf("%d streams, MovieObject.bdmv %d", streams, movie)
	}
	if h := discdb.ContentHash(files); h != "464BF072317C9E47EC463F5C8F0F61F4" {
		t.Errorf("hash %s", h)
	}
}

// Too little room: refused before any title is ripped, nothing left behind,
// the disc left in.
func TestRefusedWithoutRoom(t *testing.T) {
	s := newScene(t)
	s.free = 70 * gib // 29.3 film + 50 kept free > 70
	_, err := s.run()
	if err == nil || !strings.Contains(err.Error(), "GiB free") {
		t.Fatalf("err %v", err)
	}
	if c := strings.Join(s.fake.Calls, "\n"); strings.Contains(c, " mkv ") || strings.Contains(c, "eject") {
		t.Errorf("went on: %q", c)
	}
	if entries, _ := os.ReadDir(s.work); len(entries) != 0 {
		t.Errorf("wrote %v", entries)
	}
}

// A disc whose file list can't be read is ripped all the same, saying why
// it has no hash.
func TestAFileListUnread(t *testing.T) {
	s := newScene(t)
	s.noList = fmt.Errorf("exit status 2")
	res, err := s.run()
	if err != nil || res.Ripped() != 2 || res.Hash != "" || !strings.Contains(res.HashErr, "exit status 2") {
		t.Errorf("%+v %v", res, err)
	}
}

// answer waits for the disc's list, as the page would find it, then acts.
func (s *scene) answer(act func(res *Result)) {
	go func() {
		for range 1000 {
			dirs, _ := filepath.Glob(filepath.Join(s.work, "*", "disc.json"))
			if len(dirs) == 1 {
				if res, err := LoadListed(filepath.Dir(dirs[0])); err == nil {
					act(res)
					return
				}
			}
			time.Sleep(2 * time.Millisecond)
		}
	}()
}

// Titles picked: the disc waits, says so, and only those are ripped.
func TestOnlyThePickedTitlesAreRipped(t *testing.T) {
	s := newScene(t)
	events := filepath.Join(t.TempDir(), "event")
	s.c = Config{Event: events}
	saw, waited := make(chan string, 1), make(chan Progress, 1)
	s.answer(func(res *Result) {
		var b []byte
		for range 1000 {
			if b, _ = os.ReadFile(events); len(b) > 0 {
				break
			}
			time.Sleep(2 * time.Millisecond)
		}
		saw <- string(b)
		p, _ := LoadProgress(res.Dir)
		waited <- p
		if err := WritePicks(res, []int{1}); err != nil {
			t.Error(err)
		}
	})
	res, err := s.run()
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Titles) != 1 || res.Titles[0].Index != 1 || res.Titles[0].Status != "ripped" {
		t.Errorf("titles %+v", res.Titles)
	}
	if got := <-saw; got != "waiting\tA_FRENCH_FILM\n" {
		t.Errorf("event %q", got)
	}
	if p := <-waited; !p.Waiting {
		t.Errorf("progress %+v", p)
	}
	if b, _ := os.ReadFile(events); string(b) != "done\t\n" {
		t.Errorf("event after %q", b)
	}
	calls := strings.Join(s.fake.Calls, "\n")
	if !strings.Contains(calls, "mkv disc:0 1 ") || strings.Contains(calls, "mkv disc:0 0 ") || strings.Contains(calls, "mkv disc:0 all") {
		t.Errorf("calls:\n%s", calls)
	}
}

// Let go: none picked, or disarmed while waiting - the tray opened, nothing
// ripped, nothing left, and said.
func TestADiscLetGo(t *testing.T) {
	for want, act := range map[string]func(s *scene, res *Result){
		"nothing ripped - no title was picked":                  func(_ *scene, res *Result) { WritePicks(res, nil) },
		"nothing ripped - disarmed before any title was picked": func(s *scene, _ *Result) { os.Remove(s.c.Armed) },
	} {
		s := newScene(t)
		s.c = Config{Armed: filepath.Join(t.TempDir(), "armed")}
		os.WriteFile(s.c.Armed, nil, 0o644)
		s.answer(func(res *Result) { act(s, res) })
		res, err := s.run()
		if err != nil || !strings.Contains(res.Text(), want) {
			t.Fatalf("%v: %v", want, err)
		}
		calls := strings.Join(s.fake.Calls, "\n")
		if strings.Contains(calls, " mkv ") || !strings.HasSuffix(calls, "eject /dev/sr1") {
			t.Errorf("%s: calls\n%s", want, calls)
		}
		if entries, _ := os.ReadDir(s.work); len(entries) != 0 {
			t.Errorf("%s: left %v", want, entries)
		}
	}
}

// Picks the page never writes - a title not on the disc - rip nothing.
func TestPicksNotOnTheDisc(t *testing.T) {
	s := newScene(t)
	s.c = Config{}
	s.answer(func(res *Result) {
		if WritePicks(res, []int{9}) == nil || WritePicks(res, []int{1, 1}) == nil {
			t.Error("bad picks written")
		}
		os.WriteFile(filepath.Join(res.Dir, "picks.json"), []byte(`{"titles":[9]}`), 0o644)
	})
	if _, err := s.run(); err == nil || !strings.Contains(err.Error(), "title 9 isn't on the disc") {
		t.Errorf("err %v", err)
	}
}

// What a dead rip left goes at the next; a ripped disc and anything else
// stay.
func TestSweep(t *testing.T) {
	s := newScene(t)
	for _, f := range []string{"dead/disc.json", "ripped/disc.json", "ripped/summary.json", "other/file"} {
		p := filepath.Join(s.work, f)
		os.MkdirAll(filepath.Dir(p), 0o755)
		os.WriteFile(p, nil, 0o644)
	}
	if _, err := s.run(); err != nil {
		t.Fatal(err)
	}
	if exists(filepath.Join(s.work, "dead")) || !exists(filepath.Join(s.work, "ripped")) || !exists(filepath.Join(s.work, "other")) {
		t.Error("swept the wrong folders")
	}
}

// A rip whose tracks don't line up with its title is kept, saying that
// its tracks can't be chosen; one the wrong length fails, with no file.
func TestAMismatchedRip(t *testing.T) {
	s := newScene(t)
	s.rawJ = jsonTracks(filmLength, raw[:5]...)
	res, err := s.run()
	if err != nil {
		t.Fatal(err)
	}
	if n := res.Titles[0]; n.Status != "ripped" || !exists(n.File) || !strings.HasPrefix(n.Note, "its tracks can't be chosen: the rip has 5 tracks") {
		t.Errorf("%+v", n)
	}
	s = newScene(t)
	s.rawJ = jsonTracks(time.Hour, raw...)
	if res, err = s.run(); err != nil {
		t.Fatal(err)
	}
	// Another length is said, and the file kept.
	if n := res.Titles[0]; n.Status != "ripped" || !exists(n.File) || !strings.HasPrefix(n.Warn, "1h0m0s long, the title") {
		t.Errorf("%+v", n)
	}
	if res.Ripped() != 2 || res.Failed() != 0 || res.Warned() != 1 || !strings.Contains(res.Text(), ": 2 ripped, 0 failed, 1 to check - ") {
		t.Errorf("summary %s", res.Text())
	}
}

// A forced-only copy MakeMKV found empty isn't in the file: the title is
// recorded with the streams it has, and its tracks can be chosen.
func TestARipWithoutAnEmptyCopy(t *testing.T) {
	s := newScene(t)
	s.sample = append(s.sample, []byte(`SINFO:0,11,1,0,"Subtitles"
SINFO:0,11,3,0,"deu"
SINFO:0,11,22,0,"6144"
`)...)
	res, err := s.run()
	if err != nil {
		t.Fatal(err)
	}
	if n := res.Titles[0]; n.Status != "ripped" || n.Note != "" {
		t.Errorf("%+v", n)
	}
	got, err := Load(res.Dir)
	if err != nil {
		t.Fatal(err)
	}
	if n := len(got.Disc.Titles[0].Streams); n != 11 {
		t.Errorf("%d streams recorded", n)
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
	s.files = "----------\nPath = VIDEO_TS/VTS_01_1.VOB\nSize = 7\n"
	old := s.fake.On
	s.fake.On = func(line string) ([]byte, error, bool) {
		f := strings.Fields(line)
		if strings.HasPrefix(line, "makemkvcon -r --cache=16 --minlength=0 --progress=") && strings.Contains(line, " mkv disc:0 all ") {
			for name := range wrote {
				os.WriteFile(filepath.Join(f[len(f)-1], name), []byte("raw"), 0o644)
			}
			return nil, ripErr, true
		}
		if strings.HasPrefix(line, "mkvmerge -J ") {
			name := filepath.Base(f[2])
			if name == "D1_t02.mkv" {
				return jsonTracks(wrote[name], "video:und"), nil, true
			}
			return jsonTracks(wrote[name], "video:und", "audio:eng", "audio:fre"), nil, true
		}
		return old(line)
	}
	return s
}

// A DVD: every title ripped from the disc in one MakeMKV run,
// however short, none taken for a repeat, each kept as MakeMKV wrote it;
// the tray opened at the end.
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
	for _, n := range res.Titles {
		if n.Note != "" {
			t.Errorf("title %d: %q", n.Index, n.Note)
		}
	}
	if strings.Contains(strings.Join(s.fake.Calls, "\n"), "mkvmerge -o") {
		t.Error("tracks cut at the rip")
	}
	if exists(filepath.Join(res.Dir, "raw")) {
		t.Error("the raw folder is left")
	}
	calls := strings.Join(s.fake.Calls, "\n")
	if !strings.Contains(calls, "mkv disc:0 all ") || !strings.Contains(calls, " /dev/sr1 VIDEO_TS/*.IFO") || res.Hash == "" || !strings.HasSuffix(calls, "eject /dev/sr1") {
		t.Errorf("calls:\n%s", calls)
	}
	if back, err := Load(res.Dir); err != nil || len(back.Titles) != 3 {
		t.Errorf("summary: %v %+v", err, back)
	}
}

// MakeMKV stopping part-way: what it wrote is kept, a title cut short with
// a warning; one never written fails.
func TestADVDStoppedPartWay(t *testing.T) {
	s := dvdScene(t, map[string]time.Duration{"C1_t00.mkv": 42*time.Minute + 27*time.Second, "C2_t01.mkv": 9 * time.Minute}, fmt.Errorf("exit status 1"))
	res, err := s.run()
	if err != nil {
		t.Fatal(err)
	}
	if res.Ripped() != 2 || res.Failed() != 1 || !strings.Contains(res.Titles[1].Warn, "9m0s long, the title") || !exists(res.Titles[1].File) || !strings.Contains(res.Titles[2].Status, "MakeMKV wrote no") {
		t.Errorf("titles %+v", res.Titles)
	}
}

// One title's file is found by its listed name, or as the only one there;
// two strangers are neither.
func TestWritten(t *testing.T) {
	raw := t.TempDir()
	put := func(n string) { os.WriteFile(filepath.Join(raw, n), nil, 0o644) }
	if got := written(raw, "a_t03.mkv"); got != "a_t03.mkv" {
		t.Errorf("nothing written: %q", got)
	}
	put("title_t00.mkv")
	if got := written(raw, "a_t03.mkv"); got != "title_t00.mkv" {
		t.Errorf("another name: %q", got)
	}
	put("x.mkv")
	if got := written(raw, "a_t03.mkv"); got != "a_t03.mkv" {
		t.Errorf("two strangers: %q", got)
	}
	put("a_t03.mkv")
	if got := written(raw, "a_t03.mkv"); got != "a_t03.mkv" {
		t.Errorf("the listed name: %q", got)
	}
	empty(raw)
	if left, _ := os.ReadDir(raw); len(left) != 0 {
		t.Errorf("left %v", left)
	}
}

// MakeMKV's progress file: the last step it named, and how far it is. The
// lines are its own, version 2.1.0 (2026-12-23).
func TestParseProgress(t *testing.T) {
	path := filepath.Join(t.TempDir(), "p")
	for _, c := range []struct {
		text, what string
		percent    int
	}{
		{"", "", 0},
		{"PRGT:5018,0,\"Scanning CD-ROM devices\"\nPRGC:5018,0,\"Scanning CD-ROM devices\"\nPRGV:0,0,65536\nPRGV:65536,32768,65536\n", "Scanning CD-ROM devices", 50},
		{"PRGT:1,0,\"One\"\nPRGV:9,65536,65536\nPRGT:2,0,\"Two, then\"\n", "Two, then", 0},
		{"PRGT:1,0,\"One\"\nPRGV:0,65536,65536\nPRGV:0,655", "One", 100}, // cut off mid-write
	} {
		os.WriteFile(path, []byte(c.text), 0o644)
		if what, percent := parseProgress(path); what != c.what || percent != c.percent {
			t.Errorf("%q: %q %d%%", c.text, what, percent)
		}
	}
}

// A reading whose rip died isn't said for ever; one that fails is taken back.
func TestAReadingThatEnds(t *testing.T) {
	s := newScene(t)
	s.sample = nil
	if _, err := s.run(); err == nil {
		t.Fatal("no error")
	}
	if _, ok := LoadReading(s.work, time.Now()); !s.wasReading || ok {
		t.Errorf("was %v, still %v", s.wasReading, ok)
	}
	stop := Config{Work: s.work}.reading(time.Now())
	defer stop()
	if _, ok := LoadReading(s.work, time.Now().Add(Stale+time.Minute)); ok {
		t.Error("a dead one is still said")
	}
}

// A long rip goes on being heard from, by a file written anew: once the
// inbox's owner has taken the old one, its time can't be set.
func TestARipKeepsBeating(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "progress.json")
	Config{}.progress(&Result{Dir: dir}, Progress{Title: 3, N: 1, Of: 2})
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	stop := keepBeating(dir, time.Millisecond)
	defer stop()
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
		if now, err := os.Stat(path); err == nil && !os.SameFile(before, now) && now.ModTime().After(before.ModTime()) {
			break
		}
		if time.Now().After(end) {
			t.Fatal("progress.json isn't written again")
		}
	}
	if p, _ := LoadProgress(dir); p != (Progress{Title: 3, N: 1, Of: 2}) {
		t.Errorf("changed to %+v", p)
	}
}

// A finished title outlives a rip that died: the next rip's sweep keeps it,
// as a disc to organise. One with nothing finished is removed.
func TestAFinishedTitleIsNeverSwept(t *testing.T) {
	s := newScene(t)
	res, err := s.run()
	if err != nil {
		t.Fatal(err)
	}
	died := filepath.Join(s.work, "20261221-100000-DIED")
	os.MkdirAll(filepath.Join(died, "titles"), 0o755)
	file := filepath.Join(died, "titles", "title00.mkv")
	os.WriteFile(file, []byte("a film"), 0o644)
	half := *res
	half.Titles = []Title{{Index: 0, Status: "ripped", File: file}}
	writeJSON(filepath.Join(died, discFile), &half)
	writeJSON(filepath.Join(died, partialFile), &half)
	bare := filepath.Join(s.work, "20261221-110000-BARE") // a file, no record of it
	os.MkdirAll(filepath.Join(bare, "titles"), 0o755)
	os.WriteFile(filepath.Join(bare, "titles", "title00.mkv"), nil, 0o644)
	writeJSON(filepath.Join(bare, discFile), &half)
	none := filepath.Join(s.work, "20261221-120000-NONE")
	os.MkdirAll(filepath.Join(none, "titles"), 0o755)
	writeJSON(filepath.Join(none, discFile), &half)

	sweep(Config{Work: s.work})
	if back, err := Load(died); err != nil || back.Ripped() != 1 || !exists(file) {
		t.Errorf("the finished title: %v %+v", err, back)
	}
	if !exists(filepath.Join(bare, "titles", "title00.mkv")) {
		t.Error("a file with no record was removed")
	}
	if exists(none) {
		t.Error("an empty one is left")
	}
}

// A file mkvmerge can't read is a FAIL, and still there.
func TestAnUnreadableRipIsKept(t *testing.T) {
	s := newScene(t)
	s.rawJ = []byte("nonsense")
	res, err := s.run()
	if err != nil {
		t.Fatal(err)
	}
	if n := res.Titles[0]; !strings.HasPrefix(n.Status, "FAIL: ") || !exists(n.File) {
		t.Errorf("%+v", n)
	}
	if exists(filepath.Join(res.Dir, partialFile)) {
		t.Error("partial.json is left")
	}
}

// While MakeMKV rips, progress.json follows the progress file it writes.
func TestARipSaysHowFar(t *testing.T) {
	dir := t.TempDir()
	stop := Config{}.follow(&Result{Dir: dir}, Progress{Title: 3, N: 1, Of: 2})
	if p, _ := LoadProgress(dir); p.Title != 3 || p.Started.IsZero() || p.What != "" {
		t.Errorf("at the start %+v", p)
	}
	log := filepath.Join(dir, "rip.log")
	os.WriteFile(log, []byte("PRGT:5018,0,\"Opening\"\nPRGV:9,65536,65536\nPRGT:5024,1,\"Saving to MKV file\"\nPRGV:1,28180,65536\n"), 0o644)
	for end := time.Now().Add(20 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if p, _ := LoadProgress(dir); p.What == "Saving to MKV file" && p.Percent == 42 && p.Title == 3 && !p.Started.IsZero() {
			break
		} else if time.Now().After(end) {
			t.Fatalf("still %+v", p)
		}
	}
	stop()
	if exists(log) {
		t.Error("MakeMKV's progress file is left")
	}
}
