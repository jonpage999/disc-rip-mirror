// Package bluray reads what a Blu-ray's own HDMV navigation says about a
// playlist's default audio: a SET_STREAM command (primary audio, player
// register 1) in a movie object that then plays the playlist. A disc whose
// menus are Java (BD-J), or sets the stream from a register or from a menu
// button, sets nothing this can read - and says so, found false.
//
// The layout is MovieObject.bdmv as libbluray reads it (mobj_parse.c) and
// the instruction encoding as its HDMV virtual machine runs it
// (hdmv_insn.h, hdmv_vm.c): big-endian, 12-byte commands.
package bluray

import (
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Default is a playlist's default audio as the disc sets it: the primary
// audio stream number (1-based, in the playlist's stream table) and the
// movie object that set it.
type Default struct {
	Stream int
	Where  string
}

// command is one HDMV instruction: its opcode word and two operands.
type command struct{ op, dst, src uint32 }

func (c command) group() (grp, sub int) { return int(c.op>>27) & 0x3, int(c.op>>24) & 0x7 }
func (c command) immDst() bool          { return c.op&0x00800000 != 0 }
func (c command) branchOpt() int        { return int(c.op>>16) & 0xF }
func (c command) setOpt() int           { return int(c.op) & 0x1F }

// Instruction groups and options (hdmv_insn.h).
const (
	grpBranch    = 0
	grpSet       = 2
	branchPlay   = 2 // sub-group PLAY
	playPL       = 0 // PLAY_PL
	playPLItem   = 1 // PLAY_PL_PI
	playPLMark   = 2 // PLAY_PL_PM
	setSetSystem = 1 // sub-group SETSYSTEM
	setStream    = 1 // SET_STREAM
)

// objects reads MovieObject.bdmv's movie objects, each its commands.
func objects(b []byte) ([][]command, error) {
	if len(b) < 46 || string(b[:4]) != "MOBJ" {
		return nil, fmt.Errorf("MovieObject.bdmv isn't a movie object file")
	}
	n := int(binary.BigEndian.Uint16(b[48:]))
	off := 50
	var out [][]command
	for i := 0; i < n; i++ {
		if off+4 > len(b) {
			return nil, fmt.Errorf("movie object %d past the end", i)
		}
		cmds := int(binary.BigEndian.Uint16(b[off+2:]))
		off += 4
		if off+cmds*12 > len(b) {
			return nil, fmt.Errorf("movie object %d's commands past the end", i)
		}
		var cs []command
		for k := 0; k < cmds; k++ {
			o := off + k*12
			cs = append(cs, command{binary.BigEndian.Uint32(b[o:]), binary.BigEndian.Uint32(b[o+4:]), binary.BigEndian.Uint32(b[o+8:])})
		}
		off += cmds * 12
		out = append(out, cs)
	}
	return out, nil
}

// Defaults maps each playlist a movie object plays to the primary audio
// the same object set, immediately, before playing it.
func Defaults(backup string) (map[int]Default, error) {
	b, err := os.ReadFile(filepath.Join(backup, "BDMV", "MovieObject.bdmv"))
	if err != nil {
		return nil, err
	}
	objs, err := objects(b)
	if err != nil {
		return nil, err
	}
	out := map[int]Default{}
	for i, cs := range objs {
		audio := 0
		for _, c := range cs {
			grp, sub := c.group()
			switch {
			case grp == grpSet && sub == setSetSystem && c.setOpt() == setStream:
				// Bit 31 of the first operand: the primary audio is set,
				// its number in bits 16-27. From a register (no immediate
				// flag), only running it would tell: forget any earlier.
				audio = 0
				if c.immDst() && c.dst&0x80000000 != 0 {
					audio = int(c.dst>>16) & 0xFFF
				}
			case grp == grpBranch && sub == branchPlay && c.branchOpt() <= playPLMark:
				if audio > 0 && c.immDst() {
					pl := int(c.dst)
					if _, seen := out[pl]; !seen {
						out[pl] = Default{Stream: audio, Where: fmt.Sprintf("movie object %d", i)}
					}
				}
			}
		}
	}
	return out, nil
}

// Playlist is a MakeMKV source file's playlist number: 00800.mpls is 800.
func Playlist(source string) (int, bool) {
	n, err := strconv.Atoi(strings.TrimSuffix(source, ".mpls"))
	return n, err == nil && strings.HasSuffix(source, ".mpls")
}
