package whatsapp

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestParseRecipient(t *testing.T) {
	tests := map[string]string{
		"+94 77 123 4567":            "94771234567@s.whatsapp.net",
		"94771234567":                "94771234567@s.whatsapp.net",
		" 120363025246125486@g.us ":  "120363025246125486@g.us",
		"94771234567@s.whatsapp.net": "94771234567@s.whatsapp.net",
		"0771234567":                 "", // no country code
		"":                           "",
		"front door":                 "",
		"@g.us":                      "",
		"someone@example.com":        "",
	}
	for in, want := range tests {
		got, err := ParseRecipient(in)
		if got != want || (err == nil) != (want != "") {
			t.Errorf("ParseRecipient(%q) = %q, %v, want %q", in, got, err, want)
		}
	}
}

func TestSendImage(t *testing.T) {
	path := filepath.Join(t.TempDir(), "photo.jpg")
	if err := os.WriteFile(path, []byte("jpeg"), 0o600); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, password, _ := r.BasicAuth()
		file, header, err := r.FormFile("image")
		if err != nil {
			t.Errorf("no image: %v", err)
			return
		}
		data, _ := io.ReadAll(file)
		got := []string{r.URL.Path, user, password, r.Header.Get("X-Device-Id"), r.Header.Get("Idempotency-Key"),
			r.FormValue("phone"), r.FormValue("caption"), string(data), header.Header.Get("Content-Type")}
		want := []string{"/send/image", "me", "secret", "dev", "key-1", "1@g.us", "hello", "jpeg", "image/jpeg"}
		if fmt.Sprint(got) != fmt.Sprint(want) {
			t.Errorf("got %v, want %v", got, want)
		}
		_, _ = fmt.Fprint(w, `{"code":"SUCCESS","message":"Success","results":{"message_id":"A"}}`)
	}))
	defer server.Close()

	client := NewClient(server.URL+"/", "me", "secret", "dev")
	if err := client.SendImage(context.Background(), "1@g.us", path, "hello", "key-1"); err != nil {
		t.Error(err)
	}
	if err := client.SendImage(context.Background(), "1@g.us", path+".missing", "hello", "key-1"); err == nil {
		t.Error("missing file: want an error")
	}
}

// The answers are copied from GOWA v10.9.0.
func TestErrors(t *testing.T) {
	tests := []struct {
		name               string
		status             int
		body               string
		notReady, rejected bool
	}{
		{"not linked", 409, `{"code":"DEVICE_NOT_READY","message":"WhatsApp client is not initialized"}`, true, false},
		{"unknown device", 404, `{"code":"DEVICE_NOT_FOUND","message":"device not found","results":{"device_id":"x"}}`, true, false},
		{"wrong password", 401, `Unauthorized`, false, false},
		{"bad number", 400, `{"code":"VALIDATION_ERROR","message":"phone: cannot be blank."}`, false, true},
		{"rate limited", 429, `{"code":"SEND_PACING_LIMITED","message":"Send pacing","results":{"retry_after":3600}}`, false, false},
		{"not a gateway", 200, `<html>`, false, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tt.status)
				_, _ = fmt.Fprint(w, tt.body)
			}))
			defer server.Close()
			err := NewClient(server.URL, "", "", "dev").SendText(context.Background(), "1@g.us", "hi", "k")
			if err == nil {
				t.Fatal("want an error")
			}
			if errors.Is(err, ErrNotReady) != tt.notReady || IsRejected(err) != tt.rejected {
				t.Errorf("%v: notReady=%v rejected=%v, want %v %v", err, errors.Is(err, ErrNotReady), IsRejected(err), tt.notReady, tt.rejected)
			}
		})
	}
}

func TestReadyRegistersTheDevice(t *testing.T) {
	registered, loggedIn := false, false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/devices":
			registered = true
			_, _ = fmt.Fprint(w, `{"code":"SUCCESS","results":{"id":"dev"}}`)
		case !registered:
			w.WriteHeader(http.StatusNotFound)
			_, _ = fmt.Fprint(w, `{"code":"DEVICE_NOT_FOUND","message":"device not found"}`)
		default:
			_, _ = fmt.Fprintf(w, `{"code":"SUCCESS","results":{"device_id":"dev","is_connected":%v,"is_logged_in":%v}}`, loggedIn, loggedIn)
		}
	}))
	defer server.Close()
	client := NewClient(server.URL, "", "", "dev")

	if err := client.Ready(context.Background()); !errors.Is(err, ErrNotReady) || !registered {
		t.Errorf("first call: err %v, registered %v", err, registered)
	}
	if err := client.Ready(context.Background()); !errors.Is(err, ErrNotReady) {
		t.Errorf("not linked: %v", err)
	}
	loggedIn = true
	if err := client.Ready(context.Background()); err != nil {
		t.Errorf("linked: %v", err)
	}
}
