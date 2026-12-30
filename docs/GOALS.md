# Feature goals

Scope comes from Stage 1 in `BETA-ROADMAP.md` (`internal-docs` repo): several stations and ad breaks, on CC-licensed or owned audio only.

## Working now

- Any number of stations, added or removed while running
- Stations by folder, genre, or any mix of rules on artist, album, title, year and path
- Position taken from the clock, surviving restarts
- Libraries with mixed formats
- Dead-air detection in the logs
- Repeat limits: an hour between tracks by the same artist or from the same album
- Scale to zero: a station's encoder runs only while someone is listening
- Now playing: the current track only, in the stream and in the station list
- Station list and streams for `listener-web`
- An admin site for building stations, apart from everything listeners can reach
- Listening history: which tracks were heard, when and by how many, shown on the admin site
- Artist stations that play the approved uploads from `catalog-services`, and nothing else
- Ads between tracks, scheduled on the admin site by period, station, run rate and total runs
- Signed links that expire, and a limit on streams per address, against copying
- An invalid station file leaves the stations as they were, as long as nothing restarts

## Stage 1, not built yet

- **Strict playback rules.** The repeat limits are for better listening and give way on small stations. Statutory licensing would need the performance complement as a hard rule, including for tracks whose tags don't name an artist.
- **Alerting on dead air**, beyond a log line.

## Rules every feature has to respect

From `CONCEPT.md` §3. Breaking either one costs the platform its access to the statutory webcasting license.

- Listeners can't pick, replay or preview a particular track.
- Upcoming tracks are never published.

## Out of scope for this repo

Artist uploads, the rights catalog and takedown requests, which are in `catalog-services`. Taking down music from the library is still done with an `exclude` rule on each station. Accounts, SoundExchange reporting and statutory-licensed music are outside the beta altogether.
