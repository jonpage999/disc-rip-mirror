package bluray

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func cmd(op, dst, src uint32) command { return command{op, dst, src} }

// The opcodes as the HDMV encoding has them: byte 0 operand count, group
// and sub-group; byte 1 the immediate flags and branch option; byte 3 the
// set option.
var (
	setStreamImm = uint32(0x51800001) // 010 10 001: 2 operands, SET, SETSYSTEM; imm op1; SET_STREAM
	setStreamReg = uint32(0x51000001) // the same from a register
	playPLImm    = uint32(0x22800000) // 001 00 010: 1 operand, BRANCH, PLAY; imm; PLAY_PL
	gotoLine     = uint32(0x20800000) // BRANCH, GOTO
)

func audio(n int) uint32 { return 0x80000000 | uint32(n)<<16 }

func mobj(t *testing.T, objs ...[]command) string {
	t.Helper()
	b := make([]byte, 50)
	copy(b, "MOBJ0200")
	binary.BigEndian.PutUint16(b[48:], uint16(len(objs)))
	for _, cs := range objs {
		h := make([]byte, 4)
		binary.BigEndian.PutUint16(h[2:], uint16(len(cs)))
		b = append(b, h...)
		for _, c := range cs {
			w := make([]byte, 12)
			binary.BigEndian.PutUint32(w, c.op)
			binary.BigEndian.PutUint32(w[4:], c.dst)
			binary.BigEndian.PutUint32(w[8:], c.src)
			b = append(b, w...)
		}
	}
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "BDMV"), 0o755)
	os.WriteFile(filepath.Join(dir, "BDMV", "MovieObject.bdmv"), b, 0o644)
	return dir
}

// A movie object setting audio 2 then playing 00800: that playlist's
// default is its second primary audio stream.
func TestSetStreamThenPlay(t *testing.T) {
	d, err := Defaults(mobj(t,
		[]command{cmd(gotoLine, 0, 0)},
		[]command{cmd(setStreamImm, audio(2), 0), cmd(playPLImm, 800, 0)},
	))
	if err != nil {
		t.Fatal(err)
	}
	if got := d[800]; got.Stream != 2 || !strings.Contains(got.Where, "movie object 1") || len(d) != 1 {
		t.Errorf("%+v", d)
	}
}

// Set from a register: unknown, so nothing for the playlist played after.
func TestARegisterSetIsUnknown(t *testing.T) {
	d, _ := Defaults(mobj(t, []command{cmd(setStreamImm, audio(1), 0), cmd(setStreamReg, 5, 0), cmd(playPLImm, 801, 0)}))
	if len(d) != 0 {
		t.Errorf("%+v", d)
	}
}

// Setting only the subtitles (bit 31 clear) sets no audio; a play with no
// set before it in its object gives nothing.
func TestNoAudioSet(t *testing.T) {
	d, _ := Defaults(mobj(t,
		[]command{cmd(setStreamImm, 0x00008001, 0), cmd(playPLImm, 800, 0)},
		[]command{cmd(playPLImm, 802, 0)},
	))
	if len(d) != 0 {
		t.Errorf("%+v", d)
	}
}

// The first object to play a playlist decides it.
func TestTheFirstObjectWins(t *testing.T) {
	d, _ := Defaults(mobj(t,
		[]command{cmd(setStreamImm, audio(1), 0), cmd(playPLImm, 800, 0)},
		[]command{cmd(setStreamImm, audio(3), 0), cmd(playPLImm, 800, 0)},
	))
	if d[800].Stream != 1 {
		t.Errorf("%+v", d)
	}
}

func TestNotAMovieObjectFile(t *testing.T) {
	dir := mobj(t)
	os.WriteFile(filepath.Join(dir, "BDMV", "MovieObject.bdmv"), []byte("INDX0200 and then some more bytes to be long enough....."), 0o644)
	if _, err := Defaults(dir); err == nil {
		t.Error("accepted")
	}
	b := make([]byte, 50)
	copy(b, "MOBJ0200")
	binary.BigEndian.PutUint16(b[48:], 3)
	os.WriteFile(filepath.Join(dir, "BDMV", "MovieObject.bdmv"), b, 0o644)
	if _, err := Defaults(dir); err == nil {
		t.Error("a cut-off file accepted")
	}
}

func TestPlaylist(t *testing.T) {
	if n, ok := Playlist("00800.mpls"); !ok || n != 800 {
		t.Errorf("%d %v", n, ok)
	}
	if _, ok := Playlist(""); ok {
		t.Error("empty accepted")
	}
}
