package frigate

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"

	"github.com/oldtyt/frigate-telegram/internal/config"
	"github.com/oldtyt/frigate-telegram/internal/log"
	"github.com/oldtyt/frigate-telegram/internal/redis"
	"github.com/oldtyt/frigate-telegram/internal/whatsapp"
)

// whatsAppPrefix keeps the WhatsApp state of an event apart from the Telegram
// state, in Redis and in memory, so the two never influence each other.
const whatsAppPrefix = "WhatsApp_"

// whatsAppGracePeriod is how long the gateway may be unavailable before it is
// reported as a problem.
const whatsAppGracePeriod = time.Minute

// whatsAppQueue has a single worker: alerts are sent one after another, which
// also makes the cooldown and the hourly limit exact.
var whatsAppQueue = make(chan eventJob, 100)

// WhatsApp forwards events to WhatsApp. An unofficial gateway risks a ban when
// it sends a lot, so unlike Telegram it has a cooldown per camera and label, an
// hourly limit, and drops alerts that are no longer news.
type WhatsApp struct {
	client     *whatsapp.Client
	recipients []string
	bot        *tgbotapi.BotAPI // for problem reports, nil without Telegram
	ready      bool
	reported   bool
	notReady   time.Time // since when, zero while ready
}

// NewWhatsApp returns the WhatsApp destination described by conf.
func NewWhatsApp(conf *config.Config, bot *tgbotapi.BotAPI) (*WhatsApp, error) {
	w := &WhatsApp{
		client: whatsapp.NewClient(conf.WhatsAppAPIURL, conf.WhatsAppAPIUser, conf.WhatsAppAPIPassword, conf.WhatsAppDeviceID),
		bot:    bot,
	}
	for _, recipient := range conf.WhatsAppRecipients {
		parsed, err := whatsapp.ParseRecipient(recipient)
		if err != nil {
			return nil, fmt.Errorf("WHATSAPP_RECIPIENT: %w", err)
		}
		w.recipients = append(w.recipients, parsed)
	}
	return w, nil
}

// StartWorker starts the worker that sends queued alerts.
func (w *WhatsApp) StartWorker(ctx context.Context) {
	go runWorker(ctx, whatsAppQueue, func(job eventJob) { w.send(ctx, job) })
}

// QueueEvents queues what still has to be sent for the polled events.
func (w *WhatsApp) QueueEvents(ctx context.Context, events EventsStruct) {
	if !w.checkReady(ctx) {
		return
	}
	conf := config.New()
	filter := newWhatsAppFilter(conf)
	for i := len(events) - 1; i >= 0; i-- {
		event := events[i]
		if event.EndTime == 0 || w.tooOld(event, conf) || !filter.allows(event) {
			continue
		}
		id := whatsAppPrefix + event.ID
		if isEventQueued(id) || waitsAfterFailure(id) {
			continue
		}
		state, ok := redis.GetEventState(id)
		if !ok || state.Done {
			continue
		}
		photoSent := state.PhotoMessageID != 0
		if photoSent && !eventReadyToSend(event, conf) {
			continue
		}
		enqueueAs(whatsAppQueue, id, eventJob{event: event, photoMessageID: state.PhotoMessageID})
	}
}

// checkReady reports whether an account is connected, and logs changes. A
// problem is only reported once it has lasted for whatsAppGracePeriod: after a
// restart the gateway needs some seconds to connect.
func (w *WhatsApp) checkReady(ctx context.Context) bool {
	err := w.client.Ready(ctx)
	if err == nil {
		if !w.ready {
			log.Info.Println("WhatsApp account connected")
		}
		w.ready, w.reported, w.notReady = true, false, time.Time{}
		return true
	}
	if ctx.Err() != nil {
		return false
	}

	w.ready = false
	if w.notReady.IsZero() {
		w.notReady = time.Now()
		log.Info.Println("WhatsApp is not ready yet: " + err.Error())
	}
	if w.reported || time.Since(w.notReady) < whatsAppGracePeriod {
		return false
	}
	w.reported = true
	text := "WhatsApp gateway not available: " + err.Error()
	if errors.Is(err, whatsapp.ErrNotReady) {
		text = "WhatsApp alerts are waiting: no connected account. Open the gateway dashboard and link the phone."
	}
	WarnSend(text, w.bot, "ALL")
	return false
}

func (w *WhatsApp) tooOld(event EventStruct, conf *config.Config) bool {
	return time.Since(time.Unix(int64(event.EndTime), 0)) > time.Duration(conf.WhatsAppMaxAge)*time.Second
}

func (w *WhatsApp) send(ctx context.Context, job eventJob) {
	conf := config.New()
	event := job.event
	id := whatsAppPrefix + event.ID
	ttl := time.Duration(conf.RedisTTL) * time.Second

	var err error
	withClip := conf.WhatsAppIncludeClip && event.HasClip
	if job.photoMessageID == 0 {
		if reason := w.limited(event, conf); reason != "" {
			log.Info.Printf("Not sending event %s to WhatsApp: %s", event.ID, reason)
			redis.AddNewEvent(id, redis.StateFinished, ttl)
			return
		}
		err = w.sendPhoto(ctx, event, conf)
	} else {
		err = w.sendClip(ctx, event, conf)
	}

	switch {
	case ctx.Err() != nil:
		// Shutting down: the state in Redis says where to continue.
	case err == nil:
		clearFailures(id)
		if job.photoMessageID == 0 {
			redis.SetCooldown(cooldownKey(event), time.Duration(conf.WhatsAppCooldown)*time.Second)
			redis.CountInHour(hourlyKey(time.Now()))
			if withClip {
				redis.AddPhotoSent(id, 1, ttl)
				return
			}
		}
		redis.AddNewEvent(id, redis.StateFinished, ttl)
	case whatsapp.IsRejected(err):
		log.Error.Printf("WhatsApp refused event %s: %s", event.ID, err)
		clearFailures(id)
		redis.AddNewEvent(id, redis.StateFinished, ttl)
	default:
		log.Warn.Printf("Sending event %s to WhatsApp failed, next attempt in %s: %s", event.ID, recordFailure(id), err)
	}
}

// limited returns why an alert must not be sent now, or "".
func (w *WhatsApp) limited(event EventStruct, conf *config.Config) string {
	if conf.WhatsAppCooldown > 0 && redis.InCooldown(cooldownKey(event)) {
		return fmt.Sprintf("%s on %s was already reported in the last %d seconds", event.Label, event.Camera, conf.WhatsAppCooldown)
	}
	if conf.WhatsAppMaxPerHour > 0 && redis.HourCount(hourlyKey(time.Now())) >= conf.WhatsAppMaxPerHour {
		return fmt.Sprintf("limit of %d alerts per hour reached", conf.WhatsAppMaxPerHour)
	}
	return ""
}

func cooldownKey(event EventStruct) string {
	return whatsAppPrefix + "Cooldown_" + event.Camera + "_" + event.Label
}

func hourlyKey(now time.Time) string {
	return whatsAppPrefix + "Hour_" + strconv.FormatInt(now.Unix()/3600, 10)
}

func (w *WhatsApp) sendPhoto(ctx context.Context, event EventStruct, conf *config.Config) error {
	text := whatsAppCaption(event, conf)
	// The snapshot is the full camera picture. The thumbnail Telegram gets is
	// only 175 pixels wide.
	path := ""
	for _, file := range []string{"snapshot.jpg", "thumbnail.jpg"} {
		downloaded, err := downloadMedia(ctx, conf, eventFileURL(conf.FrigateURL, event.ID, file), event.ID+"-*.jpg", telegramMaxPhotoSize)
		if err == nil {
			path = downloaded
			defer removeFile(path)
			break
		}
		log.Debug.Printf("No %s for event %s: %s", file, event.ID, err)
	}
	return w.toEveryone(event, "photo", func(recipient, key string) error {
		if path == "" {
			return w.client.SendText(ctx, recipient, text, key)
		}
		return w.client.SendImage(ctx, recipient, path, text, key)
	})
}

func (w *WhatsApp) sendClip(ctx context.Context, event EventStruct, conf *config.Config) error {
	path, reason := DownloadClip(ctx, event.ID)
	convert := false
	if path != "" {
		path, convert, reason = fitClipForWhatsApp(ctx, path, event.ID, int64(conf.WhatsAppMaxClipMB)*1024*1024)
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if path == "" {
		// The alert itself has arrived, so another message isn't worth it.
		log.Warn.Printf("No WhatsApp clip for event %s: %s", event.ID, reason)
		return nil
	}
	defer removeFile(path)
	caption := "🎬 " + readable(event.Camera) + ", " + time.Unix(int64(event.StartTime), 0).Format("15:04:05")
	return w.toEveryone(event, "clip", func(recipient, key string) error {
		return w.client.SendVideo(ctx, recipient, path, caption, key, convert)
	})
}

// toEveryone sends to each recipient. If one fails, the whole step is repeated
// later; the key stops the gateway from sending twice to the others.
func (w *WhatsApp) toEveryone(event EventStruct, step string, send func(recipient, key string) error) error {
	var errs []error
	for i, recipient := range w.recipients {
		if err := send(recipient, fmt.Sprintf("frigate-%s-%s-%d", event.ID, step, i)); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// whatsAppCaption is the alert text. WhatsApp has no link syntax and shows
// *text* in bold.
func whatsAppCaption(event EventStruct, conf *config.Config) string {
	start := time.Unix(int64(event.StartTime), 0)
	who := readable(event.Label)
	if name := firstString(event.SubLabel); name != "" {
		who += " (" + readable(name) + ")"
	}
	text := fmt.Sprintf("*%s* on *%s*\n🕒 %s, %d s\n🎯 %.0f%%",
		who, readable(event.Camera), start.Format("2006-01-02 15:04:05"), int(event.EndTime-event.StartTime), event.Data.TopScore*100)
	var zones []string
	for _, zone := range event.Zones {
		if name, ok := zone.(string); ok {
			zones = append(zones, readable(name))
		}
	}
	if len(zones) > 0 {
		text += "\n📍 " + strings.Join(zones, ", ")
	}
	return text + "\n" + eventFileURL(conf.FrigateExternalURL, event.ID, "clip.mp4")
}

// readable turns a Frigate name into text without formatting characters.
func readable(name string) string {
	return strings.TrimSpace(strings.NewReplacer("_", " ", "*", "", "~", "", "`", "").Replace(name))
}

// firstString returns the name in a sub label, which is a string or a list of
// name and score.
func firstString(subLabel any) string {
	switch v := subLabel.(type) {
	case string:
		return v
	case []any:
		if len(v) > 0 {
			name, _ := v[0].(string)
			return name
		}
	}
	return ""
}

// fitClipForWhatsApp makes a clip playable on every phone: H.264 and at most
// maxSize. It returns the file to send, or "" and a reason. convert is true
// when the gateway has to do the conversion because there is no ffmpeg here.
func fitClipForWhatsApp(ctx context.Context, path, eventID string, maxSize int64) (fitted string, convert bool, reason string) {
	info, err := os.Stat(path)
	if err != nil {
		return "", false, err.Error()
	}
	hevc, err := isHEVC(path)
	if err != nil {
		removeFile(path)
		return "", false, err.Error()
	}
	if !hevc && info.Size() <= maxSize {
		return path, false, ""
	}

	compressed, err := compressClip(ctx, path, eventID)
	if errors.Is(err, errNoFFmpeg) && info.Size() <= maxSize {
		return path, true, ""
	}
	removeFile(path)
	if err != nil {
		return "", false, err.Error()
	}
	if info, err = os.Stat(compressed); err != nil || info.Size() == 0 || info.Size() > maxSize {
		removeFile(compressed)
		return "", false, fmt.Sprintf("larger than %d MB even after compression", maxSize/1024/1024)
	}
	return compressed, false, ""
}

// isHEVC reports whether an MP4 file declares an H.265 track. The sample entry
// name is in the header, at the start or the end of the file.
func isHEVC(path string) (bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer func() { _ = f.Close() }()

	const chunk, overlap = 1 << 20, 3
	buf := make([]byte, chunk+overlap)
	kept := 0
	for {
		n, err := io.ReadFull(f, buf[kept:])
		data := buf[:kept+n]
		if bytes.Contains(data, []byte("hvc1")) || bytes.Contains(data, []byte("hev1")) {
			return true, nil
		}
		if err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
				return false, nil
			}
			return false, err
		}
		kept = copy(buf, data[len(data)-overlap:])
	}
}
