# disc-rip

DVDs and Blu-rays into the Movies and TV Shows libraries. The design is server-rebuild's
`docs/proposals/video-rip.md`.

## What it does today

- `internal/makemkv` reads `makemkvcon -r info`: the disc, its titles and their streams.
- `internal/tracks` chooses each title's streams by the operator's rule: the video; every
  English audio track, commentary included; the disc's default audio track (its first),
  always, kept as the default; every English subtitle; forced subtitles in any language,
  kept as forced. An HD track's core (AC3 or DTS) goes with it, so a player that can't
  decode the HD track plays the core rather than the server transcoding.
- `internal/naming` builds the libraries' names:
  `Movies/<Title> (<Year>)/<Title> (<Year>).mkv` and
  `TV Shows/<Show> (<Year>)/Season NN/<Show> (<Year>) - SxxEyy - <Episode>.mkv`, a
  colon as ` - `, Windows' forbidden characters dropped.

## Tests

`bin/test` - podman only.
