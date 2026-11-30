# Open work — library-studio-kh

Open tasks and known defects for this repository only; updated in the same commit whenever work starts, changes, or closes.

- [ ] **Discovery, calendar, multilingual subtitles, and household additions (shelved)** — Six-slice feature plan (slices A–F, none implemented), deferred until urgent studio work has shipped. **Next:** Wait for owner go-ahead, then start with slice A (foundations: preferences, catalog, catalog store, adoption, selection) with tests before UI changes.
- [ ] **A music import Lidarr never recorded a file for stays unproven** — Lidarr's whole-import history row names the album but no folder; the folder comes from Lidarr's own per-file import row for the same download. A download Lidarr imported without writing that row (a re-import of tracks it already had) has no folder, so its copy is left protected and the skip is logged in `host.err.log`. **Next:** Read the album's track files (`GET /api/v1/trackfile?albumId=N`) when a proof is missing, if the owner wants those copies cleared too.
