package page

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"

	"disc-rip/internal/job"
	"disc-rip/internal/makemkv"
	"disc-rip/internal/mkvmerge"
	"disc-rip/internal/run"
	"disc-rip/internal/tracks"
)

const yourChoice = "your choice"

// TrackChoice is the operator's own choice of a title's tracks, by stream.
type TrackChoice struct {
	Keep    []int `json:"keep"`
	Default int   `json:"default"` // the default audio, -1 for none picked
	Forced  []int `json:"forced,omitempty"`
}

// rulePlan is the track rule's plan for a title: with what the disc said
// of its default audio, and the film's original language once it is known.
func rulePlan(t job.Title, title makemkv.Title, lang string) tracks.Plan {
	h := tracks.NoHint
	if t.Hint != nil {
		h = *t.Hint
	}
	if lang != "" {
		h.OriginalLang = lang
	}
	return tracks.Choose(title, h)
}

// TrackPlan is which of a title's tracks filing keeps: the operator's
// choice, or the rule's until they make one. A nil plan, with why, is a
// title filed with every track it has.
func TrackPlan(res *job.Result, t job.Title, c *Choices) (*tracks.Plan, string, error) {
	if t.Note != "" {
		return nil, t.Note, nil
	}
	title := discTitle(res, t.Index)
	if title == nil {
		return nil, "its tracks can't be chosen: the disc's list has no such title", nil
	}
	if ch := c.Titles[t.Index].Tracks; ch != nil {
		p, err := ChosenPlan(*title, *ch)
		return &p, "", err
	}
	p := rulePlan(t, *title, c.OriginalLang)
	if err := p.Check(); err != nil {
		return nil, "every track kept: " + err.Error(), nil
	}
	return &p, "", nil
}

// asChoice is a plan as the form would send it back.
func asChoice(p tracks.Plan) TrackChoice {
	c := TrackChoice{Default: -1}
	for _, k := range p.Keep {
		c.Keep = append(c.Keep, k.Stream.Index)
		if k.Default {
			c.Default = k.Stream.Index
		}
		if k.Forced {
			c.Forced = append(c.Forced, k.Stream.Index)
		}
	}
	return c
}

// ChosenPlan is the operator's choice as a plan. The default must be a
// kept audio track and not an HD track's split core, forced marks only go
// on kept subtitles, and the plan needs a video and an audio track. With
// an error the plan is still what was asked for, to show.
func ChosenPlan(t makemkv.Title, c TrackChoice) (tracks.Plan, error) {
	var p tracks.Plan
	var bad error
	say := func(f string, a ...any) {
		if bad == nil {
			bad = fmt.Errorf(f, a...)
		}
	}
	hasDef := false
	for _, s := range t.Streams {
		def, forced := s.Index == c.Default, slices.Contains(c.Forced, s.Index)
		if !slices.Contains(c.Keep, s.Index) {
			if def {
				say("the default audio (track %d) isn't kept", s.Index)
			}
			if forced {
				say("track %d is marked forced but isn't kept", s.Index)
			}
			p.Drop = append(p.Drop, s)
			continue
		}
		if def && (s.Kind != makemkv.Audio || s.Has(makemkv.FlagCoreAudio)) {
			say("track %d can't be the default audio", s.Index)
		}
		if forced && s.Kind != makemkv.Subtitles {
			say("track %d isn't subtitles - only subtitles are forced", s.Index)
		}
		hasDef = hasDef || def
		p.Keep = append(p.Keep, tracks.Choice{Stream: s, Default: def, Forced: forced, Why: yourChoice})
	}
	if err := p.Check(); err != nil {
		say("%v", err)
	}
	if !hasDef {
		say("no default audio chosen")
	}
	return p, bad
}

// trackRow is one of a title's tracks on its page, as its plan has it.
type trackRow struct {
	makemkv.Stream
	Keep, Default, Forced bool
	CanDefault, CanForce  bool
	Notes                 []string
	Why                   string
}

func trackRows(title makemkv.Title, p tracks.Plan) []trackRow {
	var out []trackRow
	for _, s := range title.Streams {
		row := trackRow{Stream: s, CanForce: s.Kind == makemkv.Subtitles,
			CanDefault: s.Kind == makemkv.Audio && !s.Has(makemkv.FlagCoreAudio)}
		if s.Commentary() {
			row.Notes = append(row.Notes, "commentary")
		}
		if s.Has(makemkv.FlagCoreAudio) {
			row.Notes = append(row.Notes, "core of the HD track")
		}
		if s.Has(makemkv.FlagForcedSubtitles) {
			row.Notes = append(row.Notes, "forced on the disc")
		}
		for _, k := range p.Keep {
			if k.Stream.Index == s.Index {
				row.Keep, row.Default, row.Forced, row.Why = true, k.Default, k.Forced, k.Why
			}
		}
		out = append(out, row)
	}
	return out
}

// ready gives the file to file for a title: its rip, or that cut to the
// plan's tracks, or it and its parts joined. The notes are what to look at.
func ready(ctx context.Context, r run.Runner, f Filing, say func(string)) (string, []string, error) {
	switch {
	case f.Tracks == nil:
		return f.From, nil, nil
	case len(f.Parts) > 0:
		return join(ctx, r, f, say)
	}
	out, err := cut(ctx, r, f, false, say)
	return out, nil, err
}

// cut is the rip itself when it already is what the plan wants (unless
// always), or a new file beside it with the plan's tracks alone, checked.
// The rip stays until the disc is filed, so a choice can still change after
// a filing that stopped. A cut finished by an earlier filing with the same
// plan is used again.
func cut(ctx context.Context, r run.Runner, f Filing, always bool, say func(string)) (string, error) {
	in, err := mkvmerge.Identify(ctx, r, f.From)
	if err != nil {
		return "", err
	}
	if err := mkvmerge.Match(f.title, in); err != nil {
		return "", err
	}
	if !always && mkvmerge.Already(*f.Tracks, in.Duration(), in) {
		return f.From, nil
	}
	base := filepath.Join(filepath.Dir(f.From), fmt.Sprintf("cut%02d", f.Index))
	out, record := base+".mkv", base+".json"
	if b, err := os.ReadFile(record); err == nil {
		var was tracks.Plan
		if _, err := os.Stat(out); err == nil && json.Unmarshal(b, &was) == nil && reflect.DeepEqual(asChoice(was), asChoice(*f.Tracks)) {
			return out, nil
		}
	}
	os.Remove(record)
	say(fmt.Sprintf("writing title %d with the %d of its %d tracks you keep", f.Index, len(f.Tracks.Keep), len(in.Tracks)))
	_, err = mkvmerge.Write(ctx, r, mkvmerge.Args(*f.Tracks, f.From, out))
	if err == nil {
		var g mkvmerge.File
		if g, err = mkvmerge.Identify(ctx, r, out); err == nil {
			err = mkvmerge.Check(*f.Tracks, in.Duration(), g)
		}
	}
	var b []byte
	if err == nil {
		b, err = json.Marshal(f.Tracks)
	}
	if err == nil {
		err = os.WriteFile(record, b, 0o644)
	}
	if err != nil {
		os.Remove(out)
		os.Remove(record)
		return "", err
	}
	return out, nil
}
