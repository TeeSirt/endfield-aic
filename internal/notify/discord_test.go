package notify

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestDiscordSendEmbedAndRetry(t *testing.T) {
	var attempts int
	var gotPayload webhookPayload

	d := NewDiscord("https://discord.example/api/webhooks/1/abc", "123456789")
	d.HTTP = &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			attempts++
			if attempts == 1 {
				return &http.Response{
					StatusCode: http.StatusTooManyRequests,
					Header:     http.Header{"Retry-After": []string{"0.01"}},
					Body:       io.NopCloser(strings.NewReader(`{"message":"rate limited"}`)),
				}, nil
			}
			if err := json.NewDecoder(r.Body).Decode(&gotPayload); err != nil {
				t.Errorf("decode payload: %v", err)
			}
			return &http.Response{
				StatusCode: http.StatusNoContent,
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader("")),
			}, nil
		}),
	}

	if err := d.SendAuthExpired(context.Background(), "Main", "token expired"); err != nil {
		t.Fatalf("SendAuthExpired: %v", err)
	}

	if attempts != 2 {
		t.Fatalf("attempts = %d, want 2", attempts)
	}
	if gotPayload.Content != "<@123456789>" {
		t.Fatalf("Content = %q, want <@123456789>", gotPayload.Content)
	}
	if len(gotPayload.Embeds) != 1 || gotPayload.Embeds[0].Color != ColorRed {
		t.Fatalf("unexpected embeds: %+v", gotPayload.Embeds)
	}
}

func TestDiscordTransportErrorDoesNotLeakWebhookURL(t *testing.T) {
	secretToken := "SUPER_SECRET_WEBHOOK_TOKEN_987654"
	d := NewDiscord("https://discord.com/api/webhooks/111222333/"+secretToken, "")
	d.HTTP = &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			return nil, io.ErrUnexpectedEOF
		}),
	}

	err := d.SendTest(context.Background())
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	if strings.Contains(err.Error(), secretToken) || strings.Contains(err.Error(), "111222333") {
		t.Fatalf("error leaked webhook credentials: %v", err)
	}
}

func TestDiscordInvalidURLDoesNotLeakTokenAndTruncatesFields(t *testing.T) {
	secretToken := "SECRET_MALFORMED_TOKEN_999"
	d := NewDiscord("https://discord.com/api/webhooks/123/"+secretToken+"%", "")
	err := d.SendTest(context.Background())
	if err == nil {
		t.Fatal("expected error for malformed URL")
	}
	if strings.Contains(err.Error(), secretToken) {
		t.Fatalf("malformed URL error leaked token: %v", err)
	}

	var gotPayload webhookPayload
	d2 := NewDiscord("https://discord.example/api/webhooks/1/abc", "")
	d2.HTTP = &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			_ = json.NewDecoder(r.Body).Decode(&gotPayload)
			return &http.Response{
				StatusCode: http.StatusNoContent,
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader("")),
			}, nil
		}),
	}
	longErr := strings.Repeat("x", 2500)
	if err := d2.SendFailure(context.Background(), "Main", "Code Feed Fetch", longErr); err != nil {
		t.Fatalf("SendFailure: %v", err)
	}
	for _, f := range gotPayload.Embeds[0].Fields {
		if len(f.Value) > 1024 {
			t.Fatalf("field %q exceeded Discord 1024-char limit: len=%d", f.Name, len(f.Value))
		}
	}
}
