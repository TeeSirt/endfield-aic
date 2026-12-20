package codes

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const DefaultFeedURL = "https://api.ennead.cc/codes/endfield"

type GiftCode struct {
	Code    string   `json:"code"`
	Rewards []string `json:"rewards"`
}

func Fetch(ctx context.Context, httpClient *http.Client, feedURL string) ([]GiftCode, error) {
	if feedURL == "" {
		feedURL = DefaultFeedURL
	}
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 15 * time.Second}
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, feedURL, nil)
	if err != nil {
		return nil, fmt.Errorf("codes feed invalid URL")
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "endfield-aic/0.1")

	resp, err := httpClient.Do(req)
	if err != nil {
		var uerr *url.Error
		if errors.As(err, &uerr) {
			return nil, fmt.Errorf("codes feed %s failed: %w", uerr.Op, uerr.Err)
		}
		return nil, fmt.Errorf("codes feed request failed: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		preview := strings.TrimSpace(string(body))
		if len(preview) > 200 {
			preview = preview[:200] + "..."
		}
		return nil, fmt.Errorf("codes feed HTTP %d: %s", resp.StatusCode, preview)
	}

	var list []GiftCode
	if err := json.Unmarshal(body, &list); err != nil {
		return nil, fmt.Errorf("parse codes feed: %w", err)
	}
	return list, nil
}
