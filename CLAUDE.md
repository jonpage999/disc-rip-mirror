# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

## What this repo is

`disc-rip`: DVDs and Blu-rays from the home server's drive into its Movies and TV Shows
libraries - backed up, identified, the titles chosen, ripped with MakeMKV, the streams
filtered and the files named. Its design, and every decision the operator has made on
it, are server-rebuild's `docs/proposals/video-rip.md` (Part 1); `README.md` here is
what the app does today. The service that runs it is server-rebuild's
`services/video-rip/`.

Hosted by the `claude-server-rebuild` agent as a further checkout
(`docs/proposals/app-projects.md`). It lives on the operator's Forgejo, which mirrors it
to GitHub.

## How it reaches the box

server-rebuild builds video-rip's image from this repo at a commit it pins
(`[source.disc-rip]`), with a read-only deploy key. Nothing here is live until the
operator bumps that pin and upgrades the service.

## Rules

- **Nothing is installed on the host** beyond podman: Go and every other tool run in a
  pinned container. A new host dependency or language is the operator's decision.
- **Tests are part of the work**, in the same change. Command runs (makemkvcon,
  mkvmerge) go through `internal/run`'s `Runner`, which tests replace; the parsers are
  tested against real tool output in `testdata/` where we have it.
- **`bin/test`** is the whole suite (gofmt, vet, staticcheck, `go test`), in a container
  pinned like server-rebuild's `bin/sr-test`; keep the Go pins together. Nothing is
  vendored; `go.sum` pins every module's hash.
- **Status words and colours are server-rebuild's**: the operator is colour deficient,
  so a status is always a word (`matched`, `skipped: too short`), never colour alone.
- **The operator's decisions are recorded in the proposal**, not here, the same turn.
- Commits are authored as the operator, with the session's `Co-Authored-By` and
  `Claude-Session` trailers.
- **Every change reaches `main` through a pull request on Forgejo**, however small: the
  agent pushes a branch, without asking, and opens it once tested; the operator approves
  it; the agent merges it, with a merge commit. Forgejo refuses the agent's push to
  `main`, and a merge of any commit made after the approval. The operator can push to
  `main` (operator, 2026-12-28 (Mon)).
- **A release is a tag**, `v1.2.3`: server-rebuild offers an upgrade only for a new one
  (operator, 2026-12-28 (Mon)). After a merge that changes the program, its
  Containerfile, its dependencies or the Go version, the agent puts an annotated tag on
  the merge commit and pushes it; a merge of documents, tests or editor settings alone
  gets none. A fix raises the last number, something new the middle one, a change its
  deployment must follow the first.
