# REST API

An optional HTTP API to control the bot. Enable it with `REST_API_ENABLE=true`. With the bundled
Compose file it listens on port 3232.

Base path: `/api/v1`. The interactive Swagger UI is at `http://<host>:3232/docs/index.html`.

## Authentication

Set `REST_API_KEY` and send it in the `X-API-Key` header. Without a key the API is open to anyone who
can reach the port, and the bot logs a warning at startup.

```bash
curl -H "X-API-Key: $REST_API_KEY" http://localhost:3232/api/v1/status
```

## Endpoints

| Method and path | Key needed | Effect |
|---|---|---|
| `GET /api/v1/ping` | no | Liveness check |
| `GET /api/v1/status` | yes | Current state |
| `GET /api/v1/stop` | yes | Pause alerts |
| `GET /api/v1/resume` | yes | Continue sending alerts |
| `GET /api/v1/mute` | yes | Send alerts without a notification sound |
| `GET /api/v1/unmute` | yes | Restore the notification sound |

The endpoints that change state also use `GET`. Don't expose them to anything that prefetches links.

## Responses

| Field | Type | Present in |
|---|---|---|
| `error` | boolean | every response |
| `message` | string | every response |
| `send_event` | string, `"true"` or `"false"` | `/status` |
| `mute_event` | string, `"true"` or `"false"` | `/status` |

```json
{"error": false, "message": "", "send_event": "true", "mute_event": "false"}
```

| Status | Meaning |
|---|---|
| `200` | Done |
| `401` | API key missing or wrong |
| `502` | Redis did not accept the change |

State is stored in Redis, so it is shared with the Telegram commands and survives restarts.

## Example: pause while you are at home

Home Assistant:

```yaml
rest_command:
  frigate_telegram_stop:
    url: http://192.168.1.10:3232/api/v1/stop
    headers:
      X-API-Key: !secret frigate_telegram_key
  frigate_telegram_resume:
    url: http://192.168.1.10:3232/api/v1/resume
    headers:
      X-API-Key: !secret frigate_telegram_key
```
