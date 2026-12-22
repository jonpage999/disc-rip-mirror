package page

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"disc-rip/internal/job"
	"disc-rip/internal/makemkv"
	"disc-rip/internal/tracks"
)

const firstTrack = "the default audio: the first track"

// NeedsRerip says whether the job's title in slot i took its first audio
// track as the default only because nothing better was known, and the
// film's original language would now pick another.
func NeedsRerip(res *job.Result, i int, lang string) bool {
	t := res.Titles[i]
	if lang == "" || t.Plan == nil || t.Status != "ripped" {
		return false
	}
	var def *tracks.Choice
	for k := range t.Plan.Keep {
		if t.Plan.Keep[k].Default {
			def = &t.Plan.Keep[k]
		}
	}
	if def == nil || def.Why != firstTrack {
		return false
	}
	title := discTitle(res, t.Index)
	if title == nil {
		return false
	}
	s, _, ok := tracks.Default(*title, tracks.Hint{DiscRank: -1, OriginalLang: lang})
	return ok && s.Index != def.Stream.Index
}

func discTitle(res *job.Result, index int) *makemkv.Title {
	for k := range res.Disc.Titles {
		if res.Disc.Titles[k].Index == index {
			return &res.Disc.Titles[k]
		}
	}
	return nil
}

// Filed is what filing wrote, kept as filed.json in the job's folder.
type Filed struct {
	At    time.Time `json:"at"`
	Files []Filing  `json:"files"`
}

func filedPath(dir string) string { return filepath.Join(dir, "filed.json") }

// LoadFiled reads what a job filed; nil for a job not filed.
func LoadFiled(dir string) *Filed {
	b, err := os.ReadFile(filedPath(dir))
	if err != nil {
		return nil
	}
	var f Filed
	if json.Unmarshal(b, &f) != nil {
		return nil
	}
	return &f
}

// progress is a filing under way, kept as filing.json in the job's folder:
// the files the host's filer has already moved, so a filing stopped part
// way (a failed file, a stop) goes on from the next one.
type progress struct {
	Done []Filing `json:"done"`
}

func progressPath(dir string) string { return filepath.Join(dir, "filing.json") }

func loadProgress(dir string) progress {
	var p progress
	if b, err := os.ReadFile(progressPath(dir)); err == nil {
		json.Unmarshal(b, &p)
	}
	return p
}

func (p progress) save(dir string) error {
	b, err := json.Marshal(p)
	if err != nil {
		return err
	}
	tmp := progressPath(dir) + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, progressPath(dir))
}

func (p progress) moved(index int) bool {
	for _, f := range p.Done {
		if f.Index == index {
			return true
		}
	}
	return false
}

// Recover tidies what a stop left part-way, in every job of the work
// area: a title being ripped again given its first file back. Run at the
// page's start. A filing needs nothing: the host's filer runs outside the
// page, and a plan it hasn't answered is picked up by the next filing.
func Recover(work string, log func(string, ...any)) {
	entries, _ := os.ReadDir(work)
	for _, e := range entries {
		dir := filepath.Join(work, e.Name())
		olds, _ := filepath.Glob(filepath.Join(dir, "titles", "*.mkv.old"))
		for _, old := range olds {
			first := old[:len(old)-len(".old")]
			log("==> %s: a second rip was cut short - %s is put back", e.Name(), filepath.Base(first))
			os.Remove(first)
			os.Rename(old, first)
		}
		os.RemoveAll(filepath.Join(dir, "raw"))
	}
}

// Handoff is how the page hands a filing to the host's filer: the work
// area and the two libraries are separate mounts in the page's container,
// so a move between them would be a copy (minutes for a Blu-ray film).
// The filer - the service's own account, on the host, where the three
// trees are one filesystem - renames each file instead, music-ingest's
// way (operator, 2026-12-22 (Tue)). The page writes <job>.plan into Dir;
// the filer answers with <job>.done and removes the plan.
type Handoff struct {
	Dir     string        // the folder the filer watches
	Work    string        // the work area, as the page sees it
	Lib     Libraries     // the libraries, as the page sees them
	Timeout time.Duration // how long to wait for the filer's answer
	Poll    time.Duration // how often to look for it
}

// treeKey is a library as the plan names it.
func treeKey(tree string) (string, error) {
	switch tree {
	case "Movies":
		return "movies", nil
	case "TV Shows":
		return "tv", nil
	}
	return "", fmt.Errorf("no library %q", tree)
}

// planLines is the plan the filer reads, one file a line:
// <index> TAB <path in the work area> TAB <movies|tv> TAB <path in that library>.
func (h Handoff) planLines(job string, fs []Filing) ([]byte, error) {
	var b strings.Builder
	for _, f := range fs {
		src, err := filepath.Rel(h.Work, f.From)
		if err != nil || !strings.HasPrefix(src, job+"/") {
			return nil, fmt.Errorf("title %d: %s isn't in the job's folder", f.Index, f.From)
		}
		tree, err := treeKey(f.Tree)
		if err != nil {
			return nil, fmt.Errorf("title %d: %w", f.Index, err)
		}
		for _, field := range []string{src, f.Name} {
			if strings.ContainsAny(field, "\t\n\r") {
				return nil, fmt.Errorf("title %d: %q can't be said in a plan", f.Index, field)
			}
		}
		fmt.Fprintf(&b, "%d\t%s\t%s\t%s\n", f.Index, src, tree, f.Name)
	}
	return []byte(b.String()), nil
}

// answer is the filer's <job>.done: the indexes it moved, and the first
// that failed with why.
type answer struct {
	ok      []int
	failing bool
	failed  int
	failure string
}

func readAnswer(path string) (answer, error) {
	var a answer
	b, err := os.ReadFile(path)
	if err != nil {
		return a, err
	}
	for _, line := range strings.Split(strings.TrimRight(string(b), "\n"), "\n") {
		f := strings.SplitN(line, "\t", 3)
		if len(f) < 2 {
			continue
		}
		n, err := strconv.Atoi(f[1])
		if err != nil {
			continue
		}
		switch {
		case f[0] == "ok":
			a.ok = append(a.ok, n)
		case f[0] == "fail" && !a.failing:
			a.failing, a.failed = true, n
			if len(f) == 3 {
				a.failure = f[2]
			}
		}
	}
	return a, nil
}

// File hands each planned file not yet moved to the host's filer, which
// renames it into its library - never over a file that is there - then
// records what was filed and removes the job's backup, rips and previews,
// keeping only its summary, choices and record. A failure stops at that
// file: the files moved before it stay filed, and the next filing goes on
// from there.
func File(ctx context.Context, res *job.Result, plan []Filing, h Handoff, now time.Time, log func(string, ...any)) error {
	prog := loadProgress(res.Dir)
	name := filepath.Base(res.Dir)
	planFile := filepath.Join(h.Dir, name+".plan")
	doneFile := filepath.Join(h.Dir, name+".done")
	byIndex := map[int]Filing{}
	for _, f := range plan {
		byIndex[f.Index] = f
	}
	// take reads an answer into the progress: what moved, and what failed.
	take := func() error {
		a, err := readAnswer(doneFile)
		if err != nil {
			return err
		}
		for _, n := range a.ok {
			if f, ok := byIndex[n]; ok && !prog.moved(n) {
				log("==> filed title %d as %s/%s", n, f.Tree, f.Name)
				prog.Done = append(prog.Done, f)
			}
		}
		if err := prog.save(res.Dir); err != nil {
			return err
		}
		os.Remove(doneFile)
		if a.failing {
			if f, ok := byIndex[a.failed]; ok {
				return fmt.Errorf("filing title %d as %s/%s: %s", a.failed, f.Tree, f.Name, a.failure)
			}
			return fmt.Errorf("filing: the filer says %s", a.failure)
		}
		return nil
	}
	// An answer to an earlier filing the page didn't wait out (a stop).
	if _, err := os.Stat(doneFile); err == nil {
		if err := take(); err != nil {
			log("WARNING: the last filing stopped: %v - going on", err)
		}
	}
	var pending []Filing
	for _, f := range plan {
		if !prog.moved(f.Index) {
			pending = append(pending, f)
		}
	}
	if len(pending) > 0 {
		if _, err := os.Stat(planFile); err == nil {
			log("==> an earlier plan is still with the filer - waiting for its answer")
		} else {
			b, err := h.planLines(name, pending)
			if err != nil {
				return err
			}
			for _, f := range pending {
				log("==> filing title %d as %s/%s", f.Index, f.Tree, f.Name)
			}
			if err := os.MkdirAll(h.Dir, 0o755); err != nil {
				return err
			}
			if err := os.WriteFile(planFile+".tmp", b, 0o644); err != nil {
				return err
			}
			if err := os.Rename(planFile+".tmp", planFile); err != nil {
				return err
			}
		}
		if err := h.wait(ctx, planFile, doneFile); err != nil {
			return err
		}
		if err := take(); err != nil {
			return err
		}
		for _, f := range pending {
			if !prog.moved(f.Index) {
				return fmt.Errorf("the filer's answer didn't say title %d was moved - file again to go on", f.Index)
			}
		}
	}
	b, err := json.MarshalIndent(Filed{At: now.UTC(), Files: prog.Done}, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(filedPath(res.Dir), append(b, '\n'), 0o644); err != nil {
		return err
	}
	os.Remove(progressPath(res.Dir))
	for _, d := range []string{"backup", "titles", "previews", "raw"} {
		log("==> removing the job's %s", d)
		if err := os.RemoveAll(filepath.Join(res.Dir, d)); err != nil {
			log("WARNING: couldn't remove %s: %v", filepath.Join(res.Dir, d), err)
		}
	}
	return nil
}

// wait waits for the filer's answer: its <job>.done, the plan gone.
func (h Handoff) wait(ctx context.Context, planFile, doneFile string) error {
	poll := h.Poll
	if poll <= 0 {
		poll = 500 * time.Millisecond
	}
	deadline := time.Now().Add(h.Timeout)
	for {
		_, errPlan := os.Stat(planFile)
		if _, err := os.Stat(doneFile); err == nil && errPlan != nil {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("the filer hasn't answered in %s - nothing is lost: it files the plan when it runs, and filing again picks up its answer. Check: sudo systemctl --user -M video-rip@ status file.path file.service", h.Timeout)
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("stopped while the filer works - filing again picks up its answer: %w", ctx.Err())
		case <-time.After(poll):
		}
	}
}
