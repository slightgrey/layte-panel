// Package mail sends plain-text emails for Layte Panel's alerts, either
// through any SMTP server or through Resend's HTTP API. Stdlib only.
package mail

import (
	"context"
	"errors"
	"fmt"
	"net"
	"regexp"
	"strings"

	"github.com/slightgrey/layte-panel/internal/validate"
)

// Providers.
const (
	ProviderSMTP   = "smtp"
	ProviderResend = "resend"
)

// SMTP connection security.
const (
	SecuritySTARTTLS = "starttls" // plain connect, then upgrade (port 587)
	SecurityTLS      = "tls"      // TLS from the first byte (port 465)
	SecurityNone     = "none"     // localhost only
)

// MaxRecipients caps the alert address list.
const MaxRecipients = 5

// Message is one plain-text email.
type Message struct {
	From    string
	To      []string
	Subject string
	Text    string
}

// Sender sends a message. *SMTP and *Resend implement it.
type Sender interface {
	Send(ctx context.Context, m Message) error
}

// Config is everything needed to build a Sender (secrets already decrypted).
type Config struct {
	Provider string
	Host     string
	Port     int
	Security string
	Username string
	Password string
	APIKey   string
}

var hostRe = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9.-]{0,251}[A-Za-z0-9])?$`)

// Validate checks the provider settings are complete and safe to use.
func (c Config) Validate() error {
	switch c.Provider {
	case ProviderResend:
		if c.APIKey == "" {
			return errors.New("enter the Resend API key")
		}
		if len(c.APIKey) > 256 || strings.ContainsAny(c.APIKey, " \t\r\n") {
			return errors.New("the Resend API key looks wrong")
		}
		return nil
	case ProviderSMTP:
	default:
		return fmt.Errorf("unknown email provider %q", c.Provider)
	}
	if !hostRe.MatchString(c.Host) && net.ParseIP(c.Host) == nil {
		return fmt.Errorf("%q is not a valid SMTP host name", c.Host)
	}
	if c.Port < 1 || c.Port > 65535 {
		return errors.New("SMTP port must be between 1 and 65535")
	}
	switch c.Security {
	case SecuritySTARTTLS, SecurityTLS:
	case SecurityNone:
		if !isLocal(c.Host) {
			return errors.New("an unencrypted connection is only allowed to localhost")
		}
	default:
		return fmt.Errorf("unknown SMTP security %q", c.Security)
	}
	if len(c.Username) > 256 || strings.ContainsAny(c.Username, "\r\n") {
		return errors.New("SMTP username is too long or has a line break")
	}
	if len(c.Password) > 512 || strings.ContainsAny(c.Password, "\r\n") {
		return errors.New("SMTP password is too long or has a line break")
	}
	if c.Username != "" && c.Password == "" {
		return errors.New("enter the SMTP password")
	}
	return nil
}

// New builds the Sender for c. It validates c first.
func New(c Config) (Sender, error) {
	if err := c.Validate(); err != nil {
		return nil, err
	}
	if c.Provider == ProviderResend {
		return &Resend{APIKey: c.APIKey}, nil
	}
	return &SMTP{Host: c.Host, Port: c.Port, Security: c.Security, Username: c.Username, Password: c.Password}, nil
}

// CheckAddresses validates the From address and 1..MaxRecipients To addresses.
func CheckAddresses(from string, to []string) error {
	if err := validate.Email(from); err != nil {
		return fmt.Errorf("from address: %w", err)
	}
	if len(to) == 0 {
		return errors.New("add at least one address to send alerts to")
	}
	if len(to) > MaxRecipients {
		return fmt.Errorf("at most %d alert addresses", MaxRecipients)
	}
	for _, a := range to {
		if err := validate.Email(a); err != nil {
			return err
		}
	}
	return nil
}

func isLocal(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// oneLine removes line breaks so a value can't add mail headers.
func oneLine(s string) string {
	return strings.Join(strings.Fields(strings.NewReplacer("\r", " ", "\n", " ").Replace(s)), " ")
}
