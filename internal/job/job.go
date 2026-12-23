// Package job is one disc, start to end, before anything is chosen or
// filed: every title ripped - a DVD's straight from the disc, a Blu-ray's
// from a backup of it - and filtered to the operator's track rule, the tray
// opened, and a summary written beside them. Choosing and filing come
// after, from the summary.
package job

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"disc-rip/internal/makemkv"
	"disc-rip/internal/mkvmerge"
	"disc-rip/internal/run"
	"disc-rip/internal/tracks"
)

const gib = 1 << 30

// theDisc is the drive as MakeMKV numbers it. Its backup command takes no
// device path; the container is given one drive, so that is the first.
const theDisc = "disc:0"

// everything stops MakeMKV leaving out titles under two minutes, its own
// default. A title's number depends on it, so every call passes it.
const everything = "--minlength=0"

// Config is one job's settings.
type Config struct {
	Device string // the drive, /dev/sr1, for opening its tray
	Work   string // the work area, VideoImport
	// Reserve is the free space the media disk keeps after the job's
	// worst case: the backup or MakeMKV's own files, and every rip.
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
	// Note is why a ripped title has every track MakeMKV wrote and no
	// plan: the track rule couldn't be applied to it.
	Note string       `json:"note,omitempty"`
	File string       `json:"file,omitempty"`
	Plan *tracks.Plan `json:"plan,omitempty"`
}

// Result is the job's summary, written as summary.json in its folder.
type Result struct {
	Dir     string        `json:"dir"`
	Started time.Time     `json:"started"`
	Ended   time.Time     `json:"ended"`
	Disc    *makemkv.Disc `json:"disc"`
	Titles  []Title       `json:"titles"`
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

func (c Config) logf(format string, a ...any) {
	if c.Log != nil {
		fmt.Fprintf(c.Log, format+"\n", a...)
	}
}

// capacity is the most a Blu-ray holds, and so its backup.
const capacity = 50 * gib

var unsafe = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

func info(ctx context.Context, r run.Runner, source string) (*makemkv.Disc, error) {
	out, err := r.Run(ctx, "makemkvcon", "-r", "--cache=1", everything, "info", source)
	if err != nil {
		return nil, err
	}
	return makemkv.Parse(strings.NewReader(string(out)))
}

// Run does one disc. An error is a job that stopped; a title that failed
// is in the result, the job going on to the next.
func Run(ctx context.Context, r run.Runner, c Config) (*Result, error) {
	res := &Result{Started: c.Now().UTC()}
	c.logf("==> reading the disc in %s", c.Device)
	disc, err := info(ctx, r, theDisc)
	if err != nil {
		return nil, fmt.Errorf("reading the disc: %w", err)
	}
	var longest, total uint64
	for _, t := range disc.Titles {
		total += uint64(t.Bytes)
		longest = max(longest, uint64(t.Bytes))
	}
	if len(disc.Titles) == 0 {
		return nil, fmt.Errorf("MakeMKV found no titles on the disc")
	}
	// A DVD's titles are all on the disk as MakeMKV wrote them before the
	// first is filtered.
	bluray := strings.Contains(disc.Type, "Blu-ray")
	need := 2*total + c.Reserve
	if bluray {
		need = capacity + total + longest + c.Reserve
	}
	free, err := c.Free(c.Work)
	if err != nil {
		return nil, err
	}
	if free < need {
		return nil, fmt.Errorf("%s has %d GiB free; this %s needs up to %d GiB and %d GiB kept free",
			c.Work, free/gib, disc.Type, (need-c.Reserve)/gib, c.Reserve/gib)
	}

	label := unsafe.ReplaceAllString(disc.Volume, "_")
	if label == "" {
		label = "disc"
	}
	res.Dir = filepath.Join(c.Work, res.Started.Format("20060102-150405")+"-"+label)
	backup := filepath.Join(res.Dir, "backup")
	raw := filepath.Join(res.Dir, "raw")
	for _, d := range []string{raw, filepath.Join(res.Dir, "titles")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return nil, err
		}
	}
	if !bluray {
		return res, ripDisc(ctx, r, c, res, disc, raw)
	}

	c.logf("==> backing up %s (%s) to %s", disc.Volume, disc.Type, backup)
	if _, err := r.Run(ctx, "makemkvcon", "-r", "--decrypt", "--cache=16", everything, "backup", theDisc, backup); err != nil {
		return nil, fmt.Errorf("backing up the disc: %w", err)
	}
	if !exists(filepath.Join(backup, "BDMV")) {
		return nil, fmt.Errorf("the backup in %s has no BDMV", backup)
	}
	eject(ctx, r, c)

	// The backup's own titles, from here on: MakeMKV numbers them the same
	// way, and it reads faster than the disc.
	disc, err = info(ctx, r, "file:"+backup)
	if err != nil {
		return nil, fmt.Errorf("reading the backup: %w", err)
	}
	res.Disc = disc
	hints := Hints(backup, disc, c.OriginalLang, c.logf)
	for _, t := range disc.Titles {
		tr := Title{Index: t.Index, Duration: t.Duration, Status: "ripped"}
		tr.File, tr.Plan, err = ripTitle(ctx, r, c, res.Dir, backup, t, tracks.Choose(t, hints[t.Index]))
		if err != nil {
			tr.Status, tr.File = "FAIL: "+err.Error(), ""
		}
		c.logf("    title %d (%s): %s", t.Index, t.Duration, tr.Status)
		res.Titles = append(res.Titles, tr)
	}
	os.Remove(raw)
	res.Ended = c.Now().UTC()
	return res, write(res)
}

func eject(ctx context.Context, r run.Runner, c Config) {
	c.logf("==> opening the tray")
	if _, err := r.Run(ctx, "eject", c.Device); err != nil {
		c.logf("WARNING: the tray didn't open: %v", err)
	}
}

// ripDisc rips a DVD's titles straight from it, all in one MakeMKV run - it
// takes a minute to open the disc each time - then filters each.
func ripDisc(ctx context.Context, r run.Runner, c Config, res *Result, disc *makemkv.Disc, raw string) error {
	res.Disc = disc
	c.logf("==> ripping all %d titles of %s (%s) to %s", len(disc.Titles), disc.Volume, disc.Type, raw)
	_, ripErr := r.Run(ctx, "makemkvcon", "-r", "--cache=16", everything, "mkv", theDisc, "all", raw)
	if ripErr != nil {
		c.logf("WARNING: MakeMKV ended with an error - keeping what it finished: %v", ripErr)
	}
	for _, t := range disc.Titles {
		tr := Title{Index: t.Index, Duration: t.Duration, Status: "ripped"}
		hint := tracks.Hint{DiscRank: -1, OriginalLang: c.OriginalLang}
		var err error
		if tr.File, tr.Plan, tr.Note, err = keepTitle(ctx, r, res.Dir, raw, t, tracks.Choose(t, hint)); err != nil {
			tr.Status, tr.File = "FAIL: "+err.Error(), ""
		}
		c.logf("    title %d (%s): %s", t.Index, t.Duration, tr.line())
		res.Titles = append(res.Titles, tr)
	}
	os.Remove(raw)
	eject(ctx, r, c)
	res.Ended = c.Now().UTC()
	return write(res)
}

// keepTitle filters a title MakeMKV wrote to the plan; when that can't be
// done, the title is kept as MakeMKV wrote it, and why is returned. An error
// is a title that wasn't ripped whole.
func keepTitle(ctx context.Context, r run.Runner, dir, raw string, t makemkv.Title, plan tracks.Plan) (string, *tracks.Plan, string, error) {
	in := filepath.Join(raw, t.OutputFile)
	if t.OutputFile == "" || !exists(in) {
		return "", nil, "", fmt.Errorf("MakeMKV wrote no %q", t.OutputFile)
	}
	f, err := mkvmerge.Identify(ctx, r, in)
	if err == nil && (f.Duration()-t.Duration).Abs() > max(2*time.Second, t.Duration/100) {
		err = fmt.Errorf("the rip is %s long, the title %s", f.Duration().Round(time.Second), t.Duration)
	}
	if err != nil {
		os.Remove(in)
		return "", nil, "", err
	}
	if err = plan.Check(); err == nil {
		var out string
		if out, err = filter(ctx, r, dir, in, t, f, plan); err == nil {
			os.Remove(in)
			return out, &plan, "", nil
		}
	}
	out := titleFile(dir, t)
	if e := os.Rename(in, out); e != nil {
		return "", nil, "", e
	}
	return out, nil, "every track kept: " + err.Error(), nil
}

func titleFile(dir string, t makemkv.Title) string {
	return filepath.Join(dir, "titles", fmt.Sprintf("title%02d.mkv", t.Index))
}

func (t Title) line() string {
	if t.Note != "" {
		return t.Status + ", " + t.Note
	}
	return t.Status
}

func ripTitle(ctx context.Context, r run.Runner, c Config, dir, backup string, t makemkv.Title, plan tracks.Plan) (string, *tracks.Plan, error) {
	if err := plan.Check(); err != nil {
		return "", nil, err
	}
	raw := filepath.Join(dir, "raw")
	c.logf("==> ripping title %d (%s)", t.Index, t.Duration)
	if _, err := r.Run(ctx, "makemkvcon", "-r", "--cache=16", everything, "mkv", "file:"+backup, fmt.Sprint(t.Index), raw); err != nil {
		return "", nil, err
	}
	in := filepath.Join(raw, t.OutputFile)
	defer os.Remove(in)
	if t.OutputFile == "" || !exists(in) {
		return "", nil, fmt.Errorf("MakeMKV wrote no %q", t.OutputFile)
	}
	f, err := mkvmerge.Identify(ctx, r, in)
	if err != nil {
		return "", nil, err
	}
	out, err := filter(ctx, r, dir, in, t, f, plan)
	if err != nil {
		return "", nil, err
	}
	return out, &plan, nil
}

// filter writes the title from in, MakeMKV's file f, with the plan's tracks
// alone, checked after; nothing is left of one that fails.
func filter(ctx context.Context, r run.Runner, dir, in string, t makemkv.Title, f mkvmerge.File, plan tracks.Plan) (string, error) {
	if err := mkvmerge.Match(t, f); err != nil {
		return "", err
	}
	out := titleFile(dir, t)
	if _, err := r.Run(ctx, "mkvmerge", mkvmerge.Args(plan, in, out)...); err != nil {
		os.Remove(out)
		return "", err
	}
	g, err := mkvmerge.Identify(ctx, r, out)
	if err == nil {
		err = mkvmerge.Check(plan, t.Duration, g)
	}
	if err != nil {
		os.Remove(out)
		return "", err
	}
	return out, nil
}

func exists(p string) bool { _, err := os.Stat(p); return err == nil }

func write(res *Result) error {
	b, err := json.MarshalIndent(res, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(res.Dir, "summary.json"), append(b, '\n'), 0o644)
}

// Text is the result as lines for a person: one line for the disc, one a
// title, every status in words.
func (r *Result) Text() string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s (%s): %d ripped, %d failed - %s\n", r.Disc.Volume, r.Disc.Type, r.Ripped(), r.Failed(), r.Dir)
	for _, t := range r.Titles {
		fmt.Fprintf(&b, "  title %2d  %8s  %s\n", t.Index, t.Duration, t.line())
	}
	return b.String()
}

// Load reads a job's summary from its folder.
func Load(dir string) (*Result, error) {
	b, err := os.ReadFile(filepath.Join(dir, "summary.json"))
	if err != nil {
		return nil, err
	}
	var res Result
	if err := json.Unmarshal(b, &res); err != nil {
		return nil, fmt.Errorf("%s/summary.json: %w", dir, err)
	}
	if res.Disc == nil {
		return nil, fmt.Errorf("%s/summary.json has no disc", dir)
	}
	res.Dir = dir
	return &res, nil
}

// Rerip rips one title again from the job's backup with a new plan - the
// rule's, once the film's original language is known where the disc set
// no default, or the operator's own choice of tracks - and writes the
// summary with it. The title's earlier
// file stays until the new one has passed every check.
func Rerip(ctx context.Context, r run.Runner, c Config, res *Result, index int, plan tracks.Plan) error {
	var t *makemkv.Title
	for i := range res.Disc.Titles {
		if res.Disc.Titles[i].Index == index {
			t = &res.Disc.Titles[i]
		}
	}
	slot := -1
	for i := range res.Titles {
		if res.Titles[i].Index == index {
			slot = i
		}
	}
	if t == nil || slot < 0 {
		return fmt.Errorf("the job has no title %d", index)
	}
	backup := filepath.Join(res.Dir, "backup")
	if !exists(backup) {
		return fmt.Errorf("the job's backup is gone - title %d can't be ripped again", index)
	}
	old := res.Titles[slot].File
	if old != "" {
		if err := os.Rename(old, old+".old"); err != nil {
			return err
		}
	}
	if err := os.MkdirAll(filepath.Join(res.Dir, "raw"), 0o755); err != nil {
		return err
	}
	file, kept, err := ripTitle(ctx, r, c, res.Dir, backup, *t, plan)
	os.Remove(filepath.Join(res.Dir, "raw"))
	if err != nil {
		if old != "" {
			os.Rename(old+".old", old)
		}
		return fmt.Errorf("ripping title %d again: %w", index, err)
	}
	if old != "" {
		os.Remove(old + ".old")
	}
	res.Titles[slot].File, res.Titles[slot].Plan, res.Titles[slot].Status = file, kept, "ripped"
	return write(res)
}
