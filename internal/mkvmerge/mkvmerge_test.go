package mkvmerge

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"disc-rip/internal/makemkv"
	"disc-rip/internal/run"
	"disc-rip/internal/tracks"
)

func film(t *testing.T) makemkv.Title {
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

// identifyJSON is `mkvmerge -J` for tracks given as type:lang[:d][:f].
func identifyJSON(dur time.Duration, specs ...string) string {
	var ts []string
	for i, s := range specs {
		p := strings.Split(s, ":")
		ts = append(ts, fmt.Sprintf(`{"id":%d,"type":%q,"properties":{"language":%q,"default_track":%v,"forced_track":%v}}`,
			i, p[0], p[1], strings.Contains(s, ":d"), strings.Contains(s, ":f")))
	}
	return fmt.Sprintf(`{"container":{"recognized":true,"properties":{"duration":%d}},"tracks":[%s]}`, dur, strings.Join(ts, ","))
}

// The rip as MakeMKV writes it: every stream, MKV's own language codes.
var filmRip = []string{"video:und", "audio:fre", "audio:fre", "audio:eng", "audio:eng", "audio:ger",
	"subtitles:eng", "subtitles:fre", "subtitles:eng", "subtitles:fre", "subtitles:ger"}

func TestMatchAndArgs(t *testing.T) {
	ti := film(t)
	r := &run.Fake{On: func(line string) ([]byte, error, bool) {
		if line == "mkvmerge -J /w/raw.mkv" {
			return []byte(identifyJSON(ti.Duration, filmRip...)), nil, true
		}
		return nil, nil, false
	}}
	f, err := Identify(context.Background(), r, "/w/raw.mkv")
	if err != nil {
		t.Fatal(err)
	}
	if err := Match(ti, f); err != nil {
		t.Fatal(err)
	}
	got := strings.Join(Args(tracks.Choose(ti, tracks.NoHint), "/w/raw.mkv", "/w/out.mkv"), " ")
	want := "-o /w/out.mkv" +
		" --default-track-flag 1:1 --default-track-flag 2:0 --default-track-flag 3:0 --default-track-flag 4:0" +
		" --default-track-flag 6:0 --forced-display-flag 6:0" +
		" --default-track-flag 8:0 --forced-display-flag 8:1" +
		" --default-track-flag 9:0 --forced-display-flag 9:1" +
		" --video-tracks 0 --audio-tracks 1,2,3,4 --subtitle-tracks 6,8,9 /w/raw.mkv"
	if got != want {
		t.Errorf("args\n got %s\nwant %s", got, want)
	}
}

// A rip that doesn't line up with the title is refused, never filtered.
func TestMatchRefusesAMismatch(t *testing.T) {
	ti := film(t)
	for name, specs := range map[string][]string{
		"a track short": filmRip[:10],
		"types moved":   append([]string{"audio:fre", "video:und"}, filmRip[2:]...),
		"English moved": append(append([]string{}, filmRip[:3]...), append([]string{"audio:spa"}, filmRip[4:]...)...),
	} {
		r := &run.Fake{On: func(string) ([]byte, error, bool) { return []byte(identifyJSON(ti.Duration, specs...)), nil, true }}
		f, err := Identify(context.Background(), r, "x")
		if err != nil {
			t.Fatal(err)
		}
		if err := Match(ti, f); err == nil {
			t.Errorf("%s: matched", name)
		}
	}
}

// tron is a real rip: MakeMKV left out the 12 forced-only copies it found
// empty.
func tron(t *testing.T) (makemkv.Title, File) {
	t.Helper()
	var ti makemkv.Title
	var f File
	for name, v := range map[string]any{"title": &ti, "tracks": &f} {
		b, err := os.ReadFile("testdata/tron-" + name + ".json")
		if err == nil {
			err = json.Unmarshal(b, v)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	return ti, f
}

func TestWrittenLeavesOutTheEmptyCopies(t *testing.T) {
	ti, f := tron(t)
	if err := Match(ti, f); err == nil {
		t.Fatal("the list as it was lined up")
	}
	got, err := Written(ti, f)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Streams) != 18 || len(ti.Streams) != 30 {
		t.Fatalf("%d streams left of %d", len(got.Streams), len(ti.Streams))
	}
	for i, s := range got.Streams {
		if s.Index != f.Tracks[i].ID || s.Has(makemkv.FlagForcedSubtitles) {
			t.Errorf("track %d: %+v", i, s)
		}
	}
	args := strings.Join(Args(tracks.Choose(got, tracks.NoHint), "in", "out"), " ")
	if want := "--video-tracks 0 --audio-tracks 1,2,3,4 --subtitle-tracks 6,7 in"; !strings.HasSuffix(args, want) {
		t.Errorf("got %s\nwant %s", args, want)
	}
}

// One forced-only copy with lines in it is in the file, and is the one its
// number says, whatever its language.
func TestWrittenKeepsACopyWithLines(t *testing.T) {
	ti, f := tron(t)
	for i, tr := range f.Tracks {
		if tr.Properties.Number == 9 { // stream 8, the second English one
			extra := tr
			extra.Properties.Number = 10
			f.Tracks = slices.Insert(f.Tracks, i+1, extra)
			break
		}
	}
	for i := range f.Tracks {
		f.Tracks[i].ID = i
	}
	got, err := Written(ti, f)
	if err != nil {
		t.Fatal(err)
	}
	for i, s := range got.Streams {
		if forced := s.Has(makemkv.FlagForcedSubtitles); forced != (i == 8) || s.Index != i {
			t.Errorf("track %d: %+v", i, s)
		}
	}
}

// Anything else missing, or numbers that don't say which, is refused.
func TestWrittenRefuses(t *testing.T) {
	for name, change := range map[string]func(*File){
		"a full subtitle missing": func(f *File) { f.Tracks = slices.Delete(f.Tracks, 8, 9) },
		"an audio track missing":  func(f *File) { f.Tracks = slices.Delete(f.Tracks, 3, 4) },
		"the last track missing":  func(f *File) { f.Tracks = f.Tracks[:17] },
		"tracks numbered from 1": func(f *File) {
			for i := range f.Tracks {
				f.Tracks[i].Properties.Number = i + 1
			}
		},
		"no numbers": func(f *File) {
			for i := range f.Tracks {
				f.Tracks[i].Properties.Number = 0
			}
		},
	} {
		ti, f := tron(t)
		change(&f)
		if _, err := Written(ti, f); err == nil || !strings.HasPrefix(err.Error(), "the rip has ") {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestIdentifyRefusesAnUnrecognisedFile(t *testing.T) {
	r := &run.Fake{On: func(string) ([]byte, error, bool) { return []byte(`{"container":{"recognized":false}}`), nil, true }}
	if _, err := Identify(context.Background(), r, "x"); err == nil {
		t.Error("accepted")
	}
}

// The written file against the plan: flags, order and length.
func TestCheck(t *testing.T) {
	ti := film(t)
	p := tracks.Choose(ti, tracks.NoHint)
	good := []string{"video:und", "audio:fre:d", "audio:fre", "audio:eng", "audio:eng", "subtitles:eng", "subtitles:eng:f", "subtitles:fre:f"}
	check := func(d time.Duration, specs []string) error {
		r := &run.Fake{On: func(string) ([]byte, error, bool) { return []byte(identifyJSON(d, specs...)), nil, true }}
		f, _ := Identify(context.Background(), r, "x")
		return Check(p, ti.Duration, f)
	}
	if err := check(ti.Duration+time.Second, good); err != nil {
		t.Errorf("good: %v", err)
	}
	if err := check(ti.Duration-30*time.Second, good); err == nil {
		t.Error("30 s short passed")
	}
	noDefault := append([]string{}, good...)
	noDefault[1] = "audio:fre"
	if err := check(ti.Duration, noDefault); err == nil {
		t.Error("no default passed")
	}
	notForced := append([]string{}, good...)
	notForced[6] = "subtitles:eng"
	if err := check(ti.Duration, notForced); err == nil {
		t.Error("forced lost passed")
	}
	if err := check(ti.Duration, good[:7]); err == nil {
		t.Error("a track short passed")
	}
}

// No subtitle kept: mkvmerge is told none, never an empty list.
func TestArgsWithNoSubtitles(t *testing.T) {
	p := tracks.Choose(makemkv.Title{Streams: []makemkv.Stream{{Index: 0, Kind: makemkv.Video}, {Index: 1, Kind: makemkv.Audio, Lang: "eng"}}}, tracks.NoHint)
	got := strings.Join(Args(p, "in", "out"), " ")
	if got != "-o out --default-track-flag 1:1 --video-tracks 0 --audio-tracks 1 --no-subtitles in" {
		t.Errorf("%s", got)
	}
}

// Parts joined, each moved back by what the one before ran over; the form
// the real mkvmerge is held to by internal/page's join_tools_test.go.
func TestJoinArgs(t *testing.T) {
	got := strings.Join(JoinArgs([]Input{{"a", 2, 8 * time.Second}, {"b", 2, 0}, {"c", 2, time.Second}}, "ch", "out"), " ")
	want := "-o out --chapters ch --no-chapters a --sync 0:-8000 --sync 1:-8000 --no-chapters + b" +
		" --sync 0:0 --sync 1:0 --no-chapters + c --append-to 1:0:0:0,1:1:0:1,2:0:1:0,2:1:1:1"
	if got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

type exit int

func (e exit) Error() string { return fmt.Sprint("exit status ", int(e)) }
func (e exit) ExitCode() int { return int(e) }

// Exit status 1 is a file with warnings; 2 is no file.
func TestWriteWarnings(t *testing.T) {
	for code, want := range map[exit]bool{1: true, 2: false} {
		r := &run.Fake{On: func(string) ([]byte, error, bool) {
			return []byte("mkvmerge v92\nWarning: odd\nMultiplexing took 1 second.\n"), fmt.Errorf("mkvmerge: %w", code), true
		}}
		w, err := Write(context.Background(), r, []string{"-o", "x"})
		if (err == nil) != want || want && (len(w) != 1 || w[0] != "odd") {
			t.Errorf("exit %d: %q %v", code, w, err)
		}
	}
}

// Each track's own length, as mkvmerge -J gives it.
func TestTrackLengths(t *testing.T) {
	r := &run.Fake{On: func(string) ([]byte, error, bool) {
		return []byte(`{"container":{"recognized":true,"properties":{"duration":1}},"tracks":[
			{"id":0,"type":"video","properties":{"language":"und","tag_duration":"01:43:02.176000000"}},
			{"id":1,"type":"audio","properties":{"language":"eng"}},
			{"id":2,"type":"subtitles","properties":{"language":"eng","tag_duration":"01:43:34.000000000"}}]}`), nil, true
	}}
	f, err := Identify(context.Background(), r, "x")
	if long, err := f.Picture(); err != nil || long != time.Hour+43*time.Minute+2176*time.Millisecond {
		t.Errorf("picture %v %v", long, err)
	}
	if got := f.TrackLengths(); err != nil || got != "0 video und 01:43:02, 2 subtitles eng 01:43:34" {
		t.Errorf("%q %v", got, err)
	}
}

func TestChapters(t *testing.T) {
	r := &run.Fake{On: func(string) ([]byte, error, bool) {
		return []byte("CHAPTER01=00:00:00.000\nCHAPTER01NAME=a=b\nCHAPTER02=01:02:03.250000000\nCHAPTER02NAME=\n"), nil, true
	}}
	at, err := Chapters(context.Background(), r, "x")
	if err != nil || len(at) != 2 || at[1] != time.Hour+2*time.Minute+3250*time.Millisecond {
		t.Fatalf("%v %v", at, err)
	}
	want := "CHAPTER01=00:00:00.000\nCHAPTER01NAME=Chapter 1\nCHAPTER02=01:02:03.250\nCHAPTER02NAME=Chapter 2\n"
	if got := ChaptersFile(at); got != want {
		t.Errorf("%q", got)
	}
}
