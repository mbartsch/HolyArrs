---
title: Needed tracks for plugin Downloaders
description: Proposal to tell a plugin Downloader which tracks of an album are still needed.
level: Expert
sidebar: { order: 9 }
---

**Status:** proposal, not implemented in HolyArrs. The slskd plugin has support for it on a branch.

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

- `tracks` holds only the tracks this grab should fill, not the whole album.
- `disc` starts at 1. A one-disc album uses 1. `number` is the track's number on that disc.
- `title` is the track name on the chosen pressing.
- Leave `tracks` out for movies and shows, and whenever the list can't be read in full. A partial list would leave tracks behind.
- It is a hint. A plugin may ignore it and fetch the whole album, so older plugins keep working.
- The plugin lists only the files it queued in `Files`, with their total in `Size`.

## Changes in HolyArrs

Paths are under `app/backend/internal/`.

1. **`plugins/hooks/downloader.go`:** add `Tracks` to `AddJob` with `json:"tracks,omitempty"`, and copy it from the request in `PluginEngine.Add`.
2. **`downloads/client.go`:** add the same list to `AddRequest`. The other Downloaders ignore it.
3. **`downloads/grab_send.go`, `send`:** fill it for plugin Downloaders when the Slot is a track.
   - Start with the grabbed Slot. Add the Slots from `sources.PickSlots(rel)` that are still chosen for this Release and belong to the same Version. `grab.go` applies the same rule after sending, when it fills `slot_ids`. Share that rule so the two lists agree.
   - Read disc, number and title from each Slot's item, as `albumTracks` in `importer/check_reads.go` does.
4. **`importer/fake.go`, `claimMismatch`:** don't compare sizes when only some tracks were requested. The rule refuses a download that holds less than a tenth of the Release's size, so one track of a long album would be refused as a likely fake. The check needs to know that `tracks` was sent, for example from a flag stored on the download. The track length check still applies.
5. **`docs/dev/plugins.md`:** add `tracks` to the `add` row of the Downloader table.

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
- One track under a tenth of the Release's size is imported when `tracks` was sent, and still refused when it was not.
- A track filled this way leaves the album's other tracks unchanged.
