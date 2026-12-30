# disc-rip

DVDs and Blu-rays ripped, organised and named for the Movies and TV Shows libraries. The
designs are server-rebuild's `docs/proposals/video-rip.md` and
`docs/proposals/video-three-services.md`: `run` is video-rip's, `page` and `thediscdb`
are video-import's; moving files into the libraries is video-ingest's, with no code here.

## What it does today

- `internal/makemkv` reads `makemkvcon -r info`: the disc, its titles and their streams.
- `internal/tracks` suggests which of each title's streams to keep, by the operator's rule: the video; every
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
  `Movies/<Title> (<Year>) {tmdb-N}/<Title> (<Year>) {tmdb-N}.mkv` and
  `TV Shows/<Show> (<Year>) {tmdb-N}/Season NN/<Show> (<Year>) - SxxEyy - <Episode>.mkv`, a
  colon as ` - `, Windows' forbidden characters dropped. The id (operator, 2026-12-23
  (Wed)) is what Plex and Jellyfin match by; on an episode's file Jellyfin would take it
  for the episode's own. A title typed in without TMDB has none.

- `disc-rip run` (`internal/job`) rips a disc in two halves (operator, 2026-12-23 (Wed)).
  It reads MakeMKV's title list and, with 7-Zip for a DVD and VideoLAN's `udfls` and
  `udfcat` for a Blu-ray (its UDF 2.50 is beyond 7-Zip), the disc's file list (the content hash)
  and its navigation files (the default audio). It leaves
  them in the job's folder as `disc.json` and waits for `picks.json`, looking every two
  seconds. Then it rips the titles picked, straight from the disc, no copy of the whole
  made: one MakeMKV run for every title, else one run each, as MakeMKV takes one or all.
  `progress.json` says how far it is, its time renewed every 10 seconds. Each title keeps
  every track on the disc: which to drop is chosen on the page. MakeMKV leaves out the
  forced-only copies of a Blu-ray's subtitles that are empty, and so does the title's list. `--all` asks nothing;
  `--armed F` lets a waiting disc go once F is gone; `--event F` is told when a disc
  starts and stops waiting. A folder a dead rip left is removed by the next.

## The page

`disc-rip page --work W --outbox O --filer F` is where a ripped disc is organised and
filed into the outbox (`internal/page`), under `O/Movies` and `O/TV Shows` by the names it
will have in the libraries. It never sees the libraries. Behind its own login form - never HTTP basic auth (operator,
2026-12-23 (Wed)): the password (`PAGE_PASSWORD`; it never runs without one) gives a
session cookie (HttpOnly, Secure, SameSite=Strict) good for 30 days, signed with a key
derived from the password, so it outlives the page's idle stop and a new password ends
every session; a wrong password waits a second, one try at a time; "Log out" on every
page ends it. A form posted from another site is refused, the login's included.

- The front page lists the work area's discs, each with a status word: `waiting for you to
  pick its titles`, `ripping title N, i of n`, `waiting for a choice`, `busy: ...`, `filed`, `nothing ripped`,
  `joined onto <disc>, to be filed with it`; and above them, a disc being read now, for
  how long and how far by MakeMKV's own count (`reading.json`, `internal/job/reading.go`):
  its titles aren't known until that ends, minutes in. It refreshes itself.
- **Picking** (`pick.go`): a disc `run` is waiting on shows every title with its length,
  size, tracks and everything MakeMKV says of it; the film or episodes TheDiscDB names are
  ticked; a Blu-ray's versions of one film (lengths within a tenth, at least half their
  pieces shared) are put together, with the pieces each alone plays. The picks are
  written once. A rip not heard from for two minutes is said to have stopped, and can be
  forgotten.
- A disc's page once ripped: what it is - found on TMDB (`TMDB_TOKEN`, TMDB's API read access
  token, sent as a header) or typed in - then one section per title with its source,
  length, chapters, size, segments and status, six stills and a 20-second
  clip (made by ffmpeg when first asked for, one at a time, kept until filing).
- Each title is used as the film, an episode (season, number, a last number for two in
  one file, its name - TMDB's when left blank) or skipped. The page suggests, marked
  `suggested` until saved: for a film the longest title; for a series the titles within
  a fifth of the commonest length, numbered on from the operator's last.
- **Tracks**: each title lists every track on the disc, ticked as the rule has it (its
  default audio following the film's original language once that is known). Tick others,
  pick the default audio, mark forced subtitles; saved as it was, a title goes on
  following the rule. A choice needs a video track, an audio track and a kept default
  (never an HD track's core), or it can't be filed. Filing then writes the title again
  with `mkvmerge`, those tracks alone, checked after, and files that; one with nothing to
  change is filed as it is. The rip itself stays until the whole disc is filed.
- **Parts** (`join.go`): a film over two discs, or an episode in two titles, is one file.
  On the first part's page, "In parts" picks the title that goes on its end, from any disc
  not yet filed, and then the next. Each part keeps the tracks chosen on its own disc's
  page, and those have to line up - as many, each the same kind, language, format and
  channels, in order - or the review names the first difference and nothing is filed.
  Filing cuts each part to its tracks, then appends them with `mkvmerge`, nothing
  re-encoded. A part that runs on past its picture (a late subtitle, longer sound) would
  hold the picture still at the join: the next is moved back by that much. The chapters
  are written again to match, and the joined picture must be as long as the parts'
  together. The review then says where each part starts, to play the file over, and
  anything `mkvmerge` warned of. The first part gives the file its name and marks.
  A disc that was only a part needs no identifying and is closed with the first; one with
  other titles ripped stays for them, and can't be filed before the first part's.
- **A finished rip is never deleted but by filing** (Titanic's first disc was, over a
  length 32 seconds from the disc's list, 2026-12-23 (Wed)): a file longer or shorter than
  listed is kept with a WARNING giving each track's own length; one that can't be read is
  kept, its title a FAIL; a rip that stops part-way keeps the titles it had finished
  (`partial.json`), as does forgetting it. Filing removes what the review says it will.
- Flagged, as WARNING lines: a title the same length as another with its segments in
  another order (a decoy, or another cut).
- **Episode order by dragging** (`static/order.js`, a series disc): a title dropped on
  another moves there, and the episodes are numbered again in the page's order from the
  lowest, within each season; a renumbered episode's name is cleared, so saving fills
  TMDB's in again. The numbers can always be typed instead.
- A rip still being written has no summary yet: it is listed with how far it is -
  the title, for how long, and MakeMKV's step and percentage (`rip.log`, its `--progress`
  file) - and can't be organised.
- The review lists every file filing will write, with its final name, and what stops it
  (nothing identified, a name the outbox has - never overwritten - two titles to one
  name, two titles as the film). Filing hands the
  files to **the host's filer** (operator, 2026-12-22 (Tue): music-ingest's way): the
  page's work area and outbox are separate mounts, so a move there would be a copy -
  minutes for a Blu-ray film. `page --filer F` names a folder the filer watches; the
  page writes `<job>.plan` there, one file a line (`<title> TAB <path in the work area>
  TAB movies|tv TAB <path beneath that folder>`, nothing outside the job's own folder), and
  waits up to 2 minutes for `<job>.done` (`ok TAB <title>`, or `fail TAB <title> TAB
  <why>` at the first it can't move). The filer - the service's own account, on the
  host, where the two are one filesystem - renames each file, never over one there.
  What moved is kept in `filing.json`, so filing again goes on from the next file; an
  answer the page didn't wait for is taken by the next filing. Once every file is in,
  filing records them in `filed.json` and removes what is left of the disc.

## TheDiscDB

`internal/discdb` (server-rebuild's `docs/proposals/thediscdb.md`): which film or series
a disc is, and each title's part in it, from TheDiscDB's data (github.com/TheDiscDb/data,
MIT).

- `disc-rip thediscdb refresh --dir D`: a fresh shallow, blob-less, sparse clone of the
  data's JSON (`metadata.json`, `release.json`, `discNN.json`) into `D/checkout.new`,
  an index built from it (`D/index.json`, content hash -> discs), put in place of the
  last, the clone removed. Any failure - no network, the repo gone or moved, more than a
  tenth of the files unreadable, no disc, under half the last index's discs - keeps the
  last index and writes `D/warning`; so does a refresh past its own 10-minute deadline (`RefreshConfig.Timeout`; a hung fetch is killed). It exits 0 all the same.
- The content hash: MD5 over the sizes of a Blu-ray's `BDMV/STREAM/*.m2ts` or a DVD's
  `VIDEO_TS` VOB/IFO/BUP files, sorted by name, each as 8 little-endian bytes - read
  from the disc by `run`. Tested against two real discs' file lists.
- The page (`--thediscdb D`): a disc whose hash is in the index is offered with a
  **Use** button - the film or series, and each title paired (source file and segment
  map, else length and size) as the film, an episode or skipped, marked `matched`. The
  copy's state - a failed refresh, never fetched - is said on the page; no copy is a page
  as before.

## The library tidy

`disc-rip tidy --movies M --tv T` compares the libraries with the naming rule and
prints the renames it wants - a folder before what is in it, each path as it stands
after the renames above it - and what needs a hand (no year in a folder's name, more
than one video in a film's folder, an episode with no SxxEyy or in another season's
folder, a folder that isn't a season). A colon written as ` -` or dropped, a file named
apart from its folder, `Season 1` and `Specials` (`Season 00`) are all named again; an
episode keeps the name that follows its code; subtitles and `.nfo` files sharing a
video's name go with it, and a folder's TMDB id is kept. It changes nothing: bringing the files in line is a job of its
own (the operator, 2026-12-22).

## Tests

`bin/test` - podman only. `bin/test-tools` joins made-up DVD video with the real
`mkvmerge` and `ffmpeg`, in the page's image: run it after a change to cutting or joining.

## The image

`Containerfile` builds two, on Debian trixie. The default is video-rip's: MakeMKV 2.1
(makemkv-oss 2.1.1 from source, makemkv-bin 2.1.0's `makemkvcon`, each tarball checked by
SHA-256), mkvmerge and disc-rip. `--target page` is video-import's: ffmpeg,
mkvmerge, git and disc-rip, no MakeMKV. Building the first accepts MakeMKV's EULA; the operator holds a
purchased licence, and the key comes from the service's secrets at run time.
