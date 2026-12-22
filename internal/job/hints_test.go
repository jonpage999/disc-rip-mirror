package job

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"

	"disc-rip/internal/makemkv"
)

// A Blu-ray backup whose movie object sets audio 3 before playing 00800:
// the title from that playlist gets rank 2; another playlist none.
func TestHintsFromABluray(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "BDMV"), 0o755)
	b := make([]byte, 50)
	copy(b, "MOBJ0200")
	binary.BigEndian.PutUint16(b[48:], 1)
	b = append(b, 0, 0, 0, 2)
	for _, w := range [][3]uint32{{0x51800001, 0x80000000 | 3<<16, 0}, {0x22800000, 800, 0}} {
		c := make([]byte, 12)
		binary.BigEndian.PutUint32(c, w[0])
		binary.BigEndian.PutUint32(c[4:], w[1])
		binary.BigEndian.PutUint32(c[8:], w[2])
		b = append(b, c...)
	}
	os.WriteFile(filepath.Join(dir, "BDMV", "MovieObject.bdmv"), b, 0o644)
	d := &makemkv.Disc{Titles: []makemkv.Title{{Index: 0, SourceFile: "00800.mpls"}, {Index: 1, SourceFile: "00900.mpls"}}}
	h := Hints(dir, d, "fr", func(string, ...any) { t.Error("warned") })
	if h[0].DiscRank != 2 || h[0].DiscWhere != "movie object 0, playlist 00800" || h[0].OriginalLang != "fr" {
		t.Errorf("%+v", h[0])
	}
	if h[1].DiscRank != -1 || h[1].OriginalLang != "fr" {
		t.Errorf("%+v", h[1])
	}
}

// An unreadable navigation file is a warning; the fallbacks still choose.
func TestHintsFromABrokenDVD(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "VIDEO_TS"), 0o755)
	d := &makemkv.Disc{Titles: []makemkv.Title{{Index: 0, Original: "01"}}}
	warned := 0
	h := Hints(dir, d, "", func(string, ...any) { warned++ })
	if warned != 1 || h[0].DiscRank != -1 {
		t.Errorf("warned %d, %+v", warned, h[0])
	}
}
