package frigate

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/oldtyt/frigate-telegram/internal/config"
	"github.com/oldtyt/frigate-telegram/internal/log"
	"github.com/oldtyt/frigate-telegram/internal/redis"

	"github.com/alicebob/miniredis/v2"
	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"
	goredis "github.com/redis/go-redis/v9"
)

func TestMain(m *testing.M) {
	log.LogFunc()
	os.Exit(m.Run())
}

func TestEventReadyToSend(t *testing.T) {
	t.Setenv("TIME_WAIT_SAVE", "30")
	conf := config.New()
	now := float64(time.Now().Unix())

	tests := []struct {
		name  string
		event EventStruct
		want  bool
	}{
		{"in progress", EventStruct{HasClip: true, EndTime: 0}, false},
		{"just ended with clip", EventStruct{HasClip: true, EndTime: now - 5}, false},
		{"ended long enough ago", EventStruct{HasClip: true, EndTime: now - 60}, true},
		{"just ended without clip", EventStruct{HasClip: false, EndTime: now - 5}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := eventReadyToSend(tt.event, conf); got != tt.want {
				t.Errorf("eventReadyToSend() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestDownloadMedia(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ok":
			// Streamed without Content-Length, like Frigate's clip.mp4.
			for i := 0; i < 3; i++ {
				_, _ = w.Write([]byte("0123456789"))
				w.(http.Flusher).Flush()
			}
		case "/empty":
		case "/missing":
			http.Error(w, "No recordings found", http.StatusBadRequest)
		}
	}))
	defer server.Close()
	conf := config.New()
	prefix := fmt.Sprintf("/tmp/frigate-telegram-test-%d-", time.Now().UnixNano())
	pattern := strings.TrimPrefix(prefix, "/tmp/") + "*.mp4"

	path, err := downloadMedia(context.Background(), conf, server.URL+"/ok", pattern, 1000)
	if err != nil {
		t.Fatalf("download failed: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil || len(data) != 30 {
		t.Errorf("got %d bytes (err %v), want 30", len(data), err)
	}
	removeFile(path)

	if _, err := downloadMedia(context.Background(), conf, server.URL+"/ok", pattern, 29); !errors.Is(err, errMediaTooLarge) {
		t.Errorf("oversized stream: got %v, want errMediaTooLarge", err)
	}
	if _, err := downloadMedia(context.Background(), conf, server.URL+"/empty", pattern, 1000); err == nil {
		t.Error("empty response: expected an error")
	}
	if _, err := downloadMedia(context.Background(), conf, server.URL+"/missing", pattern, 1000); err == nil {
		t.Error("bad status: expected an error")
	}

	if leftovers, _ := filepath.Glob(prefix + "*"); len(leftovers) != 0 {
		t.Errorf("failed downloads left files behind: %v", leftovers)
	}
}

// fakeTelegram records what is sent. The first failFirst sends are rejected
// with flood control. fail, if set, can answer a send with an error.
type fakeTelegram struct {
	mu        sync.Mutex
	failFirst int
	fail      func(message sentMessage) (response string)
	calls     int
	sent      []sentMessage
}

type sentMessage struct {
	method  string
	text    string
	types   []string // photo, video
	replyTo string
	silent  bool
}

func (f *fakeTelegram) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	method := path.Base(r.URL.Path)
	if method == "getMe" {
		_, _ = fmt.Fprint(w, `{"ok":true,"result":{"id":1,"is_bot":true,"first_name":"bot","username":"bot"}}`)
		return
	}
	if err := r.ParseMultipartForm(10 << 20); err != nil && !errors.Is(err, http.ErrNotMultipart) {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	message := sentMessage{
		method:  method,
		text:    r.FormValue("caption") + r.FormValue("text"),
		replyTo: r.FormValue("reply_to_message_id"),
		silent:  r.FormValue("disable_notification") == "true",
	}
	if method == "sendPhoto" {
		message.types = []string{"photo"}
	}
	var media []map[string]any
	_ = json.Unmarshal([]byte(r.FormValue("media")), &media)
	for _, item := range media {
		message.types = append(message.types, item["type"].(string))
		if caption, ok := item["caption"].(string); ok {
			message.text = caption
		}
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if f.calls <= f.failFirst {
		_, _ = fmt.Fprint(w, `{"ok":false,"error_code":429,"description":"Too Many Requests: retry after 1","parameters":{"retry_after":1}}`)
		return
	}
	if f.fail != nil {
		if response := f.fail(message); response != "" {
			_, _ = fmt.Fprint(w, response)
			return
		}
	}
	f.sent = append(f.sent, message)
	result := fmt.Sprintf(`{"message_id":%d,"date":0,"chat":{"id":1,"type":"private"}}`, 100+len(f.sent))
	if method == "sendMediaGroup" {
		result = "[" + result + "]"
	}
	_, _ = fmt.Fprintf(w, `{"ok":true,"result":%s}`, result)
}

// fakeFrigate serves a thumbnail and a clip that fails clipFailures times
// before it becomes available, like a slow Frigate still saving recordings.
func fakeFrigate(t *testing.T, eventID string, clipFailures int) *httptest.Server {
	var mu sync.Mutex
	clipRequests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/events/" + eventID + "/thumbnail.jpg":
			_, _ = w.Write([]byte("jpeg"))
		case "/api/events/" + eventID + "/clip.mp4":
			mu.Lock()
			clipRequests++
			n := clipRequests
			mu.Unlock()
			if n <= clipFailures {
				http.Error(w, `{"success":false,"message":"No recordings found for the specified time range"}`, http.StatusBadRequest)
				return
			}
			_, _ = w.Write([]byte("mp4 data"))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	return server
}

func setupSend(t *testing.T, frigateURL string, telegram *fakeTelegram) *tgbotapi.BotAPI {
	t.Setenv("FRIGATE_URL", frigateURL)
	t.Setenv("TELEGRAM_CHAT_ID", "1")
	oldClipDelay, oldSendDelay := clipRetryDelay, telegramRetryDelay
	clipRetryDelay, telegramRetryDelay = 10*time.Millisecond, 10*time.Millisecond
	t.Cleanup(func() { clipRetryDelay, telegramRetryDelay = oldClipDelay, oldSendDelay })
	t.Cleanup(redis.UseClient(goredis.NewClient(&goredis.Options{Addr: miniredis.RunT(t).Addr(), MaxRetries: -1})))

	server := httptest.NewServer(telegram)
	t.Cleanup(server.Close)
	bot, err := tgbotapi.NewBotAPIWithClient("token", server.URL+"/bot%s/%s", server.Client())
	if err != nil {
		t.Fatal(err)
	}
	return bot
}

func testEvent(id string) EventStruct {
	now := float64(time.Now().Unix())
	return EventStruct{ID: id, Camera: "front", Label: "person", StartTime: now - 120, EndTime: now - 60, HasClip: true}
}

func TestSendMessageEventRetriesClipAndTelegram(t *testing.T) {
	event := testEvent("1700000000.000001-retry")
	telegram := &fakeTelegram{failFirst: 1}
	bot := setupSend(t, fakeFrigate(t, event.ID, 2).URL, telegram)
	t.Setenv("CLIP_RETRY_TIMEOUT", "30")

	SendMessageEvent(context.Background(), event, bot, 0)

	if telegram.calls != 2 || len(telegram.sent) != 1 {
		t.Fatalf("got %d sendMediaGroup calls and %d sent groups, want 2 and 1", telegram.calls, len(telegram.sent))
	}
	message := telegram.sent[0]
	if !slices.Equal(message.types, []string{"photo", "video"}) {
		t.Fatalf("want photo + video, got %+v", message)
	}
	if strings.Contains(message.text, "not attached") {
		t.Errorf("caption should not report a missing clip: %q", message.text)
	}
	if leftovers, _ := filepath.Glob("/tmp/" + event.ID + "*"); len(leftovers) != 0 {
		t.Errorf("temporary files not removed: %v", leftovers)
	}
}

func TestSendMessageEventExplainsMissingClip(t *testing.T) {
	event := testEvent("1700000000.000002-noclip")
	telegram := &fakeTelegram{}
	bot := setupSend(t, fakeFrigate(t, event.ID, 1000).URL, telegram)
	t.Setenv("CLIP_RETRY_TIMEOUT", "0")

	SendMessageEvent(context.Background(), event, bot, 0)

	if len(telegram.sent) != 1 || telegram.sent[0].method != "sendPhoto" {
		t.Fatalf("want only the thumbnail, got %+v", telegram.sent)
	}
	caption := telegram.sent[0].text
	if !strings.Contains(caption, "Clip not attached: not available from Frigate after 1 attempts") {
		t.Errorf("caption should explain the missing clip: %q", caption)
	}
}

func TestNormalizeTagText(t *testing.T) {
	tests := map[string]string{
		"front_door":        "frontdoor",
		"Cam-02 (garage)":   "Cam02garage",
		"license_plate":     "licenseplate",
		"ünïcødé 9":         "ncd9",
		"":                  "",
		"already0K":         "already0K",
		"\xff\xfeinvalid-1": "invalid1",
	}
	for in, want := range tests {
		if got := NormalizeTagText(in); got != want {
			t.Errorf("NormalizeTagText(%q) = %q, want %q", in, got, want)
		}
	}
}

func BenchmarkNormalizeTagText(b *testing.B) {
	for b.Loop() {
		NormalizeTagText("front_door-cam 2 (garage) ünï")
	}
}

func TestGetEvents(t *testing.T) {
	bot := setupSend(t, "http://unused", &fakeTelegram{})
	var gotQuery url.Values
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotQuery = r.URL.Query()
		switch r.URL.Path {
		case "/api/events":
			_, _ = fmt.Fprint(w, `[{"id":"1700000000.000003-abc","camera":"front","label":"person"}]`)
		case "/huge/api/events":
			_, _ = w.Write([]byte("["))
			_, _ = w.Write([]byte(strings.Repeat(" ", maxEventsResponseSize)))
			_, _ = w.Write([]byte("]"))
		}
	}))
	defer server.Close()

	events := GetEvents(context.Background(), server.URL+"/api/events", bot, false)
	if len(events) != 1 || events[0].ID != "1700000000.000003-abc" {
		t.Fatalf("got %+v, want one event", events)
	}
	if gotQuery.Get("include_thumbnails") != "0" {
		t.Errorf("thumbnails should be left out of polls, query was %v", gotQuery)
	}

	if events := GetEvents(context.Background(), server.URL+"/huge/api/events", bot, false); len(events) != 0 {
		t.Errorf("oversized response: got %d events, want none", len(events))
	}

	// Frigate compares "before" with the start time, so it delays alerts: it
	// must only be sent when it was asked for.
	GetEvents(context.Background(), server.URL+"/api/events", bot, true)
	if gotQuery.Has("before") {
		t.Errorf("default settings must not hold events back, query was %v", gotQuery)
	}
	if got := gotQuery.Get("limit"); got != "100" {
		t.Errorf("default limit = %q, want 100", got)
	}
	t.Setenv("EVENT_BEFORE_SECONDS", "60")
	GetEvents(context.Background(), server.URL+"/api/events", bot, true)
	if !gotQuery.Has("before") {
		t.Errorf("EVENT_BEFORE_SECONDS=60 should set before, query was %v", gotQuery)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if events := GetEvents(ctx, server.URL+"/api/events", bot, false); len(events) != 0 {
		t.Errorf("cancelled context: got %d events, want none", len(events))
	}
}

func TestSaveThumbnailUsesUniqueTempFile(t *testing.T) {
	bot := setupSend(t, "http://unused", &fakeTelegram{})
	data := base64.StdEncoding.EncodeToString([]byte("jpeg"))

	path := SaveThumbnail("1700000000.000004-thumb", data, bot)
	if path == "" {
		t.Fatal("thumbnail not saved")
	}
	defer removeFile(path)
	if filepath.Dir(path) != "/tmp" || !strings.HasPrefix(filepath.Base(path), "1700000000.000004-thumb-") {
		t.Errorf("unexpected thumbnail path %q", path)
	}
	if got, _ := os.ReadFile(path); string(got) != "jpeg" {
		t.Errorf("thumbnail content = %q, want %q", got, "jpeg")
	}

	// Event IDs come from Frigate's API and must not be able to pick the path.
	if path := SaveThumbnail("../../escape", data, bot); path != "" {
		removeFile(path)
		t.Errorf("event ID with a path separator was written to %q", path)
	}
}

func TestFitClipToUploadLimitKeepsSmallClip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "small.mp4")
	if err := os.WriteFile(path, []byte("not really a video"), 0o600); err != nil {
		t.Fatal(err)
	}

	got, reason := fitClipToUploadLimit(context.Background(), path, "1700000000.000003-small")
	if got != path || reason != "" {
		t.Fatalf("small clip should be returned unchanged, got %q, %q", got, reason)
	}
	if _, err := os.Stat(path); err != nil {
		t.Errorf("small clip must not be removed: %v", err)
	}
}

func TestFitClipToUploadLimitWithoutFFmpeg(t *testing.T) {
	path := filepath.Join(t.TempDir(), "large.mp4")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	// A sparse file is enough: only the size is checked before compressing.
	if err := f.Truncate(telegramMaxUploadSize + 1); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", t.TempDir())

	got, reason := fitClipToUploadLimit(context.Background(), path, "1700000000.000004-large")
	if got != "" || !strings.Contains(reason, "compression failed") {
		t.Fatalf("want no clip and a compression reason, got %q, %q", got, reason)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("oversized original should be removed, stat err: %v", err)
	}
}

func TestCompressClipProducesSmallerVideo(t *testing.T) {
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg not installed")
	}
	input := filepath.Join(t.TempDir(), "input.mp4")
	gen := exec.Command(ffmpeg, "-loglevel", "error", "-f", "lavfi", "-i", "testsrc=duration=2:size=1920x1080:rate=10",
		"-f", "lavfi", "-i", "sine=duration=2", "-c:v", "libx264", "-crf", "10", "-c:a", "aac", "-shortest", input)
	if out, err := gen.CombinedOutput(); err != nil {
		t.Fatalf("generate test clip: %v: %s", err, out)
	}

	output, err := compressClip(context.Background(), input, "1700000000.000005-compress")
	if err != nil {
		t.Fatalf("compressClip: %v", err)
	}
	defer removeFile(output)

	in, _ := os.Stat(input)
	out, err := os.Stat(output)
	if err != nil || out.Size() == 0 || out.Size() >= in.Size() {
		t.Fatalf("compressed clip should exist and be smaller: in=%d out=%v err=%v", in.Size(), out, err)
	}
}
