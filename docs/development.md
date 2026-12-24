# Development

## Set up

You need the Go version from `go.mod` and a Redis to talk to. Tests that re-encode video also need
`ffmpeg` in `PATH`; they are skipped without it.

```bash
docker run --rm -d -p 127.0.0.1:6379:6379 redis:7.4-alpine
go build .
TELEGRAM_BOT_TOKEN=… TELEGRAM_CHAT_ID=… FRIGATE_URL=http://nvr:5000 ./frigate-telegram
```

Use a separate test bot. Running against the production token breaks command handling for both
instances.

## Checks

```bash
go vet ./...
go test ./...
golangci-lint run
```

| Test file | Covers |
|---|---|
| `internal/frigate/frigate_test.go` | Event readiness, downloads, retries, captions, clip compression. Uses fake Frigate and Telegram servers |
| `internal/frigate/delivery_test.go` | Photo and video steps, outages, rejected messages |
| `internal/frigate/filter_test.go` | Filters and the startup lookback |
| `internal/redis/redis_test.go` | Circuit breaker and event state, with an in-memory Redis |
| `internal/frigate/whatsapp_test.go`, `internal/whatsapp/client_test.go` | WhatsApp steps, limits, conversion and gateway errors, with a fake gateway |
| `internal/telegram/client_test.go` | Bot token redaction |
| `internal/restapi/restapi_test.go` | API key check |

## Continuous integration

```mermaid
flowchart LR
    push["Push to any branch"] --> lint["golangci-lint"]
    push --> dev["Build and publish images<br/>tagged branch-arch"]
    pr["Pull request"] --> lint
    main["Push to main"] --> rel["Build and publish images<br/>latest, amd64, arm64v8,<br/>arm32v7, arm32v6"]
```

CI doesn't run the Go tests, so run them before opening a pull request.

## Conventions

- Create the Telegram client only with `telegram.NewBot`. It removes the token from errors.
- Create temporary files with `os.CreateTemp`. Never build a path from an event ID.
- Pass the context to anything that waits. Docker kills the container 10 seconds after `SIGTERM`.
- `ErrorSend` and `WarnSend` report to the chat at most once per 15 minutes and don't stop the
  caller.
- `redis.SetStateSendEvent(true)` **stops** sending. The name refers to the "stop" key.
- After changing REST annotations, regenerate the Swagger files with `swag init`. The guides in
  `docs/` sit next to the generated `docs.go`, `swagger.json` and `swagger.yaml`.

## Updating ffmpeg

The `amd64` image builds ffmpeg from the official release tarball. Image scanners don't recognise a
static ffmpeg binary, so they won't report its vulnerabilities. When FFmpeg publishes a security
release, update `FFMPEG_VERSION`, `FFMPEG_SHA256` and the image label in `docker/amd64/Dockerfile`.
