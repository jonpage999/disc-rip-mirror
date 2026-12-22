# discdb testdata

From TheDiscDB's data (github.com/TheDiscDb/data, MIT), as fetched 2026-12-22:

- `repo/` - three real titles' `metadata.json`, `release.json` and `disc01.json`, as
  they sit in the repo: Unstoppable (2010) on DVD, Total Recall (1990) on Blu-ray, and
  24 (2001) season 1 disc 1 on DVD (a series, with episode numbers).
- `*.files` - the first two discs' file inventories (`<size> <path>`), from the same
  releases' `disc01.odm.json`: every file on the disc, so the content hash's choice of
  files is tested too. Their hashes are the `ContentHash` of the `disc01.json` beside
  them.
