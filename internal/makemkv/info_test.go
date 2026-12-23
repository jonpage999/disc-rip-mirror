package makemkv

import (
	"os"
	"reflect"
	"strings"
	"testing"
	"time"
)

func parseFile(t *testing.T, name string) *Disc {
	t.Helper()
	f, err := os.Open("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	d, err := Parse(f)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// spike is the spike's real output, cut after title 0: TCOUNT made 1 to
// match.
func spike(t *testing.T) *Disc {
	t.Helper()
	b, _ := os.ReadFile("testdata/ncis-dvd.txt")
	d, err := Parse(strings.NewReader(strings.Replace(string(b), "TCOUNT:4", "TCOUNT:1", 1)))
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// A DVD, its label, the drive, and the short titles MakeMKV skipped.
func TestParseTheSpikesDVD(t *testing.T) {
	d := spike(t)
	if d.Type != "DVD disc" || d.Volume != "NAVY_NCIS" || d.Name != "NAVY_NCIS" {
		t.Errorf("disc %q %q %q", d.Type, d.Name, d.Volume)
	}
	if d.Drive != "BD-ROM HL-DT-ST BDDVDRW CH12NS30 1.02 K9MF8BB0740" {
		t.Errorf("drive %q", d.Drive)
	}
	if !reflect.DeepEqual(d.Skipped, []int{5}) {
		t.Errorf("skipped %v", d.Skipped)
	}
}

func TestParseRefusesMissingTitles(t *testing.T) {
	f, _ := os.Open("testdata/ncis-dvd.txt")
	defer f.Close()
	if _, err := Parse(f); err == nil || !strings.Contains(err.Error(), "title 1 has no lines") {
		t.Errorf("err %v", err)
	}
}

func TestParseTheSpikesTitle(t *testing.T) {
	ti := spike(t).Titles[0]
	if ti.Duration != 42*time.Minute+27*time.Second || ti.Chapters != 6 || ti.Bytes != 1894195200 ||
		ti.Original != "01" || ti.OutputFile != "C1_t00.mkv" || !reflect.DeepEqual(ti.Segments, []string{"1-6"}) {
		t.Errorf("title %+v", ti)
	}
	want := []Stream{
		{Index: 0, Kind: Video, Codec: "V_MPEG2"},
		{Index: 1, Kind: Audio, Lang: "eng", LangName: "English", Codec: "A_AC3", Channels: 2, Name: "Stereo"},
	}
	// Every attribute MakeMKV gave is kept, used here or not.
	for i := range ti.Streams {
		if len(ti.Streams[i].Attrs) == 0 {
			t.Errorf("stream %d has no attributes", i)
		}
		ti.Streams[i].Attrs = nil
	}
	b, _ := os.ReadFile("testdata/ncis-dvd.txt")
	if want := strings.Count(string(b), "\nTINFO:0,"); len(ti.Attrs) != want || want == 0 {
		t.Errorf("%d attributes of title 0 kept, MakeMKV gave %d", len(ti.Attrs), want)
	}
	if !reflect.DeepEqual(ti.Streams, want) {
		t.Errorf("streams\n%+v\nwant\n%+v", ti.Streams, want)
	}
}

func TestParseTheBluray(t *testing.T) {
	d := parseFile(t, "film-bluray.txt")
	if d.Type != "Blu-ray disc" || d.Name != "Un Film Français" || len(d.Titles) != 2 {
		t.Fatalf("disc %+v", d)
	}
	ti := d.Titles[0]
	if ti.SourceFile != "00800.mpls" || !reflect.DeepEqual(ti.Segments, []string{"12", "13"}) ||
		ti.Duration != time.Hour+52*time.Minute+7*time.Second || len(ti.Streams) != 11 {
		t.Errorf("title %+v", ti)
	}
	if s := ti.Streams[4]; !s.Commentary() || s.Lang != "eng" || s.Channels != 2 {
		t.Errorf("commentary %+v", s)
	}
	if s := ti.Streams[8]; !s.Has(FlagForcedSubtitles) || s.Kind != Subtitles {
		t.Errorf("forced %+v", s)
	}
	if s := ti.Streams[2]; !s.Has(FlagCoreAudio) || !ti.Streams[1].Has(FlagHasCoreAudio) {
		t.Errorf("core %+v", s)
	}
}

func TestFieldsQuotingAndEscapes(t *testing.T) {
	for _, c := range []struct {
		in   string
		want []string
	}{
		{`0,1,2`, []string{"0", "1", "2"}},
		{`0,"a, b",2`, []string{"0", "a, b", "2"}},
		{`"say \"hi\"",x`, []string{`say "hi"`, "x"}},
		{`1,""`, []string{"1", ""}},
		{`1,`, []string{"1", ""}},
	} {
		got, err := fields(c.in)
		if err != nil || !reflect.DeepEqual(got, c.want) {
			t.Errorf("fields(%q) = %q, %v; want %q", c.in, got, err, c.want)
		}
	}
	if _, err := fields(`"open`); err == nil {
		t.Error("an unterminated string is accepted")
	}
}

func TestParseWithoutTCOUNTIsAnError(t *testing.T) {
	if _, err := Parse(strings.NewReader("MSG:5010,0,0,\"Failed to open disc\",\"\"\n")); err == nil {
		t.Error("no TCOUNT accepted as an empty disc")
	}
}

func TestParseRefusesABadDuration(t *testing.T) {
	in := "TCOUNT:1\nTINFO:0,9,0,\"42 minutes\"\n"
	if _, err := Parse(strings.NewReader(in)); err == nil || !strings.Contains(err.Error(), "line 2") {
		t.Errorf("err %v", err)
	}
}

func TestAttributeNames(t *testing.T) {
	for id, want := range map[int]string{1: "Type", 16: "SourceFileName", 27: "OutputFileName", 33: "OrderWeight", 49: "Comment", 50: "OffsetSequenceId", 0: "attribute 0", 51: "attribute 51"} {
		if got := (Attr{ID: id}).Name(); got != want {
			t.Errorf("%d is %q, want %q", id, got, want)
		}
	}
}
