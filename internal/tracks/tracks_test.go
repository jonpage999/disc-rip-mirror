package tracks

import (
	"os"
	"testing"

	"disc-rip/internal/makemkv"
)

func bluray(t *testing.T) makemkv.Title {
	t.Helper()
	f, err := os.Open("../makemkv/testdata/film-bluray.txt")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	d, err := makemkv.Parse(f)
	if err != nil {
		t.Fatal(err)
	}
	return d.Titles[0]
}

func kept(p Plan) map[int]Choice {
	m := map[int]Choice{}
	for _, c := range p.Keep {
		m[c.Stream.Index] = c
	}
	return m
}

// The rule against a film whose default audio is French: French TrueHD
// kept as the default with its core, the English dub and commentary kept,
// German dropped; English and forced subtitles kept, forced French too,
// plain French and German dropped.
func TestChooseByTheOperatorsRule(t *testing.T) {
	p := Choose(bluray(t), NoHint)
	k := kept(p)
	want := map[int]string{
		0: "the video",
		1: "the default audio: the first track",
		2: "the core of the track before it",
		3: "English audio",
		4: "English commentary",
		6: "English subtitles",
		8: "forced English subtitles",
		9: "forced subtitles in the default audio's language",
	}
	if len(k) != len(want) {
		t.Errorf("kept %d streams, want %d: %+v", len(k), len(want), p.Keep)
	}
	for i, why := range want {
		if k[i].Why != why {
			t.Errorf("stream %d: %q, want %q", i, k[i].Why, why)
		}
	}
	for i, c := range k {
		if c.Default != (i == 1) {
			t.Errorf("stream %d default=%v", i, c.Default)
		}
		if c.Forced != (i == 8 || i == 9) {
			t.Errorf("stream %d forced=%v", i, c.Forced)
		}
	}
	var dropped []int
	for _, s := range p.Drop {
		dropped = append(dropped, s.Index)
	}
	if len(dropped) != 3 || dropped[0] != 5 || dropped[1] != 7 || dropped[2] != 10 {
		t.Errorf("dropped %v, want [5 7 10]", dropped)
	}
	if err := p.Check(); err != nil {
		t.Error(err)
	}
}

// A core whose HD track is dropped goes with it.
func TestCoreOfADroppedTrackIsDropped(t *testing.T) {
	ti := makemkv.Title{Streams: []makemkv.Stream{
		{Index: 0, Kind: makemkv.Video},
		{Index: 1, Kind: makemkv.Audio, Lang: "eng"},
		{Index: 2, Kind: makemkv.Audio, Lang: "deu", Flags: makemkv.FlagHasCoreAudio},
		{Index: 3, Kind: makemkv.Audio, Lang: "deu", Flags: makemkv.FlagCoreAudio | makemkv.FlagDerivedStream},
	}}
	k := kept(Choose(ti, NoHint))
	if _, ok := k[2]; ok {
		t.Error("German HD kept")
	}
	if _, ok := k[3]; ok {
		t.Error("the core of a dropped track kept")
	}
	if !k[1].Default {
		t.Error("the first audio isn't the default")
	}
}

// An English-only DVD, as the spike's: everything kept, the first audio
// the default.
func TestEnglishDVDKeepsAll(t *testing.T) {
	ti := makemkv.Title{Streams: []makemkv.Stream{
		{Index: 0, Kind: makemkv.Video},
		{Index: 1, Kind: makemkv.Audio, Lang: "eng"},
		{Index: 2, Kind: makemkv.Subtitles, Lang: "eng"},
	}}
	p := Choose(ti, NoHint)
	if len(p.Keep) != 3 || len(p.Drop) != 0 || !p.Keep[1].Default {
		t.Errorf("%+v", p)
	}
}

// Forced subtitles in a language that is neither English nor the default
// audio's are dropped.
func TestForcedInAnotherLanguageDropped(t *testing.T) {
	p := Choose(makemkv.Title{Streams: []makemkv.Stream{
		{Index: 0, Kind: makemkv.Video},
		{Index: 1, Kind: makemkv.Audio, Lang: "eng"},
		{Index: 2, Kind: makemkv.Subtitles, Lang: "spa", Flags: makemkv.FlagForcedSubtitles},
		{Index: 3, Kind: makemkv.Subtitles, Lang: "eng", Flags: makemkv.FlagForcedSubtitles},
	}}, NoHint)
	if len(p.Drop) != 1 || p.Drop[0].Index != 2 {
		t.Errorf("%+v", p)
	}
}

func TestCheckRefusesNoVideoOrAudio(t *testing.T) {
	if err := Choose(makemkv.Title{Streams: []makemkv.Stream{{Kind: makemkv.Audio, Lang: "eng"}}}, NoHint).Check(); err == nil {
		t.Error("no video passed")
	}
	if err := Choose(makemkv.Title{Streams: []makemkv.Stream{{Kind: makemkv.Video}}}, NoHint).Check(); err == nil {
		t.Error("no audio passed")
	}
}

// Only the first video is the picture; a second (3D's MVC view) is dropped.
func TestSecondVideoDropped(t *testing.T) {
	p := Choose(makemkv.Title{Streams: []makemkv.Stream{
		{Index: 0, Kind: makemkv.Video}, {Index: 1, Kind: makemkv.Video}, {Index: 2, Kind: makemkv.Audio},
	}}, NoHint)
	if len(p.Drop) != 1 || p.Drop[0].Index != 1 {
		t.Errorf("%+v", p)
	}
}

// The default's chain: the disc's command, then the original language,
// then the first track - a core or secondary audio never counted.
func TestDefaultChain(t *testing.T) {
	ti := makemkv.Title{Streams: []makemkv.Stream{
		{Index: 0, Kind: makemkv.Video},
		{Index: 1, Kind: makemkv.Audio, Lang: "eng", Flags: makemkv.FlagHasCoreAudio},
		{Index: 2, Kind: makemkv.Audio, Lang: "eng", Flags: makemkv.FlagCoreAudio},
		{Index: 3, Kind: makemkv.Audio, Lang: "eng", Flags: makemkv.FlagSecondaryAudio},
		{Index: 4, Kind: makemkv.Audio, Lang: "fre"},
		{Index: 5, Kind: makemkv.Audio, Lang: "ita"},
	}}
	for _, c := range []struct {
		name  string
		h     Hint
		index int
		why   string
	}{
		{"the disc's", Hint{DiscRank: 2, DiscWhere: "movie object 3", OriginalLang: "fr"}, 5, "the disc's default audio (movie object 3)"},
		{"original, two-letter against bibliographic", Hint{DiscRank: -1, OriginalLang: "fr"}, 4, "the default audio: the film's original language"},
		{"original, terminological against bibliographic", Hint{DiscRank: -1, OriginalLang: "fra"}, 4, "the default audio: the film's original language"},
		{"a language not on the disc", Hint{DiscRank: -1, OriginalLang: "ja"}, 1, "the default audio: the first track"},
		{"a disc rank past the streams", Hint{DiscRank: 7}, 1, "the default audio: the first track"},
		{"nothing known", NoHint, 1, "the default audio: the first track"},
	} {
		s, why, ok := Default(ti, c.h)
		if !ok || s.Index != c.index || why != c.why {
			t.Errorf("%s: stream %d %q", c.name, s.Index, why)
		}
	}
	// Chosen by language, the default keeps its core; the other tracks
	// aren't the default.
	k := kept(Choose(ti, Hint{DiscRank: -1, OriginalLang: "fr"}))
	if !k[4].Default || k[1].Default || k[5].Why != "" {
		t.Errorf("%+v", k)
	}
}
