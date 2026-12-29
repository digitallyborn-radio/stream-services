# stream-services

The audio pipeline for the radio platform: it decides what each station is playing and streams it over HLS. This is Stage 1 of the public beta roadmap (`BETA-ROADMAP.md` in the `internal-docs` repo), and it carries over the engine proven in `mvp`.

- **`worker`** keeps every station listed in `config/stations.json` ready, and streams the ones someone is listening to. It rereads the file every 10 seconds, so stations can be added, changed or removed without a restart.
- **`gateway`** serves the station list and the streams to listeners, and tells the worker which stations have any.

## Run it

```
cp .env.example .env                                   # point it at your music
cp config/stations.example.json config/stations.json   # list your stations
docker compose up -d --build
```

Then open `http://localhost:8099/hls/<station id>/stream.m3u8` in an HLS player such as VLC.

| Endpoint | Returns |
|---|---|
| `GET /stations` | Each station's `id`, `name`, `on_air`, `now_playing` and `stream_url`. An idle station is on air, because it plays as soon as someone tunes in |
| `GET /hls/{station}/stream.m3u8` | The live stream |
| `GET /healthz` | `ok` while the gateway is up |

## Stations

| Field | Meaning |
|---|---|
| `id` | Lowercase letters, digits and hyphens. Used in URLs, and it determines the shuffle order |
| `name` | What listeners see |
| `tracks_dir` | Folder inside the music library, scanned recursively. `.` is the whole library |
| `epoch` | When the station's schedule began. Playback position is measured from it |
| `disabled` | Optional. `true` takes the station off air |

Tracks are read when a station starts. The first scan of a large library can take 20 minutes, and the station is off air until it finishes. After that, durations and tags are remembered and only new or changed files are read. After changing its files, run `docker compose restart worker`. Adding, removing or retagging tracks changes the loop, so the station's position jumps.

## Streaming on demand

A station without listeners keeps its place in the schedule but runs no encoder. When someone tunes in, it starts at the point the broadcast has reached, usually within a second.

- **Who counts as a listener:** anyone who fetched the station's playlist recently. Players fetch it about once per segment for as long as they play.
- **When it stops:** `IDLE_AFTER_SECONDS` (60 by default) after the last fetch, so a dropped connection or a quick change of station doesn't restart it. It has to be at least four segments long.
- **How it starts so fast:** the worker keeps each station's schedule in memory and first renders the last three segments at full speed, which is where players begin.

## Track information

Listeners see the title, artist and album of the current track, never of an upcoming one. It comes from the files' tags. A track without a title is named after its file.

- **In the stream:** timed ID3 tags (`TIT2`, `TPE1`, `TALB`), as in Apple's HLS specification. Every segment starts with one, and another marks the moment a track changes, so what a player shows matches what it plays however far behind it is. Safari and hls.js pass them to the page as text track cues.
- **In `/stations`:** `now_playing`, for stations nobody is listening to as well. It is what a player tuning in now would hear, which is three segments behind the schedule. Without that delay it would announce tracks early.

## Repeat limits

After a track, a station waits at least an hour before playing the same artist or the same album again. The limits are constants in `internal/schedule/spacing.go`.

- **Small or single-artist stations** can't wait that long, so an artist or album that fills much of a station gets a shorter wait: at most half of what perfectly even spacing would allow. A single-artist station has no artist limit and still mixes its albums.
- **Artist and album come from the files' tags.** Spelling differences such as "10 CC" and "10cc" are ignored, and "feat." guests don't count. Tracks with no tag, or tagged "Various Artists", aren't limited by artist.

## How it works

1. `internal/library` finds the station's audio files and reads their durations and tags.
2. `internal/schedule` works out the track and position from the clock, the epoch and a shuffle that is the same in every process. The repeat limits are part of that shuffle. A restarted worker rejoins where the broadcast would have been.
3. `internal/stream` decodes each track separately to one PCM format and feeds a single HLS encoder, while the station has listeners. Each track fills exactly its scheduled time, so the stream can't drift from the schedule. It also logs an error when a station has been silent for 30 seconds. ffmpeg can't write ID3 tags into a stream, so the worker adds them to each finished segment before listing it in the playlist that players get.

The gateway reports listeners to the worker over HTTP (`cmd/worker/channel.go`). That port isn't published outside the stack.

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

Pushing `main` to `deploy` runs the hook in `deploy/`, which updates `/srv/docker-stacks/stream-services` and rebuilds the stack. The station list and `.env` live only in that folder, so edit them there.

What's planned next is in [docs/GOALS.md](docs/GOALS.md).
