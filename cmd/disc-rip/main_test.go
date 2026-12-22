package main

import (
	"bytes"
	"context"
	"os"
	"strings"
	"testing"

	"disc-rip/internal/run"
)

func fakeInfo(t *testing.T) *run.Fake {
	sample, err := os.ReadFile("../../internal/makemkv/testdata/film-bluray.txt")
	if err != nil {
		t.Fatal(err)
	}
	return &run.Fake{On: func(line string) ([]byte, error, bool) {
		if line == "makemkvcon -r --cache=1 info file:/b" {
			return sample, nil, true
		}
		return nil, nil, false
	}}
}

func TestInfoPrintsTitlesAndPlans(t *testing.T) {
	var out, errOut bytes.Buffer
	if rc := cli(context.Background(), []string{"info", "file:/b"}, fakeInfo(t), &out, &errOut, nil); rc != 0 {
		t.Fatalf("rc %d: %s", rc, errOut.String())
	}
	for _, want := range []string{
		"A_FRENCH_FILM - Un Film Français (Blu-ray disc)",
		"Title 0  00800.mpls  1h52m7s  24 ch",
		"keep  Audio     fra  A_TRUEHD       the default audio: the first track [default]",
		"keep  Subtitles eng  S_HDMV/PGS     forced English subtitles [forced]",
		"drop  Audio     deu  A_AC3",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("no %q in:\n%s", want, out.String())
		}
	}
}

func TestInfoJSON(t *testing.T) {
	var out, errOut bytes.Buffer
	if rc := cli(context.Background(), []string{"info", "--json", "file:/b"}, fakeInfo(t), &out, &errOut, nil); rc != 0 {
		t.Fatalf("rc %d", rc)
	}
	if !strings.Contains(out.String(), `"why": "the default audio: the first track"`) {
		t.Errorf("%s", out.String())
	}
}

func TestUsage(t *testing.T) {
	for _, args := range [][]string{nil, {"run"}, {"run", "--device", "/dev/sr1"}, {"info"}, {"nope"}} {
		var out, errOut bytes.Buffer
		if rc := cli(context.Background(), args, &run.Fake{}, &out, &errOut, nil); rc != 2 || !strings.Contains(errOut.String(), "usage:") {
			t.Errorf("%q: rc %d", args, rc)
		}
	}
}
