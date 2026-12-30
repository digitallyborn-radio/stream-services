# CLAUDE.md

Read `README.md` for the layout and `docs/GOALS.md` for scope and the licensing rules features must respect.

- Go isn't installed on the server. Test with `docker build --target test .`, which also checks formatting and runs `go vet`.
- Standard library only so far. Audio work goes through the `ffmpeg` and `ffprobe` commands.
- Playback position must stay a pure function of the clock, the epoch, the playlist and the recorded ad runs (`internal/schedule`). Record a run before its ad plays, and never change or remove one. Don't store or resume a position.
- A running container doesn't prove the stream works. Check that a segment has sound: `ffmpeg -i segment.ts -af volumedetect -f null -`.
- Uploads may only play if `catalog-services` lists them in `tracks.json` as playable (`internal/library/uploads.go`). Keep them apart from the music library.
- The platform's name isn't settled. Keep it out of code and identifiers.
- Listening history (`internal/history`) is append-only and can't be recreated. Add fields to it, but never change what one means. Listener numbers belong on the admin site only.
- Keep the admin site and the listener side apart: nothing on the gateway may write, and nothing listeners can reach may lead to `cmd/admin`. Admin pages are plain HTML, CSS and JavaScript in `cmd/admin/ui`, without a build step.
- Audio is only served through signed links (`cmd/gateway/links.go`). Give new ways to reach it the same check and the same limit per address. Never publish the gateway's port 8082, which believes the listener's address it is told.
