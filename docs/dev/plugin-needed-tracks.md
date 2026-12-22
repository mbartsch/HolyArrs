---
title: Needed tracks for plugin Downloaders
description: Proposal to tell a plugin Downloader which tracks of an album are still needed.
level: Expert
sidebar: { order: 9 }
---

**Status:** [Proposal for HolyArrs](https://github.com/HolyArrs/HolyArrs/issues/2771). A branch of the slskd plugin supports the `tracks` request. This proposal also asks the plugin to confirm what it queued.

## Problem

When one track of an album is missing, HolyArrs searches for the album again and the plugin queues every file. Tested with HolyArrs 1.4.12 and slskd 0.26.2: 12 of 13 tracks imported, one was refused for its length, and the next grab queued all 13 files to fill it.

A plugin can't avoid this. A search carries artist, album and year. The `add` job carries `name`, `category`, `file`, `magnet`, `info_hash` and `stopped`. Neither names the missing track.

Reported in [mbartsch/HolyArrs-slskd#19](https://github.com/mbartsch/HolyArrs-slskd/issues/19).

## Contract

Add an optional `tracks` list to the `add` job of the `downloader` hook:

```json
{
  "name": "Artist - Album (2008) [FLAC]",
  "category": "music",
  "file": "<base64>",
  "tracks": [{ "disc": 2, "number": 3, "title": "The Future" }]
}
```

- `tracks` lists the tracks this grab should fill. It can include the whole album.
- `disc` starts at 1. A one-disc album uses 1. `number` is the track's number on that disc.
- `title` is the track name on the chosen pressing.
- Leave `tracks` out for movies and shows, and whenever the list can't be read in full. A partial list would leave tracks behind.
- It is a hint. A plugin may ignore it and fetch the whole album, so older plugins keep working.
- The plugin lists only the files it queued in `Files`, with their total in `Size`.

When the plugin queues every requested track and deliberately leaves out other audio tracks from the Release, it confirms that in the `add` reply.

```json
{ "id": "job-42", "partial_tracks": true }
```

For a whole album, including a fallback when a match is unclear, omit `partial_tracks` or return `false`. An older plugin's `{"id": "job-42"}` keeps the usual size check.

## Changes in HolyArrs

Paths are under `app/backend/internal/`.

1. In `downloads/client.go`, add `Tracks` to `AddRequest`. Built-in Downloaders ignore it. In `plugins/hooks/downloader.go`, copy it to `AddJob` with `json:"tracks,omitempty"` and pass the plugin's `partial_tracks` answer back to `send`.
2. In `downloads/grab_send.go`, take one snapshot before sending `add` to a plugin for a track.
   - Start with the grabbed Slot. If it appears in `sources.PickSlots(rel)`, include the other Slots still chosen for this Release and Version.
   - Keep each Slot's ID, creation time and item ID. Build `tracks` from those items, using disc, number and title as in `importer/check_reads.go`. Record whether the request covers fewer tracks than the chosen pressing.
3. If `add` carried `tracks`, recheck only the saved Slots in the `downloads/grab.go` transaction. Verify each Slot's identity, item, Version and chosen Release. Keep the existing error if the grabbed Slot changed. Drop any other Slot that changed. Never add a newly chosen Slot to `slot_ids`, even when reusing the download.
4. Set `partial_tracks` on the download only if the request covered fewer tracks than the chosen pressing and the plugin confirmed it. Otherwise store `false`, including on a fresh send that reuses a row. Never infer this flag from the final `slot_ids`.
5. In `importer/fake.go`, skip `claimMismatch` only for that confirmed subset. A single track can hold less than a tenth of the Release's size. Keep the track length and minimum file size checks.
6. Document both fields in the Downloader table in `docs/dev/plugins.md`.

## Open questions

- **Same Release again:** a retry of a Release that already has a finished download may return a new id when the track list differs. Check that `heldBy` and the reuse of an earlier download in `grab.go` accept that.
- **Which Release to pick:** the Release with the bad track must not be picked again for that track. Check that the existing refusal rules cover one track of an album.
- **Space check:** it reserves the full Release size. That is safe but too high for one track.

## What the slskd plugin does

- It queues only the matching files when every needed track has exactly one file whose name ends in the title, with the track number before it.
- Otherwise it queues the whole album, as it does today. This includes files with running numbers across discs, or with no numbers.
- It needs no version check: no `tracks`, no change.

## Tests to add

- The `add` job for one missing track holds that track only.
- The `add` job for a full album holds every needed track, with the right discs.
- Movies, shows and an unreadable track list leave `tracks` out.
- A confirmed single track under a tenth of the Release's size passes the size comparison. A track with the wrong length still fails.
- The same small download fails the comparison for a whole-album request, an ignored hint or a fallback to the whole album. Repeat with a row reused after a confirmed partial download.
- Start with tracks 1, 2 and 3 in `PickSlots`, with only 1 and 2 still chosen. Grab track 1 and pause the plugin's reply. Choose track 3 for the same Release and move track 2 to another Release. After the reply, only track 1 joins the download. Changing track 1 instead must fail the grab.
- A track filled this way leaves the album's other tracks unchanged.
