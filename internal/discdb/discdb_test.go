package discdb

import (
	"bufio"
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"disc-rip/internal/makemkv"
	"disc-rip/internal/run"
)

// The two real discs' hashes, from their disc01.json in TheDiscDB's data.
const (
	unstoppableDVD    = "E726A95A30F4E1535A857064674792B5"
	totalRecallBluray = "856905A23625C2E53407F2FE815BC92C"
	twentyFourDVD     = "61485B316D32A8ECF5961523172045BF"
)

func inventory(t *testing.T, name string) []File {
	t.Helper()
	f, err := os.Open(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var out []File
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		size, p, ok := strings.Cut(sc.Text(), " ")
		n, err := strconv.ParseInt(size, 10, 64)
		if !ok || err != nil {
			t.Fatalf("%s: bad line %q", name, sc.Text())
		}
		out = append(out, File{Path: p, Size: n})
	}
	return out
}

func TestContentHashRealDiscs(t *testing.T) {
	for _, c := range []struct{ files, want string }{
		{"unstoppable-2017-dvd.files", unstoppableDVD},
		{"total-recall-2006-bluray.files", totalRecallBluray},
	} {
		if got := ContentHash(inventory(t, c.files)); got != c.want {
			t.Errorf("%s: %s, want %s", c.files, got, c.want)
		}
	}
}

// The hash of a backup folder on disk - the entry point the page calls -
// with each file made at its real size (sparse, so nothing is written).
// Files the recipe leaves out are made too, and a BDMV/BACKUP copy of a
// stream, so its choice is what is tested.
func TestHashBackupRealDiscs(t *testing.T) {
	for _, c := range []struct{ files, want string }{
		{"unstoppable-2017-dvd.files", unstoppableDVD},
		{"total-recall-2006-bluray.files", totalRecallBluray},
	} {
		dir := t.TempDir()
		files := inventory(t, c.files)
		files = append(files, File{"BDMV/BACKUP/STREAM/00000.m2ts", 5}, File{"BDMV/STREAM/SSIF/00000.ssif", 7})
		for _, f := range files {
			p := filepath.Join(dir, filepath.FromSlash(f.Path))
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatal(err)
			}
			fh, err := os.Create(p)
			if err != nil {
				t.Fatal(err)
			}
			if err := fh.Truncate(f.Size); err != nil {
				t.Fatal(err)
			}
			fh.Close()
		}
		got, err := HashBackup(dir)
		if err != nil || got != c.want {
			t.Errorf("%s: %s, %v; want %s", c.files, got, err, c.want)
		}
	}
	if _, err := HashBackup(t.TempDir()); err == nil {
		t.Error("an empty folder hashed")
	}
}

func TestContentHashChoosesFiles(t *testing.T) {
	base := []File{{"BDMV/STREAM/00001.m2ts", 10}, {"BDMV/STREAM/00002.m2ts", 20}}
	want := ContentHash(base)
	for name, extra := range map[string]File{
		"backup copy": {"BDMV/BACKUP/STREAM/00003.m2ts", 30},
		"ssif":        {"BDMV/STREAM/SSIF/00001.ssif", 30},
		"playlist":    {"BDMV/PLAYLIST/00001.mpls", 30},
		"clip info":   {"BDMV/CLIPINF/00001.clpi", 30},
	} {
		if got := ContentHash(append(append([]File{}, base...), extra)); got != want {
			t.Errorf("%s counted", name)
		}
	}
	// The order is the bare names', whatever order they come in.
	if got := ContentHash([]File{base[1], base[0]}); got != want {
		t.Error("input order changed the hash")
	}
	if ContentHash([]File{{"AACS/Unit_Key_RO.inf", 1}}) != "" {
		t.Error("a disc with no video files hashed")
	}
}

func buildTestdata(t *testing.T) *Index {
	t.Helper()
	idx, rep, err := Build(os.DirFS("testdata/repo"), time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	if rep.Discs != 3 || len(rep.Unreadable) != 0 {
		t.Fatalf("report %+v, want 3 discs, none unreadable", rep)
	}
	return idx
}

func TestBuildRealData(t *testing.T) {
	idx := buildTestdata(t)
	ds := idx.Find(strings.ToLower(totalRecallBluray))
	if len(ds) != 1 {
		t.Fatalf("Total Recall: %d discs", len(ds))
	}
	d := ds[0]
	if d.Kind != Movie || d.Title != "Total Recall" || d.Year != 1990 || d.TMDB != 861 || d.Release != "Blu-ray (2006)" ||
		d.Disc != 1 || d.Format != "Blu-ray" {
		t.Errorf("Total Recall: %+v", d)
	}
	if len(d.Titles) != 8 || d.Titles[0] != (Title{Source: "00000.mpls", Segments: "0", Seconds: 6800, Bytes: 23919777792, Type: "MainMovie", Name: "Total Recall"}) {
		t.Errorf("Total Recall's first title: %+v", d.Titles[0])
	}
	if d.Titles[1].Type != "" {
		t.Errorf("a title the data doesn't name: %+v", d.Titles[1])
	}
	s := idx.Find(twentyFourDVD)
	if len(s) != 1 || s[0].Kind != Series || s[0].Title != "24" || s[0].TMDB != 1973 {
		t.Fatalf("24: %+v", s)
	}
	if e := s[0].Titles[1]; e.Type != "Episode" || e.Season != 1 || e.Episode != 2 {
		t.Errorf("24's second title: %+v", e)
	}
	if idx.Find("") != nil || idx.Find("00") != nil || (*Index)(nil).Find(unstoppableDVD) != nil {
		t.Error("found a disc not there")
	}
}

// A copy with a broken file: the disc it holds is left out and reported;
// with too many, or none readable, the build fails.
func TestBuildCorruptJSON(t *testing.T) {
	good := `{"Index":1,"Format":"DVD","ContentHash":"%s","Titles":[]}`
	meta := `{"Title":"T","Year":2000,"ExternalIds":{"Tmdb":"1"}}`
	fsys := fstest.MapFS{"data/movie/T (2000)/metadata.json": {Data: []byte(meta)}}
	for i := range 12 {
		fsys["data/movie/T (2000)/r"+strconv.Itoa(i)+"/disc01.json"] = &fstest.MapFile{Data: []byte(strings.Replace(good, "%s", "H"+strconv.Itoa(i), 1))}
	}
	fsys["data/movie/T (2000)/rx/disc01.json"] = &fstest.MapFile{Data: []byte(`{"Index":1,"ContentHash":`)}
	idx, rep, err := Build(fsys, time.Now())
	if err != nil || rep.Discs != 12 || len(rep.Unreadable) != 1 || !strings.Contains(rep.Unreadable[0], "rx/disc01.json") {
		t.Fatalf("one broken disc: %v, %+v", err, rep)
	}
	if len(idx.Discs) != 12 {
		t.Errorf("%d discs indexed", len(idx.Discs))
	}
	fsys["data/movie/T (2000)/ry/disc01.json"] = &fstest.MapFile{Data: []byte(`not json`)}
	if _, _, err := Build(fsys, time.Now()); err == nil {
		t.Error("2 broken against 12 read built an index")
	}
	broken := fstest.MapFS{"data/movie/T (2000)/metadata.json": {Data: []byte(`{`)}}
	for k, v := range fsys {
		if !strings.HasSuffix(k, "metadata.json") {
			broken[k] = v
		}
	}
	if _, rep, err := Build(broken, time.Now()); err == nil || len(rep.Unreadable) != 1 {
		t.Errorf("a broken metadata.json: %v, %+v", err, rep)
	}
	if _, _, err := Build(fstest.MapFS{"README.md": {}}, time.Now()); err == nil {
		t.Error("an empty copy built an index")
	}
}

func TestPair(t *testing.T) {
	idx := buildTestdata(t)
	bd := idx.Find(totalRecallBluray)[0]
	got := bd.Pair([]makemkv.Title{
		{Index: 0, SourceFile: "00000.mpls", Segments: []string{"0"}, Duration: 6800 * time.Second, Bytes: 1},
		{Index: 1, SourceFile: "00003.m2ts", Segments: []string{"3"}},
		{Index: 2, SourceFile: "00000.mpls", Segments: []string{"0", "1"}},
	})
	if got[0].Type != "MainMovie" || got[1].Name != "Visions of Mars" || len(got) != 2 {
		t.Errorf("Blu-ray pairs: %+v", got)
	}
	// A DVD's titles have no source file from MakeMKV: by length and size.
	dvd := idx.Find(unstoppableDVD)[0]
	got = dvd.Pair([]makemkv.Title{
		{Index: 0, Duration: time.Hour + 38*time.Minute + 12*time.Second + 300*time.Millisecond, Bytes: 6250080256},
		{Index: 1, Duration: 29*time.Minute + 38*time.Second, Bytes: 1179158528},
		{Index: 2, Duration: 6 * time.Second, Bytes: 108544}, // two credits titles alike: no pair
		{Index: 3, Duration: time.Hour, Bytes: 6250080256},
	})
	if got[0].Type != "MainMovie" || got[1].Type != "Featurette" || len(got) != 2 {
		t.Errorf("DVD pairs: %+v", got)
	}
}

func TestIndexSaveLoad(t *testing.T) {
	dir := t.TempDir()
	idx := buildTestdata(t)
	file := filepath.Join(dir, IndexFile)
	if err := idx.Save(file); err != nil {
		t.Fatal(err)
	}
	back, err := Load(file)
	if err != nil || len(back.Find(unstoppableDVD)) != 1 {
		t.Fatalf("loaded: %v", err)
	}
	os.WriteFile(file, []byte(`{"version":99,"discs":{}}`), 0o644)
	if _, err := Load(file); err == nil {
		t.Error("another version read")
	}
	if _, err := Load(filepath.Join(dir, "none")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("missing: %v", err)
	}
}

// refreshScene is a refresh whose git is faked: the clone copies the
// testdata repo, or fails as asked.
type refreshScene struct {
	t        *testing.T
	dir      string
	cloneErr error
	repo     string // the tree the clone copies
	now      time.Time
}

func newRefresh(t *testing.T) *refreshScene {
	return &refreshScene{t: t, dir: t.TempDir(), repo: "testdata/repo", now: time.Date(2026, 12, 27, 3, 0, 0, 0, time.UTC)}
}

func (s *refreshScene) run() (*run.Fake, error) {
	f := &run.Fake{On: func(line string) ([]byte, error, bool) {
		args := strings.Fields(line)
		switch {
		case strings.HasPrefix(line, "git clone "):
			if s.cloneErr != nil {
				return nil, s.cloneErr, true
			}
			dst := args[len(args)-1]
			if out, err := exec.Command("cp", "-R", s.repo, dst).CombinedOutput(); err != nil {
				s.t.Fatalf("cp: %v %s", err, out)
			}
			return nil, nil, true
		case strings.Contains(line, " sparse-checkout set --no-cone "):
			return nil, nil, true
		case strings.HasSuffix(line, " rev-parse HEAD"):
			return []byte("abc123\n"), nil, true
		}
		return nil, nil, false
	}}
	err := Refresh(context.Background(), f, RefreshConfig{Dir: s.dir, Now: func() time.Time { return s.now }})
	return f, err
}

func TestRefreshWorks(t *testing.T) {
	s := newRefresh(t)
	os.WriteFile(filepath.Join(s.dir, WarningFile), []byte("old warning\n"), 0o644)
	f, err := s.run()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(f.Calls[0], "--depth 1 --filter=blob:none --sparse --no-tags "+Repo+" ") {
		t.Errorf("clone: %s", f.Calls[0])
	}
	c := Read(s.dir)
	if c.Index == nil || c.Index.Commit != "abc123" || c.Warning != "" || len(c.Index.Find(totalRecallBluray)) != 1 {
		t.Errorf("after a refresh: %+v", c)
	}
	if _, err := os.Stat(filepath.Join(s.dir, checkout)); !errors.Is(err, fs.ErrNotExist) {
		t.Error("the clone was left behind")
	}
	if !strings.HasPrefix(c.Status(), "TheDiscDB: 3 discs, the copy of 2026-12-27T03:00:00Z (Sun)") {
		t.Errorf("status: %s", c.Status())
	}
}

// Each way a refresh fails leaves the last index as it was, the clone
// removed, and a warning saying what happened and what the page uses.
func TestRefreshFailures(t *testing.T) {
	for _, c := range []struct {
		name     string
		set      func(s *refreshScene)
		haveLast bool
		want     string
	}{
		{"no network", func(s *refreshScene) { s.cloneErr = errors.New("git clone: exit status 128") }, true, "fetching " + Repo},
		{"repo gone", func(s *refreshScene) { s.cloneErr = errors.New("git clone: exit status 128") }, false, "the page goes without it"},
		{"corrupt JSON", func(s *refreshScene) { s.repo = corruptRepo(s.t) }, true, "files unreadable"},
		{"emptied", func(s *refreshScene) { s.repo = s.t.TempDir() }, true, "no disc found"},
		{"far fewer discs", func(s *refreshScene) { s.repo = oneDiscRepo(s.t) }, true, "1 discs against 3 last time"},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := newRefresh(t)
			if c.haveLast {
				if _, err := s.run(); err != nil {
					t.Fatal(err)
				}
			}
			before, _ := os.ReadFile(filepath.Join(s.dir, IndexFile))
			c.set(s)
			s.now = s.now.Add(7 * 24 * time.Hour)
			_, err := s.run()
			if err == nil {
				t.Fatal("the refresh worked")
			}
			after, _ := os.ReadFile(filepath.Join(s.dir, IndexFile))
			if string(before) != string(after) {
				t.Error("the last index changed")
			}
			cp := Read(s.dir)
			if !strings.Contains(cp.Warning, "TheDiscDB: the refresh at 2027-01-03T03:00:00Z (Sun) failed") || !strings.Contains(cp.Warning, c.want) {
				t.Errorf("warning: %q", cp.Warning)
			}
			if c.haveLast && !strings.Contains(cp.Warning, "the page uses the copy of 2026-12-27T03:00:00Z (Sun)") {
				t.Errorf("warning doesn't name the copy in use: %q", cp.Warning)
			}
			if c.haveLast && cp.Index == nil {
				t.Error("the last index no longer reads")
			}
			if cp.Status() != cp.Warning {
				t.Errorf("status %q isn't the warning", cp.Status())
			}
			if _, err := os.Stat(filepath.Join(s.dir, checkout)); !errors.Is(err, fs.ErrNotExist) {
				t.Error("the clone was left behind")
			}
		})
	}
}

func corruptRepo(t *testing.T) string {
	dir := filepath.Join(t.TempDir(), "repo")
	if out, err := exec.Command("cp", "-R", "testdata/repo", dir).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	p := filepath.Join(dir, "data/movie/Unstoppable (2010)/2017-dvd/disc01.json")
	if err := os.WriteFile(p, []byte(`{"Index": 1, "Titles": [`), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func oneDiscRepo(t *testing.T) string {
	dir := filepath.Join(t.TempDir(), "repo")
	if out, err := exec.Command("cp", "-R", "testdata/repo", dir).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	os.RemoveAll(filepath.Join(dir, "data/series"))
	os.RemoveAll(filepath.Join(dir, "data/movie/Unstoppable (2010)"))
	return dir
}

func TestReadNeverFetched(t *testing.T) {
	c := Read(filepath.Join(t.TempDir(), "none"))
	if !c.Missing || c.Index != nil || c.Status() != "TheDiscDB: not fetched yet - the page goes without it" {
		t.Errorf("never fetched: %+v %q", c, c.Status())
	}
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, IndexFile), []byte(`{`), 0o644)
	c = Read(dir)
	if c.Index != nil || !strings.HasPrefix(c.Status(), "TheDiscDB: its copy won't read") {
		t.Errorf("a broken index: %q", c.Status())
	}
}

// hangs is a runner whose commands never return until their context ends,
// as a git stalled on the network does under exec.CommandContext.
type hangs struct{}

func (hangs) Run(ctx context.Context, name string, args ...string) ([]byte, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

// A fetch that never returns is cut off by the refresh's own deadline:
// the warning written, the last index kept, the refresh returning.
func TestRefreshHungFetch(t *testing.T) {
	s := newRefresh(t)
	if _, err := s.run(); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(filepath.Join(s.dir, IndexFile))
	start := time.Now()
	err := Refresh(context.Background(), hangs{}, RefreshConfig{Dir: s.dir, Now: func() time.Time { return s.now }, Timeout: 50 * time.Millisecond})
	if err == nil || time.Since(start) > 5*time.Second {
		t.Fatalf("a hung fetch: %v after %s", err, time.Since(start))
	}
	after, _ := os.ReadFile(filepath.Join(s.dir, IndexFile))
	if string(before) != string(after) {
		t.Error("the last index changed")
	}
	if w := Read(s.dir).Warning; !strings.Contains(w, "no end within 50ms, cut off") || !strings.Contains(w, "the page uses the copy of") {
		t.Errorf("warning: %q", w)
	}
}
