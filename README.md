# disc-rip

DVDs and Blu-rays into the Movies and TV Shows libraries. The design is server-rebuild's
`docs/proposals/video-rip.md`.

## What it does today

- `internal/makemkv` reads `makemkvcon -r info`: the disc, its titles and their streams.
- `internal/tracks` chooses each title's streams by the operator's rule: the video; every
  English audio track, commentary included; the disc's default audio track (its first),
  always, kept as the default; every English subtitle; forced subtitles in English and in the
  default audio's language, kept as forced. An HD track's core (AC3 or DTS) goes with it, so a player that can't
  decode the HD track plays the core rather than the server transcoding.
- **The default audio** (`tracks.Default`): the disc's own command where it can be read -
  a DVD's "Set Audio Stream" pre-command for the title (`internal/dvd`, its IFO files), a
  Blu-ray's SET_STREAM in the movie object that plays the playlist (`internal/bluray`,
  `MovieObject.bdmv`) - then the film's original language (`--original-language`, from
  TMDB once identification exists), then the first track. A disc with Java menus, or one
  setting it from a register or a menu button, sets nothing readable. MakeMKV's own "d"
  mark is never used: it marks the first track it writes.
- `internal/naming` builds the libraries' names:
  `Movies/<Title> (<Year>)/<Title> (<Year>).mkv` and
  `TV Shows/<Show> (<Year>)/Season NN/<Show> (<Year>) - SxxEyy - <Episode>.mkv`, a
  colon as ` - `, Windows' forbidden characters dropped.

## Tests

`bin/test` - podman only.

## The image

`Containerfile` builds video-rip's image: MakeMKV 2.1 (makemkv-oss 2.1.1 from source,
makemkv-bin 2.1.0's `makemkvcon`, each tarball checked by SHA-256), mkvmerge, eject and
disc-rip, on Debian trixie (MakeMKV's binary needs glibc). Built 2026-12-22 (Tue):
306 MB, `makemkvcon` 2.1.0 and `mkvmerge` v92.0 run in it. Building it accepts MakeMKV's
EULA; the operator holds a purchased licence, and the key comes from the service's
secrets at run time.
