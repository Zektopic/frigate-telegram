# Frigate Telegram

[![Lint](https://github.com/Zektopic/frigate-telegram/actions/workflows/golang.yml/badge.svg)](https://github.com/Zektopic/frigate-telegram/actions/workflows/golang.yml)
[![Docker image](https://github.com/Zektopic/frigate-telegram/actions/workflows/github-docker.yml/badge.svg)](https://github.com/Zektopic/frigate-telegram/actions/workflows/github-docker.yml)
[![Go Report Card](https://goreportcard.com/badge/github.com/Zektopic/frigate-telegram)](https://goreportcard.com/report/Zektopic/frigate-telegram)

Sends [Frigate NVR](https://frigate.video/) detection events to **Telegram** and, if you want, to
**WhatsApp**: a photo as soon as the event ends, then the video clip. You choose which cameras,
labels and zones are forwarded to each, and you can pause alerts from the chat or over a REST API.

It is one static Go binary plus Redis. It needs no Home Assistant, no MQTT broker and no inbound
internet access.

<p align="center">
  <img src="resources/img/telegram_msg.png" alt="Two Frigate events in a Telegram chat, each with images and the camera, label, times and score" width="300">
</p>

## Contents

- [How it works](#how-it-works)
- [Features](#features)
- [Telegram and WhatsApp compared](#telegram-and-whatsapp-compared)
- [Requirements](#requirements)
- [Quick start](#quick-start)
- [Add WhatsApp](#add-whatsapp)
- [Settings](#settings)
- [Controlling the bot](#controlling-the-bot)
- [Performance](#performance)
- [Security and privacy](#security-and-privacy)
- [Troubleshooting](#troubleshooting)
- [Upgrading](#upgrading)
- [Documentation](#documentation)
- [Project layout](#project-layout)
- [Development](#development)
- [Origin](#origin)

## How it works

```mermaid
flowchart LR
    cams["IP cameras"] --> frigate

    subgraph host["Your server"]
        frigate["Frigate NVR"]
        bot["frigate-telegram"]
        redis[("Redis<br/>what was sent, pause, limits")]
        gowa["WhatsApp gateway<br/>(optional)"]
    end

    frigate -- "events, photos, clips" --> bot
    bot <--> redis
    bot --> gowa
    bot -- "alerts" --> tg["Telegram"]
    tg -- "commands" --> bot
    gowa --> wa["WhatsApp"]
    admin["Scripts, dashboards"] -. "REST API (optional)" .-> bot
```

What happens to an event:

```mermaid
sequenceDiagram
    participant F as Frigate
    participant B as frigate-telegram
    participant C as Your chat

    Note over F: Person walks past, event ends
    B->>F: any new events? (every SLEEP_TIME)
    F-->>B: event
    B->>B: apply filters, check it wasn't sent before
    B->>C: photo with camera, label, times, score
    Note over F: Frigate builds the clip
    B->>F: clip.mp4
    B->>B: shrink or convert if needed
    B->>C: clip
```

1. The bot asks Frigate for recent events every `SLEEP_TIME` seconds.
2. Events that pass your filters and were not sent before are queued.
3. The photo is sent right away with the camera, label, times and score.
4. When Frigate has built the clip, it follows. Clips that are too large for the service, or that
   phones can't play, are re-encoded with ffmpeg.
5. Each step is recorded in Redis, so nothing is sent twice, even after a restart.

If Telegram, WhatsApp or Frigate can't be reached, the event stays pending and is tried again. The
[architecture guide](docs/architecture.md) covers each step in detail.

## Features

| Area | What you get |
|---|---|
| **Alerts** | Photo as soon as an event ends, then the clip and preview as a silent reply, or everything as one album. Full or one-line format. Optional text alert as soon as an event starts |
| **WhatsApp** | Optional second destination for people and groups. Own filters, cooldown and hourly limit. Uses an unofficial gateway, so [read the risks first](docs/whatsapp.md) |
| **Filtering** | Include and exclude lists for cameras, labels and zones, separately for each destination |
| **Control** | Pause, resume, mute and unmute from Telegram or over HTTP |
| **Video handling** | Clips over Telegram's 50 MB limit are shrunk. H.265 clips are converted for WhatsApp. One ffmpeg at a time, with limited threads |
| **Reliability** | Event queue, clip download retries, flood-control handling, growing retry delays. An outage delays alerts instead of losing them |
| **Security** | Distroless non-root image, bot token removed from logs, constant-time API key check, Redis and gateway bound to localhost |
| **Platforms** | Images for `amd64`, `arm64v8`, `arm32v7` and `arm32v6` |

## Telegram and WhatsApp compared

| | Telegram | WhatsApp |
|---|---|---|
| Interface | Official Bot API | [GOWA](https://github.com/aldinokemal/go-whatsapp-web-multidevice), an unofficial gateway |
| Risk | None | The linked account can be banned. Use a spare number |
| Default | On | Off |
| Photo | Thumbnail | Full camera snapshot |
| Video | Clip and preview, up to 50 MB each | Clip, up to 16 MB, always H.264 |
| Limits | None, apart from Telegram's own | Cooldown per camera and label, alerts per hour, maximum age |
| Filters | `FRIGATE_INCLUDE_…`, `FRIGATE_EXCLUDE_…` | `WHATSAPP_INCLUDE_…`, `WHATSAPP_EXCLUDE_…` |
| Chat commands | Yes | No, but `/stop` in Telegram pauses both |

Keep Telegram for alerts you can't miss.

## Requirements

- Docker with Compose v2
- A running Frigate with recording and snapshots enabled, reachable over HTTP
- A Telegram account, or a spare phone with WhatsApp for a WhatsApp-only setup
- Outbound HTTPS. No ports need to be opened
- About 50 MB of memory for the containers. Clips are processed in memory, so allow up to 2 GB for
  short peaks if your cameras produce long clips

## Quick start

```bash
git clone https://github.com/Zektopic/frigate-telegram.git
cd frigate-telegram
./deploy.sh
```

The script helps you create a bot and find your chat ID, writes `.env` with generated passwords,
then builds and starts the containers. The first build compiles ffmpeg and can take a while.

When it works, the bot posts `Starting frigate-telegram. Frigate URL: …` in your chat.

To configure it by hand instead:

```bash
cp .env.example .env    # then fill in the required values
docker compose up -d --build
```

The [deployment guide](docs/deployment.md) has the full walkthrough, including how to create the
bot, find a chat ID, use the prebuilt images, run on ARM and upgrade.

## Add WhatsApp

> WhatsApp's terms don't allow unofficial clients, and the linked account can be banned. Use a spare
> number, never your main one.

1. Add to `.env`:
   ```ini
   COMPOSE_PROFILES=whatsapp
   WHATSAPP_ENABLE=true
   WHATSAPP_API_PASSWORD=<output of: openssl rand -hex 16>
   WHATSAPP_RECIPIENT=+94XXXXXXXXX
   ```
2. Start the gateway with the bot: `docker compose up -d --build`
3. On the server, open <http://localhost:3100>, log in as `frigate` with that password, choose the
   device `frigate`, and scan the QR code with the spare phone under *Linked devices*.

The recipient is a number with country code or a group ID. By default WhatsApp gets at most one
alert per camera and label every 5 minutes, and 20 per hour. The [WhatsApp guide](docs/whatsapp.md)
explains groups, limits, linking from another computer, and how to keep the ban risk low.

## Settings

All configuration is done with environment variables, usually in `.env`. The most useful ones:

| Variable | Default with Compose | Meaning |
|---|---|---|
| `TELEGRAM_BOT_TOKEN` | | **Required.** Token from [@BotFather](https://t.me/BotFather) |
| `TELEGRAM_CHAT_ID` | | **Required.** Chat that receives alerts. Group IDs are negative |
| `FRIGATE_URL` | `http://localhost:5000` | Where the bot reaches Frigate |
| `FRIGATE_EXTERNAL_URL` | | **Required.** Frigate address used for links, must work from your phone |
| `REDIS_PASSWORD` | | **Required.** Any long random string |
| `SLEEP_TIME` | `30` | Seconds between polls |
| `SEND_PHOTO_FIRST` | `true` | `false` sends photo and video together as one album |
| `FRIGATE_INCLUDE_CAMERA`, `FRIGATE_INCLUDE_LABEL` | `All` | Only these cameras or labels |
| `EVENT_WORKERS` | `1` | Events processed at the same time |
| `FFMPEG_THREADS` | `1` | Higher is faster but takes more CPU from Frigate |
| `TZ` | `UTC` | Time zone for times in messages |

Example: only people and cars at the front, and only people on WhatsApp.

```ini
FRIGATE_INCLUDE_CAMERA=front_door,driveway
FRIGATE_INCLUDE_LABEL=person,car
WHATSAPP_INCLUDE_CAMERA=front_door,driveway
WHATSAPP_INCLUDE_LABEL=person
```

The [configuration reference](docs/configuration.md) lists every variable with its default.

## Controlling the bot

Send these in the configured chat, or call the [REST API](docs/api.md):

| Telegram | REST | Effect |
|---|---|---|
| `/status` | `GET /api/v1/status` | Show whether alerts are active and muted |
| `/stop` | `GET /api/v1/stop` | Pause all alerts, WhatsApp included |
| `/resume` | `GET /api/v1/resume` | Continue sending |
| `/mute` | `GET /api/v1/mute` | Keep sending to Telegram, without a notification sound |
| `/unmute` | `GET /api/v1/unmute` | Restore the notification sound |
| `/help` | | List the commands |
| `/ping` | `GET /api/v1/ping` | Check that the bot is alive |

## Performance

Measured on a busy multi-camera installation:

| Part | Cost |
|---|---|
| Bot | About 0.06% of one core and 12 MB of memory |
| WhatsApp gateway | About 40 MB of memory |
| Re-encoding a 30 MB H.265 clip | 7 seconds on about 2 cores |

Re-encoding is the only expensive part. The bot runs one ffmpeg at a time and limits its threads, so
that Frigate on the same machine keeps the CPU it needs. See [CPU use](docs/operations.md#cpu-use).

Expect the photo within `SLEEP_TIME` after an event **ends**. The clip follows after at least
`TIME_WAIT_SAVE` (30 seconds), because Frigate first has to save the recording.

## Security and privacy

- Photos and clips leave your network and are stored by Telegram and WhatsApp. Think about which
  indoor cameras you forward.
- Chat commands only change anything in the configured chat.
- Set `REST_API_KEY` if you enable the REST API.
- Redis and the WhatsApp gateway only listen on `127.0.0.1`. Whoever can open the gateway can use the
  linked account, so don't publish its port.
- `.env` holds all secrets. It is ignored by Git and by the Docker build. Keep it at `chmod 600`.

The [security model](docs/architecture.md#security-model) has the details.

## Troubleshooting

| Problem | First thing to check |
|---|---|
| No alerts at all | Send `/status`, then look at `docker compose logs frigate-telegram` |
| Every alert is minutes late | `EVENT_BEFORE_SECONDS` in `.env` must be `0` or missing |
| Photo arrives, clip doesn't | The message says why. On slow machines raise `CLIP_RETRY_TIMEOUT` |
| Links don't open on the phone | `FRIGATE_EXTERNAL_URL` must be an address the phone can reach |
| Nothing on WhatsApp | `docker compose logs frigate-telegram`, then [WhatsApp troubleshooting](docs/whatsapp.md#troubleshooting) |
| Two bots fight over commands | Every instance needs its own bot token |

More in the [operations guide](docs/operations.md#troubleshooting).

## Upgrading

```bash
git pull
docker compose up -d --build
```

Sent-event history is kept, so old alerts are not repeated. When you come from a version before
WhatsApp support:

- Remove `EVENT_BEFORE_SECONDS=300` from `.env`. Older versions of `deploy.sh` wrote it, and it delays
  every alert by five minutes.
- Each event with a clip now arrives as two Telegram messages. `SEND_PHOTO_FIRST=false` brings the
  single album back.

How to roll back is in the [deployment guide](docs/deployment.md#upgrade-and-roll-back).

## Documentation

| Guide | Read it to |
|---|---|
| [Architecture](docs/architecture.md) | Understand components, the event lifecycle, state and failure handling |
| [Configuration](docs/configuration.md) | Look up every environment variable, filter rules and tuning advice |
| [Deployment](docs/deployment.md) | Install, upgrade, roll back, run on ARM or without host networking |
| [WhatsApp](docs/whatsapp.md) | Send alerts to WhatsApp, and understand the risks |
| [REST API](docs/api.md) | Control the bot from scripts and dashboards |
| [Operations](docs/operations.md) | Monitor, troubleshoot and tune a running instance |
| [Development](docs/development.md) | Build, test and contribute |

## Project layout

```
main.go                      Startup, polling loop, graceful shutdown
internal/config/             Environment variables and startup validation
internal/frigate/            Frigate client, filters, queues, media, Telegram and WhatsApp delivery
internal/telegram/           Telegram client (token redaction) and chat commands
internal/whatsapp/           Client for the WhatsApp gateway
internal/redis/              Sent-event history, pause and mute state, limits, circuit breaker
internal/restapi/            HTTP control API and Swagger UI
internal/log/                Leveled loggers
docker/<arch>/               One Dockerfile per architecture
docker-compose.yml           Bot and Redis, plus the gateway with COMPOSE_PROFILES=whatsapp
docker-compose.whatsapp.yml  A separate WhatsApp-only instance
docker-compose.dev.yml       Example without host networking
deploy.sh                    Interactive setup
docs/                        Guides, plus the generated Swagger definition
```

## Development

```bash
go vet ./...
go test ./...
golangci-lint run
```

The tests use fake Frigate, Telegram and WhatsApp servers and an in-memory Redis, so nothing has to be
running. The [development guide](docs/development.md) covers conventions, CI and updating ffmpeg.

## Origin

This is a fork of [OldTyT/frigate-telegram](https://github.com/OldTyT/frigate-telegram). It adds
WhatsApp delivery, photo-first alerts, the event queue with retries, clip compression, REST API
authentication, the Redis circuit breaker, error-message throttling, startup validation, graceful
shutdown, hardened images and the interactive deployment script.
