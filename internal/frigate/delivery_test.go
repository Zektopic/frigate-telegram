package frigate

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"

	"github.com/oldtyt/frigate-telegram/internal/redis"
)

// pollAndSend runs one poll over events, then sends whatever it queued.
func pollAndSend(events EventsStruct, bot *tgbotapi.BotAPI) {
	ParseEvents(events, bot, false)
	for {
		var job eventJob
		select {
		case job = <-photoQueue:
			SendEventPhoto(context.Background(), job.event, bot)
		case job = <-eventQueue:
			SendMessageEvent(context.Background(), job.event, bot, job.photoMessageID)
		default:
			return
		}
		queuedEventsMu.Lock()
		delete(queuedEvents, job.event.ID)
		queuedEventsMu.Unlock()
	}
}

func isFinished(t *testing.T, eventID string) bool {
	t.Helper()
	state, ok := redis.GetEventState(eventID)
	if !ok {
		t.Fatal("Redis not available")
	}
	return state.Done
}

func TestPhotoIsSentBeforeTheClipIsReady(t *testing.T) {
	event := testEvent("1700000000.000010-first")
	telegram := &fakeTelegram{}
	bot := setupSend(t, fakeFrigate(t, event.ID, 0).URL, telegram)

	// Just ended: Frigate is still saving the recording.
	event.EndTime = float64(time.Now().Unix())
	pollAndSend(EventsStruct{event}, bot)
	pollAndSend(EventsStruct{event}, bot)
	if len(telegram.sent) != 1 || telegram.sent[0].method != "sendPhoto" || telegram.sent[0].silent {
		t.Fatalf("want one photo with sound, got %+v", telegram.sent)
	}
	if !strings.Contains(telegram.sent[0].text, "#front") {
		t.Errorf("photo should carry the full caption, got %q", telegram.sent[0].text)
	}

	event.EndTime = float64(time.Now().Unix() - 60)
	pollAndSend(EventsStruct{event}, bot)
	pollAndSend(EventsStruct{event}, bot)
	if len(telegram.sent) != 2 {
		t.Fatalf("want photo and video, got %+v", telegram.sent)
	}
	video := telegram.sent[1]
	if !slices.Equal(video.types, []string{"video"}) || video.replyTo != "101" || !video.silent {
		t.Errorf("want the video as a silent reply to message 101, got %+v", video)
	}
	if !isFinished(t, event.ID) {
		t.Error("event should be finished")
	}
}

func TestAlbumWhenPhotoFirstIsOff(t *testing.T) {
	t.Setenv("SEND_PHOTO_FIRST", "false")
	event := testEvent("1700000000.000011-album")
	telegram := &fakeTelegram{}
	bot := setupSend(t, fakeFrigate(t, event.ID, 0).URL, telegram)

	pollAndSend(EventsStruct{event}, bot)
	if len(telegram.sent) != 1 || !slices.Equal(telegram.sent[0].types, []string{"photo", "video"}) {
		t.Fatalf("want one album, got %+v", telegram.sent)
	}
}

func TestOutageDelaysAlertsInsteadOfLosingThem(t *testing.T) {
	event := testEvent("1700000000.000012-outage")
	telegram := &fakeTelegram{}
	bot := setupSend(t, fakeFrigate(t, event.ID, 0).URL, telegram)
	t.Cleanup(func() { clearFailures(event.ID) })

	telegram.fail = func(sentMessage) string { return `{"ok":false,"error_code":502,"description":"Bad Gateway"}` }
	pollAndSend(EventsStruct{event}, bot)
	if isFinished(t, event.ID) {
		t.Fatal("an event that wasn't delivered must not be marked as finished")
	}
	calls := telegram.calls
	pollAndSend(EventsStruct{event}, bot)
	if telegram.calls != calls {
		t.Error("a failed event should wait before the next attempt")
	}

	telegram.fail = nil
	clearFailures(event.ID) // the wait is over
	pollAndSend(EventsStruct{event}, bot)
	pollAndSend(EventsStruct{event}, bot)
	if len(telegram.sent) != 2 || !isFinished(t, event.ID) {
		t.Errorf("want photo and video after the outage, got %+v", telegram.sent)
	}
}

func TestRejectedEventIsNotRetried(t *testing.T) {
	event := testEvent("1700000000.000013-rejected")
	telegram := &fakeTelegram{fail: func(m sentMessage) string {
		if m.method == "sendMessage" {
			return "" // the error report itself
		}
		return `{"ok":false,"error_code":400,"description":"Bad Request: can't parse entities"}`
	}}
	bot := setupSend(t, fakeFrigate(t, event.ID, 0).URL, telegram)

	pollAndSend(EventsStruct{event}, bot)
	if !isFinished(t, event.ID) {
		t.Error("a message Telegram will never accept should not be retried")
	}
}

func TestVideoIsSentWhenThePhotoMessageWasDeleted(t *testing.T) {
	event := testEvent("1700000000.000014-deleted")
	telegram := &fakeTelegram{fail: func(m sentMessage) string {
		if m.replyTo != "" {
			return `{"ok":false,"error_code":400,"description":"Bad Request: message to be replied not found"}`
		}
		return ""
	}}
	bot := setupSend(t, fakeFrigate(t, event.ID, 0).URL, telegram)

	SendMessageEvent(context.Background(), event, bot, 55)
	if len(telegram.sent) != 1 || !slices.Equal(telegram.sent[0].types, []string{"video"}) {
		t.Fatalf("want the video without a reply, got %+v", telegram.sent)
	}
	if !isFinished(t, event.ID) {
		t.Error("event should be finished")
	}
}

func TestFailureDelayGrows(t *testing.T) {
	const id = "1700000000.000015-delay"
	t.Cleanup(func() { clearFailures(id) })
	var got []time.Duration
	for range 7 {
		got = append(got, recordFailure(id).Round(time.Second))
	}
	want := []time.Duration{time.Minute, 2 * time.Minute, 4 * time.Minute, 8 * time.Minute, 16 * time.Minute, 30 * time.Minute, 30 * time.Minute}
	if !slices.Equal(got, want) {
		t.Errorf("delays = %v, want %v", got, want)
	}
	if !waitsAfterFailure(id) {
		t.Error("should wait after a failure")
	}
}
