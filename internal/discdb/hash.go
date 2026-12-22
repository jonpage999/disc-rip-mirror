// Package discdb is TheDiscDB (thediscdb.com, its data at
// github.com/TheDiscDb/data): which film or series a disc is, and what
// each of its titles is - the film, an episode, an extra - found by the
// disc's content hash in a copy of its data kept on the box
// (server-rebuild's docs/proposals/thediscdb.md). The copy is refreshed
// weekly; a refresh that fails, or a copy never fetched, leaves the page
// as it is without one, and is never in the way of a rip or a filing.
package discdb

import (
	"crypto/md5"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// File is one file of a disc, as its path from the disc's root.
type File struct {
	Path string
	Size int64
}

// ContentHash is TheDiscDB's identifier for a disc, from its files' sizes
// (the thediscdb-content-hash recipe, github.com/TheDiscDb/
// optical-disc-manifest): the files chosen - a Blu-ray's BDMV/STREAM/
// *.m2ts, a DVD's VIDEO_TS/*.VOB, .IFO and .BUP, never BDMV/BACKUP or a
// 3D disc's .ssif - sorted by their bare names byte by byte, and MD5 over
// each size as an 8-byte little-endian integer, in upper-case hex. "" when
// no file is chosen.
func ContentHash(files []File) string {
	var chosen []File
	for _, f := range files {
		// Matched without regard to case, as the recipe's own reference
		// (PowerShell's -like and -in) does.
		p := filepath.ToSlash(f.Path)
		up, ext := strings.ToUpper(p), strings.ToUpper(filepath.Ext(p))
		switch {
		case strings.HasPrefix(up, "BDMV/STREAM/") && ext == ".M2TS":
		case strings.HasPrefix(up, "VIDEO_TS/") && (ext == ".VOB" || ext == ".IFO" || ext == ".BUP"):
		default:
			continue
		}
		chosen = append(chosen, File{Path: filepath.Base(p), Size: f.Size})
	}
	if len(chosen) == 0 {
		return ""
	}
	sort.Slice(chosen, func(i, j int) bool { return chosen[i].Path < chosen[j].Path })
	h := md5.New()
	var b [8]byte
	for _, f := range chosen {
		binary.LittleEndian.PutUint64(b[:], uint64(f.Size))
		h.Write(b[:])
	}
	return strings.ToUpper(hex.EncodeToString(h.Sum(nil)))
}

// HashBackup is the content hash of a disc's backup folder - MakeMKV's
// decrypted backup keeps each file's size - from its VIDEO_TS or
// BDMV/STREAM. An error when it has neither.
func HashBackup(dir string) (string, error) {
	var files []File
	for _, sub := range []string{"VIDEO_TS", filepath.Join("BDMV", "STREAM")} {
		entries, err := os.ReadDir(filepath.Join(dir, sub))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return "", err
		}
		for _, e := range entries {
			if !e.Type().IsRegular() {
				continue
			}
			info, err := e.Info()
			if err != nil {
				return "", err
			}
			files = append(files, File{Path: filepath.ToSlash(filepath.Join(sub, e.Name())), Size: info.Size()})
		}
	}
	h := ContentHash(files)
	if h == "" {
		return "", fmt.Errorf("%s has no VIDEO_TS or BDMV/STREAM files", dir)
	}
	return h, nil
}
