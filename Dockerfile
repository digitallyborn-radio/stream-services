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

FROM alpine:3.23
RUN apk add --no-cache ffmpeg && mkdir /hls /cache && chown 1000:1000 /hls /cache
COPY --from=build /out/ /usr/local/bin/
USER 1000:1000
