# Configuration

Every setting is an environment variable. There is no configuration file and there are no command
line flags. Required values are checked at startup.

With Docker Compose, put values in `.env` next to `docker-compose.yml`. Compose only passes on the
variables listed under `environment:` in that file, so a variable marked **no** in the *Compose*
column must be added there first.

## Required

| Variable | Default | Compose | Description |
|---|---|---|---|
| `TELEGRAM_BOT_TOKEN` | | yes | Token from [@BotFather](https://t.me/BotFather) |
| `TELEGRAM_CHAT_ID` | | yes | Target chat. Group and channel IDs are negative |
| `FRIGATE_URL` | `http://localhost:5000` | yes | Frigate address the bot uses |
| `FRIGATE_EXTERNAL_URL` | `http://localhost:5000` | yes | Frigate address used for links in messages. It must work from your phone |

## Polling and sending

| Variable | Default | Compose | Description |
|---|---|---|---|
| `SLEEP_TIME` | `5` | yes (`30`) | Seconds between polls |
| `FRIGATE_EVENT_LIMIT` | `100` | yes | Newest events requested per poll. See [event limit](#event-limit) |
| `STARTUP_LOOKBACK_SECONDS` | `3600` | yes | At startup, ignore events that ended longer ago than this. Events that end while the bot runs are never too old |
| `EVENT_BEFORE_SECONDS` | `0` | yes | Hold every event back until this many seconds after it **started**. See [alert delay](#alert-delay) |
| `TIME_WAIT_SAVE` | `30` | yes | Seconds to wait after an event ends before downloading its clip |
| `EVENT_WORKERS` | `1` | yes | Events processed at the same time |
| `CLIP_RETRY_TIMEOUT` | `300` | yes | Seconds to keep retrying a clip that isn't ready. `0` tries once |
| `MEDIA_DOWNLOAD_TIMEOUT` | `300` | yes | Timeout in seconds for one clip or preview download |

### Alert delay

The photo goes out at the first poll after the event ends, so within `SLEEP_TIME`. The video follows
once `TIME_WAIT_SAVE` has passed and Frigate has built the clip. With `SEND_PHOTO_FIRST=false`, both
wait for the clip.

`EVENT_BEFORE_SECONDS` adds to that. It is passed to Frigate as `before = now - EVENT_BEFORE_SECONDS`
and compared with the event's start time, so 300 hides every event for its first five minutes. That
was the default in earlier versions. If your `.env` still contains `EVENT_BEFORE_SECONDS=300`, remove
the line or set it to `0`. The bot logs a warning at startup when it is set.

### Event limit

Frigate returns the newest events first, and events that are still in progress count towards the
limit. If more events than this start between two polls, the oldest ones are never seen. The default
of 100 leaves plenty of room, and events that were already sent cost only one Redis lookup. If
Telegram can't be reached for hours on a busy system, a higher limit lets the bot catch up on more.

## Destinations

| Variable | Default | Compose | Description |
|---|---|---|---|
| `TELEGRAM_ENABLE` | `true` | yes | `false` runs without Telegram, for a WhatsApp-only instance. The token and chat ID are then not needed |
| `COMPOSE_PROFILES` | | `.env` only | `whatsapp` starts the WhatsApp gateway with the bot |
| `WHATSAPP_ENABLE` | `false` | yes | Also send alerts to WhatsApp. All `WHATSAPP_` settings are in the [WhatsApp guide](whatsapp.md#settings) |

## Message content

| Variable | Default | Compose | Description |
|---|---|---|---|
| `INCLUDE_THUMBNAIL_EVENT` | `true` | yes | Attach the thumbnail |
| `INCLUDE_CLIP_EVENT` | `true` | yes | Attach the clip |
| `INCLUDE_PREVIEW_EVENT` | `true` | yes | Attach the short preview |
| `SEND_PHOTO_FIRST` | `true` | yes | Send the photo and details as soon as the event ends, and the video as a silent reply when it is ready. `false` sends everything as one album |
| `FFMPEG_THREADS` | `1` | yes | Threads for each stage of clip compression. See [CPU use](operations.md#cpu-use). `0` uses every core |
| `SHORT_EVENT_MESSAGE_FORMAT` | `false` | yes | One-line caption instead of the full one |
| `SEND_TEXT_EVENT` | `false` | yes | Also send a text message as soon as an event starts |
| `WATCH_DOG_SLEEP_TIME` | `3` | yes | Seconds between polls for those text messages |
| `TZ` | `UTC` | yes | Time zone for times in messages and logs |

## Filters

| Variable | Default | Compose | Description |
|---|---|---|---|
| `FRIGATE_INCLUDE_CAMERA` | `All` | yes | Only these cameras |
| `FRIGATE_EXCLUDE_CAMERA` | `None` | yes | Never these cameras |
| `FRIGATE_INCLUDE_LABEL` | `All` | yes | Only these labels |
| `FRIGATE_EXCLUDE_LABEL` | `None` | yes | Never these labels |
| `FRIGATE_INCLUDE_ZONE` | `All` | yes | Only events in these zones |
| `FRIGATE_EXCLUDE_ZONE` | `None` | yes | Never events in these zones |

Rules:

- Values are comma-separated, without spaces around the commas, and are case-sensitive.
- `All` and `None` switch a filter off.
- An event must pass every filter. Exclusion wins over inclusion.
- **Zones:** an event can touch several zones. With `FRIGATE_INCLUDE_ZONE` set, *all* of its zones
  must be in the list, and an event without a zone is skipped. An event is excluded if *any* of its
  zones is in `FRIGATE_EXCLUDE_ZONE`.
- Zone names are compared without punctuation, so `front_porch` and `frontporch` are the same zone.

```ini
# People and cars at the front of the house
FRIGATE_INCLUDE_CAMERA=front_door,driveway
FRIGATE_INCLUDE_LABEL=person,car
```

## Redis

| Variable | Default | Compose | Description |
|---|---|---|---|
| `REDIS_ADDR` | `localhost:6379` | from `REDIS_PORT` | Address and port |
| `REDIS_PASSWORD` | | yes | Password, also applied to the bundled Redis |
| `REDIS_DB` | `0` | no | Database number. Give each bot instance its own |
| `REDIS_PROTOCOL` | `3` | no | RESP version, 2 or 3 |
| `REDIS_TTL` | `1209600` | yes | Seconds to remember a sent event (14 days) |

With the bundled Compose file, `REDIS_PORT` (default `6379`) sets the port for Redis and the bot, and
`REDIS_DATA_DIR` (default `/mnt/docker/redis/data`) sets where Redis stores its data.

## REST API

| Variable | Default | Compose | Description |
|---|---|---|---|
| `REST_API_ENABLE` | `false` | yes | Start the [REST API](api.md) |
| `REST_API_LISTEN_ADDR` | `:8080` | yes (`:3232`) | Listen address |
| `REST_API_KEY` | | yes | Value required in the `X-API-Key` header. Empty disables the check |
| `SWAGGER_HOST` | `localhost:8080` | yes (`localhost:3232`) | Host that the Swagger UI sends requests to |

## Diagnostics

| Variable | Default | Compose | Description |
|---|---|---|---|
| `DEBUG` | `false` | yes | Log every poll, filter decision and Telegram request |
