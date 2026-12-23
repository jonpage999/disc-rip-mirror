package job

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"
)

// A disc is ripped in two halves, met through files in its folder: the rip
// leaves disc.json - what is on the disc - and waits; the page writes
// picks.json, the titles to rip; progress.json says how far the rip is, its
// time renewed while the rip is alive.
const (
	discFile     = "disc.json"
	picksFile    = "picks.json"
	progressFile = "progress.json"
	summaryFile  = "summary.json"
	partialFile  = "partial.json" // the summary so far, after each title
	ripLog       = "rip.log"      // MakeMKV's own progress, while it rips
)

// beat is how often a rip renews progress.json; Stale is the age at which
// the page takes the rip for dead.
const (
	beat  = 10 * time.Second
	Stale = 2 * time.Minute
)

// Picks is the page's answer: the titles to rip, none to let the disc go.
type Picks struct {
	Titles []int `json:"titles"`
}

// Progress is how far a rip has got.
type Progress struct {
	Waiting bool `json:"waiting"`
	Title   int  `json:"title"` // being ripped now; -1 for all in one run
	N       int  `json:"n"`     // the how-manyth it is
	Of      int  `json:"of"`

	Started time.Time `json:"started,omitzero"`  // this title's rip
	What    string    `json:"what,omitempty"`    // MakeMKV's words for its step
	Percent int       `json:"percent,omitempty"` // of that step
}

var (
	errNone  = errors.New("no title was picked")
	errLetGo = errors.New("disarmed before any title was picked")
)

func writeJSON(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	// 0666: the inbox is two services', and its default ACL grants no more
	// than the mode asks for.
	if err := os.WriteFile(path+".tmp", append(b, '\n'), 0o666); err != nil {
		return err
	}
	return os.Rename(path+".tmp", path)
}

// WritePicks leaves the page's answer for a disc, once: the rip takes the
// first it sees. Every title must be on the disc's list.
func WritePicks(res *Result, titles []int) error {
	if err := onDisc(res, titles); err != nil {
		return err
	}
	if _, ok, _ := LoadPicks(res.Dir); ok {
		return errors.New("this disc's titles are picked already")
	}
	if titles == nil {
		titles = []int{}
	}
	return writeJSON(filepath.Join(res.Dir, picksFile), Picks{Titles: titles})
}

func onDisc(res *Result, titles []int) error {
	for i, n := range titles {
		if !slices.ContainsFunc(res.Disc.Titles, func(t discTitle) bool { return t.Index == n }) {
			return fmt.Errorf("title %d isn't on the disc", n)
		}
		if slices.Contains(titles[:i], n) {
			return fmt.Errorf("title %d is picked twice", n)
		}
	}
	return nil
}

// LoadPicks reads the page's answer; false when there is none yet.
func LoadPicks(dir string) (Picks, bool, error) {
	var p Picks
	b, err := os.ReadFile(filepath.Join(dir, picksFile))
	if errors.Is(err, fs.ErrNotExist) {
		return p, false, nil
	}
	if err == nil {
		err = json.Unmarshal(b, &p)
	}
	return p, err == nil, err
}

// LoadProgress reads how far a disc's rip has got, and when it last said so.
func LoadProgress(dir string) (Progress, time.Time) {
	var p Progress
	path := filepath.Join(dir, progressFile)
	fi, err := os.Stat(path)
	if err != nil {
		return p, time.Time{}
	}
	if b, err := os.ReadFile(path); err == nil {
		json.Unmarshal(b, &p)
	}
	return p, fi.ModTime()
}

// waitForPicks waits for the page's answer, as long as the arming lasts:
// its file (c.Armed) gone - disarmed, or 04:00 - lets the disc go.
func (c Config) waitForPicks(ctx context.Context, res *Result) ([]int, error) {
	c.logf("==> waiting for the titles to rip to be picked on the page")
	c.event("waiting\t" + res.Disc.Volume)
	defer c.event("done\t")
	poll := c.Poll
	if poll <= 0 {
		poll = 2 * time.Second
	}
	for {
		p, ok, err := LoadPicks(res.Dir)
		if err != nil {
			return nil, fmt.Errorf("the picks can't be read: %w", err)
		}
		if ok {
			if err := onDisc(res, p.Titles); err != nil {
				return nil, fmt.Errorf("the picks: %w", err)
			}
			if len(p.Titles) == 0 {
				return nil, errNone
			}
			slices.Sort(p.Titles)
			c.logf("==> picked: titles %v", p.Titles)
			return p.Titles, nil
		}
		if c.Armed != "" && !exists(c.Armed) {
			return nil, errLetGo
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(poll):
		}
	}
}

// event tells the host's side, through a file it watches, that a disc is
// waiting for its picks or no longer is.
func (c Config) event(line string) {
	if c.Event == "" {
		return
	}
	err := os.WriteFile(c.Event+".new", []byte(line+"\n"), 0o644)
	if err == nil {
		err = os.Rename(c.Event+".new", c.Event)
	}
	if err != nil {
		c.logf("WARNING: %s can't be written, so no login notice: %v", c.Event, err)
	}
}

// progressMu keeps a beat from putting back what progress has just replaced.
var progressMu sync.Mutex

func (c Config) progress(res *Result, p Progress) {
	progressMu.Lock()
	defer progressMu.Unlock()
	if err := writeJSON(filepath.Join(res.Dir, progressFile), p); err != nil {
		c.logf("WARNING: the page can't be told how far this is: %v", err)
	}
}

// follow says how far MakeMKV has got with a rip, from the progress file it
// writes, until stopped.
func (c Config) follow(res *Result, p Progress) (stop func()) {
	log := filepath.Join(res.Dir, ripLog)
	os.Remove(log)
	p.Started = time.Now()
	c.progress(res, p)
	stopped := every(2*time.Second, func() {
		if what, percent := parseProgress(log); what != p.What || percent != p.Percent {
			p.What, p.Percent = what, percent
			c.progress(res, p)
		}
	})
	return func() {
		stopped()
		os.Remove(log)
	}
}

// every calls do every so often until stopped, which waits for the last.
func every(d time.Duration, do func()) (stop func()) {
	done, ended := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(ended)
		for {
			select {
			case <-done:
				return
			case <-time.After(d):
				do()
			}
		}
	}()
	return func() { close(done); <-ended }
}

// keepBeating renews progress.json until stopped, writing it again rather
// than setting its time: on the box the inbox's owner takes each file over
// as it arrives, and only a file's owner may set its time (the page said a
// rip was dead two minutes into Titanic, 2026-12-23 (Wed)).
func keepBeating(dir string, often time.Duration) (stop func()) {
	path := filepath.Join(dir, progressFile)
	return every(often, func() {
		progressMu.Lock()
		defer progressMu.Unlock()
		if b, err := os.ReadFile(path); err == nil {
			writeJSON(path, json.RawMessage(b))
		}
	})
}

// Recover makes a rip that died the disc it had got to: its finished titles
// kept, to be organised. False when it had finished none.
func Recover(dir string) bool {
	res, err := load(dir, partialFile)
	if err != nil {
		// Finished files with no readable record are still never removed.
		left, _ := filepath.Glob(filepath.Join(dir, "titles", "*.mkv"))
		return len(left) > 0
	}
	kept := false
	for _, t := range res.Titles {
		kept = kept || t.File != ""
	}
	if !kept {
		return false
	}
	if err := os.Rename(filepath.Join(dir, partialFile), filepath.Join(dir, summaryFile)); err == nil {
		os.Remove(filepath.Join(dir, progressFile))
	}
	return true
}

// sweep clears what a rip that died left: a folder with a disc's list and
// no summary, removed unless it has finished titles. One rip runs at a
// time, so none of them is alive.
func sweep(c Config) {
	entries, err := os.ReadDir(c.Work)
	if err != nil {
		return
	}
	for _, e := range entries {
		dir := filepath.Join(c.Work, e.Name())
		if !e.IsDir() || !exists(filepath.Join(dir, discFile)) || exists(filepath.Join(dir, summaryFile)) {
			continue
		}
		if Recover(dir) {
			c.logf("==> %s: a rip that stopped part-way - its finished titles are kept", dir)
			continue
		}
		c.logf("==> removing %s, left by a rip that stopped part-way", dir)
		if err := os.RemoveAll(dir); err != nil {
			c.logf("WARNING: %v", err)
		}
	}
}
