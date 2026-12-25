# Architecture

How frigate-telegram is built, what happens to an event, and how it behaves when something fails.

- [System context](#system-context)
- [Components](#components)
- [Event lifecycle](#event-lifecycle)
- [Which events are sent](#which-events-are-sent)
- [Media handling](#media-handling)
- [State in Redis](#state-in-redis)
- [Failure handling](#failure-handling)
- [Security model](#security-model)
- [Design decisions](#design-decisions)

## System context

```mermaid
flowchart TB
    subgraph lan["Local network"]
        cams["IP cameras"] -- RTSP --> frigate["Frigate NVR<br/>detection and recording"]
        subgraph compose["Docker Compose project"]
            bot["frigate-telegram<br/>Go, distroless, non-root"]
            redis[("Redis 7.4<br/>127.0.0.1 only")]
            gowa["WhatsApp gateway<br/>optional, 127.0.0.1 only"]
        end
        ops["Scripts, dashboards"]
    end
    subgraph cloud["Internet"]
        tg["Telegram Bot API"]
        wa["WhatsApp"]
    end
    user["Phone or desktop"]

    bot -- "GET /api/events, clip.mp4,<br/>thumbnail.jpg, preview.mp4" --> frigate
    bot -- "RESP" --> redis
    bot -- "HTTPS: alerts, long polling" --> tg
    tg <--> user
    bot -- "HTTP, password" --> gowa
    gowa -- "linked device" --> wa
    wa --> user
    ops -. "HTTP, X-API-Key" .-> bot
```

All connections to the internet are outbound. Telegram commands arrive by long polling, so no port
has to be opened. The only listener is the optional REST API.

## Components

```mermaid
flowchart LR
    frigate["Frigate"]
    subgraph process["frigate-telegram process"]
        direction LR
        loops["Polling loops<br/>main and text alerts"]
        filter["Filters and<br/>duplicate check"]
        queue[["Event queue<br/>100 events"]]
        workers["Workers<br/>EVENT_WORKERS"]
        ff["ffmpeg<br/>child process"]
        control["Control<br/>chat commands, REST API"]
    end
    redis[("Redis")]
    tg["Telegram"]

    frigate -- "events" --> loops
    loops --> filter --> queue --> workers
    frigate -- "media" --> workers
    workers <-- "clip over 50 MB" --> ff
    workers -- "alerts" --> tg
    filter <-- "sent before?" --> redis
    control -- "pause, mute" --> redis
```

| Goroutine | Started by | Runs when |
|---|---|---|
| Main loop | `main()` | Always |
| Event workers | `frigate.StartEventWorkers` | Always, `EVENT_WORKERS` of them |
| Photo worker | `frigate.StartEventWorkers` | Always, one. Photos never wait for a clip download |
| Command handler | `telegram.ChatBot` | `TELEGRAM_ENABLE=true` |
| WhatsApp worker | `frigate.WhatsApp` | `WHATSAPP_ENABLE=true`, one |
| Text alert loop | `frigate.NotifyEvents` | `SEND_TEXT_EVENT=true` |
| REST API | `restapi.RunServer` | `REST_API_ENABLE=true` |

| Package | Responsibility |
|---|---|
| `internal/config` | Reads environment variables into a `Config` and validates it at startup |
| `internal/frigate` | Polling, filtering, the queue, media download and compression, sending |
| `internal/telegram` | Telegram client that removes the token from errors, and the chat commands |
| `internal/whatsapp` | Client for the optional [WhatsApp gateway](whatsapp.md) |
| `internal/redis` | Sent-event history, pause and mute flags, circuit breaker |
| `internal/restapi` | Gin server, API key check, Swagger UI |
| `internal/log` | `Debug`, `Info`, `Warn`, `Error` and `Trace` loggers |

## Event lifecycle

```mermaid
sequenceDiagram
    autonumber
    participant M as Main loop
    participant F as Frigate
    participant R as Redis
    participant W as Worker
    participant T as Telegram

    loop every SLEEP_TIME
        M->>R: paused?
        M->>F: GET /api/events
        F-->>M: newest events
        M->>M: apply camera, label and zone filters
        M->>M: skip events still in progress
        M->>R: what was already sent?
        M->>W: queue the next step
    end

    rect rgba(128, 128, 128, 0.12)
        Note over F,T: Step 1, as soon as the event has ended
        W->>F: thumbnail.jpg
        W->>T: photo with the full caption
        W->>R: photo sent, with its message ID
    end

    Note over F,T: Step 2, TIME_WAIT_SAVE after the end
    loop until available or CLIP_RETRY_TIMEOUT
        W->>F: clip.mp4
    end
    opt clip over 50 MB
        W->>W: re-encode with ffmpeg
    end
    W->>F: preview.mp4
    W->>T: videos as a silent reply to the photo
    alt upload fails
        W->>T: send the reason instead of the video
    end
    W->>R: finished, keep for REDIS_TTL
```

With `SEND_PHOTO_FIRST=false`, or for events without a clip, there is only one step: everything goes
out together as an album.

While an event is queued or being sent, its ID is also kept in memory. A slow upload is therefore
never picked up a second time by the next poll.

### WhatsApp

When WhatsApp is on, the same poll also feeds a second, independent path with its own filters, queue,
worker and state. It adds limits, because an unofficial client that sends a lot risks a ban:

```mermaid
flowchart LR
    poll["Polled events"] --> tgf["FRIGATE_ filters"] --> tgq[["Telegram queues"]] --> tg["Telegram"]
    poll --> waf["WHATSAPP_ filters,<br/>maximum age"] --> waq[["WhatsApp queue"]] --> lim["Cooldown,<br/>hourly limit"] --> gw["Gateway"] --> wa["WhatsApp"]
```

A failure on one path never delays or repeats alerts on the other. They only share the pause state and
the rule that one ffmpeg runs at a time.

## Which events are sent

An event is queued only when every answer below is yes:

```mermaid
flowchart TD
    A["Event returned by Frigate"] --> B{"Camera, label and<br/>zones allowed?"}
    B -- no --> X["Skip"]
    B -- yes --> C{"Event ended?"}
    C -- no --> L["Check again next poll"]
    C -- yes --> S{"Ended more than STARTUP_LOOKBACK_SECONDS<br/>before the bot started?"}
    S -- yes --> X
    S -- no --> E{"Already queued, finished,<br/>or waiting after a failure?"}
    E -- yes --> X
    E -- no --> P{"Photo still to be sent?"}
    P -- yes --> Q1["Queue the photo"]
    P -- no --> D{"Ended at least<br/>TIME_WAIT_SAVE ago?"}
    D -- no --> L
    D -- yes --> Q2["Queue the video"]
```

`TIME_WAIT_SAVE` exists because Frigate builds `clip.mp4` from recording segments, and the last
segments are only on disk some seconds after the event ends.

## Media handling

| Media | Source | Limits |
|---|---|---|
| Thumbnail | `/api/events/<id>/thumbnail.jpg` | 10 MB |
| Clip | `/api/events/<id>/clip.mp4` | Download up to 512 MB, upload up to 50 MB |
| Preview | `/api/events/<id>/preview.mp4` | 50 MB |

- Files are written to unique names in `/tmp`, which Compose mounts as a 2 GB tmpfs, and are removed
  after sending.
- A clip over 50 MB is re-encoded to at most 720p H.264 (CRF 28) with AAC audio. One clip is
  re-encoded at a time, with `FFMPEG_THREADS` threads per stage and a limit of 5 minutes. Smaller clips are sent unchanged.
- The ffmpeg in the `amd64` image is a minimal static build with only the formats Frigate produces.
  The ARM images do not include ffmpeg, so there an oversized clip is left out.
- When a clip can't be attached, the caption says why.

## State in Redis

| Key | Value | Expiry | Purpose |
|---|---|---|---|
| `<event id>` | `PhotoSent:<message id>` | `REDIS_TTL` | Photo was sent, the video still has to follow |
| `<event id>` | `Finished` | `REDIS_TTL` | Event was handled, don't send it again |
| `WatchDog_<event id>` | `Finished` | `REDIS_TTL` | Text alert was sent for this event |
| `WhatsApp_<event id>` | as above | `REDIS_TTL` | The same for WhatsApp, independent of Telegram |
| `WhatsApp_Cooldown_<camera>_<label>` | `1` | `WHATSAPP_COOLDOWN` | Recently reported on WhatsApp |
| `WhatsApp_Hour_<hour>` | counter | 2 hours | WhatsApp alerts sent in this hour |
| `FrigateTelegramStopSendEventMessage` | `1` | none | Alerts are paused |
| `FrigateTelegramMuteEventMessage` | `1` | none | Alerts are sent silently |

Losing Redis data is harmless apart from one effect: events that are still in the poll window are
sent again.

## Failure handling

| Failure | Behaviour |
|---|---|
| Frigate unreachable or returns an error | Logged, reported in the chat at most once per 15 minutes, retried on the next poll |
| Clip not ready | Retried with growing delays (15 s, up to 2 min) until `CLIP_RETRY_TIMEOUT` |
| Telegram flood control | Waits for the time Telegram asks for |
| Video upload fails | 3 attempts, then a message with the reason instead of the video |
| Telegram unreachable | The event stays pending and is retried after 1 minute, then 2, 4 and so on up to 30. It stays visible as long as it is among the newest `FRIGATE_EVENT_LIMIT` events |
| Telegram refuses a message for good | Not retried. Logged and reported in the chat |
| WhatsApp gateway or phone offline | WhatsApp events wait up to `WHATSAPP_MAX_AGE`, reported in the Telegram chat after one minute. Telegram is not affected |
| Redis unreachable | After 5 failures in a row a circuit breaker stops event processing, which prevents repeated alerts. It closes as soon as Redis answers |
| Required setting missing | The process exits at startup and lists what is wrong |
| `SIGTERM` or `SIGINT` | Loops stop, a shutdown message is sent. Interrupted events are not marked as sent, so they go out after the restart |

## Security model

- **Bot token.** Telegram puts the token in request URLs, and Go puts URLs in network errors. The
  client in `internal/telegram/client.go` removes it from every error before it can reach a log or
  the chat.
- **Commands.** Control commands only work in `TELEGRAM_CHAT_ID`. Anyone who finds the bot can get a
  reply to `/ping`, but can't see or change its state.
- **REST API.** With `REST_API_KEY` set, every endpoint except `/ping` and the Swagger UI needs the
  key. Keys are compared as SHA-256 hashes in constant time.
- **Network.** Compose uses host networking to match Frigate, so Redis is bound to loopback only.
- **Container.** The runtime image is distroless, has no shell and runs as a non-root user.
- **Untrusted input.** Event IDs come from Frigate's API and are never used to build a file path.
  Responses and downloads have size limits.

Event media leaves your network and is stored by Telegram. Bot messages are not end-to-end
encrypted.

## Design decisions

| Decision | Reason |
|---|---|
| Poll Frigate instead of using MQTT | Works with a plain Frigate install. A missed poll is caught by the next one |
| Send after the event ends | The complete clip, end time and final score are known |
| Photo first, video later | The alert arrives at the next poll. Building and uploading the clip can take minutes |
| One worker by default | Parallel clip exports slow Frigate down on small machines. A queue delays alerts instead of dropping clips |
| Separate WhatsApp path | An unofficial service must not be able to break the reliable one |
| Redis for state | Sent-event history expires on its own and survives restarts |
| Settings re-read from the environment on every use | Kept from the original project. `config.New()` is cheap at this event rate |
