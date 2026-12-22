- `ncis-dvd.txt`: `makemkvcon -r --cache=1 info disc:0` on the server's LG with a PAL
  NCIS DVD, 2026-12-22 (Tue), MakeMKV 2.1.0 - the spike's output, cut where the
  operator's `head -80` cut it (title 0's first audio stream), with the empty drive
  slots 3-15 and titles 2-4's identical MSG lines left out.
- `film-bluray.txt`: written by hand in the same format, from MakeMKV's attribute
  numbers (`apdefs.h`, makemkv-oss 2.1.1): a film whose first audio track is French,
  with an English dub, an English commentary, a TrueHD track and its AC3 core, and
  English, French and forced English subtitles - the cases the track rule has to get
  right. Replace it with a real disc's output when one has been read.
