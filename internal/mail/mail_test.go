package mail

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestConfigValidate(t *testing.T) {
	tests := []struct {
		name string
		c    Config
		ok   bool
	}{
		{"resend", Config{Provider: ProviderResend, APIKey: "re_123"}, true},
		{"resend no key", Config{Provider: ProviderResend}, false},
		{"resend key with space", Config{Provider: ProviderResend, APIKey: "re 1"}, false},
		{"smtp starttls", Config{Provider: ProviderSMTP, Host: "smtp.example.com", Port: 587, Security: SecuritySTARTTLS, Username: "u", Password: "p"}, true},
		{"smtp tls no auth", Config{Provider: ProviderSMTP, Host: "smtp.example.com", Port: 465, Security: SecurityTLS}, true},
		{"smtp user without password", Config{Provider: ProviderSMTP, Host: "smtp.example.com", Port: 587, Security: SecuritySTARTTLS, Username: "u"}, false},
		{"plain to localhost", Config{Provider: ProviderSMTP, Host: "127.0.0.1", Port: 25, Security: SecurityNone}, true},
		{"plain to remote", Config{Provider: ProviderSMTP, Host: "smtp.example.com", Port: 25, Security: SecurityNone}, false},
		{"bad host", Config{Provider: ProviderSMTP, Host: "smtp.example.com\r\nX", Port: 587, Security: SecuritySTARTTLS}, false},
		{"url as host", Config{Provider: ProviderSMTP, Host: "https://smtp.example.com", Port: 587, Security: SecuritySTARTTLS}, false},
		{"bad port", Config{Provider: ProviderSMTP, Host: "smtp.example.com", Port: 0, Security: SecuritySTARTTLS}, false},
		{"unknown provider", Config{Provider: "sendmail"}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := tt.c.Validate(); (err == nil) != tt.ok {
				t.Errorf("Validate() = %v, want ok=%v", err, tt.ok)
			}
		})
	}
}

func TestCheckAddresses(t *testing.T) {
	if err := CheckAddresses("alerts@example.com", []string{"me@example.com"}); err != nil {
		t.Error(err)
	}
	if CheckAddresses("alerts@example.com", nil) == nil {
		t.Error("no recipients accepted")
	}
	if CheckAddresses("Alerts <alerts@example.com>", []string{"me@example.com"}) == nil {
		t.Error("display-name from accepted")
	}
	if CheckAddresses("a@example.com", []string{"me@example.com\r\nBcc: x@evil.test"}) == nil {
		t.Error("header injection in To accepted")
	}
	if CheckAddresses("a@example.com", []string{"1@x.io", "2@x.io", "3@x.io", "4@x.io", "5@x.io", "6@x.io"}) == nil {
		t.Error("too many recipients accepted")
	}
}

func TestBuildNoHeaderInjection(t *testing.T) {
	msg := string(Build(Message{
		From: "a@example.com", To: []string{"b@example.com"},
		Subject: "disk full\r\nBcc: evil@example.com", Text: "line 1\nline 2 é",
	}, time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)))
	head, body, ok := strings.Cut(msg, "\r\n\r\n")
	if !ok {
		t.Fatalf("no header/body split:\n%s", msg)
	}
	for _, line := range strings.Split(head, "\r\n") {
		if strings.HasPrefix(line, "Bcc:") {
			t.Fatalf("injected header: %q", line)
		}
	}
	for _, want := range []string{"From: a@example.com", "To: b@example.com", "Subject: disk full Bcc: evil@example.com",
		"Date: Thu, 03 Dec 2026 10:00:00 +0000", "Content-Type: text/plain; charset=utf-8", "Message-ID: <"} {
		if !strings.Contains(head, want) {
			t.Errorf("missing %q in headers:\n%s", want, head)
		}
	}
	if !strings.Contains(body, "line 1\r\nline 2 =C3=A9") {
		t.Errorf("body not quoted-printable with CRLF: %q", body)
	}
}

func TestResendSend(t *testing.T) {
	var got map[string]any
	var auth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/emails" {
			t.Errorf("request %s %s", r.Method, r.URL.Path)
		}
		auth = r.Header.Get("Authorization")
		json.NewDecoder(r.Body).Decode(&got)
		if got["subject"] == "fail" {
			w.WriteHeader(422)
			w.Write([]byte(`{"statusCode":422,"name":"validation_error","message":"The example.com domain is not verified."}`))
			return
		}
		w.Write([]byte(`{"id":"abc"}`))
	}))
	defer srv.Close()

	r := &Resend{APIKey: "re_secret", BaseURL: srv.URL}
	err := r.Send(context.Background(), Message{From: "a@example.com", To: []string{"b@example.com"}, Subject: "hi", Text: "body"})
	if err != nil {
		t.Fatal(err)
	}
	if auth != "Bearer re_secret" {
		t.Errorf("auth header %q", auth)
	}
	if got["from"] != "a@example.com" || got["text"] != "body" || got["to"].([]any)[0] != "b@example.com" {
		t.Errorf("body %v", got)
	}

	err = r.Send(context.Background(), Message{From: "a@example.com", To: []string{"b@example.com"}, Subject: "fail"})
	if err == nil || !strings.Contains(err.Error(), "domain is not verified") || !strings.Contains(err.Error(), "422") {
		t.Fatalf("error = %v", err)
	}
	if strings.Contains(err.Error(), "re_secret") {
		t.Fatal("API key in error")
	}
}

// fakeSMTP is a minimal SMTP server on 127.0.0.1 that records one message.
func fakeSMTP(t *testing.T) (port int, got chan string) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	got = make(chan string, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		rd := bufio.NewReader(conn)
		say := func(s string) { conn.Write([]byte(s + "\r\n")) }
		say("220 fake ESMTP")
		var data strings.Builder
		inData := false
		for {
			line, err := rd.ReadString('\n')
			if err != nil {
				return
			}
			if inData {
				if line == ".\r\n" {
					inData = false
					say("250 queued")
					continue
				}
				data.WriteString(line)
				continue
			}
			cmd := strings.ToUpper(strings.TrimSpace(line))
			switch {
			case strings.HasPrefix(cmd, "EHLO"):
				say("250-fake\r\n250 8BITMIME")
			case strings.HasPrefix(cmd, "MAIL"), strings.HasPrefix(cmd, "RCPT"):
				data.WriteString(strings.TrimSpace(line) + "\n")
				say("250 ok")
			case cmd == "DATA":
				inData = true
				say("354 go")
			case cmd == "QUIT":
				say("221 bye")
				got <- data.String()
				return
			default:
				say("502 no")
			}
		}
	}()
	return ln.Addr().(*net.TCPAddr).Port, got
}

func TestSMTPSendPlainLocalhost(t *testing.T) {
	port, got := fakeSMTP(t)
	s, err := New(Config{Provider: ProviderSMTP, Host: "127.0.0.1", Port: port, Security: SecurityNone})
	if err != nil {
		t.Fatal(err)
	}
	err = s.Send(context.Background(), Message{From: "a@example.com", To: []string{"b@example.com", "c@example.com"}, Subject: "Disk full", Text: "hello"})
	if err != nil {
		t.Fatal(err)
	}
	conv := <-got
	for _, want := range []string{"MAIL FROM:<a@example.com>", "RCPT TO:<b@example.com>", "RCPT TO:<c@example.com>", "Subject: Disk full", "hello"} {
		if !strings.Contains(conv, want) {
			t.Errorf("missing %q in:\n%s", want, conv)
		}
	}
}

func TestSMTPStartTLSRequired(t *testing.T) {
	port, _ := fakeSMTP(t) // offers no STARTTLS
	s := &SMTP{Host: "127.0.0.1", Port: port, Security: SecuritySTARTTLS}
	err := s.Send(context.Background(), Message{From: "a@example.com", To: []string{"b@example.com"}, Subject: "x", Text: "y"})
	if err == nil || !strings.Contains(err.Error(), "STARTTLS") {
		t.Fatalf("err = %v, want STARTTLS refusal", err)
	}
}

func TestSMTPConnectError(t *testing.T) {
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	s := &SMTP{Host: "127.0.0.1", Port: port, Security: SecurityNone}
	err := s.Send(context.Background(), Message{From: "a@example.com", To: []string{"b@example.com"}})
	if err == nil || !strings.Contains(err.Error(), "127.0.0.1:"+strconv.Itoa(port)) {
		t.Fatalf("err = %v", err)
	}
}
