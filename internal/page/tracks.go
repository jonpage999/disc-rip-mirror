package page

import (
	"fmt"

	"disc-rip/internal/makemkv"
	"disc-rip/internal/tracks"
)

const yourChoice = "your choice"

// streamRow is one of a title's streams on its page, marked as its
// current plan has it.
type streamRow struct {
	makemkv.Stream
	Kept, Default, Forced, Core bool
}

func streamRows(t *makemkv.Title, p *tracks.Plan) []streamRow {
	var out []streamRow
	for _, s := range t.Streams {
		row := streamRow{Stream: s, Core: s.Has(makemkv.FlagCoreAudio)}
		if p != nil {
			for _, c := range p.Keep {
				if c.Stream.Index == s.Index {
					row.Kept, row.Default, row.Forced = true, c.Default, c.Forced
				}
			}
		}
		out = append(out, row)
	}
	return out
}

// ChosenPlan is the operator's own choice of a title's streams (the
// operator, 2026-12-22: a way to pick other tracks than the rule's,
// through the page): those to keep, the default audio among them, and the
// subtitles to mark forced. The default must be a kept audio track and
// not an HD track's split core, forced marks only go on kept subtitles,
// and the plan needs a video and an audio track.
func ChosenPlan(t makemkv.Title, keep map[int]bool, def int, forced map[int]bool) (tracks.Plan, error) {
	var p tracks.Plan
	hasDef := false
	for _, s := range t.Streams {
		if !keep[s.Index] {
			if s.Index == def {
				return tracks.Plan{}, fmt.Errorf("the default audio (stream %d) isn't kept", def)
			}
			if forced[s.Index] {
				return tracks.Plan{}, fmt.Errorf("stream %d is marked forced but isn't kept", s.Index)
			}
			p.Drop = append(p.Drop, s)
			continue
		}
		c := tracks.Choice{Stream: s, Why: yourChoice}
		if s.Index == def {
			if s.Kind != makemkv.Audio || s.Has(makemkv.FlagCoreAudio) {
				return tracks.Plan{}, fmt.Errorf("stream %d can't be the default audio: it is %s", def, describe(s))
			}
			c.Default, hasDef = true, true
		}
		if forced[s.Index] {
			if s.Kind != makemkv.Subtitles {
				return tracks.Plan{}, fmt.Errorf("stream %d is %s, not subtitles - only subtitles are forced", s.Index, describe(s))
			}
			c.Forced = true
		}
		p.Keep = append(p.Keep, c)
	}
	if err := p.Check(); err != nil {
		return tracks.Plan{}, err
	}
	if !hasDef {
		return tracks.Plan{}, fmt.Errorf("no default audio chosen")
	}
	return p, nil
}

func describe(s makemkv.Stream) string {
	if s.Has(makemkv.FlagCoreAudio) {
		return "the core of an HD audio track"
	}
	return "a " + string(s.Kind) + " stream"
}
