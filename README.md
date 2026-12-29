# stream-services

The audio pipeline for the radio platform: it decides what each station is playing and streams it over HLS. This is Stage 1 of the public beta roadmap (`BETA-ROADMAP.md` in the `internal-docs` repo), and it carries over the engine proven in `mvp`.

- **`worker`** streams every station listed in `config/stations.json`. It rereads the file every 10 seconds, so stations can be added, changed or removed without a restart.
- **`gateway`** serves the station list and the streams to listeners.

## Run it

```
cp .env.example .env                                   # point it at your music
cp config/stations.example.json config/stations.json   # list your stations
docker compose up -d --build
```

Then open `http://localhost:8099/hls/<station id>/stream.m3u8` in an HLS player such as VLC.

| Endpoint | Returns |
|---|---|
| `GET /stations` | Each station's `id`, `name`, `on_air` and `stream_url` |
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

Tracks are read when a station starts. The first scan of a large library takes a few minutes; after that, durations are remembered and only new or changed files are measured. After changing its files, run `docker compose restart worker`. Adding or removing tracks changes the loop, so the station's position jumps.

## How it works

1. `internal/library` finds the station's audio files and measures them.
2. `internal/schedule` works out the track and position from the clock, the epoch and a shuffle that is the same in every process. A restarted worker rejoins where the broadcast would have been.
3. `internal/stream` decodes each track separately to one PCM format and feeds a single HLS encoder. Each track fills exactly its scheduled time, so the stream can't drift from the schedule. It also logs an error when a station has been silent for 30 seconds.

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
