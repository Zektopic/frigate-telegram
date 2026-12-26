# Deployment

- [Requirements](#requirements)
- [Create a Telegram bot](#create-a-telegram-bot)
- [Find the chat ID](#find-the-chat-id)
- [Install with Docker Compose](#install-with-docker-compose)
- [Topology](#topology)
- [ARM](#arm)
- [Without host networking](#without-host-networking)
- [Several instances](#several-instances)
- [Upgrade and roll back](#upgrade-and-roll-back)

## Requirements

- Docker Engine with the Compose v2 plugin
- Frigate with recording enabled, reachable over HTTP. Clips come from recordings
- Outbound HTTPS to `api.telegram.org`
- Up to 2 GB of free memory for temporary clips. The tmpfs only uses what is stored in it

## Create a Telegram bot

1. Open a chat with [@BotFather](https://t.me/BotFather) and send `/newbot`.
2. Pick a display name and a username that ends in `bot`.
3. Copy the token. Anyone who has it controls the bot, so treat it like a password.

## Find the chat ID

**Private chat:** send any message to the bot first, because bots can't start a conversation.

**Group:** add the bot to the group and send `/help` there.

Then list what the bot has received:

```bash
curl -s "https://api.telegram.org/bot<TOKEN>/getUpdates"
```

Look for `"chat":{"id":…}`. Group IDs are negative. If the result is empty, stop any running
instance of the bot, send another message and try again.

## Install with Docker Compose

Interactive:

```bash
git clone https://github.com/Zektopic/frigate-telegram.git
cd frigate-telegram
./deploy.sh
```

Manual:

```bash
cp .env.example .env
chmod 600 .env
"${EDITOR:-nano}" .env
docker compose up -d --build
docker compose logs -f frigate-telegram
```

Redis stores its data in `/mnt/docker/redis/data` on the host. Set `REDIS_DATA_DIR` in `.env` if you
want it elsewhere.

Keep changes that only apply to your server in a `docker-compose.override.yml`. Compose reads it
automatically, and `git pull` then never conflicts with them.

## Topology

```mermaid
flowchart LR
    subgraph hostnet["Host network"]
        frigate["Frigate :5000"]
        bot["frigate-telegram<br/>REST API :3232 (optional)"]
        redis[("Redis<br/>127.0.0.1:6379")]
        tmp["tmpfs /tmp, 2 GB"]
    end
    data["/mnt/docker/redis/data"]
    lan["Local network"]
    tg["api.telegram.org"]

    gowa["WhatsApp gateway<br/>127.0.0.1:3100 (optional)"]
    wa["WhatsApp"]

    bot --> frigate
    bot --> redis
    bot --- tmp
    bot --> gowa --> wa
    redis --- data
    lan -. "X-API-Key" .-> bot
    bot -- "HTTPS" --> tg
```

Both containers use host networking so that `localhost` means the same as it does for Frigate. If
port 6379 is already taken, set `REDIS_PORT` in `.env`. With `COMPOSE_PROFILES=whatsapp` a third
container runs the [WhatsApp gateway](whatsapp.md) on `127.0.0.1:3100`.

## ARM

Images are published for each architecture:

| Tag | Platform |
|---|---|
| `ghcr.io/zektopic/frigate-telegram:latest`, `:amd64` | x86-64 |
| `ghcr.io/zektopic/frigate-telegram:arm64v8` | 64-bit ARM, for example Raspberry Pi 4 and 5 |
| `ghcr.io/zektopic/frigate-telegram:arm32v7` | 32-bit ARMv7 |
| `ghcr.io/zektopic/frigate-telegram:arm32v6` | ARMv6, for example Raspberry Pi Zero |

`docker-compose.yml` builds the `amd64` Dockerfile. On ARM, change `dockerfile:` to the matching file
under `docker/`, or replace the `build:` block with an `image:` line. The ARM images have no ffmpeg,
so clips over 50 MB are left out there.

## Without host networking

`docker-compose.dev.yml` runs both containers on a private bridge network. `localhost` then means the
container itself, so point `FRIGATE_URL` at the server's LAN address or at the Frigate container
name, and use `REDIS_ADDR=redis:6379`.

## Several instances

You can run more than one instance, for example one per chat. Each needs:

- its **own bot token**, because Telegram allows only one consumer of a bot's updates
- its own `REDIS_DB` or its own Redis, or the instances will mark events as sent for each other
- its own `REST_API_LISTEN_ADDR` if the API is enabled

## Upgrade and roll back

```bash
docker tag frigate-telegram-frigate-telegram:latest frigate-telegram:previous
git pull
docker compose up -d --build
```

To go back, check out the previous commit and restore the image:

```bash
git checkout <previous commit>
docker tag frigate-telegram:previous frigate-telegram-frigate-telegram:latest
docker compose up -d --no-build
```

Sent-event history is kept in Redis, so an upgrade does not repeat old alerts.
