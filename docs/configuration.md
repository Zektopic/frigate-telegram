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
| `FRIGATE_EVENT_LIMIT` | `20` | fixed at `5` | Newest events requested per poll |
| `EVENT_BEFORE_SECONDS` | `300` | yes | Only look at events that **started more than** this many seconds ago. See [alert delay](#alert-delay) |
| `TIME_WAIT_SAVE` | `30` | yes | Seconds to wait after an event ends before downloading its clip |
| `EVENT_WORKERS` | `1` | yes | Events processed at the same time |
| `CLIP_RETRY_TIMEOUT` | `300` | yes | Seconds to keep retrying a clip that isn't ready. `0` tries once |
| `MEDIA_DOWNLOAD_TIMEOUT` | `300` | yes | Timeout in seconds for one clip or preview download |

### Alert delay

`EVENT_BEFORE_SECONDS` is passed to Frigate as `before = now - EVENT_BEFORE_SECONDS`, and Frigate
compares it with the event's start time. With the default of 300, an event is invisible to the bot
until five minutes after it started.

For faster alerts, lower `EVENT_BEFORE_SECONDS` and raise `FRIGATE_EVENT_LIMIT` **together**. Events
that are still in progress count towards the limit. If the limit stays at 5, a busy moment can push
a finished event out of the window before it is ever picked up.

## Message content

| Variable | Default | Compose | Description |
|---|---|---|---|
| `INCLUDE_THUMBNAIL_EVENT` | `true` | yes | Attach the thumbnail |
| `INCLUDE_CLIP_EVENT` | `true` | yes | Attach the clip |
| `INCLUDE_PREVIEW_EVENT` | `true` | yes | Attach the short preview |
| `SHORT_EVENT_MESSAGE_FORMAT` | `false` | no | One-line caption instead of the full one |
| `SEND_TEXT_EVENT` | `false` | no | Also send a text message as soon as an event starts |
| `WATCH_DOG_SLEEP_TIME` | `3` | no | Seconds between polls for those text messages |
| `TZ` | `UTC` | yes | Time zone for times in messages and logs |

## Filters

| Variable | Default | Compose | Description |
|---|---|---|---|
| `FRIGATE_INCLUDE_CAMERA` | `All` | no | Only these cameras |
| `FRIGATE_EXCLUDE_CAMERA` | `None` | no | Never these cameras |
| `FRIGATE_INCLUDE_LABEL` | `All` | no | Only these labels |
| `FRIGATE_EXCLUDE_LABEL` | `None` | no | Never these labels |
| `FRIGATE_INCLUDE_ZONE` | `All` | no | Only events in these zones |
| `FRIGATE_EXCLUDE_ZONE` | `None` | no | Never events in these zones |

Rules:

- Values are comma-separated, without spaces around the commas, and are case-sensitive.
- `All` and `None` switch a filter off.
- An event must pass every filter. Exclusion wins over inclusion.
- **Zones:** an event can touch several zones. With `FRIGATE_INCLUDE_ZONE` set, *all* of its zones
  must be in the list, and an event without a zone is skipped. An event is excluded if *any* of its
  zones is in `FRIGATE_EXCLUDE_ZONE`.
- Zone names are compared without punctuation: write `front_porch` as `frontporch`.

```ini
# People and cars at the front of the house
FRIGATE_INCLUDE_CAMERA=front_door,driveway
FRIGATE_INCLUDE_LABEL=person,car
```

## Redis

| Variable | Default | Compose | Description |
|---|---|---|---|
| `REDIS_ADDR` | `localhost:6379` | fixed | Address and port |
| `REDIS_PASSWORD` | | yes | Password, also applied to the bundled Redis |
| `REDIS_DB` | `0` | no | Database number. Give each bot instance its own |
| `REDIS_PROTOCOL` | `3` | no | RESP version, 2 or 3 |
| `REDIS_TTL` | `1209600` | no | Seconds to remember a sent event (14 days) |

## REST API

| Variable | Default | Compose | Description |
|---|---|---|---|
| `REST_API_ENABLE` | `false` | yes | Start the [REST API](api.md) |
| `REST_API_LISTEN_ADDR` | `:8080` | fixed at `:3232` | Listen address |
| `REST_API_KEY` | | yes | Value required in the `X-API-Key` header. Empty disables the check |
| `SWAGGER_HOST` | `localhost:8080` | yes (`localhost:3232`) | Host that the Swagger UI sends requests to |

## Diagnostics

| Variable | Default | Compose | Description |
|---|---|---|---|
| `DEBUG` | `false` | yes | Log every poll, filter decision and Telegram request |
