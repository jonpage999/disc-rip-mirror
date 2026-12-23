//go:build tools

package page

import (
	"context"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"disc-rip/internal/makemkv"
	"disc-rip/internal/run"
)

// The join with the real mkvmerge and ffmpeg, on made-up DVD video: run by
// bin/test-tools, in the page's own image. Three parts, a subtitle running
// 8 seconds past the first's picture: no gap, no frame lost, every subtitle
// and chapter where it belongs, the marks the first's.
func TestJoinWithTheRealTools(t *testing.T) {
	dir := t.TempDir()
	sh := func(name string, args ...string) string {
		t.Helper()
		out, err := exec.Command(name, args...).CombinedOutput()
		if err != nil && !(name == "mkvmerge" && err.(*exec.ExitError).ExitCode() == 1) {
			t.Fatalf("%s %s: %v\n%s", name, strings.Join(args, " "), err, out)
		}
		return string(out)
	}
	title := makemkv.Title{Streams: []makemkv.Stream{
		{Index: 0, Kind: makemkv.Video, Codec: "Mpeg2"},
		{Index: 1, Kind: makemkv.Audio, Lang: "eng", Codec: "DD", Channels: 2},
		{Index: 2, Kind: makemkv.Audio, Lang: "fre", Codec: "DD", Channels: 2},
		{Index: 3, Kind: makemkv.Subtitles, Lang: "eng"}}}
	part := func(n, seconds int, rate, cue string) Filing {
		p := func(ext string) string { return filepath.Join(dir, fmt.Sprintf("p%d%s", n, ext)) }
		d := strconv.Itoa(seconds)
		sh("ffmpeg", "-nostdin", "-loglevel", "error", "-f", "lavfi", "-i", "testsrc=size=720x576:rate=25:duration="+d,
			"-f", "lavfi", "-i", "sine=duration="+d, "-map", "0", "-map", "1", "-map", "1", "-c:v", "mpeg2video", "-b:v", rate, "-c:a", "ac3", "-ac", "2", p(".av.mkv"))
		os.WriteFile(p(".srt"), []byte("1\n"+cue+"\nx\n"), 0o644)
		os.WriteFile(p(".txt"), []byte("CHAPTER01=00:00:00.000\nCHAPTER01NAME=c\nCHAPTER02=00:00:03.000\nCHAPTER02NAME=c\n"), 0o644)
		sh("mkvmerge", "-o", p(".mkv"), "--chapters", p(".txt"), "--language", "1:eng", "--language", "2:fre", p(".av.mkv"), "--language", "0:eng", p(".srt"))
		plan, err := ChosenPlan(title, TrackChoice{Keep: []int{0, 1, 3}, Default: 1, Forced: []int{3}})
		if err != nil {
			t.Fatal(err)
		}
		tt := title
		tt.Duration = time.Duration(seconds) * time.Second
		return Filing{Index: n, From: p(".mkv"), Tracks: &plan, title: tt}
	}
	f := part(1, 10, "3M", "00:00:08,000 --> 00:00:18,000")
	for _, p := range []Filing{part(2, 7, "5M", "00:00:01,000 --> 00:00:09,000"), part(3, 5, "4M", "00:00:01,000 --> 00:00:02,000")} {
		f.Parts = append(f.Parts, PartFile{Part: Part{"other", p.Index}, From: p.From, Tracks: p.Tracks, title: p.title})
	}
	out, notes, err := ready(context.Background(), run.Exec{}, f, func(s string) { t.Log(s) })
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("notes %q", notes)
	times := func(stream string) (at []float64) {
		for _, l := range strings.Fields(sh("ffprobe", "-v", "error", "-select_streams", stream, "-show_entries", "packet=dts_time", "-of", "csv=p=0", out)) {
			if v, err := strconv.ParseFloat(strings.Trim(l, ","), 64); err == nil {
				at = append(at, v)
			}
		}
		return
	}
	pts := func(stream string) (at []float64) {
		for _, l := range strings.Fields(sh("ffprobe", "-v", "error", "-select_streams", stream, "-show_entries", "packet=pts_time", "-of", "csv=p=0", out)) {
			if v, err := strconv.ParseFloat(strings.Trim(l, ","), 64); err == nil {
				at = append(at, v)
			}
		}
		return
	}
	near := func(a, b float64) bool { return math.Abs(a-b) < 0.05 }
	v := pts("v")
	if len(v) != 22*25 {
		t.Errorf("%d frames, want %d", len(v), 22*25)
	}
	hi := 0.0
	for _, x := range v {
		hi = max(hi, x)
	}
	if !near(hi, 21.96) {
		t.Errorf("the last frame is at %v", hi)
	}
	a := times("a")
	for i := 1; i < len(a); i++ {
		if a[i]-a[i-1] > 0.1 {
			t.Errorf("the sound stops from %v to %v", a[i-1], a[i])
		}
	}
	if s := pts("s"); len(s) != 3 || !near(s[0], 8) || !near(s[1], 11) || !near(s[2], 18) {
		t.Errorf("subtitles at %v, want 8, 11, 18", s)
	}
	var ch []float64
	for _, l := range strings.Fields(sh("ffprobe", "-v", "error", "-show_entries", "chapter=start_time", "-of", "csv=p=0", out)) {
		x, _ := strconv.ParseFloat(l, 64)
		ch = append(ch, x)
	}
	if len(ch) != 6 || !near(ch[2], 10) || !near(ch[3], 13) || !near(ch[4], 17) || !near(ch[5], 20) {
		t.Errorf("chapters at %v, want 0 3 10 13 17 20", ch)
	}
	if d := sh("ffprobe", "-v", "error", "-show_entries", "stream=codec_type:stream_disposition=default,forced", "-of", "csv=p=0", out); !strings.Contains(d, "audio,1,0") || !strings.Contains(d, "subtitle,0,1") {
		t.Errorf("marks:\n%s", d)
	}
}
