# CLAUDE.md

Read `README.md` for the layout and `docs/GOALS.md` for scope and the licensing rules features must respect.

- Go isn't installed on the server. Test with `docker build --target test .`, which also checks formatting and runs `go vet`.
- Standard library only so far. Audio work goes through the `ffmpeg` and `ffprobe` commands.
- Playback position must stay a pure function of the clock, the epoch and the playlist (`internal/schedule`). Don't store or resume a position.
- A running container doesn't prove the stream works. Check that a segment has sound: `ffmpeg -i segment.ts -af volumedetect -f null -`.
- The platform's name isn't settled. Keep it out of code and identifiers.
