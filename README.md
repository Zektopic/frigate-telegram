# Frigate Telegram

[![Lint](https://github.com/Zektopic/frigate-telegram/actions/workflows/golang.yml/badge.svg)](https://github.com/Zektopic/frigate-telegram/actions/workflows/golang.yml)
[![Docker image](https://github.com/Zektopic/frigate-telegram/actions/workflows/github-docker.yml/badge.svg)](https://github.com/Zektopic/frigate-telegram/actions/workflows/github-docker.yml)
[![Go Report Card](https://goreportcard.com/badge/github.com/Zektopic/frigate-telegram)](https://goreportcard.com/report/Zektopic/frigate-telegram)

Sends [Frigate NVR](https://frigate.video/) detection events to a Telegram chat, with the
thumbnail, the video clip and a short preview. [WhatsApp](docs/whatsapp.md) is available as an
optional, unofficial second destination. You choose which cameras, labels and zones are
forwarded, and you can pause or mute alerts from the chat or over a REST API.

It is one static Go binary plus Redis. It needs no Home Assistant, no MQTT broker and no inbound
internet access.

<p align="center">
  <img src="resources/img/telegram_msg.png" alt="Two Frigate events in a Telegram chat, each with images and the camera, label, times and score" width="300">
</p>

## Contents

- [How it works](#how-it-works)
- [Features](#features)
- [Quick start](#quick-start)
- [Essential settings](#essential-settings)
- [Controlling the bot](#controlling-the-bot)
- [Documentation](#documentation)
- [Project layout](#project-layout)
- [Origin](#origin)

## How it works

```mermaid
flowchart LR
    cams["IP cameras"] --> frigate["Frigate NVR"]

    subgraph host["Your server"]
        frigate
        bot["frigate-telegram"]
        redis[("Redis<br/>sent events, pause and mute")]
    end

    bot -- "polls events,<br/>downloads media" --> frigate
    bot <--> redis
    bot -- "alerts" --> tg["Telegram Bot API"]
    tg -- "commands" --> bot
    tg --> chat["Your chat or group"]
    admin["Scripts, dashboards"] -. "REST API (optional)" .-> bot
```

1. The bot asks Frigate for recent events every `SLEEP_TIME` seconds.
2. Events that pass your filters, have ended and were not sent before go into a queue.
3. The photo is sent right away with the camera, label, times and score.
4. When Frigate has built the clip, it follows as a silent reply. Clips over Telegram's 50 MB limit
   are re-encoded with ffmpeg.
5. The event ID is stored in Redis, so an event is never sent twice.

The [architecture guide](docs/architecture.md) covers each step in detail.

## Features

| Area | What you get |
|---|---|
| **Alerts** | Photo as soon as an event ends, then the clip and preview as a reply, or everything as one album. Full or one-line format. Optional text alert as soon as an event starts |
| **WhatsApp** | Optional. Own filters, cooldown and hourly limit, and clips every phone can play. Uses an unofficial gateway, so [read the risks first](docs/whatsapp.md) |
| **Filtering** | Include and exclude lists for cameras, labels and zones |
| **Control** | Pause, resume, mute and unmute from Telegram or over HTTP |
| **Large clips** | Clips over 50 MB are re-encoded to 720p H.264 (amd64 image) |
| **Reliability** | Event queue, clip download retries, Telegram flood-control handling, duplicate protection that survives restarts. Alerts are delayed by an outage, not lost |
| **Security** | Distroless non-root image, bot token removed from logs, constant-time API key check, Redis bound to localhost |
| **Platforms** | Images for `amd64`, `arm64v8`, `arm32v7` and `arm32v6` |

## Quick start

You need Docker with Compose v2, a running Frigate, and a Telegram account.

```bash
git clone https://github.com/Zektopic/frigate-telegram.git
cd frigate-telegram
./deploy.sh
```

The script helps you create a bot and find your chat ID, writes `.env` with generated passwords,
then builds and starts the containers. When it works, the bot posts
`Starting frigate-telegram. Frigate URL: …` in your chat.

To configure it by hand instead:

```bash
cp .env.example .env    # then fill in the required values
docker compose up -d --build
```

The [deployment guide](docs/deployment.md) has the full walkthrough, including how to create the
bot, find a chat ID, run on ARM and upgrade.

## Essential settings

All configuration is done with environment variables.

| Variable | Example | Meaning |
|---|---|---|
| `TELEGRAM_BOT_TOKEN` | `1234567890:ABC…` | **Required.** Token from [@BotFather](https://t.me/BotFather) |
| `TELEGRAM_CHAT_ID` | `-1001234567890` | **Required.** Chat that receives alerts. Group IDs are negative |
| `FRIGATE_URL` | `http://localhost:5000` | Where the bot reaches Frigate |
| `FRIGATE_EXTERNAL_URL` | `https://nvr.example.com` | Frigate address used for links in messages |
| `REDIS_PASSWORD` | (generated) | Password for the bundled Redis |
| `SLEEP_TIME` | `30` | Seconds between polls |
| `EVENT_WORKERS` | `1` | Events processed at the same time |

The [configuration reference](docs/configuration.md) lists every variable with its default.

## Controlling the bot

Send these in the configured chat, or call the [REST API](docs/api.md):

| Telegram | REST | Effect |
|---|---|---|
| `/status` | `GET /api/v1/status` | Show whether alerts are active and muted |
| `/stop` | `GET /api/v1/stop` | Pause alerts |
| `/resume` | `GET /api/v1/resume` | Continue sending |
| `/mute` | `GET /api/v1/mute` | Keep sending, without a notification sound |
| `/unmute` | `GET /api/v1/unmute` | Restore the notification sound |
| `/help` | | List the commands |
| `/ping` | `GET /api/v1/ping` | Check that the bot is alive |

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
main.go                  Startup, polling loop, graceful shutdown
internal/config/         Environment variables and startup validation
internal/frigate/        Frigate client, filters, event queue, media handling
internal/telegram/       Telegram client (token redaction) and chat commands
internal/whatsapp/       Client for the WhatsApp gateway
internal/redis/          Sent-event history, pause and mute state, circuit breaker
internal/restapi/        HTTP control API and Swagger UI
internal/log/            Leveled loggers
docker/<arch>/           One Dockerfile per architecture
docs/                    Guides, plus the generated Swagger definition
```

## Origin

This is a fork of [OldTyT/frigate-telegram](https://github.com/OldTyT/frigate-telegram). It adds
the event queue with clip retries, clip compression, REST API authentication, the Redis circuit
breaker, error-message throttling, startup validation, graceful shutdown, hardened images and the
interactive deployment script.
