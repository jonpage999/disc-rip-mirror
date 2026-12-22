package main

import (
	"bytes"
	"context"
	"errors"
	"net/http"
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

func TestPageNeedsAPassword(t *testing.T) {
	t.Setenv("PAGE_PASSWORD", "")
	var out, errOut bytes.Buffer
	args := []string{"page", "--work", "/w", "--movies", "/m", "--tv", "/t", "--filer", "/f"}
	if rc := cli(context.Background(), args, &run.Fake{}, &out, &errOut, nil); rc != 2 || !strings.Contains(errOut.String(), "no PAGE_PASSWORD") {
		t.Errorf("rc %d: %s", rc, errOut.String())
	}
}

func TestPageServes(t *testing.T) {
	t.Setenv("PAGE_PASSWORD", "pw")
	t.Setenv("TMDB_TOKEN", "")
	var got string
	serve = func(_ context.Context, addr string, h http.Handler) error {
		got = addr
		return nil
	}
	var out, errOut bytes.Buffer
	args := []string{"page", "--work", "/w", "--movies", "/m", "--tv", "/t", "--filer", "/f", "--listen", "0.0.0.0:8080"}
	if rc := cli(context.Background(), args, &run.Fake{}, &out, &errOut, nil); rc != 0 || got != "0.0.0.0:8080" {
		t.Errorf("rc %d, served on %q: %s", rc, got, errOut.String())
	}
	if !strings.Contains(errOut.String(), "WARNING: no TMDB_TOKEN") {
		t.Errorf("no warning for a missing token: %s", errOut.String())
	}
	if rc := cli(context.Background(), []string{"page", "--work", "/w"}, &run.Fake{}, &out, &errOut, nil); rc != 2 {
		t.Errorf("no libraries: rc %d", rc)
	}
	if rc := cli(context.Background(), []string{"page", "--work", "/w", "--movies", "/m", "--tv", "/t"}, &run.Fake{}, &out, &errOut, nil); rc != 2 {
		t.Errorf("no filer folder: rc %d", rc)
	}
}

func TestTidy(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(dir+"/Movies/Alien: Covenant (2017)", 0o755)
	os.WriteFile(dir+"/Movies/Alien: Covenant (2017)/alien.mkv", nil, 0o644)
	var out, errOut bytes.Buffer
	if rc := cli(context.Background(), []string{"tidy", "--movies", dir + "/Movies"}, &run.Fake{}, &out, &errOut, nil); rc != 0 {
		t.Fatalf("rc %d: %s", rc, errOut.String())
	}
	if !strings.Contains(out.String(), "Movies: 2 rename(s), 0 to check by hand - nothing has been changed") ||
		!strings.Contains(out.String(), "->  Alien - Covenant (2017)/Alien - Covenant (2017).mkv") {
		t.Errorf("%s", out.String())
	}
	if _, err := os.Stat(dir + "/Movies/Alien: Covenant (2017)/alien.mkv"); err != nil {
		t.Error("tidy changed the library")
	}
	if rc := cli(context.Background(), []string{"tidy"}, &run.Fake{}, &out, &errOut, nil); rc != 2 {
		t.Errorf("no library: rc %d", rc)
	}
}

// A refresh that can't reach the repo is never the service failing: exit
// 0, the warning written and said.
func TestTheDiscDBRefreshFailureExitsZero(t *testing.T) {
	dir := t.TempDir()
	var out, errOut bytes.Buffer
	fake := &run.Fake{On: func(line string) ([]byte, error, bool) {
		if strings.HasPrefix(line, "git clone ") {
			return nil, errors.New("git clone: exit status 128"), true
		}
		return nil, nil, false
	}}
	rc := cli(context.Background(), []string{"thediscdb", "refresh", "--dir", dir, "--repo", "https://example.invalid/data.git"}, fake, &out, &errOut, nil)
	if rc != 0 {
		t.Fatalf("rc %d: %s", rc, errOut.String())
	}
	if !strings.Contains(errOut.String(), "WARNING: TheDiscDB: the refresh at ") ||
		!strings.Contains(errOut.String(), "fetching https://example.invalid/data.git") {
		t.Errorf("said: %s", errOut.String())
	}
	if b, err := os.ReadFile(dir + "/warning"); err != nil || !strings.Contains(string(b), "the page goes without it") {
		t.Errorf("warning file: %q %v", b, err)
	}
	for _, args := range [][]string{{"thediscdb"}, {"thediscdb", "refresh"}, {"thediscdb", "fetch", "--dir", dir}} {
		if rc := cli(context.Background(), args, fake, &out, &errOut, nil); rc != 2 {
			t.Errorf("%v: rc %d", args, rc)
		}
	}
}
