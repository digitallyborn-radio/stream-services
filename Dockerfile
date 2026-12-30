# The same Alpine release as the final image, so the tests run its ffmpeg.
FROM golang:1.27-alpine3.23 AS build
WORKDIR /src
COPY go.mod ./
COPY cmd ./cmd
COPY internal ./internal
RUN go build -o /out/ ./cmd/...

# Adds ffmpeg so the audio tests run instead of being skipped.
FROM build AS test
RUN apk add --no-cache ffmpeg
COPY config ./config
RUN test -z "$(gofmt -l .)" && go vet ./... && go test ./...

# An image of its own, so that changing the admin site doesn't restart the
# stations.
# Whichever container starts first decides who owns a new volume.
# It has ffmpeg to check and convert the audio of ads.
FROM alpine:3.23 AS admin
RUN apk add --no-cache ffmpeg && mkdir /cache /history /approved /ads && chown 1000:1000 /cache /history /approved /ads
COPY --from=build /out/admin /usr/local/bin/
USER 1000:1000

FROM alpine:3.23 AS stations
RUN apk add --no-cache ffmpeg && mkdir /hls /cache /history /approved /ads && chown 1000:1000 /hls /cache /history /approved /ads
COPY --from=build /out/worker /out/gateway /out/catalog /usr/local/bin/
USER 1000:1000
