// Package job is one disc's rip: what is on it read and left for the page,
// the titles picked there ripped straight from the disc with every track,
// the tray opened, and a summary written beside them. Organising and filing
// come after, from the summary.
package job

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"disc-rip/internal/makemkv"
	"disc-rip/internal/mkvmerge"
	"disc-rip/internal/run"
	"disc-rip/internal/tracks"
)

const gib = 1 << 30

// theDisc is the drive as MakeMKV numbers it: the container is given one,
// so the first.
const theDisc = "disc:0"

// everything stops MakeMKV leaving out titles under two minutes, its own
// default. A title's number depends on it, so every call passes it.
const everything = "--minlength=0"

type discTitle = makemkv.Title

// Config is one job's settings.
type Config struct {
	Device string       // the drive, /dev/sr1
	Eject  func() error // opens its tray
	Work   string       // the work area, VideoImport
	All    bool         // rip every title, asking nothing
	// Armed is the arming's file: a disc waiting for its picks is let go
	// once it is gone. "" waits for as long as it takes.
	Armed string
	Event string        // the file that tells the host a disc is waiting
	Poll  time.Duration // how often to look for the picks
	// Reserve is the free space the media disk keeps after the rips.
	Reserve uint64
	// OriginalLang is the film's original language, when known (TMDB's
	// ISO 639-1): a fallback for the default audio.
	OriginalLang string
	Free         func(path string) (uint64, error)
	Now          func() time.Time
	Log          io.Writer
}

// Title is what happened to one title.
type Title struct {
	Index    int           `json:"index"`
	Duration time.Duration `json:"duration"`
	Status   string        `json:"status"` // ripped, FAIL: ...
	// Note is why a ripped title's tracks can't be chosen.
	Note string `json:"note,omitempty"`
	// Warn is what is odd about a ripped title's file, for a person to
	// look at.
	Warn string `json:"warn,omitempty"`
	File string `json:"file,omitempty"`
	// Hint is what the disc says of its default audio, for the page's
	// track rule; nil when it says nothing.
	Hint *tracks.Hint `json:"hint,omitempty"`
}

// Result is the job's summary, written as summary.json in its folder.
type Result struct {
	Dir     string        `json:"dir"`
	Started time.Time     `json:"started"`
	Ended   time.Time     `json:"ended"`
	Disc    *makemkv.Disc `json:"disc"`
	Titles  []Title       `json:"titles"`
	// Hash is the disc's content hash, as TheDiscDB knows it; HashErr why
	// there is none.
	Hash    string `json:"hash,omitempty"`
	HashErr string `json:"hash_error,omitempty"`
	// Stopped is why nothing was ripped, when that was asked for.
	Stopped string `json:"-"`
}

// Failed counts titles that failed.
func (r *Result) Failed() int {
	n := 0
	for _, t := range r.Titles {
		if strings.HasPrefix(t.Status, "FAIL:") {
			n++
		}
	}
	return n
}

// Ripped counts titles ripped.
func (r *Result) Ripped() int {
	n := 0
	for _, t := range r.Titles {
		if t.Status == "ripped" {
			n++
		}
	}
	return n
}

// Warned is how many ripped titles have something odd about them.
func (r *Result) Warned() int {
	n := 0
	for _, t := range r.Titles {
		if t.Warn != "" {
			n++
		}
	}
	return n
}

func (c Config) logf(format string, a ...any) {
	if c.Log != nil {
		fmt.Fprintf(c.Log, format+"\n", a...)
	}
}

var unsafe = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

func info(ctx context.Context, r run.Runner, c Config, source string) (*makemkv.Disc, error) {
	out, err := r.Run(ctx, "makemkvcon", "-r", "--cache=1", everything, "--progress="+filepath.Join(c.Work, readingLog), "info", source)
	if err != nil {
		return nil, err
	}
	return makemkv.Parse(strings.NewReader(string(out)))
}

// Run does one disc. An error is a job that stopped, its folder removed; a
// title that failed is in the result, the job going on to the next.
func Run(ctx context.Context, r run.Runner, c Config) (*Result, error) {
	sweep(c)
	res := &Result{Started: c.Now().UTC()}
	c.logf("==> reading the disc in %s", c.Device)
	listed := c.reading(res.Started)
	defer listed()
	disc, err := info(ctx, r, c, theDisc)
	if err != nil {
		return nil, fmt.Errorf("reading the disc: %w", err)
	}
	if len(disc.Titles) == 0 {
		return nil, fmt.Errorf("MakeMKV found no titles on the disc")
	}
	res.Disc = disc
	hints := look(ctx, r, c, res)

	label := unsafe.ReplaceAllString(disc.Volume, "_")
	if label == "" {
		label = "disc"
	}
	res.Dir = filepath.Join(c.Work, res.Started.Format("20060102-150405")+"-"+label)
	raw := filepath.Join(res.Dir, "raw")
	for _, d := range []string{raw, filepath.Join(res.Dir, "titles")} {
		// 0777: video-import organises and removes what is ripped here, and
		// the inbox's default ACL grants no more than the mode asks for.
		if err := os.MkdirAll(d, 0o777); err != nil {
			return nil, err
		}
	}
	done := false
	defer func() {
		// Never a finished title: a rip that stopped keeps those.
		if !done && !Recover(res.Dir) {
			os.RemoveAll(res.Dir)
		}
	}()
	c.progress(res, Progress{Waiting: !c.All, Title: -1})
	defer keepBeating(res.Dir, beat)()
	if err := writeJSON(filepath.Join(res.Dir, discFile), res); err != nil {
		return nil, err
	}
	listed()

	picked := disc.Titles
	if !c.All {
		nums, err := c.waitForPicks(ctx, res)
		if err == errNone || err == errLetGo {
			res.Stopped = err.Error()
			eject(c)
			return res, nil
		}
		if err != nil {
			return nil, err
		}
		picked = nil
		for _, t := range disc.Titles {
			if slices.Contains(nums, t.Index) {
				picked = append(picked, t)
			}
		}
	}
	if err := c.room(picked); err != nil {
		return nil, err
	}
	ripDisc(ctx, r, c, res, picked, hints, raw)
	if ctx.Err() != nil && res.Ripped() == 0 {
		return nil, ctx.Err()
	}
	os.Remove(raw)
	eject(c)
	res.Ended = c.Now().UTC()
	if err := writeJSON(filepath.Join(res.Dir, summaryFile), res); err != nil {
		return nil, err
	}
	done = true
	os.Remove(filepath.Join(res.Dir, progressFile))
	os.Remove(filepath.Join(res.Dir, partialFile))
	return res, nil
}

// room refuses a rip the disk hasn't room for.
func (c Config) room(picked []makemkv.Title) error {
	var total uint64
	for _, t := range picked {
		total += uint64(t.Bytes)
	}
	free, err := c.Free(c.Work)
	if err != nil {
		return err
	}
	if free < total+c.Reserve {
		return fmt.Errorf("%s has %d GiB free; these %d titles need up to %d GiB and %d GiB kept free",
			c.Work, free/gib, len(picked), total/gib, c.Reserve/gib)
	}
	return nil
}

func eject(c Config) {
	c.logf("==> opening the tray")
	if err := c.Eject(); err != nil {
		c.logf("WARNING: the tray didn't open: %v", err)
	}
}

// ripDisc rips the picked titles straight from the disc: all of them in one
// MakeMKV run when that is every title, as it takes a minute to open the
// disc each time, else each on its own - MakeMKV takes one title or all.
func ripDisc(ctx context.Context, r run.Runner, c Config, res *Result, picked []makemkv.Title, hints map[int]tracks.Hint, raw string) {
	mkv := func(which string, p Progress) error {
		defer c.follow(res, p)()
		_, err := r.Run(ctx, "makemkvcon", "-r", "--cache=16", everything, "--progress="+filepath.Join(res.Dir, ripLog), "mkv", theDisc, which, raw)
		if err != nil {
			c.logf("WARNING: MakeMKV ended with an error - keeping what it finished: %v", err)
		}
		return err
	}
	whole := len(picked) == len(res.Disc.Titles)
	if whole {
		c.logf("==> ripping all %d titles of %s (%s) to %s", len(picked), res.Disc.Volume, res.Disc.Type, raw)
		mkv("all", Progress{Title: -1, Of: len(picked)})
	}
	for i, t := range picked {
		if !whole {
			c.logf("==> ripping title %d (%s), %d of %d", t.Index, t.Duration, i+1, len(picked))
			empty(raw)
			mkv(fmt.Sprint(t.Index), Progress{Title: t.Index, N: i + 1, Of: len(picked)})
			t.OutputFile = written(raw, t.OutputFile)
		}
		tr := Title{Index: t.Index, Duration: t.Duration, Status: "ripped"}
		if h, ok := hints[t.Index]; ok {
			tr.Hint = &h
		}
		var err error
		if tr.File, tr.Note, tr.Warn, err = keepTitle(ctx, r, res.Dir, raw, &t); err != nil {
			tr.Status = "FAIL: " + err.Error()
		}
		res.hold(t)
		c.logf("    title %d (%s): %s", t.Index, t.Duration, tr.line())
		res.Titles = append(res.Titles, tr)
		if err := writeJSON(filepath.Join(res.Dir, partialFile), res); err != nil {
			c.logf("WARNING: what is ripped so far can't be recorded: %v", err)
		}
	}
}

// empty removes what an earlier title's failed run left.
func empty(raw string) {
	files, _ := filepath.Glob(filepath.Join(raw, "*"))
	for _, f := range files {
		os.Remove(f)
	}
}

// written is the file a run for one title left: the name MakeMKV's list
// gave, or whatever the one file there is called.
func written(raw, want string) string {
	files, _ := filepath.Glob(filepath.Join(raw, "*.mkv"))
	if len(files) != 1 || exists(filepath.Join(raw, want)) {
		return want
	}
	return filepath.Base(files[0])
}

// keepTitle checks the file MakeMKV wrote for a title and moves it into
// titles/ whole: which tracks to drop is chosen later, on the page. A note
// says why they can't be, when the file's tracks don't line up with the
// title's streams. A file longer or shorter than the disc's list has it is
// kept, with a warning: the list can be wrong (Titanic's first disc, 32
// seconds, 2026-12-23 (Wed)), and a rip is never thrown away on a doubt. An
// error is a title with no file that can be read. t is left with the
// streams the file has.
func keepTitle(ctx context.Context, r run.Runner, dir, raw string, t *makemkv.Title) (file, note, warn string, err error) {
	in := filepath.Join(raw, t.OutputFile)
	if t.OutputFile == "" || !exists(in) {
		return "", "", "", fmt.Errorf("MakeMKV wrote no %q", t.OutputFile)
	}
	out := titleFile(dir, *t)
	f, err := mkvmerge.Identify(ctx, r, in)
	if err != nil {
		// Not a title that can be filed, but not ours to throw away.
		if mv := os.Rename(in, out); mv != nil {
			return "", "", "", errors.Join(err, mv)
		}
		return out, "", "", err
	}
	if err := mkvmerge.CheckLength(t.Duration, f); err != nil {
		warn = err.Error()
		if each := f.TrackLengths(); each != "" {
			warn += " (its tracks: " + each + ")"
		}
	}
	if w, err := mkvmerge.Written(*t, f); err != nil {
		note = "its tracks can't be chosen: " + err.Error()
	} else {
		*t = w
	}
	if err := os.Rename(in, out); err != nil {
		return "", "", "", err
	}
	return out, note, warn, nil
}

// hold puts a title's streams, as its file has them, in the disc's list.
func (r *Result) hold(t makemkv.Title) {
	for k := range r.Disc.Titles {
		if r.Disc.Titles[k].Index == t.Index {
			r.Disc.Titles[k].Streams = t.Streams
		}
	}
}

// Recheck looks again at each title whose tracks couldn't be chosen, by the
// rule as it is now: a rip made before the rule learnt its case needs no
// second rip. One that still can't be, or whose file can't be read, stays.
// What changed is written to the summary, for a disc this one is a part of.
func (r *Result) Recheck(ctx context.Context, run run.Runner) error {
	changed := false
	for i := range r.Titles {
		if r.Titles[i].Note == "" || r.Titles[i].File == "" {
			continue
		}
		for _, t := range r.Disc.Titles {
			if t.Index != r.Titles[i].Index {
				continue
			}
			f, err := mkvmerge.Identify(ctx, run, r.Titles[i].File)
			if err != nil {
				continue
			}
			if w, err := mkvmerge.Written(t, f); err == nil {
				r.hold(w)
				r.Titles[i].Note = ""
				changed = true
			}
		}
	}
	if !changed {
		return nil
	}
	return writeJSON(filepath.Join(r.Dir, summaryFile), r)
}

func titleFile(dir string, t makemkv.Title) string {
	return filepath.Join(dir, "titles", fmt.Sprintf("title%02d.mkv", t.Index))
}

func (t Title) line() string {
	s := t.Status
	if t.Note != "" {
		s += ", " + t.Note
	}
	if t.Warn != "" {
		s += ", WARNING: " + t.Warn
	}
	return s
}

func exists(p string) bool { _, err := os.Stat(p); return err == nil }

// Text is the result as lines for a person: one line for the disc, one a
// title, every status in words.
func (r *Result) Text() string {
	if r.Stopped != "" {
		return fmt.Sprintf("%s (%s): nothing ripped - %s\n", r.Disc.Volume, r.Disc.Type, r.Stopped)
	}
	var b strings.Builder
	check := ""
	if n := r.Warned(); n > 0 {
		check = fmt.Sprintf(", %d to check", n)
	}
	fmt.Fprintf(&b, "%s (%s): %d ripped, %d failed%s - %s\n", r.Disc.Volume, r.Disc.Type, r.Ripped(), r.Failed(), check, r.Dir)
	for _, t := range r.Titles {
		fmt.Fprintf(&b, "  title %2d  %8s  %s\n", t.Index, t.Duration, t.line())
	}
	return b.String()
}

// Load reads a ripped disc's summary from its folder.
func Load(dir string) (*Result, error) { return load(dir, summaryFile) }

// LoadListed reads what is on a disc whose rip hasn't ended.
func LoadListed(dir string) (*Result, error) { return load(dir, discFile) }

func load(dir, name string) (*Result, error) {
	b, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		return nil, err
	}
	var res Result
	if err := json.Unmarshal(b, &res); err != nil {
		return nil, fmt.Errorf("%s/%s: %w", dir, name, err)
	}
	if res.Disc == nil {
		return nil, fmt.Errorf("%s/%s has no disc", dir, name)
	}
	res.Dir = dir
	return &res, nil
}
