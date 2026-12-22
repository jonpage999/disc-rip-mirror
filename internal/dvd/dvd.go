// Package dvd reads what a DVD's own navigation says about a title's
// default audio: the "Set Audio Stream" command (SetSTN, system register
// 1) a program chain runs before it plays. A disc that sets none leaves the
// choice to the player's language setting - so does this package, saying
// it found none.
//
// The layout is the DVD-Video IFO format as libdvdread reads it
// (ifo_types.h) and the command encoding as libdvdnav prints it
// (vmcmd.c): big-endian, 2048-byte sectors.
package dvd

import (
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
)

const sector = 2048

// Default is a title's default audio as the disc sets it: the DVD audio
// stream number (0-7) and the rank it has among the streams the title's
// program chain makes available - MakeMKV lists only those, in order.
type Default struct {
	Stream int
	Rank   int
	Where  string // which command set it, for a person
}

func u16(b []byte, off int) (int, error) {
	if off < 0 || off+2 > len(b) {
		return 0, fmt.Errorf("offset %d past the end (%d bytes)", off, len(b))
	}
	return int(binary.BigEndian.Uint16(b[off:])), nil
}

func u32(b []byte, off int) (int, error) {
	if off < 0 || off+4 > len(b) {
		return 0, fmt.Errorf("offset %d past the end (%d bytes)", off, len(b))
	}
	return int(binary.BigEndian.Uint32(b[off:])), nil
}

// titleOf finds DVD title n (1-based) in VIDEO_TS.IFO's title search
// pointer table: its title set and the title's number within the set.
func titleOf(vmg []byte, n int) (vts, ttn int, err error) {
	if len(vmg) < 12 || string(vmg[:12]) != "DVDVIDEO-VMG" {
		return 0, 0, fmt.Errorf("VIDEO_TS.IFO isn't a DVD video manager")
	}
	sec, err := u32(vmg, 0xC4) // TT_SRPT's sector
	if err != nil {
		return 0, 0, err
	}
	base := sec * sector
	count, err := u16(vmg, base)
	if err != nil {
		return 0, 0, err
	}
	if n < 1 || n > count {
		return 0, 0, fmt.Errorf("title %d isn't on the disc (%d titles)", n, count)
	}
	e := base + 8 + (n-1)*12 // title_info_t: 12 bytes
	if e+12 > len(vmg) {
		return 0, 0, fmt.Errorf("title table past the end")
	}
	return int(vmg[e+6]), int(vmg[e+7]), nil
}

// pgcOf finds the program chain a title starts with, in its title set:
// the part-of-title table's first entry for the title.
func pgcOf(vts []byte, ttn int) (int, error) {
	sec, err := u32(vts, 0xC8) // VTS_PTT_SRPT's sector
	if err != nil {
		return 0, err
	}
	base := sec * sector
	count, err := u16(vts, base)
	if err != nil {
		return 0, err
	}
	if ttn < 1 || ttn > count {
		return 0, fmt.Errorf("title %d isn't in its title set (%d)", ttn, count)
	}
	off, err := u32(vts, base+8+(ttn-1)*4)
	if err != nil {
		return 0, err
	}
	return u16(vts, base+off) // ptt_info_t: pgcn, pgn
}

// pgc is the byte offset of program chain n (1-based) in the title set.
func pgc(vts []byte, n int) (int, error) {
	sec, err := u32(vts, 0xCC) // VTS_PGCIT's sector
	if err != nil {
		return 0, err
	}
	base := sec * sector
	count, err := u16(vts, base)
	if err != nil {
		return 0, err
	}
	if n < 1 || n > count {
		return 0, fmt.Errorf("program chain %d isn't there (%d)", n, count)
	}
	off, err := u32(vts, base+8+(n-1)*8+4) // pgci_srp_t: category, offset
	if err != nil {
		return 0, err
	}
	return base + off, nil
}

// setAudio reads one 8-byte command: the audio stream an immediate
// SetSTN sets, if it is one that sets the audio.
func setAudio(c []byte) (int, bool) {
	// 0101 0001: a set-system command (010), immediate (1), SetSTN (0001).
	// 0x41 is the same from a register: not knowable without running it.
	if c[0] != 0x51 || c[3]&0x80 == 0 {
		return 0, false
	}
	return int(c[3] & 0x7F), true
}

// preAudio is the audio the program chain's pre-commands set, the last
// one winning.
func preAudio(vts []byte, at int) (int, int, bool, error) {
	tbl, err := u16(vts, at+0xE4) // command table, from the PGC's start
	if err != nil || tbl == 0 {
		return 0, 0, false, err
	}
	pre, err := u16(vts, at+tbl)
	if err != nil {
		return 0, 0, false, err
	}
	stream, n, found := 0, 0, false
	for i := 0; i < pre; i++ {
		o := at + tbl + 8 + i*8
		if o+8 > len(vts) {
			return 0, 0, false, fmt.Errorf("command %d past the end", i)
		}
		if s, ok := setAudio(vts[o : o+8]); ok {
			stream, n, found = s, i+1, true
		}
	}
	return stream, n, found, nil
}

// rank is stream's place among the streams the PGC makes available (its
// audio control table: eight entries, bit 15 available).
func rank(vts []byte, at, stream int) (int, error) {
	r := 0
	for k := 0; k < 8; k++ {
		ctl, err := u16(vts, at+0x0C+k*2)
		if err != nil {
			return 0, err
		}
		if ctl&0x8000 == 0 {
			continue
		}
		if (ctl>>8)&0x07 == stream {
			return r, nil
		}
		r++
	}
	return 0, fmt.Errorf("audio stream %d isn't available in the title", stream)
}

// DefaultAudio is DVD title n's default audio as the backup's own
// commands set it. found false: the disc sets none (or sets it from a
// register, which only running it would tell).
func DefaultAudio(backup string, n int) (d Default, found bool, err error) {
	dir := filepath.Join(backup, "VIDEO_TS")
	vmg, err := os.ReadFile(filepath.Join(dir, "VIDEO_TS.IFO"))
	if err != nil {
		return d, false, err
	}
	set, ttn, err := titleOf(vmg, n)
	if err != nil {
		return d, false, err
	}
	vts, err := os.ReadFile(filepath.Join(dir, fmt.Sprintf("VTS_%02d_0.IFO", set)))
	if err != nil {
		return d, false, err
	}
	if len(vts) < 12 || string(vts[:12]) != "DVDVIDEO-VTS" {
		return d, false, fmt.Errorf("VTS_%02d_0.IFO isn't a DVD title set", set)
	}
	pn, err := pgcOf(vts, ttn)
	if err != nil {
		return d, false, err
	}
	at, err := pgc(vts, pn)
	if err != nil {
		return d, false, err
	}
	stream, cmd, found, err := preAudio(vts, at)
	if err != nil || !found {
		return d, false, err
	}
	r, err := rank(vts, at, stream)
	if err != nil {
		return d, false, err
	}
	return Default{Stream: stream, Rank: r, Where: fmt.Sprintf("VTS_%02d PGC %d pre-command %d", set, pn, cmd)}, true, nil
}
