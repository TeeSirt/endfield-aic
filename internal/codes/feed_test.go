package codes

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
)

type rtFunc func(*http.Request) (*http.Response, error)

func (f rtFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestFetchTruncatesLongErrorsAndDoesNotLeakURL(t *testing.T) {
	c := &http.Client{
		Transport: rtFunc(func(r *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusBadGateway,
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader("<html>" + strings.Repeat("A", 5000) + "</html>")),
			}, nil
		}),
	}

	_, err := Fetch(context.Background(), c, "https://feed.example/codes?key=SECRET_KEY_123")
	if err == nil {
		t.Fatal("expected error for 502")
	}
	if len(err.Error()) > 300 {
		t.Fatalf("expected truncated error, got len=%d", len(err.Error()))
	}

	cErr := &http.Client{
		Transport: rtFunc(func(r *http.Request) (*http.Response, error) {
			return nil, io.ErrUnexpectedEOF
		}),
	}
	_, err = Fetch(context.Background(), cErr, "https://feed.example/codes?key=SECRET_KEY_123")
	if err == nil {
		t.Fatal("expected transport error")
	}
	if strings.Contains(err.Error(), "SECRET_KEY_123") {
		t.Fatalf("transport error leaked query secret: %v", err)
	}
}
