# WhatsApp

frigate-telegram can send alerts to WhatsApp as well as, or instead of, Telegram. It is off by
default.

> **Read this first.** WhatsApp has no free official way to send alerts like these. This feature uses
> [GOWA](https://github.com/aldinokemal/go-whatsapp-web-multidevice), an **unofficial** gateway that
> links to an account the way WhatsApp Web does. WhatsApp's
> [terms](https://faq.whatsapp.com/1217634902127718) don't allow this and the account can be banned,
> temporarily or for good. **Use a spare number, never your main one.**

- [How it works](#how-it-works)
- [Set up](#set-up)
- [Recipients](#recipients)
- [Settings](#settings)
- [Keeping the ban risk low](#keeping-the-ban-risk-low)
- [Security and privacy](#security-and-privacy)
- [Troubleshooting](#troubleshooting)

## How it works

```mermaid
flowchart LR
    frigate["Frigate"] -- "events, snapshot, clip" --> bot
    subgraph server["Your server"]
        frigate
        bot["frigate-telegram"]
        gowa["GOWA gateway<br/>127.0.0.1:3100"]
        redis[("Redis")]
    end
    bot <--> redis
    bot -- "HTTP, password" --> gowa
    gowa -- "linked device" --> wa["WhatsApp"]
    wa --> phone["Your phone or group"]
    bot -. "optional" .-> tg["Telegram"]
```

```mermaid
flowchart TD
    A["Event has ended"] --> B{"Phone linked?"}
    B -- no --> W["Wait, check again next poll"]
    B -- yes --> C{"Ended less than<br/>WHATSAPP_MAX_AGE ago?"}
    C -- no --> X["Not sent"]
    C -- yes --> D{"Passes the<br/>WHATSAPP_ filters?"}
    D -- no --> X
    D -- yes --> E{"Same label on this camera within<br/>WHATSAPP_COOLDOWN?"}
    E -- yes --> X
    E -- no --> F{"WHATSAPP_MAX_PER_HOUR<br/>reached?"}
    F -- yes --> X
    F -- no --> P["Send the snapshot"] --> V["Send the clip when it is ready"]
```

- The photo is Frigate's full snapshot, not the small thumbnail.
- Many cameras record H.265, which not every phone can play. Those clips are converted to H.264, as
  are clips over `WHATSAPP_MAX_CLIP_MB`. On images without ffmpeg the gateway converts them.
- Telegram and WhatsApp keep separate records. A problem with one doesn't affect the other.
- Every message has a key that the gateway uses to avoid duplicates when a send is repeated.

## Set up

### 1. Choose a password

Add to `.env`:

```ini
# openssl rand -hex 16
WHATSAPP_API_PASSWORD=<long random string>
WHATSAPP_RECIPIENT=<see below>
```

### 2. Start it

**Telegram and WhatsApp together (recommended).** Add this to `.env`, which also starts the gateway:

```ini
COMPOSE_PROFILES=whatsapp
WHATSAPP_ENABLE=true
```

```bash
docker compose up -d --build
```

**Or a separate WhatsApp instance**, which leaves a running Telegram instance untouched. It has its own
Redis and no Telegram token:

```bash
docker compose -f docker-compose.whatsapp.yml up -d --build
```

### 3. Link the phone

1. On the server, open <http://localhost:3100>. The user is `frigate`, with the password from step 1.
   From another computer, use a tunnel: `ssh -L 3100:localhost:3100 <server>`.
2. Select the device `frigate`. The bot creates it at its first start. If it isn't there yet, add a
   device with that ID.
3. Start the login to get a QR code.
4. On the spare phone: *WhatsApp > Settings > Linked devices > Link a device*, and scan it. A code is
   valid for about 30 seconds.

The bot notices within one poll and logs `WhatsApp account connected`. The link survives restarts and
upgrades, because the session is stored in the `whatsapp-storages` volume.

WhatsApp unlinks devices when the phone itself hasn't been online for a while, so keep the spare
phone charged and connected from time to time.

## Recipients

`WHATSAPP_RECIPIENT` takes one or more entries, separated by commas:

| Recipient | Format | Example |
|---|---|---|
| Person | Number with country code | `+94XXXXXXXXX` |
| Group | Group ID | `120363025246125486@g.us` |

Use another number than the linked one, because WhatsApp doesn't notify you about your own messages.
A wrong number is refused with `recipient is not on WhatsApp`, so check the country code and the
number of digits first.

**A group is often the better choice:** several people can get the alerts, and you change who gets them
in WhatsApp instead of in `.env`. Create it with the linked number as a member, then find its ID:

```bash
curl -s -u "frigate:$WHATSAPP_API_PASSWORD" -H "X-Device-Id: frigate" \
  http://localhost:3100/user/my/groups
```

## Settings

| Variable | Default | Description |
|---|---|---|
| `WHATSAPP_ENABLE` | `false` | Send alerts to WhatsApp |
| `WHATSAPP_RECIPIENT` | | **Required.** Numbers or group IDs |
| `WHATSAPP_API_URL` | `http://localhost:3100` | Gateway address |
| `WHATSAPP_API_USER` | `frigate` | Gateway user |
| `WHATSAPP_API_PASSWORD` | | Gateway password |
| `WHATSAPP_DEVICE_ID` | `frigate` | Name of the account on the gateway |
| `WHATSAPP_INCLUDE_CLIP` | `true` | Send the clip after the photo |
| `WHATSAPP_MAX_CLIP_MB` | `16` | Convert larger clips, and leave them out if they are still larger |
| `WHATSAPP_COOLDOWN` | `300` | Seconds before the same label on the same camera is reported again. `0` turns it off |
| `WHATSAPP_MAX_PER_HOUR` | `20` | Alerts per clock hour. `0` means no limit |
| `WHATSAPP_MAX_AGE` | `900` | Drop alerts for events that ended longer ago than this many seconds |
| `WHATSAPP_INCLUDE_CAMERA`, `WHATSAPP_EXCLUDE_CAMERA` | `All`, `None` | Camera filters |
| `WHATSAPP_INCLUDE_LABEL`, `WHATSAPP_EXCLUDE_LABEL` | `All`, `None` | Label filters |
| `WHATSAPP_INCLUDE_ZONE`, `WHATSAPP_EXCLUDE_ZONE` | `All`, `None` | Zone filters |
| `TELEGRAM_ENABLE` | `true` | `false` runs without Telegram |

The filters follow the [same rules](configuration.md#filters) as the `FRIGATE_` ones but are
independent of them. `docker-compose.whatsapp.yml` also reads `WHATSAPP_GATEWAY_PORT` (default
`3100`) and `WHATSAPP_FRIGATE_URL` (default `http://host.docker.internal:5000`).

`docker-compose.yml` uses port 3100 and `FRIGATE_URL` for the gateway and the bot.

`/stop` and `/resume` apply to Telegram and WhatsApp of the same instance. Mute only affects
Telegram. A separate WhatsApp instance is paused by stopping its container.

## Keeping the ban risk low

- Use a number you can afford to lose, ideally one that has been in normal use for a while.
- Save the recipient as a contact on the spare phone, and send the linked number a message first.
- Send only what matters, for example people at the front door:
  ```ini
  WHATSAPP_INCLUDE_CAMERA=front_door
  WHATSAPP_INCLUDE_LABEL=person
  ```
- Keep the cooldown and the hourly limit on.

Nobody outside WhatsApp knows the exact rules, so none of this is a guarantee. Keep Telegram for
alerts you can't miss.

## Security and privacy

- Whoever can open the gateway can read and send messages as the linked account. The Compose file
  binds it to `127.0.0.1` and requires a password, for the QR code too. Don't publish the port.
- The gateway stores the session and the messages of the linked account in the `whatsapp-storages`
  volume. Another reason to use a spare number.
- The gateway image is pinned by digest, so it only changes when you change it. The dashboard page is
  downloaded by the gateway from its own project and updates itself.

## Troubleshooting

| Log message | Meaning |
|---|---|
| `WhatsApp is not ready yet: …` | Normal for up to a minute after a start |
| `WhatsApp alerts are waiting: no connected account` | Not connected for over a minute: the phone isn't linked, or was unlinked. [Link it](#3-link-the-phone) again |
| `WhatsApp gateway not available: … connection refused` | The gateway isn't running, or `WHATSAPP_API_URL` is wrong. The gateway stops at startup when `WHATSAPP_API_PASSWORD` is empty |
| `gateway answered 401` | User or password differ between the bot and the gateway |
| `gateway answered 429` | WhatsApp or the gateway limits sending. The alert is tried again later |
| `Not sending event … to WhatsApp: …` | Cooldown or hourly limit, with the reason |
| `recipient is not on WhatsApp` | The number in `WHATSAPP_RECIPIENT` is wrong. Fix it soon: repeated attempts look like spam |
| `WhatsApp refused event …` | WhatsApp or the gateway rejected this message. It is not tried again |

**The dashboard refuses the connection from another computer.** It only listens on the server itself. Use
the SSH tunnel from [step 3](#3-link-the-phone).

If linking stops at a passkey request, continue in the gateway dashboard. It supports that step.
