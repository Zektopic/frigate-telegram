package frigate

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/oldtyt/frigate-telegram/internal/config"
	"github.com/oldtyt/frigate-telegram/internal/redis"
)

// fakeGateway behaves like GOWA for one linked device.
type fakeGateway struct {
	mu       sync.Mutex
	unlinked bool
	status   int // answer sends with this error status, 0 = accept
	sent     []gatewayMessage
	keys     map[string]bool
}

type gatewayMessage struct{ kind, phone, text, hd string }

func (g *fakeGateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if strings.HasSuffix(r.URL.Path, "/status") {
		_, _ = fmt.Fprintf(w, `{"code":"SUCCESS","results":{"is_connected":%v,"is_logged_in":%v}}`, !g.unlinked, !g.unlinked)
		return
	}
	_ = r.ParseMultipartForm(1 << 20)
	if g.status != 0 {
		w.WriteHeader(g.status)
		_, _ = fmt.Fprint(w, `{"code":"ERROR","message":"no"}`)
		return
	}
	if key := r.Header.Get("Idempotency-Key"); !g.keys[key] {
		g.keys[key] = true
		g.sent = append(g.sent, gatewayMessage{path.Base(r.URL.Path), r.FormValue("phone"), r.FormValue("caption") + r.FormValue("message"), r.FormValue("hd")})
	}
	_, _ = fmt.Fprint(w, `{"code":"SUCCESS","results":{"message_id":"A"}}`)
}

func setupWhatsApp(t *testing.T, frigateURL string) (*WhatsApp, *fakeGateway) {
	gateway := &fakeGateway{keys: map[string]bool{}}
	server := httptest.NewServer(gateway)
	t.Cleanup(server.Close)
	setupSend(t, frigateURL, &fakeTelegram{})
	t.Setenv("WHATSAPP_API_URL", server.URL)
	t.Setenv("WHATSAPP_RECIPIENT", "94771234567")
	w, err := NewWhatsApp(config.New(), nil)
	if err != nil {
		t.Fatal(err)
	}
	return w, gateway
}

// poll runs one poll and sends what it queued.
func (w *WhatsApp) poll(events ...EventStruct) {
	w.QueueEvents(context.Background(), events)
	for {
		select {
		case job := <-whatsAppQueue:
			w.send(context.Background(), job)
			queuedEventsMu.Lock()
			delete(queuedEvents, job.queueID)
			queuedEventsMu.Unlock()
		default:
			return
		}
	}
}

func kinds(messages []gatewayMessage) string {
	var list []string
	for _, m := range messages {
		list = append(list, m.kind)
	}
	return strings.Join(list, ",")
}

func TestWhatsAppPhotoThenVideo(t *testing.T) {
	event := testEvent("1700000000.000020-wa")
	event.Camera, event.SubLabel, event.Zones = "front_door", []any{"Jane", 0.9}, []any{"front_porch"}
	_, gateway := setupWhatsApp(t, fakeFrigate(t, event.ID, 0).URL)
	t.Setenv("WHATSAPP_RECIPIENT", "94771234567,120363025246125486@g.us")
	w, err := NewWhatsApp(config.New(), nil)
	if err != nil {
		t.Fatal(err)
	}

	event.EndTime = float64(time.Now().Unix())
	w.poll(event)
	w.poll(event)
	if got := kinds(gateway.sent); got != "image,image" {
		t.Fatalf("clip not ready: sent %q, want one photo per recipient", got)
	}
	if gateway.sent[0].phone != "94771234567@s.whatsapp.net" || gateway.sent[1].phone != "120363025246125486@g.us" {
		t.Errorf("wrong recipients: %+v", gateway.sent)
	}
	for _, want := range []string{"*person (Jane)* on *front door*", "front porch", "/clip.mp4"} {
		if !strings.Contains(gateway.sent[0].text, want) {
			t.Errorf("caption misses %q: %s", want, gateway.sent[0].text)
		}
	}

	event.EndTime = float64(time.Now().Unix() - 60)
	w.poll(event)
	w.poll(event)
	if got := kinds(gateway.sent); got != "image,image,video,video" {
		t.Errorf("sent %q", got)
	}
	if redis.CheckEvent(event.ID) != true {
		t.Error("WhatsApp must not mark the event as sent for Telegram")
	}
}

func TestWhatsAppLimits(t *testing.T) {
	first := testEvent("1700000000.000021-a")
	second := testEvent("1700000000.000022-b")
	other := testEvent("1700000000.000023-c")
	other.Label = "car"
	old := testEvent("1700000000.000024-old")
	old.Label, old.EndTime = "dog", float64(time.Now().Add(-time.Hour).Unix())
	for _, e := range []*EventStruct{&first, &second, &other, &old} {
		e.HasClip = false
	}
	frigate := fakeFrigate(t, first.ID, 0).URL

	t.Run("cooldown per camera and label", func(t *testing.T) {
		w, gateway := setupWhatsApp(t, frigate)
		w.poll(other, second, first)
		if len(gateway.sent) != 2 {
			t.Errorf("want one person and one car, got %+v", gateway.sent)
		}
	})
	t.Run("hourly limit", func(t *testing.T) {
		w, gateway := setupWhatsApp(t, frigate)
		t.Setenv("WHATSAPP_COOLDOWN", "0")
		t.Setenv("WHATSAPP_MAX_PER_HOUR", "2")
		w.poll(other, second, first)
		if len(gateway.sent) != 2 {
			t.Errorf("want 2 alerts, got %+v", gateway.sent)
		}
	})
	t.Run("own filter", func(t *testing.T) {
		w, gateway := setupWhatsApp(t, frigate)
		t.Setenv("WHATSAPP_INCLUDE_LABEL", "car")
		w.poll(other, second, first)
		if len(gateway.sent) != 1 || !strings.Contains(gateway.sent[0].text, "*car*") {
			t.Errorf("want only the car, got %+v", gateway.sent)
		}
	})
	t.Run("old events", func(t *testing.T) {
		w, gateway := setupWhatsApp(t, frigate)
		w.poll(old)
		if len(gateway.sent) != 0 {
			t.Errorf("an hour old event is not an alert, got %+v", gateway.sent)
		}
	})
}

func TestWhatsAppProblems(t *testing.T) {
	event := testEvent("1700000000.000025-problem")
	event.HasClip = false
	w, gateway := setupWhatsApp(t, fakeFrigate(t, event.ID, 0).URL)
	id := whatsAppPrefix + event.ID
	t.Cleanup(func() { clearFailures(id) })

	gateway.unlinked = true
	w.poll(event)
	if !redis.CheckEvent(id) || waitsAfterFailure(id) {
		t.Error("without a linked phone the event should just wait")
	}

	gateway.unlinked, gateway.status = false, http.StatusInternalServerError
	w.poll(event)
	if !redis.CheckEvent(id) || !waitsAfterFailure(id) {
		t.Error("a gateway error should be retried later")
	}

	gateway.status = 0
	clearFailures(id)
	w.poll(event)
	if len(gateway.sent) != 1 || redis.CheckEvent(id) {
		t.Errorf("event should be sent after the problem, got %+v", gateway.sent)
	}
}

func TestWhatsAppOutageIsReportedAfterAGracePeriod(t *testing.T) {
	w, gateway := setupWhatsApp(t, "http://unused")
	gateway.unlinked = true

	w.poll()
	w.poll()
	if w.reported {
		t.Error("the gateway needs a moment to connect after a restart, that is not a problem")
	}
	w.notReady = time.Now().Add(-whatsAppGracePeriod)
	w.poll()
	if !w.reported {
		t.Error("a lasting outage should be reported")
	}

	gateway.unlinked = false
	w.poll()
	if w.reported || !w.ready || !w.notReady.IsZero() {
		t.Error("recovery should reset the state")
	}
}

func TestIsHEVC(t *testing.T) {
	filler := strings.Repeat("x", 1<<20)
	tests := map[string]bool{
		"moov....avc1" + filler: false,
		"moov....hev1" + filler: true,
		filler + "hvc1":         true,
		filler + "xhvc1x":       true,
		filler[1:] + "hvc1":     true, // across the read boundary
		"":                      false,
	}
	for content, want := range tests {
		file := filepath.Join(t.TempDir(), "clip.mp4")
		if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		if got, err := isHEVC(file); got != want || err != nil {
			t.Errorf("isHEVC(%d bytes) = %v, %v, want %v", len(content), got, err, want)
		}
	}
}

func TestFitClipForWhatsApp(t *testing.T) {
	write := func(content string) string {
		file := filepath.Join(t.TempDir(), "clip.mp4")
		if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		return file
	}
	small := write("avc1")
	if got, convert, reason := fitClipForWhatsApp(context.Background(), small, "id", 100); got != small || convert || reason != "" {
		t.Errorf("small H.264 clip should stay as it is: %q %v %q", got, convert, reason)
	}

	t.Run("without ffmpeg", func(t *testing.T) {
		t.Setenv("PATH", t.TempDir())
		hevc := write("hev1")
		if got, convert, _ := fitClipForWhatsApp(context.Background(), hevc, "id", 100); got != hevc || !convert {
			t.Errorf("the gateway should convert: %q %v", got, convert)
		}
		large := write("avc1" + strings.Repeat("x", 200))
		if got, _, reason := fitClipForWhatsApp(context.Background(), large, "id", 100); got != "" || reason == "" {
			t.Errorf("too large: %q %q", got, reason)
		}
	})

	t.Run("H.265 is converted", func(t *testing.T) {
		ffmpeg, err := exec.LookPath("ffmpeg")
		if err != nil {
			t.Skip("ffmpeg not installed")
		}
		input := filepath.Join(t.TempDir(), "hevc.mp4")
		if out, err := exec.Command(ffmpeg, "-loglevel", "error", "-f", "lavfi", "-i", "testsrc=duration=1:size=640x360:rate=10",
			"-c:v", "libx265", "-x265-params", "log-level=none", input).CombinedOutput(); err != nil {
			t.Skipf("no H.265 encoder: %s", out)
		}
		got, convert, reason := fitClipForWhatsApp(context.Background(), input, "id", 1<<20)
		if got == "" || convert {
			t.Fatalf("got %q %v %q", got, convert, reason)
		}
		defer removeFile(got)
		if hevc, err := isHEVC(got); hevc || err != nil {
			t.Errorf("still H.265: %v %v", hevc, err)
		}
	})
}
