# Operations

## Health checks

```bash
docker compose ps
docker compose logs --since 1h frigate-telegram
curl http://localhost:3232/api/v1/ping      # if the REST API is enabled
```

Send `/status` in the chat to see whether alerts are paused or muted.

Logs go to stdout and stderr, limited to 3 files of 10 MB by Compose. Set `DEBUG=true` to log every
poll and filter decision.

## Log messages

| Message | Meaning | Action |
|---|---|---|
| `Clip download for event … failed (attempt N)` | Frigate hasn't finished the clip | None if a later attempt works |
| `Sending event … without clip: not available from Frigate after N attempts` | Retries ran out | Raise `CLIP_RETRY_TIMEOUT` or `MEDIA_DOWNLOAD_TIMEOUT`. Check that Frigate records this camera |
| `clip is N MB, over the Telegram limit; compressing with ffmpeg` | A long or high-bitrate clip | None. See [CPU use](#cpu-use) |
| `Telegram send failed (attempt N/3)` | Network problem or a Telegram limit | None if it is occasional |
| `Event … will be sent again in …` | All attempts failed. The event stays pending | None, it is retried once Telegram answers |
| `Event queue is full` | Events arrive faster than they are sent | Filter more, or raise `EVENT_WORKERS` |
| `Redis circuit breaker OPEN` | 5 Redis errors in a row, event processing stops | Check the Redis container. Processing continues by itself when Redis answers |
| `WhatsApp …` | See [WhatsApp troubleshooting](whatsapp.md#troubleshooting) | |
| `Configuration error: …` | A required setting is missing or invalid | Fix `.env` and start again |

## Troubleshooting

### No alerts at all

1. Send `/status`. If sending is `false`, send `/resume`.
2. Check the token: `curl "https://api.telegram.org/bot<TOKEN>/getMe"`.
3. Check Frigate from the bot's host: `curl "$FRIGATE_URL/api/version"`.
4. Set `DEBUG=true` and look for `Skipping event`, which names the filter that matched.

### Alerts arrive minutes late

Events are sent after they end, so a car that stays in view for ten minutes is reported after ten
minutes. If every alert is late by the same amount, check that `EVENT_BEFORE_SECONDS` is `0`: older
versions wrote 300 into `.env`. See [alert delay](configuration.md#alert-delay).

### Some events never arrive

Compare with Frigate's own event list. If events go missing in busy moments, raise
`FRIGATE_EVENT_LIMIT`. Events that ended more than `STARTUP_LOOKBACK_SECONDS` before the bot started
are skipped on purpose.

### Only the picture arrives

The caption gives the reason. Common ones are a clip Frigate couldn't provide in time, and a clip
over 50 MB on an ARM image, which has no ffmpeg.

### The bot replies "Command not available in this chat"

The message was sent from a chat other than `TELEGRAM_CHAT_ID`. Groups that were upgraded to
supergroups get a new ID.

### `Conflict: terminated by other getUpdates request`

Two processes use the same bot token. Every instance needs its own bot.

### Old alerts were sent again

The Redis data was lost, or the volume path changed. To clear the history on purpose:

```bash
docker compose exec redis redis-cli -a "$REDIS_PASSWORD" FLUSHDB
```

This also clears the paused and muted state.

## CPU use

The Go process needs very little. On a busy multi-camera installation it used about 0.06% of one
core and 12 MB of memory.

Clip compression is the expensive part. On the same installation ffmpeg used about 99% of the
container's CPU time, so the bot runs one ffmpeg at a time and limits its threads.

`FFMPEG_THREADS` applies to decoding, scaling and encoding separately, so a value of 1 uses about two
cores. Measured with a 30 MB H.265 clip:

| `FFMPEG_THREADS` | Time | Average cores | Total CPU time |
|---|---|---|---|
| `1` (default) | 7.3 s | 2.2 | 16.3 s |
| `2` | 4.9 s | 4.0 | 19.5 s |
| `4` | 5.0 s | 4.4 | 21.9 s |
| `0` (no limit) | 4.3 s | 5.9 | 25.6 s |

To reduce it further, lower the recording bitrate in Frigate, or set `INCLUDE_CLIP_EVENT=false`.

## Backup

Back up `.env`, which holds the secrets, and `docker-compose.override.yml` if you have one.

| Data | If it is lost |
|---|---|
| Redis: sent-event history, pause and mute, WhatsApp limits | A few recent alerts are repeated |
| `whatsapp-storages` volume: the linked session | The phone has to be linked again |
