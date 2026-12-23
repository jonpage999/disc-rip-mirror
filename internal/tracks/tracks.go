// Package tracks suggests which of a title's streams to keep, by the
// operator's rule (2026-12-22): the video; every English audio track,
// commentary included; the disc's default audio track, always, kept as the
// default; every English subtitle; and forced subtitles, in any language,
// kept as forced. Everything else is dropped.
package tracks

import (
	"fmt"

	"disc-rip/internal/makemkv"
)

// English is MakeMKV's language code for it.
const English = "eng"

// Choice is one kept stream and how it is marked in the file.
type Choice struct {
	Stream  makemkv.Stream `json:"stream"`
	Default bool           `json:"default"`
	Forced  bool           `json:"forced"`
	Why     string         `json:"why"`
}

// Plan is what a title keeps, and what it drops with why.
type Plan struct {
	Keep []Choice         `json:"keep"`
	Drop []makemkv.Stream `json:"drop"`
}

// Hint is what is known of a title's default audio beyond the streams:
// the disc's own command (DiscRank, the stream's rank among the title's
// audio streams, -1 for none) and the film's original language (from
// TMDB, ISO 639-1 or 639-2, "" for unknown).
type Hint struct {
	DiscRank     int    `json:"disc_rank"`
	DiscWhere    string `json:"disc_where,omitempty"`
	OriginalLang string `json:"original_language,omitempty"`
}

// NoHint is a title with nothing known but its streams.
var NoHint = Hint{DiscRank: -1}

// iso6391 maps the common two-letter codes TMDB gives to the three-letter
// ones a disc's streams carry - both the bibliographic and terminological
// forms where they differ.
var iso6391 = map[string][]string{
	"en": {"eng"}, "fr": {"fra", "fre"}, "de": {"deu", "ger"}, "es": {"spa"}, "it": {"ita"},
	"ja": {"jpn"}, "zh": {"zho", "chi"}, "ko": {"kor"}, "ru": {"rus"}, "pt": {"por"},
	"nl": {"nld", "dut"}, "sv": {"swe"}, "da": {"dan"}, "no": {"nor"}, "fi": {"fin"},
	"pl": {"pol"}, "hi": {"hin"}, "cs": {"ces", "cze"}, "el": {"ell", "gre"}, "tr": {"tur"},
	"he": {"heb"}, "ar": {"ara"}, "th": {"tha"}, "hu": {"hun"}, "is": {"isl", "ice"},
}

func langIs(code, lang string) bool {
	if code == "" || lang == "" {
		return false
	}
	if code == lang {
		return true
	}
	for _, c := range iso6391[lang] {
		if c == code {
			return true
		}
	}
	// A disc's bibliographic code against a terminological hint, or back.
	for _, cs := range iso6391 {
		in := func(x string) bool {
			for _, c := range cs {
				if c == x {
					return true
				}
			}
			return false
		}
		if in(code) && in(lang) {
			return true
		}
	}
	return false
}

// Default is the title's default audio track and why (the operator,
// 2026-12-22): the disc's own Set Audio Stream command where it can be
// read; with none, the first audio track in the film's original language;
// failing that, the first audio track. MakeMKV's own "d" mark is not used:
// it marks the first track it writes, not the disc's choice. A core split
// from an HD track is never the default - its HD track is - nor is a
// Blu-ray's secondary audio (commentary mixed in by the player), which a
// disc's stream numbers don't count among the primary ones.
func Default(t makemkv.Title, h Hint) (makemkv.Stream, string, bool) {
	var audio []makemkv.Stream
	for _, s := range t.Streams {
		if s.Kind == makemkv.Audio && !s.Has(makemkv.FlagCoreAudio) && !s.Has(makemkv.FlagSecondaryAudio) {
			audio = append(audio, s)
		}
	}
	if len(audio) == 0 {
		return makemkv.Stream{}, "", false
	}
	if h.DiscRank >= 0 && h.DiscRank < len(audio) {
		return audio[h.DiscRank], "the disc's default audio (" + h.DiscWhere + ")", true
	}
	for _, s := range audio {
		if langIs(s.Lang, h.OriginalLang) {
			return s, "the default audio: the film's original language", true
		}
	}
	return audio[0], "the default audio: the first track", true
}

// Choose applies the rule to one title.
func Choose(t makemkv.Title, h Hint) Plan {
	var p Plan
	def, defWhy, hasDef := Default(t, h)
	video := false
	keptAudio := map[int]bool{}
	for i, s := range t.Streams {
		c := Choice{Stream: s}
		switch s.Kind {
		case makemkv.Video:
			// The main picture only: a Blu-ray 3D title's second view
			// (MVC) is a second video stream nothing here plays.
			if !video {
				video, c.Why = true, "the video"
			}
		case makemkv.Audio:
			switch {
			case s.Has(makemkv.FlagCoreAudio):
				// The AC3 or DTS core MakeMKV splits from an HD track:
				// kept with it, so a player that can't decode TrueHD or
				// DTS-HD plays the core rather than the server
				// transcoding.
				if i > 0 && keptAudio[i-1] && t.Streams[i-1].Has(makemkv.FlagHasCoreAudio) {
					c.Why = "the core of the track before it"
				}
			case hasDef && s.Index == def.Index:
				c.Default, c.Why = true, defWhy
			case s.Lang == English && s.Commentary():
				c.Why = "English commentary"
			case s.Lang == English:
				c.Why = "English audio"
			}
			if c.Why != "" {
				keptAudio[i] = true
			}
		case makemkv.Subtitles:
			switch {
			case s.Has(makemkv.FlagForcedSubtitles) && s.Lang == English:
				c.Forced, c.Why = true, "forced English subtitles"
			case s.Has(makemkv.FlagForcedSubtitles) && hasDef && s.Lang != "" && s.Lang == def.Lang:
				c.Forced, c.Why = true, "forced subtitles in the default audio's language"
			case s.Lang == English:
				c.Why = "English subtitles"
			}
		}
		if c.Why == "" {
			p.Drop = append(p.Drop, s)
		} else {
			p.Keep = append(p.Keep, c)
		}
	}
	return p
}

// Check says what makes a plan unfit to rip as it is: no video, or no
// audio at all.
func (p Plan) Check() error {
	var video, audio bool
	for _, c := range p.Keep {
		video = video || c.Stream.Kind == makemkv.Video
		audio = audio || c.Stream.Kind == makemkv.Audio
	}
	if !video {
		return fmt.Errorf("no video stream")
	}
	if !audio {
		return fmt.Errorf("no audio stream")
	}
	return nil
}
