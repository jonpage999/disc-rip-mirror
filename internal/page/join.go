package page

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"disc-rip/internal/job"
	"disc-rip/internal/makemkv"
	"disc-rip/internal/mkvmerge"
	"disc-rip/internal/run"
	"disc-rip/internal/tracks"
)

// Part names a ripped title by its job's folder and its number: one that
// is joined on after another, a film over two discs made one file.
type Part struct {
	Job   string `json:"job"`
	Index int    `json:"index"`
}

func (p Part) String() string { return p.Job + "/" + strconv.Itoa(p.Index) }

func parsePart(s string) (Part, bool) {
	name, n, ok := strings.Cut(s, "/")
	i, err := strconv.Atoi(n)
	if !ok || err != nil || i < 0 || name == "" || strings.HasPrefix(name, ".") {
		return Part{}, false
	}
	return Part{Job: name, Index: i}, true
}

// PartFile is a part as filing joins it on: its rip, and the tracks chosen
// for it on its own disc's page.
type PartFile struct {
	Part
	Volume string       `json:"volume"`
	From   string       `json:"from"`
	Tracks *tracks.Plan `json:"tracks"`
	title  makemkv.Title
}

// partUse is a title another is joined onto.
type partUse struct {
	Part
	Volume string
	Filed  bool
}

// partsUsed is every title in the work area joined onto another, by the
// choices of the jobs not yet filed and the records of those that are.
func partsUsed(work string) map[Part][]partUse {
	out := map[Part][]partUse{}
	entries, err := os.ReadDir(work)
	if err != nil {
		return out
	}
	for _, e := range entries {
		dir := filepath.Join(work, e.Name())
		if !e.IsDir() {
			continue
		}
		res, err := job.Load(dir)
		if err != nil {
			continue
		}
		if filed := LoadFiled(dir); filed != nil {
			for _, f := range filed.Files {
				for _, p := range f.Parts {
					out[p.Part] = append(out[p.Part], partUse{Part{e.Name(), f.Index}, res.Disc.Volume, true})
				}
			}
			continue
		}
		c, err := LoadChoices(dir)
		if err != nil {
			continue
		}
		for i, ch := range c.Titles {
			for _, p := range ch.Parts {
				out[p] = append(out[p], partUse{Part{e.Name(), i}, res.Disc.Volume, false})
			}
		}
	}
	return out
}

// parts are the titles joined on after t, each checked: ripped and not
// filed, joined nowhere else, and its kept tracks in line with keep, t's.
func parts(res *job.Result, t job.Title, c *Choices, keep *tracks.Plan, used map[Part][]partUse) ([]PartFile, error) {
	work, name := filepath.Dir(res.Dir), filepath.Base(res.Dir)
	self := Part{name, t.Index}
	if keep == nil {
		return nil, errors.New("its tracks can't be chosen, so nothing can be joined onto it")
	}
	var out []PartFile
	for n, p := range c.Titles[t.Index].Parts {
		pres, pc := res, c
		if p.Job != name {
			var err error
			if pres, err = job.Load(filepath.Join(work, p.Job)); err != nil {
				return nil, fmt.Errorf("its part %d, title %d of %s, isn't in the inbox any more", n+2, p.Index, p.Job)
			}
			if pc, err = LoadChoices(pres.Dir); err != nil {
				return nil, err
			}
		}
		say := func(f string, a ...any) error {
			return fmt.Errorf("its part %d, title %d of %s: %s", n+2, p.Index, pres.Disc.Volume, fmt.Sprintf(f, a...))
		}
		var pt *job.Title
		for _, r := range ripped(pres) {
			if r.Index == p.Index {
				pt = &r
			}
		}
		switch {
		case p == self:
			return nil, say("it can't be joined onto itself")
		case pt == nil:
			return nil, say("it wasn't ripped")
		case LoadFiled(pres.Dir) != nil || loadProgress(pres.Dir).moved(p.Index):
			return nil, say("it is filed already")
		case len(pc.Titles[p.Index].Parts) > 0:
			return nil, say("it has parts of its own - choose them all on the first")
		case len(used[p]) > 1:
			return nil, say("it is joined on more than once")
		}
		// The part's disc needn't be identified: the film is known here.
		lang := *pc
		if lang.OriginalLang == "" {
			lang.OriginalLang = c.OriginalLang
		}
		plan, why, err := TrackPlan(pres, *pt, &lang)
		if err != nil {
			return nil, say("%v", err)
		}
		if plan == nil {
			return nil, say("%s", why)
		}
		if err := lineUp(*keep, *plan); err != nil {
			return nil, say("%v - choose tracks that match, on either disc's page", err)
		}
		out = append(out, PartFile{Part: p, Volume: pres.Disc.Volume, From: pt.File, Tracks: plan, title: *discTitle(pres, p.Index)})
	}
	return out, nil
}

// lineUp holds a part's kept tracks to the first's: as many, and each the
// same kind, language and format as the one it goes on after.
func lineUp(first, part tracks.Plan) error {
	what := func(s makemkv.Stream) string {
		w := string(s.Kind)
		if s.Lang != "" {
			w += " " + s.Lang
		}
		w += " " + s.Codec
		if s.Channels > 0 {
			w += fmt.Sprintf(" %d channels", s.Channels)
		}
		return w
	}
	for i := range max(len(first.Keep), len(part.Keep)) {
		switch {
		case i >= len(part.Keep):
			return fmt.Errorf("it keeps %d tracks and the first part %d: nothing here goes after %s", len(part.Keep), len(first.Keep), what(first.Keep[i].Stream))
		case i >= len(first.Keep):
			return fmt.Errorf("it keeps %d tracks and the first part %d: %s has nothing to go after", len(part.Keep), len(first.Keep), what(part.Keep[i].Stream))
		}
		if a, b := what(first.Keep[i].Stream), what(part.Keep[i].Stream); a != b {
			return fmt.Errorf("kept track %d is %s, the first part's %s", i+1, b, a)
		}
	}
	return nil
}

// joined is what a joined file was made from, kept beside it.
type joined struct {
	Tracks TrackChoice   `json:"tracks"`
	Parts  []Part        `json:"parts"`
	Each   []TrackChoice `json:"each"`
	Notes  []string      `json:"notes"`
}

// join writes a title and its parts as one file beside the title's rip,
// nothing re-encoded: each cut to its kept tracks first, which says how far
// each runs on past its picture, then put together with that taken off. The
// picture must be as long as the parts' together: longer is a gap, shorter
// a loss. One finished by an earlier filing of the same choices is used
// again. The rips stay until the disc is filed.
func join(ctx context.Context, r run.Runner, f Filing, say func(string)) (string, []string, error) {
	was := joined{Tracks: asChoice(*f.Tracks)}
	all := []Filing{{Index: f.Index, From: f.From, Tracks: f.Tracks, title: f.title}}
	for _, p := range f.Parts {
		was.Parts = append(was.Parts, p.Part)
		was.Each = append(was.Each, asChoice(*p.Tracks))
		all = append(all, Filing{Index: p.Index, From: p.From, Tracks: p.Tracks, title: p.title})
	}
	base := filepath.Join(filepath.Dir(f.From), fmt.Sprintf("joined%02d", f.Index))
	out, record := base+".mkv", base+".json"
	if b, err := os.ReadFile(record); err == nil {
		var old joined
		if _, err := os.Stat(out); err == nil && json.Unmarshal(b, &old) == nil {
			notes := old.Notes
			if old.Notes = nil; reflect.DeepEqual(old, was) {
				return out, notes, nil
			}
		}
	}
	os.Remove(record)
	fail := func(err error) (string, []string, error) {
		os.Remove(out)
		os.Remove(record)
		return "", nil, err
	}
	var in []mkvmerge.Input
	var cuts []string
	var picture time.Duration
	var chapters []time.Duration
	for n, p := range all {
		path, err := cut(ctx, r, p, true, func(what string) { say(fmt.Sprintf("part %d of %d: %s", n+1, len(all), what)) })
		if err != nil {
			return fail(fmt.Errorf("part %d: %w", n+1, err))
		}
		cuts = append(cuts, path)
		file, err := mkvmerge.Identify(ctx, r, path)
		if err != nil {
			return fail(err)
		}
		long, err := file.Picture()
		if err != nil {
			return fail(fmt.Errorf("part %d: %w", n+1, err))
		}
		if n > 0 {
			was.Notes = append(was.Notes, "part "+strconv.Itoa(n+1)+" starts at "+clock(picture)+": play the file over that point")
		}
		starts, err := mkvmerge.Chapters(ctx, r, path)
		if err != nil {
			return fail(fmt.Errorf("part %d's chapters: %w", n+1, err))
		}
		for _, c := range starts {
			chapters = append(chapters, picture+c)
		}
		in = append(in, mkvmerge.Input{Path: path, Tracks: len(file.Tracks), Over: max(0, file.Duration()-long)})
		picture += long
	}
	say(fmt.Sprintf("joining title %d's %d parts into one file", f.Index, len(all)))
	list := ""
	if len(chapters) > 0 {
		list = base + ".chapters"
		if err := os.WriteFile(list, []byte(mkvmerge.ChaptersFile(chapters)), 0o644); err != nil {
			return fail(err)
		}
		defer os.Remove(list)
	}
	warnings, err := mkvmerge.Write(ctx, r, mkvmerge.JoinArgs(in, list, out))
	if err != nil {
		return fail(err)
	}
	for _, w := range warnings {
		was.Notes = append(was.Notes, "mkvmerge says: "+w)
	}
	g, err := mkvmerge.Identify(ctx, r, out)
	if err != nil {
		return fail(err)
	}
	// Its length is the picture's and what any part ran over by.
	if err := mkvmerge.Check(*f.Tracks, g.Duration(), g); err != nil {
		return fail(err)
	}
	long, err := g.Picture()
	if err != nil {
		return fail(err)
	}
	if (long - picture).Abs() > time.Second {
		return fail(fmt.Errorf("the joined picture is %s long, its parts' %s", long.Round(time.Second), picture.Round(time.Second)))
	}
	b, err := json.Marshal(was)
	if err == nil {
		err = os.WriteFile(record, b, 0o644)
	}
	if err != nil {
		return fail(err)
	}
	// The rips are still there; what was cut from them for this is done with.
	for _, c := range cuts {
		os.Remove(c)
		os.Remove(strings.TrimSuffix(c, ".mkv") + ".json")
	}
	return out, was.Notes, nil
}

// partsFiled closes each other disc whose every ripped title went into the
// files just filed: recorded as filed, its rips removed. A disc with titles
// left stays for them.
func partsFiled(res *job.Result, done []Filing, now time.Time, log func(string, ...any)) error {
	from := map[string]map[int]Filing{}
	for _, f := range done {
		for _, p := range f.Parts {
			if p.Job == filepath.Base(res.Dir) {
				continue
			}
			if from[p.Job] == nil {
				from[p.Job] = map[int]Filing{}
			}
			from[p.Job][p.Index] = Filing{Index: p.Index, From: p.From, To: f.To, Tree: f.Tree, Name: f.Name, Tracks: p.Tracks}
		}
	}
	for name, titles := range from {
		pres, err := job.Load(filepath.Join(filepath.Dir(res.Dir), name))
		if err != nil {
			log("WARNING: %s, joined into this filing, can't be read to close it: %v", name, err)
			continue
		}
		if LoadFiled(pres.Dir) != nil {
			continue
		}
		var files []Filing
		for _, t := range ripped(pres) {
			if f, ok := titles[t.Index]; ok {
				files = append(files, f)
			}
		}
		if len(files) < len(ripped(pres)) {
			log("==> %s has other titles ripped: it stays for them", name)
			continue
		}
		if err := recordFiled(pres.Dir, files, now); err != nil {
			return err
		}
		removeRips(pres.Dir, log)
	}
	return nil
}

// partOption is a ripped title that can be chosen as a part.
type partOption struct{ Value, Label string }

// partOptions is every ripped title not yet filed, by disc.
func partOptions(work string) []partOption {
	var out []partOption
	entries, err := os.ReadDir(work)
	if err != nil {
		return nil
	}
	for _, e := range entries {
		dir := filepath.Join(work, e.Name())
		if !e.IsDir() || LoadFiled(dir) != nil {
			continue
		}
		res, err := job.Load(dir)
		if err != nil {
			continue
		}
		for _, t := range ripped(res) {
			out = append(out, partOption{Part{e.Name(), t.Index}.String(),
				fmt.Sprintf("%s: title %d, %s (%s)", res.Disc.Volume, t.Index, clock(t.Duration), e.Name())})
		}
	}
	return out
}

// partSelect is one of a title's part choices: what it is set to, and what
// it can be.
type partSelect struct {
	N        int
	Selected string
	Options  []partOption
}

// partSelects is a choice for each part a title has and one more. A part
// no longer there is still shown, so saving doesn't drop it unsaid.
func partSelects(self Part, chosen []Part, options []partOption) []partSelect {
	var can []partOption
	for _, o := range options {
		if o.Value != self.String() {
			can = append(can, o)
		}
	}
	if len(can) == 0 && len(chosen) == 0 {
		return nil
	}
	var out []partSelect
	for i := range len(chosen) + 1 {
		s := partSelect{N: i + 2, Options: can}
		if i < len(chosen) {
			s.Selected = chosen[i].String()
			if !slices.ContainsFunc(can, func(o partOption) bool { return o.Value == s.Selected }) {
				s.Options = append(slices.Clone(can), partOption{s.Selected, s.Selected + " - not in the inbox any more"})
			}
		}
		out = append(out, s)
	}
	return out
}

// allUsed is the disc a job's every ripped title is joined onto, "" when it
// has one of its own.
func allUsed(res *job.Result, used map[Part][]partUse) string {
	onto := ""
	for _, t := range ripped(res) {
		u := used[Part{filepath.Base(res.Dir), t.Index}]
		if len(u) == 0 || u[0].Job == filepath.Base(res.Dir) {
			return ""
		}
		onto = u[0].Volume
	}
	return onto
}
