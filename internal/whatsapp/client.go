// Package whatsapp sends messages through GOWA, a self-hosted WhatsApp gateway
// (https://github.com/aldinokemal/go-whatsapp-web-multidevice).
package whatsapp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

const (
	// apiTimeout bounds requests that don't upload anything.
	apiTimeout = 15 * time.Second
	// uploadTimeout covers the upload to the gateway, a conversion there, and
	// the upload from the gateway to WhatsApp.
	uploadTimeout = 5 * time.Minute
	// maxResponseSize caps how much of a gateway response is read.
	maxResponseSize = 1 << 20
)

var extensions = map[string]string{"image/jpeg": ".jpg", "video/mp4": ".mp4"}

// ErrNotReady means the gateway works but no WhatsApp account is linked to it,
// or the account is disconnected.
var ErrNotReady = errors.New("no connected WhatsApp account")

// APIError is an error answer from the gateway.
type APIError struct {
	Status  int
	Code    string
	Message string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("gateway answered %d %s: %s", e.Status, e.Code, e.Message)
}

// Is makes errors.Is(err, ErrNotReady) work.
func (e *APIError) Is(target error) bool {
	return target == ErrNotReady && (e.Code == "DEVICE_NOT_READY" || e.Code == "DEVICE_NOT_FOUND")
}

// IsRejected reports whether the gateway refused the message itself, so sending
// the same thing again can't work.
func IsRejected(err error) bool {
	var apiErr *APIError
	return errors.As(err, &apiErr) && (apiErr.Status == http.StatusBadRequest || apiErr.Status == http.StatusRequestEntityTooLarge)
}

// Client talks to one account ("device") of a gateway.
type Client struct {
	baseURL  string
	user     string
	password string
	deviceID string
	http     *http.Client
}

// NewClient returns a client for the gateway at baseURL.
func NewClient(baseURL, user, password, deviceID string) *Client {
	return &Client{
		baseURL:  strings.TrimRight(baseURL, "/"),
		user:     user,
		password: password,
		deviceID: deviceID,
		http:     &http.Client{},
	}
}

// ParseRecipient turns a phone number in international format or a chat ID into
// the ID WhatsApp uses. Group IDs end in @g.us.
func ParseRecipient(recipient string) (string, error) {
	recipient = strings.TrimSpace(recipient)
	if name, server, found := strings.Cut(recipient, "@"); found {
		if name == "" || (server != "g.us" && server != "s.whatsapp.net") {
			return "", fmt.Errorf("%q is not a phone number or group ID", recipient)
		}
		return recipient, nil
	}
	digits := strings.NewReplacer("+", "", " ", "", "-", "", "(", "", ")", "").Replace(recipient)
	if _, err := strconv.ParseUint(digits, 10, 64); err != nil || len(digits) < 8 || len(digits) > 15 || digits[0] == '0' {
		return "", fmt.Errorf("%q is not a phone number with country code or a group ID", recipient)
	}
	return digits + "@s.whatsapp.net", nil
}

// Ready returns nil when the account is linked and connected. It registers the
// device on the gateway if needed, so that only the QR code is left to scan.
func (c *Client) Ready(ctx context.Context) error {
	var status struct {
		IsConnected bool `json:"is_connected"`
		IsLoggedIn  bool `json:"is_logged_in"`
	}
	err := c.call(ctx, http.MethodGet, "/devices/"+url.PathEscape(c.deviceID)+"/status", nil, &status)
	var apiErr *APIError
	if errors.As(err, &apiErr) && apiErr.Status == http.StatusNotFound {
		if err := c.call(ctx, http.MethodPost, "/devices", map[string]string{"device_id": c.deviceID}, nil); err != nil {
			return fmt.Errorf("register device: %w", err)
		}
		return ErrNotReady
	}
	if err != nil {
		return err
	}
	if !status.IsConnected || !status.IsLoggedIn {
		return ErrNotReady
	}
	return nil
}

// SendImage sends a JPEG file. The gateway sends a message only once per key,
// so it is safe to repeat after an unclear error.
func (c *Client) SendImage(ctx context.Context, recipient, path, caption, key string) error {
	return c.upload(ctx, "/send/image", "image", "image/jpeg", path, key, map[string]string{"phone": recipient, "caption": caption})
}

// SendVideo sends an MP4 file. With convert, the gateway re-encodes it to
// H.264 first.
func (c *Client) SendVideo(ctx context.Context, recipient, path, caption, key string, convert bool) error {
	return c.upload(ctx, "/send/video", "video", "video/mp4", path, key, map[string]string{
		"phone": recipient, "caption": caption, "hd": strconv.FormatBool(convert),
	})
}

// SendText sends a text message.
func (c *Client) SendText(ctx context.Context, recipient, text, key string) error {
	return c.upload(ctx, "/send/message", "", "", "", key, map[string]string{"phone": recipient, "message": text})
}

func (c *Client) call(ctx context.Context, method, path string, body any, result any) error {
	ctx, cancel := context.WithTimeout(ctx, apiTimeout)
	defer cancel()
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, reader)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	return c.do(req, result)
}

// upload posts a form, streaming the file so a clip isn't held in memory.
func (c *Client) upload(ctx context.Context, path, field, contentType, file, key string, values map[string]string) error {
	ctx, cancel := context.WithTimeout(ctx, uploadTimeout)
	defer cancel()

	var media io.Reader
	if file != "" {
		f, err := os.Open(file)
		if err != nil {
			return err
		}
		defer func() { _ = f.Close() }()
		media = f
	}

	reader, writer := io.Pipe()
	// Unblocks the goroutine if the request ends before the body is read.
	defer func() { _ = reader.Close() }()
	form := multipart.NewWriter(writer)
	go func() {
		_ = writer.CloseWithError(writeForm(form, field, contentType, media, values))
	}()

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+path, reader)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", form.FormDataContentType())
	req.Header.Set("X-Device-Id", c.deviceID)
	req.Header.Set("Idempotency-Key", key)
	return c.do(req, nil)
}

func writeForm(form *multipart.Writer, field, contentType string, media io.Reader, values map[string]string) error {
	for name, value := range values {
		if err := form.WriteField(name, value); err != nil {
			return err
		}
	}
	if media != nil {
		// CreateFormFile would set application/octet-stream, which the gateway
		// refuses for media.
		header := textproto.MIMEHeader{}
		header.Set("Content-Disposition", fmt.Sprintf(`form-data; name=%q; filename=%q`, field, field+extensions[contentType]))
		header.Set("Content-Type", contentType)
		part, err := form.CreatePart(header)
		if err != nil {
			return err
		}
		if _, err := io.Copy(part, media); err != nil {
			return err
		}
	}
	return form.Close()
}

func (c *Client) do(req *http.Request, result any) error {
	if c.user != "" {
		req.SetBasicAuth(c.user, c.password)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseSize))
	if err != nil {
		return err
	}

	var answer struct {
		Code    string          `json:"code"`
		Message string          `json:"message"`
		Results json.RawMessage `json:"results"`
	}
	parseErr := json.Unmarshal(body, &answer)
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		if parseErr != nil {
			// For example a plain "Unauthorized".
			answer.Message = strings.TrimSpace(string(body[:min(len(body), 200)]))
		}
		return &APIError{Status: resp.StatusCode, Code: answer.Code, Message: answer.Message}
	}
	if parseErr != nil {
		return fmt.Errorf("unexpected answer from the gateway, is WHATSAPP_API_URL right? %w", parseErr)
	}
	if result != nil {
		return json.Unmarshal(answer.Results, result)
	}
	return nil
}
