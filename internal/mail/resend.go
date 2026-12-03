package mail

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"
)

// resendURL is fixed: users enter only an API key, never a URL (no SSRF).
const resendURL = "https://api.resend.com"

// Resend sends through Resend's HTTP API (https://resend.com/docs/api-reference/emails/send-email).
// It needs no SMTP port, so it works where a VPS host blocks outgoing mail ports.
type Resend struct {
	APIKey  string
	BaseURL string       // tests only; "" = the real API
	Client  *http.Client // nil = a client with a 20s timeout
}

func (r *Resend) Send(ctx context.Context, m Message) error {
	body, err := json.Marshal(map[string]any{
		"from":    oneLine(m.From),
		"to":      m.To,
		"subject": oneLine(m.Subject),
		"text":    m.Text,
	})
	if err != nil {
		return err
	}
	base := r.BaseURL
	if base == "" {
		base = resendURL
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/emails", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+r.APIKey)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "layte-panel")

	client := r.Client
	if client == nil {
		client = &http.Client{Timeout: 20 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("resend: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 == 2 {
		return nil
	}
	// Errors look like {"statusCode":422,"name":"validation_error","message":"..."}.
	var e struct {
		Message string `json:"message"`
	}
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if json.Unmarshal(raw, &e) != nil || e.Message == "" {
		e.Message = http.StatusText(resp.StatusCode)
	}
	return fmt.Errorf("resend: %s (HTTP %d)", oneLine(e.Message), resp.StatusCode)
}
