# stream-services

The audio pipeline for the radio platform: it decides what each station is playing and streams it over HLS. This is Stage 1 of the public beta roadmap (`BETA-ROADMAP.md` in the `internal-docs` repo), and it carries over the engine proven in `mvp`.

- **`worker`** keeps every station listed in `config/stations.json` ready, and streams the ones someone is listening to. It rereads the file every 10 seconds, so stations can be added, changed or removed without a restart.
- **`gateway`** serves the station list and the streams to listeners, and tells the worker which stations have any.
- **`admin`** is the site for creating, previewing and editing stations, and for seeing who listened to what. It is separate from everything listeners can reach: see [Admin site](#admin-site).

## Run it

```
cp .env.example .env                                   # point it at your music
cp config/stations.example.json config/stations.json   # list your stations
docker volume create catalog-services_audio            # only if catalog-services has never run here
docker compose up -d --build
```

To listen in a player such as VLC, open `http://localhost:8099` followed by a `stream_url` from `http://localhost:8099/stations`. It has to be opened within an hour, see [Protection against copying](#protection-against-copying).

| Endpoint | Returns |
|---|---|
| `GET /stations` | Each station's `id`, `name`, `on_air`, `now_playing` and `stream_url`. An idle station is on air, because it plays as soon as someone tunes in |
| `GET /hls/...` | The live streams, through signed links only. Start with a `stream_url` |
| `GET /healthz` | `ok` while the gateway is up |

## Stations

| Field | Meaning |
|---|---|
| `id` | Lowercase letters, digits and hyphens. Used in URLs, and it determines the shuffle order |
| `name` | What listeners see |
| `tracks_dir` | Folder inside the music library, scanned recursively. `.` is the whole library, and the default for a station with `include` rules |
| `include` | Optional. Rules for what to play, see below. Without them the station plays the whole folder |
| `exclude` | Optional. Rules for what to leave out. They win over `include` |
| `artist_id` | Optional, instead of the three above. The station plays an artist's approved uploads, see [Artist stations](#artist-stations) |
| `ad_tags` | Optional. Words for choosing the station's ads, see [Ads](#ads) |
| `epoch` | When the station's schedule began. Playback position is measured from it |
| `disabled` | Optional. `true` takes the station off air |

### Genre and custom stations

`include` and `exclude` are lists of rules. A track matches a rule if it matches **every** field in it, and a field if it matches **any** of its values. A station plays the tracks that match at least one `include` rule and no `exclude` rule.

| Rule field | Matches |
|---|---|
| `genre` | Any of the genres in the file's tag. "Hip-Hop/Rap" counts as both Hip-Hop and Rap. The whole name has to match: "Rock" doesn't find "Indie Rock" |
| `artist` | The artist, with or without guests ("feat.") |
| `album`, `title` | The album or the track title |
| `from_year`, `to_year` | The year in the tags, inclusive. The original release year is used if the file has one |
| `path` | A file, or a folder and everything in it, relative to `tracks_dir` |

Names ignore case, spaces and punctuation, so "hip hop" finds "Hip-Hop". A genre station:

```json
{
  "id": "jazz",
  "name": "Jazz",
  "epoch": "2026-01-01T00:00:00Z",
  "include": [{ "genre": ["Jazz", "Bebop"] }]
}
```

A custom one, with everything by two artists, 80s New Wave and one hand-picked track, but no live album:

```json
{
  "id": "night-drive",
  "name": "Night Drive",
  "epoch": "2026-01-01T00:00:00Z",
  "include": [
    { "artist": ["LCD Soundsystem", "Kraftwerk"] },
    { "genre": ["New Wave"], "from_year": 1980, "to_year": 1989 },
    { "artist": ["Queens of the Stone Age"], "title": ["I Sat by the Ocean"] }
  ],
  "exclude": [{ "album": ["The Long Goodbye"] }]
}
```

Two commands help with writing rules. They answer from the worker's last scan, so they take a second:

```
docker compose exec worker catalog genres   # every genre and how many tracks it has
docker compose exec worker catalog check    # what each station would play, and rules that match nothing
```

`check` also takes the path of a draft, such as `/config/draft.json` for `config/draft.json`.

### Artist stations

A station with an `artist_id` plays everything that one artist, or their label, uploaded to `catalog-services` and that was approved there. It never plays anything from the music library, and other stations never play uploads. In the admin site, choose the artist under "Music from".

The worker mounts the approved uploads read-only and goes by their list, `tracks.json`, which `catalog-services` keeps. It reads the list every 10 seconds. A track that is muted or loses its approval is off the air within that time, plus the few seconds that players are behind. A track plays only if the list says that its artist or label cleared it directly.

Any change to an artist's list restarts their station, so listeners hear a short gap and its position jumps. A station without approved tracks is off air.

### Mistakes in the file

A mistake in `stations.json`, such as invalid JSON or a misspelled field, doesn't take stations off air: the worker and the gateway keep using the last list that worked, and log what is wrong and where. They only remember it while they run, so a restart with a broken file leaves every station off air until it is fixed. The admin site shows the mistake and can load an earlier version.

### Scanning

Tracks are read when a station starts. The first scan of a large library can take 20 minutes, and the stations that need it are off air until it finishes. After that, durations and tags are remembered and only new or changed files are read. Stations with the same `tracks_dir` share a scan for 10 minutes. After changing music files, run `docker compose restart worker`. Adding, removing or retagging tracks, or changing a station's rules, changes the loop, so the station's position jumps.

## Admin site

The site lists the stations and has a builder that shows, while you edit, how many tracks each rule matches and a random sample of what would play. Its Station file page edits `stations.json` directly and has its history.

**Who gets in.** The public side and the admin side share no port, network or login:

- The port is published on this machine's loopback interface only. [Tailscale Serve](https://tailscale.com/kb/1312/serve) puts it on the tailnet over HTTPS and tells the site who is asking, so there is no password.
- Only the Tailscale logins in `ADMIN_USERS` are let in. Tagged devices, such as servers, have no login and are refused.
- The gateway's mount of the station file is read-only. The admin container is the only one that can write it, and `listener-web` can't reach that container.

The site trusts the login header that Tailscale sets. Never publish its port on another address, because then anyone could forge it.

**Artists and labels, and takedowns.** Those menu items are served by `catalog-services`, which joins the `backoffice` network of this stack. The admin site checks the login and passes it on, so there is one address and one list of users. Without `catalog-services` running, only those pages are missing.

**Set it up:** put your login in `ADMIN_USERS` in `.env`, run `docker compose up -d`, and then either

```
# On this machine's own name: https://<machine>.<tailnet>.ts.net:8101
tailscale serve --bg --https=8101 http://127.0.0.1:8101
# Or on a name of its own, after defining the service in the Tailscale admin console
tailscale serve --service=svc:radio-admin --https=443 http://127.0.0.1:8101
```

**Editing by hand still works.** The site rereads the file for every request and changes only the station you save. If that station was changed in the meantime, it refuses to save rather than overwrite it. It rewrites the file's layout, not its contents. Every valid version, and whatever a save replaces, is kept in `config/history/`, up to 50 files.

The preview uses the worker's last scan of the whole library, so new files appear in it after the next scan.

## Streaming on demand

A station without listeners keeps its place in the schedule but runs no encoder. When someone tunes in, it starts at the point the broadcast has reached, usually within a second.

- **Who keeps a station running:** anyone who fetched its playlist recently. Players fetch it about once per segment for as long as they play.
- **When it stops:** `IDLE_AFTER_SECONDS` (60 by default) after the last fetch, so a dropped connection or a quick change of station doesn't restart it. It has to be at least four segments long.
- **How it starts so fast:** the worker keeps each station's schedule in memory and first renders the last three segments at full speed, which is where players begin.

## Protection against copying

Whoever can hear a stream can record it. This makes it harder to copy a lot, or to use the streams outside the player. It isn't encryption or DRM.

- **Signed links.** A `stream_url` from `/stations` works for an hour, and only for tuning in. It leads the player to a playlist and segments with links of its own. Those stop working once the player has been silent for 5 minutes, and after 24 hours in any case. Then the player has to tune in again, which `listener-web` does by itself.
- **A limit per address.** One address can have `STREAMS_PER_ADDRESS` streams open at once, 10 by default. A stream counts until 20 seconds after the player's last request. Another one gets status 429 and doesn't start its station.
- **Short-lived files.** A playing station keeps about the last 45 seconds on disk. When it stops for lack of listeners, they are removed at once. Every 10 seconds the worker also removes whatever is more than a minute old, such as audio of stations that were removed.

`LINK_KEY` signs the links. Changing it cuts off everyone who is listening, until their player tunes in again. Without one, that happens on every restart of the gateway.

**Whose address.** The gateway counts by the address a request comes from. Port 8082 isn't published: `listener-web` uses it to pass on its listeners' addresses, and Cloudflare passes them on to `listener-web`. IPv6 addresses count by their /64 network, which is one home. Addresses stay in the gateway's memory, for 5 minutes at most after the last request.

- People who share an address share the limit, such as a household or an office.
- On this server, Docker sees everyone who connects over Tailscale as one address, so they share one limit.
- The open streams are only known to one gateway. Several of them would need a shared store.

## Ads

Ads are uploaded and scheduled on the admin site's Ads page. They play between tracks, and the music waits for them. Listeners see "Advertisement" instead of the ad's name.

| Setting | Meaning |
|---|---|
| Stations | Some stations, every station with one of the chosen ad tags, or all, including ones added later |
| When it runs | First and last day, days of the week, and a part of the day, in the time zone of whoever created the ad |
| Run rate | Up to so many runs per hour (at most 6) or per day, on each station, spread evenly |
| Total runs | The ad stops after that many, on all stations together |

- **What counts as a run:** the ad going out once on one station. Like the music, ads keep to the schedule when nobody is listening, and those runs count towards the total too.
- **Ad tags** are free text on a station (`ad_tags` in `stations.json`). Differences in case, spacing and punctuation don't matter. Changing them doesn't restart the station.
- **Limits:** at most two ads in a row, and at least 10 minutes of music between breaks. If more are due, the one that has waited longest for its rate goes first. The limits are constants in `internal/ads/pick.go`.
- **Changes** to an ad take effect the next time a track ends. They don't restart any station.
- **Audio** is converted to FLAC on upload, so that its length is exact. It isn't made louder or quieter.

The `ads` volume has the audio and the list, `ads.json`.

**Records.** Two files in the `history` volume, which only grow:

- `ad-plays.jsonl` is the telemetry: one line for each run with the ad, the station, when it played and how many listeners heard at least a part of it. A listener is a tune-in, as in [Listening history](#listening-history). A line is written about a minute and a half after the ad ends, when nobody can still be hearing it. Times are those of the station's schedule, which listeners are some 20 seconds behind.
- `ad-runs.jsonl` has every run before it plays. Without it, totals would start again at zero and stations would jump to another position. In the listening history, an entry with an `ad` is an ad. It counts as listening time but not as a track.

## Listening history

The worker records every track that someone hears. The admin site shows it on its Listening page, and nothing on the gateway does.

**Counting.** HLS players make separate requests that nothing ties together, and behind a proxy or home router several people share an address. So the address in the station list gets a master playlist that leads to `stream.m3u8?listener=<random ID>`, and the player keeps using that address.

- One ID is one **tune-in**, not one person. Stopping and starting again, reloading the page or changing station is a new one.
- A gap shorter than `IDLE_AFTER_SECONDS` with the same ID is an interruption. After a longer one the listener has left, and coming back is a new tune-in. A restart of the worker also starts new ones.
- Someone has listened until their player's last request plus one segment.
- When someone hears a track is worked out for a player three segments behind the schedule. One that is further behind is recorded a few seconds early.

**About the listeners.** Each line also has what the player says about itself:

- The kind of device, the system and the app, worked out from the `User-Agent` header. The header itself isn't kept. Safari plays through a part of the system that doesn't name the app.
- A random `visitor` ID that `listener-web` keeps in the browser and adds to the stream's address. It shows when a browser comes back. Other players have none.
- The country, from Cloudflare's `CF-IPCountry` header. It is only there for people who connect through Cloudflare with IP Geolocation turned on.

Addresses are never recorded. The gateway only keeps them in memory, to limit streams. It has no login, so anyone who can reach it could inflate the numbers.

**Storage.** `history/` is a Docker volume with a file per UTC day, `2026-01-31.jsonl`. Each line is one listener hearing one track: when they tuned in, started and stopped hearing it, when the track itself began and would end, and what is known about the player, and a copy of the station's name and the track's path, title, artist, album, genre, year, ISRC and label. For an upload it has the ID and the rights status at the time instead of a path. It is a copy because stations and tags change, and what played can't be worked out afterwards. Lines are only added, never changed or removed.

A line is written when the track or the listener's visit ends. A deploy saves everything first, but a crash loses the track in progress. **Nothing can recreate this volume**, so don't run `docker compose down -v`. To copy it out:

```
docker compose cp worker:/history ./history-backup
```

The Listening page reads the files of all the days it covers for every request. That suits a small audience. A large one needs daily totals or a database.

This is not the performance ledger that royalty reports need: there are no rights or rates in it, because the platform doesn't have those yet.

## Track information

Listeners see the title, artist and album of the current track, never of an upcoming one. It comes from the files' tags. A track without a title is named after its file.

- **In the stream:** timed ID3 tags (`TIT2`, `TPE1`, `TALB`), as in Apple's HLS specification. Every segment starts with one, and another marks the moment a track changes, so what a player shows matches what it plays however far behind it is. Safari and hls.js pass them to the page as text track cues.
- **In `/stations`:** `now_playing`, for stations nobody is listening to as well. It is what a player tuning in now would hear, which is three segments behind the schedule. Without that delay it would announce tracks early.

## Repeat limits

After a track, a station waits at least an hour before playing the same artist or the same album again. The limits are constants in `internal/schedule/spacing.go`.

- **Small or single-artist stations** can't wait that long, so an artist or album that fills much of a station gets a shorter wait: at most half of what perfectly even spacing would allow. A single-artist station has no artist limit and still mixes its albums.
- **Artist and album come from the files' tags.** Spelling differences such as "10 CC" and "10cc" are ignored, and "feat." guests don't count. Tracks with no tag, or tagged "Various Artists", aren't limited by artist.

## How it works

1. `internal/library` finds the audio files in the station's folder, reads their durations and tags, and picks the ones its rules allow.
2. `internal/schedule` works out the track and position from the clock, the epoch, a shuffle that is the same in every process, and the ads that ran, each of which moved the music back by its length. The repeat limits are part of that shuffle. A restarted worker rejoins where the broadcast would have been.
3. `internal/stream` decodes each track separately to one PCM format and feeds a single HLS encoder, while the station has listeners. Each track fills exactly its scheduled time, so the stream can't drift from the schedule. It also logs an error when a station has been silent for 30 seconds. ffmpeg can't write ID3 tags into a stream, so the worker adds them to each finished segment before listing it in the playlist that players get.

The gateway reports listeners to the worker over HTTP (`cmd/worker/channel.go`). The admin site asks it who is listening. That port isn't published outside the stack.

## Test

```
docker build --target test .
```

## Deploy

GitHub (`origin`) is the main repository. The server deploys from a second remote:

```
git push origin main
git push deploy main    # /srv/git/stream-services.git
```

Pushing `main` to `deploy` runs the hook in `deploy/`, which updates `/srv/docker-stacks/stream-services` and rebuilds the stack. The station list and `.env` live only in that folder, so edit them there or, for stations, on the admin site. The admin site has its own image, so deploying a change to it alone doesn't interrupt the stations.

What's planned next is in [docs/GOALS.md](docs/GOALS.md).
