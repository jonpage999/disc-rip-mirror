package dvd

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func put16(b []byte, off, v int) { binary.BigEndian.PutUint16(b[off:], uint16(v)) }
func put32(b []byte, off, v int) { binary.BigEndian.PutUint32(b[off:], uint32(v)) }

// disc writes a backup with one title set holding title 1, whose program
// chain makes audio streams 0, 1 and 3 available (2 not) and runs pre.
func disc(t *testing.T, pre ...[]byte) string {
	t.Helper()
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "VIDEO_TS"), 0o755)

	vmg := make([]byte, 2*sector)
	copy(vmg, "DVDVIDEO-VMG")
	put32(vmg, 0xC4, 1) // TT_SRPT at sector 1
	put16(vmg, sector, 1)
	e := sector + 8
	vmg[e+6], vmg[e+7] = 1, 1 // title set 1, its title 1
	os.WriteFile(filepath.Join(dir, "VIDEO_TS", "VIDEO_TS.IFO"), vmg, 0o644)

	vts := make([]byte, 3*sector)
	copy(vts, "DVDVIDEO-VTS")
	put32(vts, 0xC8, 1) // PTT_SRPT at sector 1
	put16(vts, sector, 1)
	put32(vts, sector+8, 12) // title 1's parts at +12
	put16(vts, sector+12, 2) // starts with PGC 2
	put32(vts, 0xCC, 2)      // PGCIT at sector 2
	base := 2 * sector
	put16(vts, base, 2)
	put32(vts, base+8+4, 0x100) // PGC 1 (not ours)
	put32(vts, base+16+4, 0x300)
	at := base + 0x300
	for k, s := range []int{0, 1, -1, 3} {
		if s >= 0 {
			put16(vts, at+0x0C+k*2, 0x8000|s<<8)
		}
	}
	put16(vts, at+0xE4, 0x100)
	put16(vts, at+0x100, len(pre))
	for i, c := range pre {
		copy(vts[at+0x100+8+i*8:], c)
	}
	os.WriteFile(filepath.Join(dir, "VIDEO_TS", "VTS_01_0.IFO"), vts, 0o644)
	return dir
}

// setSTN is an immediate Set Audio Stream to s.
func setSTN(s int) []byte { return []byte{0x51, 0, 0, 0x80 | byte(s), 0, 0, 0, 0} }

func TestTheDiscsOwnDefault(t *testing.T) {
	d, found, err := DefaultAudio(disc(t, []byte{0x71, 0, 0, 1, 0, 0, 0, 0}, setSTN(3)), 1)
	if err != nil || !found {
		t.Fatalf("found=%v err=%v", found, err)
	}
	// Stream 3 is the third available (0, 1, 3): MakeMKV's third audio.
	if d.Stream != 3 || d.Rank != 2 || !strings.Contains(d.Where, "PGC 2 pre-command 2") {
		t.Errorf("%+v", d)
	}
}

func TestTheLastSetWins(t *testing.T) {
	d, found, _ := DefaultAudio(disc(t, setSTN(1), setSTN(0)), 1)
	if !found || d.Stream != 0 || d.Rank != 0 {
		t.Errorf("%+v %v", d, found)
	}
}

// No command, a register-set one, or one setting only subtitles: none.
func TestNoDefaultSet(t *testing.T) {
	for name, pre := range map[string][][]byte{
		"none":         nil,
		"from a GPRM":  {{0x41, 0, 0, 0x82, 0, 0, 0, 0}},
		"subpicture":   {{0x51, 0, 0, 0x00, 0xC1, 0, 0, 0}},
		"another kind": {{0x30, 0x02, 0, 0, 0, 0x01, 0, 0}},
	} {
		if _, found, err := DefaultAudio(disc(t, pre...), 1); found || err != nil {
			t.Errorf("%s: found=%v err=%v", name, found, err)
		}
	}
}

func TestAStreamTheTitleLacksIsAnError(t *testing.T) {
	if _, _, err := DefaultAudio(disc(t, setSTN(2)), 1); err == nil {
		t.Error("unavailable stream accepted")
	}
}

func TestATitleNotOnTheDisc(t *testing.T) {
	if _, _, err := DefaultAudio(disc(t), 2); err == nil || !strings.Contains(err.Error(), "isn't on the disc") {
		t.Errorf("err %v", err)
	}
}

func TestNotADVD(t *testing.T) {
	dir := disc(t)
	os.WriteFile(filepath.Join(dir, "VIDEO_TS", "VIDEO_TS.IFO"), []byte("nonsense, not a manager"), 0o644)
	if _, _, err := DefaultAudio(dir, 1); err == nil {
		t.Error("accepted")
	}
	b := []byte("DVDVIDEO-VMG")
	os.WriteFile(filepath.Join(dir, "VIDEO_TS", "VIDEO_TS.IFO"), b, 0o644)
	if _, _, err := DefaultAudio(dir, 1); err == nil {
		t.Error("a cut-off file accepted")
	}
}
