// Package makemkv reads what `makemkvcon -r info` says about a disc: its
// titles, and each title's streams. The line format and attribute numbers
// are MakeMKV's own (apdefs.h in makemkv-oss 2.1.1).
package makemkv

import (
	"bufio"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"
)

// Attribute numbers from apdefs.h's AP_ItemAttributeId.
const (
	attrType          = 1
	attrName          = 2
	attrLangCode      = 3
	attrLangName      = 4
	attrCodecID       = 5
	attrChapterCount  = 8
	attrDuration      = 9
	attrDiskSizeBytes = 11
	attrChannels      = 14
	attrSourceFile    = 16
	attrStreamFlags   = 22
	attrOriginalTitle = 24
	attrSegmentsMap   = 26
	attrOutputFile    = 27
	attrVolumeName    = 32
)

// Stream flags from apdefs.h's AP_AVStreamFlag_*.
const (
	FlagDirectorsComments    = 1
	FlagAltDirectorsComments = 2
	FlagVisuallyImpaired     = 4
	FlagCoreAudio            = 256
	FlagSecondaryAudio       = 512
	FlagHasCoreAudio         = 1024
	FlagDerivedStream        = 2048
	FlagForcedSubtitles      = 4096
)

// Kind is a stream's type, as MakeMKV names it.
type Kind string

const (
	Video     Kind = "Video"
	Audio     Kind = "Audio"
	Subtitles Kind = "Subtitles"
)

// Stream is one stream of a title, in MakeMKV's order - the order of the
// tracks in the file it writes.
type Stream struct {
	Index    int    `json:"index"`
	Kind     Kind   `json:"kind"`
	Lang     string `json:"lang,omitempty"` // ISO 639-2, as MakeMKV gives it
	LangName string `json:"lang_name,omitempty"`
	Codec    string `json:"codec,omitempty"`
	Channels int    `json:"channels,omitempty"`
	Name     string `json:"name,omitempty"`
	Flags    int    `json:"flags"`
	Attrs    []Attr `json:"attrs,omitempty"`
}

func (s Stream) Has(flag int) bool { return s.Flags&flag != 0 }

// Commentary is a director's or other commentary track.
func (s Stream) Commentary() bool {
	return s.Has(FlagDirectorsComments) || s.Has(FlagAltDirectorsComments)
}

// Title is one title MakeMKV offers to rip.
type Title struct {
	Index      int           `json:"index"`
	Duration   time.Duration `json:"duration"`
	Chapters   int           `json:"chapters"`
	Bytes      int64         `json:"bytes"`
	SourceFile string        `json:"source_file,omitempty"` // a Blu-ray's playlist, 00800.mpls
	Original   string        `json:"original_title,omitempty"`
	Segments   []string      `json:"segments,omitempty"`
	OutputFile string        `json:"output_file,omitempty"`
	Streams    []Stream      `json:"streams"`
	Attrs      []Attr        `json:"attrs,omitempty"`
}

// Disc is the whole of one info run.
type Disc struct {
	Type    string  `json:"type"` // "DVD disc", "Blu-ray disc"
	Name    string  `json:"name"`
	Volume  string  `json:"volume"`
	Drive   string  `json:"drive,omitempty"` // the drive's model line
	Titles  []Title `json:"titles"`
	Skipped []int   `json:"skipped,omitempty"` // titles under MakeMKV's minimum length (1-based, as it says)
}

// Parse reads info output. Lines it doesn't use are ignored; a malformed
// line it does use is an error, so a change in MakeMKV's format is said,
// never read as an empty disc.
func Parse(r io.Reader) (*Disc, error) {
	d := &Disc{}
	count := -1
	titles := map[int]*Title{}
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	for n := 1; sc.Scan(); n++ {
		line := sc.Text()
		tag, rest, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		var err error
		switch tag {
		case "TCOUNT":
			count, err = strconv.Atoi(rest)
		case "CINFO":
			err = d.cinfo(rest)
		case "TINFO":
			err = tinfo(titles, rest)
		case "SINFO":
			err = sinfo(titles, rest)
		case "DRV":
			f, e := fields(rest)
			if e == nil && len(f) >= 7 && f[6] != "" && d.Drive == "" {
				d.Drive = f[4]
			}
			err = e
		case "MSG":
			if f, e := fields(rest); e == nil && len(f) >= 6 && f[0] == "3025" {
				if i, e := strconv.Atoi(f[5]); e == nil {
					d.Skipped = append(d.Skipped, i)
				}
			}
		}
		if err != nil {
			return nil, fmt.Errorf("line %d: %v: %q", n, err, line)
		}
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	if count < 0 {
		return nil, fmt.Errorf("no TCOUNT line: MakeMKV didn't finish reading the disc")
	}
	for i := 0; i < count; i++ {
		t, ok := titles[i]
		if !ok {
			return nil, fmt.Errorf("TCOUNT says %d titles, title %d has no lines", count, i)
		}
		d.Titles = append(d.Titles, *t)
	}
	return d, nil
}

func (d *Disc) cinfo(rest string) error {
	f, err := fields(rest)
	if err != nil || len(f) != 3 {
		return fmt.Errorf("CINFO needs 3 fields")
	}
	switch atoi(f[0]) {
	case attrType:
		d.Type = f[2]
	case attrName:
		d.Name = f[2]
	case attrVolumeName:
		d.Volume = f[2]
	}
	return nil
}

func title(titles map[int]*Title, i int) *Title {
	t, ok := titles[i]
	if !ok {
		t = &Title{Index: i}
		titles[i] = t
	}
	return t
}

func tinfo(titles map[int]*Title, rest string) error {
	f, err := fields(rest)
	if err != nil || len(f) != 4 {
		return fmt.Errorf("TINFO needs 4 fields")
	}
	i, err := strconv.Atoi(f[0])
	if err != nil {
		return err
	}
	t, v := title(titles, i), f[3]
	t.Attrs = append(t.Attrs, Attr{atoi(f[1]), v})
	switch atoi(f[1]) {
	case attrDuration:
		t.Duration, err = duration(v)
	case attrChapterCount:
		t.Chapters, err = strconv.Atoi(v)
	case attrDiskSizeBytes:
		t.Bytes, err = strconv.ParseInt(v, 10, 64)
	case attrSourceFile:
		t.SourceFile = v
	case attrOriginalTitle:
		t.Original = v
	case attrSegmentsMap:
		t.Segments = strings.Split(v, ",")
	case attrOutputFile:
		t.OutputFile = v
	}
	return err
}

func sinfo(titles map[int]*Title, rest string) error {
	f, err := fields(rest)
	if err != nil || len(f) != 5 {
		return fmt.Errorf("SINFO needs 5 fields")
	}
	i, err1 := strconv.Atoi(f[0])
	j, err2 := strconv.Atoi(f[1])
	if err1 != nil || err2 != nil || j < 0 {
		return fmt.Errorf("bad title or stream number")
	}
	t := title(titles, i)
	for len(t.Streams) <= j {
		t.Streams = append(t.Streams, Stream{Index: len(t.Streams)})
	}
	s, v := &t.Streams[j], f[4]
	s.Attrs = append(s.Attrs, Attr{atoi(f[2]), v})
	switch atoi(f[2]) {
	case attrType:
		s.Kind = Kind(v)
	case attrName:
		s.Name = v
	case attrLangCode:
		s.Lang = v
	case attrLangName:
		s.LangName = v
	case attrCodecID:
		s.Codec = v
	case attrChannels:
		s.Channels, err = strconv.Atoi(v)
	case attrStreamFlags:
		s.Flags, err = strconv.Atoi(v)
	}
	return err
}

// duration reads MakeMKV's h:mm:ss.
func duration(v string) (time.Duration, error) {
	p := strings.Split(v, ":")
	if len(p) != 3 {
		return 0, fmt.Errorf("duration %q isn't h:mm:ss", v)
	}
	var total time.Duration
	for k, unit := range []time.Duration{time.Hour, time.Minute, time.Second} {
		n, err := strconv.Atoi(p[k])
		if err != nil {
			return 0, fmt.Errorf("duration %q isn't h:mm:ss", v)
		}
		total += time.Duration(n) * unit
	}
	return total, nil
}

func atoi(s string) int { n, _ := strconv.Atoi(s); return n }

// fields splits a comma-separated line whose strings are double-quoted
// (with backslash escapes inside, as MakeMKV writes them).
func fields(s string) ([]string, error) {
	var out []string
	for {
		if strings.HasPrefix(s, `"`) {
			var b strings.Builder
			k := 1
			for ; k < len(s); k++ {
				c := s[k]
				if c == '\\' && k+1 < len(s) {
					k++
					b.WriteByte(s[k])
					continue
				}
				if c == '"' {
					break
				}
				b.WriteByte(c)
			}
			if k >= len(s) {
				return nil, fmt.Errorf("unterminated string")
			}
			out = append(out, b.String())
			s = s[k+1:]
		} else {
			v, r, _ := strings.Cut(s, ",")
			out = append(out, v)
			if !strings.Contains(s, ",") {
				return out, nil
			}
			s = "," + r
		}
		if s == "" {
			return out, nil
		}
		if s[0] != ',' {
			return nil, fmt.Errorf("expected a comma")
		}
		s = s[1:]
	}
}
