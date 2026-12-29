# Feature goals

Scope comes from Stage 1 in `BETA-ROADMAP.md` (`internal-docs` repo): several stations and ad breaks, on CC-licensed or owned audio only.

## Working now

- Any number of stations, added or removed while running
- Position taken from the clock, surviving restarts
- Libraries with mixed formats
- Dead-air detection in the logs
- Station list and streams for `listener-web`

## Stage 1, not built yet

- **Ad breaks.** House ads placed at slots the schedule defines. An ad is another piece of audio decoded into the same encoder, so it fits where `stream.Run` moves to the next track. The slots have to be part of the schedule's timing, or position stops being a function of the clock.
- **Playback rules.** The performance complement: limits on how often an artist or album plays within three hours. This belongs in `internal/schedule`, and needs artist and album tags from `internal/library`.
- **Now playing.** The current track only.
- **Scale to zero.** Run a station's encoder only while someone is listening. The schedule already allows it; the gateway needs to count listeners and signal the worker.
- **Alerting on dead air**, beyond a log line.

## Rules every feature has to respect

From `CONCEPT.md` §3. Breaking either one costs the platform its access to the statutory webcasting license.

- Listeners can't pick, replay or preview a particular track.
- Upcoming tracks are never published.

## Out of scope for this repo

Artist uploads, the rights catalog and takedowns. Accounts, SoundExchange reporting and statutory-licensed music are outside the beta altogether.
