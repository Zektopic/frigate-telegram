package frigate

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/oldtyt/frigate-telegram/internal/config"
	"github.com/oldtyt/frigate-telegram/internal/log"
	"github.com/oldtyt/frigate-telegram/internal/redis"

	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"
)

// EventsStruct is the response of /api/events.
type EventsStruct []EventStruct

// EventStruct is one Frigate event.
type EventStruct struct {
	Box    interface{} `json:"box"`
	Camera string      `json:"camera"`
	Data   struct {
		Attributes []interface{} `json:"attributes"`
		Box        []float64     `json:"box"`
		Region     []float64     `json:"region"`
		Score      float64       `json:"score"`
		TopScore   float64       `json:"top_score"`
		Type       string        `json:"type"`
	} `json:"data"`
	EndTime            float64     `json:"end_time"`
	FalsePositive      interface{} `json:"false_positive"`
	HasClip            bool        `json:"has_clip"`
	HasSnapshot        bool        `json:"has_snapshot"`
	ID                 string      `json:"id"`
	Label              string      `json:"label"`
	PlusID             interface{} `json:"plus_id"`
	RetainIndefinitely bool        `json:"retain_indefinitely"`
	StartTime          float64     `json:"start_time"`
	SubLabel           interface{} `json:"sub_label"`
	Thumbnail          string      `json:"thumbnail"`
	TopScore           interface{} `json:"top_score"`
	Zones              []any       `json:"zones"`
}

// telegramMaxUploadSize is the largest file a bot can upload.
// See https://github.com/OldTyT/frigate-telegram/issues/5
const telegramMaxUploadSize = 50 * 1024 * 1024

// clipDownloadMaxSize caps how large a clip may be downloaded. Clips over
// telegramMaxUploadSize are re-encoded to fit; this bound keeps an unexpectedly
// long clip from filling /tmp.
const clipDownloadMaxSize = 512 * 1024 * 1024

// clipCompressTimeout bounds one ffmpeg re-encode of an oversized clip.
const clipCompressTimeout = 5 * time.Minute

// errNoFFmpeg means this image has no ffmpeg.
var errNoFFmpeg = errors.New("ffmpeg not found")

// ffmpegSlot is held while ffmpeg runs.
var ffmpegSlot = make(chan struct{}, 1)

// telegramMaxPhotoSize is the largest photo a bot can send.
const telegramMaxPhotoSize = 10 * 1024 * 1024

// maxEventsResponseSize caps how much of an /api/events response is read, so a
// misbehaving server can't exhaust memory.
const maxEventsResponseSize = 32 * 1024 * 1024

// telegramSendAttempts is how many times a message is sent before giving up.
const telegramSendAttempts = 3

// telegramRetryDelay is the wait before the second attempt. It doubles with
// every further attempt.
var telegramRetryDelay = 5 * time.Second

// clipRetryDelay is the wait before the first clip download retry. It doubles
// after every failed attempt, up to 2 minutes.
var clipRetryDelay = 15 * time.Second

// eventQueue holds finished events waiting to be sent. A fixed pool of
// EVENT_WORKERS workers drains it, so slow machines aren't overloaded by
// parallel clip downloads and uploads: events wait in line instead of
// losing their clip.
var eventQueue = make(chan eventJob, 100)

// photoQueue holds events whose photo is sent ahead of the video.
var photoQueue = make(chan eventJob, 100)

// eventJob is a queued event. photoMessageID is set when its photo was already
// sent and only the video is left.
type eventJob struct {
	event          EventStruct
	queueID        string
	photoMessageID int
}

// queuedEvents holds the IDs of events that are queued or being sent, so a
// slow send is never picked up a second time by a later poll.
var (
	queuedEvents   = make(map[string]struct{})
	queuedEventsMu sync.Mutex
)

// errMediaTooLarge means a file is over the Telegram upload limit.
var errMediaTooLarge = errors.New("file is larger than the Telegram upload limit")

// httpClient is a shared HTTP client with a reasonable timeout to prevent
// goroutine leaks when the Frigate server is unreachable or hangs.
// Clips and previews use downloadMedia instead, which has a longer timeout.
var httpClient = &http.Client{
	Timeout: 60 * time.Second,
}

// errorThrottle tracks the last time each error type was sent to Telegram
// to avoid flooding the chat with repeated error messages.
var (
	lastErrorSend   time.Time
	lastWarnSend    time.Time
	errorThrottleMu sync.Mutex
)

const errorThrottleInterval = 15 * time.Minute

// throttleErrorSend returns true if the error should be sent (enough time has passed).
func throttleErrorSend() bool {
	errorThrottleMu.Lock()
	defer errorThrottleMu.Unlock()
	if time.Since(lastErrorSend) < errorThrottleInterval {
		return false
	}
	lastErrorSend = time.Now()
	return true
}

// throttleWarnSend returns true if the warning should be sent (enough time has passed).
func throttleWarnSend() bool {
	errorThrottleMu.Lock()
	defer errorThrottleMu.Unlock()
	if time.Since(lastWarnSend) < errorThrottleInterval {
		return false
	}
	lastWarnSend = time.Now()
	return true
}

// NormalizeTagText keeps only the ASCII letters and digits of text, so it can
// be used as a Telegram hashtag. It runs several times per event, so it works
// on bytes: every byte of a multi-byte UTF-8 rune is >= 0x80 and is dropped.
func NormalizeTagText(text string) string {
	var b strings.Builder
	b.Grow(len(text))
	for i := 0; i < len(text); i++ {
		c := text[i]
		if ('0' <= c && c <= '9') || ('A' <= c && c <= 'Z') || ('a' <= c && c <= 'z') {
			b.WriteByte(c)
		}
	}
	return b.String()
}

func GetTagList(subLabel interface{}) []string {
	var my_tags []string
	switch v := subLabel.(type) {
	case string:
		if v != "" {
			my_tags = append(my_tags, NormalizeTagText(v))
		}
	case []interface{}:
		for _, item := range v {
			switch itemVal := item.(type) {
			case string:
				my_tags = append(my_tags, NormalizeTagText(itemVal))
			case float64:
				// Maybe: my_tags = append(my_tags, fmt.Sprintf("%.2f%%", itemVal*100))
			}
		}
	case nil:
	default:
		log.Warn.Printf("Unexpected sub_label type: %T", v)
	}
	return my_tags
}

func ErrorSend(TextError string, bot *tgbotapi.BotAPI, EventID string) {
	log.Error.Println(TextError + "\nEventID: " + EventID)
	// Throttle Telegram error notifications to avoid flooding the chat
	if bot == nil || !throttleErrorSend() {
		return
	}
	conf := config.New()
	_, err := bot.Send(tgbotapi.NewMessage(conf.TelegramChatID, TextError+"\nEventID: "+EventID))
	if err != nil {
		log.Error.Println(err.Error())
	}
}

func WarnSend(TextError string, bot *tgbotapi.BotAPI, EventID string) {
	log.Warn.Println(TextError + "\nEventID: " + EventID)
	// Throttle Telegram warning notifications to avoid flooding the chat
	if bot == nil || !throttleWarnSend() {
		return
	}
	conf := config.New()
	_, err := bot.Send(tgbotapi.NewMessage(conf.TelegramChatID, TextError+"\nEventID: "+EventID))
	if err != nil {
		log.Error.Println(err.Error())
	}
}

// SaveThumbnail writes the base64 thumbnail from the event data to a new file
// in /tmp and returns its path, or "" on failure.
func SaveThumbnail(EventID string, Thumbnail string, bot *tgbotapi.BotAPI) string {
	log.Debug.Printf("Processing thumbnail for event ID: %s", EventID)

	// Verify that we have a non-empty thumbnail string
	if Thumbnail == "" {
		ErrorSend("Empty thumbnail string received", bot, EventID)
		return ""
	}

	// Decode string Thumbnail base64
	dec, err := base64.StdEncoding.DecodeString(Thumbnail)
	if err != nil {
		ErrorSend("Error when base64 string decode: "+err.Error(), bot, EventID)
		return ""
	}
	if len(dec) == 0 {
		ErrorSend("Decoded thumbnail is empty", bot, EventID)
		return ""
	}

	// A unique file, like downloadMedia: the event ID comes from Frigate's API
	// and isn't used as a path, and os.CreateTemp rejects IDs containing "/".
	f, err := os.CreateTemp("/tmp", EventID+"-*.jpg")
	if err != nil {
		ErrorSend("Error when create file: "+err.Error(), bot, EventID)
		return ""
	}
	_, err = f.Write(dec)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		removeFile(f.Name())
		ErrorSend("Error when write file: "+err.Error(), bot, EventID)
		return ""
	}

	log.Debug.Printf("Saved %d byte thumbnail to %s", len(dec), f.Name())
	return f.Name()
}

// DownloadThumbnail downloads the event thumbnail to a new file in /tmp and
// returns its path, or "" on failure.
func DownloadThumbnail(ctx context.Context, EventID string, bot *tgbotapi.BotAPI) string {
	// Get config
	conf := config.New()

	ThumbnailURL := eventFileURL(conf.FrigateURL, EventID, "thumbnail.jpg")
	log.Debug.Println("Downloading thumbnail from URL: " + ThumbnailURL)

	filename, err := downloadMedia(ctx, conf, ThumbnailURL, EventID+"-*.jpg", telegramMaxPhotoSize)
	if err != nil {
		if ctx.Err() == nil {
			ErrorSend("Error thumbnail download: "+err.Error(), bot, EventID)
		}
		return ""
	}
	return filename
}

// eventFileURL returns the Frigate API URL of one of an event's files. The
// event ID comes from Frigate's API response, so it's escaped, not trusted.
func eventFileURL(baseURL string, EventID string, file string) string {
	return baseURL + "/api/events/" + url.PathEscape(EventID) + "/" + file
}

// GetEvents fetches the latest events from Frigate. It returns no events on
// error, or when ctx is cancelled.
func GetEvents(ctx context.Context, FrigateURL string, bot *tgbotapi.BotAPI, SetBefore bool) EventsStruct {
	conf := config.New()

	// Thumbnails are base64 images that make up most of the response, and
	// they're polled every few seconds. Only events that are sent need one, and
	// saveEventThumbnail downloads it then.
	FrigateURL = FrigateURL + "?limit=" + strconv.Itoa(conf.FrigateEventLimit) + "&include_thumbnails=0"

	if SetBefore && conf.EventBeforeSeconds > 0 {
		timestamp := time.Now().UTC().Unix()
		timestamp = timestamp - int64(conf.EventBeforeSeconds)
		FrigateURL = FrigateURL + "&before=" + strconv.FormatInt(timestamp, 10)
	}

	log.Debug.Println("Getting events from Frigate via URL: " + FrigateURL)

	// Request to Frigate
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, FrigateURL, nil)
	if err != nil {
		ErrorSend("Error get events from Frigate, error: "+err.Error(), bot, "ALL")
		return EventsStruct{}
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		if ctx.Err() == nil {
			ErrorSend("Error get events from Frigate, error: "+err.Error(), bot, "ALL")
		}
		return EventsStruct{}
	}
	defer func() {
		if err := resp.Body.Close(); err != nil {
			log.Error.Println("Error closing response body: " + err.Error())
		}
	}()

	// Check response status code
	if resp.StatusCode != 200 {
		WarnSend("Response status != 200, when getting events from Frigate.", bot, "ALL")
		return EventsStruct{}
	}

	// Read data from response
	byteValue, err := io.ReadAll(io.LimitReader(resp.Body, maxEventsResponseSize+1))
	if err != nil {
		if ctx.Err() == nil {
			ErrorSend("Can't read JSON: "+err.Error(), bot, "ALL")
		}
		return EventsStruct{}
	}
	if len(byteValue) > maxEventsResponseSize {
		ErrorSend(fmt.Sprintf("Events response from Frigate is larger than %d MB, ignoring it.", maxEventsResponseSize/1024/1024), bot, "ALL")
		return EventsStruct{}
	}

	// Parse data from JSON to a local struct (not package-level to avoid data race)
	var events EventsStruct
	if err := json.Unmarshal(byteValue, &events); err != nil {
		ErrorSend("Error unmarshal json: "+err.Error(), bot, "ALL")
		if e, ok := err.(*json.SyntaxError); ok {
			log.Info.Println("syntax error at byte offset " + strconv.Itoa(int(e.Offset)))
		}
		log.Info.Println("Exit.")
		return EventsStruct{}
	}

	// Return events
	return events
}

// SaveClip downloads the event clip to /tmp and makes it fit Telegram's upload
// limit. On failure it returns "" and a short reason to show in the caption.
func SaveClip(ctx context.Context, EventID string) (string, string) {
	path, reason := DownloadClip(ctx, EventID)
	if path == "" {
		return "", reason
	}
	return fitClipToUploadLimit(ctx, path, EventID)
}

// DownloadClip downloads the event clip to /tmp. Frigate builds clips from
// recording segments on request, which is slow on weaker hardware and fails
// until the segments are saved, so failed or empty downloads are retried with
// backoff for up to CLIP_RETRY_TIMEOUT seconds. On failure it returns "" and a
// short reason.
func DownloadClip(ctx context.Context, EventID string) (string, string) {
	// Get config
	conf := config.New()

	// Generate clip URL
	ClipURL := eventFileURL(conf.FrigateURL, EventID, "clip.mp4")

	deadline := time.Now().Add(time.Duration(conf.ClipRetryTimeout) * time.Second)
	delay := clipRetryDelay
	for attempt := 1; ; attempt++ {
		log.Debug.Printf("Downloading clip from URL: %s (attempt %d)", ClipURL, attempt)
		filename, err := downloadMedia(ctx, conf, ClipURL, EventID+"-*.mp4", clipDownloadMaxSize)
		if err == nil {
			return filename, ""
		}
		if errors.Is(err, errMediaTooLarge) {
			return "", "larger than the 512 MB download limit"
		}
		if ctx.Err() != nil {
			return "", "shutting down"
		}
		log.Warn.Printf("Clip download for event %s failed (attempt %d): %s", EventID, attempt, err.Error())

		if time.Now().Add(delay).After(deadline) {
			return "", fmt.Sprintf("not available from Frigate after %d attempts", attempt)
		}
		if !sleepContext(ctx, delay) {
			return "", "shutting down"
		}
		delay = min(delay*2, 2*time.Minute)
	}
}

// fitClipToUploadLimit returns path unchanged when the clip fits the Telegram
// upload limit. Otherwise it re-encodes the clip with ffmpeg and returns the
// smaller file, or "" and a reason for the caption when that isn't possible.
// The original download is removed whenever it isn't the file returned.
func fitClipToUploadLimit(ctx context.Context, path string, eventID string) (string, string) {
	info, err := os.Stat(path)
	if err != nil {
		removeFile(path)
		return "", "download could not be read: " + err.Error()
	}
	if info.Size() <= telegramMaxUploadSize {
		return path, ""
	}
	defer removeFile(path)

	log.Info.Printf("Event %s clip is %.1f MB, over the Telegram limit; compressing with ffmpeg",
		eventID, float64(info.Size())/(1024*1024))
	compressed, err := compressClip(ctx, path, eventID)
	if err != nil {
		log.Warn.Printf("Event %s clip compression failed: %s", eventID, err.Error())
		return "", "larger than the 50 MB Telegram limit (compression failed)"
	}
	compressedInfo, err := os.Stat(compressed)
	if err != nil || compressedInfo.Size() == 0 || compressedInfo.Size() > telegramMaxUploadSize {
		removeFile(compressed)
		return "", "larger than the 50 MB Telegram limit even after compression"
	}

	log.Info.Printf("Event %s clip compressed from %.1f MB to %.1f MB", eventID,
		float64(info.Size())/(1024*1024), float64(compressedInfo.Size())/(1024*1024))
	return compressed, ""
}

// compressClip re-encodes a clip to at most 720p H.264 (CRF 28) with AAC audio
// into a new file in /tmp and returns its path. It needs ffmpeg in PATH.
func compressClip(ctx context.Context, inputPath string, eventID string) (string, error) {
	ffmpegPath, err := exec.LookPath("ffmpeg")
	if err != nil {
		return "", fmt.Errorf("%w: %w", errNoFFmpeg, err)
	}

	// Frigate usually runs on the same machine and needs the CPU more than a
	// clip does, so only one re-encode runs at a time.
	select {
	case ffmpegSlot <- struct{}{}:
		defer func() { <-ffmpegSlot }()
	case <-ctx.Done():
		return "", ctx.Err()
	}
	threads := strconv.Itoa(config.New().FFmpegThreads)

	out, err := os.CreateTemp("/tmp", eventID+"-*_compressed.mp4")
	if err != nil {
		return "", err
	}
	outputPath := out.Name()
	if err := out.Close(); err != nil {
		removeFile(outputPath)
		return "", err
	}

	ctx, cancel := context.WithTimeout(ctx, clipCompressTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, ffmpegPath,
		"-y", "-loglevel", "error",
		"-threads", threads,
		"-i", inputPath,
		"-filter_threads", threads,
		"-vf", "scale=-2:min(720\\,ih)",
		"-c:v", "libx264", "-preset", "veryfast", "-crf", "28", "-pix_fmt", "yuv420p", "-threads", threads,
		"-c:a", "aac", "-b:a", "96k",
		"-movflags", "+faststart",
		outputPath,
	)
	if output, err := cmd.CombinedOutput(); err != nil {
		removeFile(outputPath)
		return "", fmt.Errorf("%w: %s", err, strings.TrimSpace(string(output)))
	}
	return outputPath, nil
}

// SavePreview downloads the event preview to /tmp. Previews are optional, so
// failures are only logged and "" is returned.
func SavePreview(ctx context.Context, EventID string) string {
	// Get config
	conf := config.New()

	// Generate preview URL
	PreviewURL := eventFileURL(conf.FrigateURL, EventID, "preview.mp4")
	log.Debug.Println("Downloading preview from URL: " + PreviewURL)

	filename, err := downloadMedia(ctx, conf, PreviewURL, EventID+"-*_preview.mp4", telegramMaxUploadSize)
	if err != nil {
		// Preview might not be available in older Frigate versions or if not generated yet
		log.Debug.Printf("Preview not available, skipping: %s", err.Error())
		return ""
	}
	return filename
}

// downloadMedia downloads url into a new file in /tmp named after pattern
// (see os.CreateTemp) and returns its path. A unique file per download means
// two sends can never overwrite or delete each other's files. Downloads that
// fail, are empty, or are larger than maxSize leave no file behind.
func downloadMedia(ctx context.Context, conf *config.Config, url string, pattern string, maxSize int64) (string, error) {
	// Frigate streams clips while ffmpeg assembles them, so the whole transfer
	// can take minutes on slow hardware; the 60s API timeout is too short.
	client := &http.Client{Timeout: time.Duration(conf.MediaDownloadTimeout) * time.Second}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer func() {
		if err := resp.Body.Close(); err != nil {
			log.Error.Println("Error closing response body: " + err.Error())
		}
	}()

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("bad status: %s", resp.Status)
	}
	if resp.ContentLength > maxSize {
		return "", errMediaTooLarge
	}

	f, err := os.CreateTemp("/tmp", pattern)
	if err != nil {
		return "", err
	}

	// Read one byte past maxSize to detect oversized streams without
	// buffering all of them to disk.
	bytesWritten, err := io.Copy(f, io.LimitReader(resp.Body, maxSize+1))
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err == nil && bytesWritten == 0 {
		err = errors.New("empty response")
	}
	if err == nil && bytesWritten > maxSize {
		err = errMediaTooLarge
	}
	if err != nil {
		removeFile(f.Name())
		return "", err
	}

	log.Debug.Printf("Downloaded %d bytes to %s", bytesWritten, f.Name())
	return f.Name(), nil
}

// sleepContext waits for d and returns true, or returns false early if ctx is
// cancelled.
func sleepContext(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func removeFile(path string) {
	if err := os.Remove(path); err != nil {
		log.Debug.Println("Error removing file: " + err.Error())
	}
}

// eventCaption is the message text for an event.
func eventCaption(FrigateEvent EventStruct, conf *config.Config) string {
	// Prepare text message
	text := ""
	t_start := time.Unix(int64(FrigateEvent.StartTime), 0)
	if conf.ShortEventMessageFormat {
		// Short message format
		text += fmt.Sprintf("#%s detected on #%s at %s",
			NormalizeTagText(FrigateEvent.Label),
			NormalizeTagText(FrigateEvent.Camera),
			t_start)

	} else {
		// Normal message format
		text += "*Event*\n"
		text += "┣*Camera*\n┗ #" + NormalizeTagText(FrigateEvent.Camera) + "\n"
		text += "┣*Label*\n┗ #" + NormalizeTagText(FrigateEvent.Label) + "\n"
		SubLabels := GetTagList(FrigateEvent.SubLabel)
		if len(SubLabels) > 0 {
			if FrigateEvent.SubLabel != nil {
				text += "┣*SubLabel*\n┗ #" + strings.Join(SubLabels, ", #") + "\n"
			}
		}
		text += fmt.Sprintf("┣*Start time*\n┗ `%s", t_start) + "`\n"
		if FrigateEvent.EndTime == 0 {
			text += "┣*End time*\n┗ `In progress`" + "\n"
		} else {
			t_end := time.Unix(int64(FrigateEvent.EndTime), 0)
			text += fmt.Sprintf("┣*End time*\n┗ `%s", t_end) + "`\n"
		}
		text += fmt.Sprintf("┣*Top score*\n┗ `%f", (FrigateEvent.Data.TopScore*100)) + "%`\n"
		text += "┣*Event id*\n┗ `" + FrigateEvent.ID + "`\n"
		text += "┣*Zones*\n┗ #" + strings.Join(GetTagList(FrigateEvent.Zones), ", #") + "\n"
		text += "*URLs*\n"
		text += "┣[Events](" + conf.FrigateExternalURL + "/events?cameras=" + FrigateEvent.Camera + "&labels=" + FrigateEvent.Label + "&zones=" + strings.Join(GetTagList(FrigateEvent.Zones), ",") + ")\n"
		text += "┣[General](" + conf.FrigateExternalURL + ")\n"
		text += "┗[Source clip](" + eventFileURL(conf.FrigateExternalURL, FrigateEvent.ID, "clip.mp4") + ")\n"
	}
	return text
}

// photoGoesFirst reports whether the photo is sent on its own as soon as the
// event ends, with the video following as a reply.
func photoGoesFirst(event EventStruct, conf *config.Config) bool {
	return conf.SendPhotoFirst && conf.IncludeThumbnailEvent && conf.IncludeClipEvent && event.HasClip
}

// SendEventPhoto sends the photo and caption of an event. The video is sent by
// SendMessageEvent once Frigate has it.
func SendEventPhoto(ctx context.Context, FrigateEvent EventStruct, bot *tgbotapi.BotAPI) {
	conf := config.New()
	photo := saveEventThumbnail(ctx, FrigateEvent, bot)
	if photo != "" {
		defer removeFile(photo)
	}

	messageID, err := sendEventMessage(ctx, bot, conf, eventMessage{text: eventCaption(FrigateEvent, conf), thumbnail: photo})
	if err != nil {
		sendFailed(ctx, FrigateEvent.ID, err, bot, conf)
		return
	}
	clearFailures(FrigateEvent.ID)
	redis.AddPhotoSent(FrigateEvent.ID, messageID, time.Duration(conf.RedisTTL)*time.Second)
}

// SendMessageEvent sends an event with all its media. When its photo was
// already sent, photoMessageID is that message, and only the video is sent, as
// a silent reply to it.
func SendMessageEvent(ctx context.Context, FrigateEvent EventStruct, bot *tgbotapi.BotAPI, photoMessageID int) {
	conf := config.New()
	message := eventMessage{replyTo: photoMessageID}
	if photoMessageID == 0 {
		message.text = eventCaption(FrigateEvent, conf)
		if conf.IncludeThumbnailEvent {
			message.thumbnail = saveEventThumbnail(ctx, FrigateEvent, bot)
			if message.thumbnail != "" {
				defer removeFile(message.thumbnail)
			}
		}
	} else {
		message.text = fmt.Sprintf("🎬 #%s #%s", NormalizeTagText(FrigateEvent.Camera), NormalizeTagText(FrigateEvent.Label))
	}

	clipNote := ""
	if conf.IncludeClipEvent && FrigateEvent.HasClip {
		FilePathClip, reason := SaveClip(ctx, FrigateEvent.ID)
		if ctx.Err() != nil {
			// Shutting down: leave the event unmarked so it's sent after restart.
			return
		}
		if FilePathClip != "" {
			defer removeFile(FilePathClip)
			message.videos = append(message.videos, FilePathClip)
		} else {
			log.Warn.Printf("Sending event %s without clip: %s", FrigateEvent.ID, reason)
			clipNote = "\n⚠️ Clip not attached: " + reason
		}
	}

	if conf.IncludePreviewEvent {
		if FilePathPreview := SavePreview(ctx, FrigateEvent.ID); FilePathPreview != "" {
			defer removeFile(FilePathPreview)
			message.videos = append(message.videos, FilePathPreview)
		}
	}

	log.Debug.Printf("Sending event %s with %d video(s)", FrigateEvent.ID, len(message.videos))
	caption := message.text
	message.text = caption + clipNote
	_, err := sendEventMessage(ctx, bot, conf, message)
	if err != nil && len(message.videos) > 0 && ctx.Err() == nil {
		// Still deliver the event if Telegram keeps rejecting the video upload.
		log.Warn.Printf("Retrying event %s without video: %s", FrigateEvent.ID, err.Error())
		if clipNote == "" {
			clipNote = "\n⚠️ Video not attached: upload to Telegram failed"
		}
		message.text = caption + clipNote
		message.videos = nil
		_, err = sendEventMessage(ctx, bot, conf, message)
	}
	if err != nil {
		sendFailed(ctx, FrigateEvent.ID, err, bot, conf)
		return
	}
	clearFailures(FrigateEvent.ID)
	redis.AddNewEvent(FrigateEvent.ID, redis.StateFinished, time.Duration(conf.RedisTTL)*time.Second)
}

// sendFailed decides what happens to an event that couldn't be sent. It is
// only marked as finished when Telegram will never accept it. Otherwise it is
// sent again by a later poll, so an outage delays alerts instead of losing
// them.
func sendFailed(ctx context.Context, eventID string, err error, bot *tgbotapi.BotAPI, conf *config.Config) {
	if ctx.Err() != nil {
		// Shutting down: leave the event unmarked so it's sent after restart.
		return
	}
	if isRejected(err) {
		redis.AddNewEvent(eventID, redis.StateFinished, time.Duration(conf.RedisTTL)*time.Second)
		clearFailures(eventID)
	} else {
		log.Warn.Printf("Event %s will be sent again in %s", eventID, recordFailure(eventID))
	}
	ErrorSend("Error sending event to Telegram: "+err.Error(), bot, eventID)
}

// saveEventThumbnail saves the event thumbnail to /tmp, from the base64 data
// in the event if possible, otherwise by downloading it. Returns "" on failure.
// Both ways only return files that were fully written and aren't empty.
func saveEventThumbnail(ctx context.Context, FrigateEvent EventStruct, bot *tgbotapi.BotAPI) string {
	if FrigateEvent.Thumbnail != "" {
		log.Debug.Println("Using base64 thumbnail from event data")
		if FilePathThumbnail := SaveThumbnail(FrigateEvent.ID, FrigateEvent.Thumbnail, bot); FilePathThumbnail != "" {
			return FilePathThumbnail
		}
		log.Debug.Println("Base64 thumbnail failed, trying direct download")
	} else {
		log.Debug.Println("No thumbnail in event data, downloading directly")
	}
	return DownloadThumbnail(ctx, FrigateEvent.ID, bot)
}

// eventMessage is one Telegram message about an event.
type eventMessage struct {
	text      string
	thumbnail string   // path of the photo, or ""
	videos    []string // paths of the videos
	replyTo   int      // message to reply to, or 0
}

// sendEventMessage sends the thumbnail and videos as one media group with the
// caption on the first item, a lone thumbnail as a photo, or a text message if
// there is no media. It returns the ID of the (first) message.
func sendEventMessage(ctx context.Context, bot *tgbotapi.BotAPI, conf *config.Config, message eventMessage) (int, error) {
	messageID, err := trySendEventMessage(ctx, bot, conf, message)
	if err != nil && message.replyTo != 0 && isRejected(err) && ctx.Err() == nil {
		// The photo message may have been deleted from the chat.
		log.Warn.Println("Sending again without replying to the photo: " + err.Error())
		message.replyTo = 0
		messageID, err = trySendEventMessage(ctx, bot, conf, message)
	}
	return messageID, err
}

func trySendEventMessage(ctx context.Context, bot *tgbotapi.BotAPI, conf *config.Config, message eventMessage) (int, error) {
	// A reply belongs to an alert that already made a sound.
	silent := message.replyTo != 0 || redis.GetStateMuteEvent()

	if len(message.videos) == 0 {
		var msg tgbotapi.Chattable
		if message.thumbnail != "" {
			photo := tgbotapi.NewPhoto(conf.TelegramChatID, tgbotapi.FilePath(message.thumbnail))
			photo.Caption = message.text
			photo.ParseMode = tgbotapi.ModeMarkdown
			photo.DisableNotification = silent
			photo.ReplyToMessageID = message.replyTo
			msg = photo
		} else {
			text := tgbotapi.NewMessage(conf.TelegramChatID, message.text)
			text.ParseMode = tgbotapi.ModeMarkdown
			text.DisableNotification = silent
			text.ReplyToMessageID = message.replyTo
			msg = text
		}
		messageID := 0
		err := sendWithRetry(ctx, func() error {
			sent, err := bot.Send(msg)
			messageID = sent.MessageID
			return err
		})
		return messageID, err
	}

	var medias []interface{}
	if message.thumbnail != "" {
		photo := tgbotapi.NewInputMediaPhoto(tgbotapi.FilePath(message.thumbnail))
		photo.Caption = message.text
		photo.ParseMode = tgbotapi.ModeMarkdown
		medias = append(medias, photo)
	}
	for _, path := range message.videos {
		video := tgbotapi.NewInputMediaVideo(tgbotapi.FilePath(path))
		if len(medias) == 0 {
			video.Caption = message.text
			video.ParseMode = tgbotapi.ModeMarkdown
		}
		medias = append(medias, video)
	}
	group := tgbotapi.MediaGroupConfig{
		ChatID:              conf.TelegramChatID,
		Media:               medias,
		DisableNotification: silent,
		ReplyToMessageID:    message.replyTo,
	}
	messageID := 0
	err := sendWithRetry(ctx, func() error {
		sent, err := bot.SendMediaGroup(group)
		if len(sent) > 0 {
			messageID = sent[0].MessageID
		}
		return err
	})
	return messageID, err
}

// isRejected reports whether Telegram refused a message for good, so sending
// the same thing again can't work. Errors of file uploads have no code, only
// Telegram's description.
func isRejected(err error) bool {
	var tgErr *tgbotapi.Error
	if !errors.As(err, &tgErr) {
		return false
	}
	return tgErr.Code == http.StatusBadRequest || tgErr.Code == http.StatusRequestEntityTooLarge ||
		strings.HasPrefix(tgErr.Message, "Bad Request") || strings.HasPrefix(tgErr.Message, "Request Entity Too Large")
}

// sendWithRetry calls send until it succeeds or telegramSendAttempts is
// reached, backing off between attempts and honouring Telegram flood control.
func sendWithRetry(ctx context.Context, send func() error) error {
	delay := telegramRetryDelay
	for attempt := 1; ; attempt++ {
		err := send()
		if err == nil {
			return nil
		}
		log.Warn.Printf("Telegram send failed (attempt %d/%d): %s", attempt, telegramSendAttempts, err.Error())
		if attempt >= telegramSendAttempts || isRejected(err) {
			return err
		}

		wait := delay
		var tgErr *tgbotapi.Error
		if errors.As(err, &tgErr) && tgErr.RetryAfter > 0 {
			wait = time.Duration(tgErr.RetryAfter) * time.Second
		}
		if !sleepContext(ctx, wait) {
			return err
		}
		delay *= 2
	}
}

func StringsContains(MyStr string, MySlice []string) bool {
	for _, v := range MySlice {
		if v == MyStr {
			return true
		}
	}
	return false
}

func ParseEvents(FrigateEvents EventsStruct, bot *tgbotapi.BotAPI, WatchDog bool) {
	conf := config.New()
	filter := newEventFilter(conf)
	RedisKeyPrefix := ""
	if WatchDog {
		RedisKeyPrefix = "WatchDog_"
	}

	// Frigate returns the newest event first; go through them backwards so
	// alerts arrive in the order things happened.
	for i := len(FrigateEvents) - 1; i >= 0; i-- {
		event := FrigateEvents[i]
		if !filter.allows(event) {
			continue
		}
		if endedBeforeLookback(event, conf) {
			log.Debug.Println("Skipping event from before the startup lookback: " + event.ID)
			continue
		}
		if WatchDog {
			if redis.CheckEvent(RedisKeyPrefix + event.ID) {
				SendTextEvent(event, bot)
			}
			continue
		}
		queueNextStep(event, conf)
	}
}

// queueNextStep queues what still has to be sent for an event, if anything can
// be sent now.
func queueNextStep(event EventStruct, conf *config.Config) {
	if event.EndTime == 0 {
		log.Debug.Println("Event not finished yet, will send it later: " + event.ID)
		return
	}
	if isEventQueued(event.ID) || waitsAfterFailure(event.ID) {
		return
	}
	state, ok := redis.GetEventState(event.ID)
	if !ok || state.Done {
		return
	}
	if state.PhotoMessageID == 0 && photoGoesFirst(event, conf) {
		enqueue(photoQueue, eventJob{event: event})
		return
	}
	if !eventReadyToSend(event, conf) {
		log.Debug.Println("Clip not ready yet, will send it later: " + event.ID)
		return
	}
	enqueue(eventQueue, eventJob{event: event, photoMessageID: state.PhotoMessageID})
}

// eventReadyToSend reports whether an event can be sent with all its media.
// Events are only sent once they have ended and, if a clip will be attached,
// TIME_WAIT_SAVE seconds after the end so Frigate can save the recording.
// Events that aren't ready are picked up again by a later poll.
func eventReadyToSend(event EventStruct, conf *config.Config) bool {
	if event.EndTime == 0 {
		return false
	}
	if !conf.IncludeClipEvent || !event.HasClip {
		return true
	}
	endTime := time.Unix(int64(event.EndTime), 0)
	return time.Since(endTime) >= time.Duration(conf.TimeWaitSave)*time.Second
}

func isEventQueued(EventID string) bool {
	queuedEventsMu.Lock()
	defer queuedEventsMu.Unlock()
	_, ok := queuedEvents[EventID]
	return ok
}

// enqueue hands an event to the workers of a queue. If the queue is full the
// event is left out and picked up again by a later poll.
func enqueue(queue chan eventJob, job eventJob) {
	enqueueAs(queue, job.event.ID, job)
}

// enqueueAs is enqueue with an explicit ID to track the event under.
func enqueueAs(queue chan eventJob, id string, job eventJob) {
	job.queueID = id
	queuedEventsMu.Lock()
	defer queuedEventsMu.Unlock()
	select {
	case queue <- job:
		queuedEvents[id] = struct{}{}
		log.Debug.Printf("Queued event %s (%d waiting)", id, len(queue))
	default:
		log.Warn.Printf("Event queue is full, event %s will be retried on the next poll", id)
	}
}

// StartEventWorkers starts n workers that send complete events and videos, and
// one that sends photos, so a photo never waits for a clip to download. A
// small n keeps the load on Frigate and the machine low: with the default of 1,
// events are sent one after another.
func StartEventWorkers(ctx context.Context, bot *tgbotapi.BotAPI, n int) {
	for i := 0; i < n; i++ {
		go runWorker(ctx, eventQueue, func(job eventJob) {
			SendMessageEvent(ctx, job.event, bot, job.photoMessageID)
		})
	}
	go runWorker(ctx, photoQueue, func(job eventJob) {
		SendEventPhoto(ctx, job.event, bot)
	})
}

func runWorker(ctx context.Context, queue chan eventJob, send func(eventJob)) {
	for {
		select {
		case <-ctx.Done():
			return
		case job := <-queue:
			send(job)
			queuedEventsMu.Lock()
			delete(queuedEvents, job.queueID)
			queuedEventsMu.Unlock()
		}
	}
}

func SendTextEvent(FrigateEvent EventStruct, bot *tgbotapi.BotAPI) {
	conf := config.New()
	text := "*New event*\n"
	text += "┣*Camera*\n┗ `" + FrigateEvent.Camera + "`\n"
	text += "┣*Label*\n┗ `" + FrigateEvent.Label + "`\n"
	t_start := time.Unix(int64(FrigateEvent.StartTime), 0)
	text += fmt.Sprintf("┣*Start time*\n┗ `%s", t_start) + "`\n"
	text += fmt.Sprintf("┣*Top score*\n┗ `%f", (FrigateEvent.Data.TopScore*100)) + "%`\n"
	text += "┣*Event id*\n┗ `" + FrigateEvent.ID + "`\n"
	text += "┣*Zones*\n┗ `" + strings.Join(GetTagList(FrigateEvent.Zones), ", ") + "`\n"
	text += "┣*Event URL*\n┗ " + conf.FrigateExternalURL + "/events?cameras=" + FrigateEvent.Camera + "&labels=" + FrigateEvent.Label + "&zones=" + strings.Join(GetTagList(FrigateEvent.Zones), ",")
	msg := tgbotapi.NewMessage(conf.TelegramChatID, text)
	msg.ParseMode = tgbotapi.ModeMarkdown
	msg.DisableNotification = redis.GetStateMuteEvent()
	_, err := bot.Send(msg)
	if err != nil {
		log.Error.Println(err.Error())
	}
	redis.AddNewEvent("WatchDog_"+FrigateEvent.ID, "Finished", time.Duration(conf.RedisTTL)*time.Second)
}

func NotifyEvents(bot *tgbotapi.BotAPI, FrigateEventsURL string, ctx context.Context) {
	conf := config.New()
	for {
		FrigateEvents := GetEvents(ctx, FrigateEventsURL, bot, false)
		ParseEvents(FrigateEvents, bot, true)
		if !sleepContext(ctx, time.Duration(conf.WatchDogSleepTime)*time.Second) {
			log.Info.Println("NotifyEvents: shutting down watchdog loop.")
			return
		}
	}
}
