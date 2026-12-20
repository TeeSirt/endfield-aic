package gryphline

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
)

const (
	U8UserAgent      = "Endfield/0 CFNetwork/3860.400.51 Darwin/25.3.0"
	GameHubUserAgent = "Mozilla/5.0 (iPhone; CPU iPhone OS 18_7 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Mobile/15E148 HGWebIOS"

	RedeemCodeNotFound            = 11003
	RedeemCodeAlreadyUsed         = 11005
	RedeemCodePlatformNotAllowed  = 11009
)

type RedeemOutcome string

const (
	RedeemOutcomeSuccess             RedeemOutcome = "redeemed"
	RedeemOutcomeAlreadyUsed         RedeemOutcome = "already_used"
	RedeemOutcomeInvalid             RedeemOutcome = "invalid"
	RedeemOutcomePlatformNotAllowed  RedeemOutcome = "platform_rejected"
	RedeemOutcomeFailed              RedeemOutcome = "failed"
)

func (c *Client) GetU8Token(ctx context.Context, oauthCode, channelMasterID string) (string, RawResponse, error) {
	channelTokenBytes, err := json.Marshal(struct {
		Type  int    `json:"type"`
		IsSuc bool   `json:"isSuc"`
		Code  string `json:"code"`
	}{
		Type:  1,
		IsSuc: true,
		Code:  oauthCode,
	})
	if err != nil {
		return "", RawResponse{}, err
	}

	payload := map[string]any{
		"appCode":         AppCodeU8,
		"channelMasterId": channelMasterID,
		"channelToken":    string(channelTokenBytes),
		"platform":        0,
		"type":            0,
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return "", RawResponse{}, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, BaseURLU8+"/u8/user/auth/v2/token_by_channel_token", bytes.NewReader(body))
	if err != nil {
		return "", RawResponse{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", U8UserAgent)

	raw, err := c.do(req)
	if err != nil {
		return "", raw, err
	}

	var env asStatusEnvelope
	_ = json.Unmarshal(raw.Body, &env)
	if err := checkASEnvelope("/u8/user/auth/v2/token_by_channel_token", raw.StatusCode, env); err != nil {
		return "", raw, err
	}

	var data struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(env.Data, &data); err != nil {
		return "", raw, fmt.Errorf("parse u8 token data: %w", err)
	}
	if data.Token == "" {
		return "", raw, fmt.Errorf("u8 token response had empty token")
	}
	return data.Token, raw, nil
}

// CreateU8Token performs OAuth grant (gift-code appCode) followed by U8 token exchange.
func (c *Client) CreateU8Token(ctx context.Context, accountToken, channelMasterID string) (string, error) {
	oauthCode, _, err := c.OAuthGrant(ctx, accountToken, AppCodeGiftCode)
	if err != nil {
		return "", err
	}
	u8Token, _, err := c.GetU8Token(ctx, oauthCode, channelMasterID)
	if err != nil {
		return "", err
	}
	return u8Token, nil
}

type RedeemRequest struct {
	ChannelID     string
	ServerID      string
	Code          string
	Platform      string
	U8Token       string
	Confirm       bool
	SendPreflight bool
}

type RedeemResponse struct {
	Code       *int            `json:"code"`
	StatusCode int             `json:"statusCode"`
	Msg        string          `json:"msg"`
	Message    string          `json:"message"`
	Data       json.RawMessage `json:"data"`
	HTTPStatus int             `json:"-"`
}

func (r RedeemResponse) CodeValue() int {
	if r.Code == nil {
		return -1
	}
	return *r.Code
}

func (r RedeemResponse) Text() string {
	if r.Msg != "" {
		return r.Msg
	}
	return r.Message
}

func (r RedeemResponse) Outcome() RedeemOutcome {
	if r.HTTPStatus != http.StatusOK || r.Code == nil {
		return RedeemOutcomeFailed
	}
	switch *r.Code {
	case 0:
		return RedeemOutcomeSuccess
	case RedeemCodeAlreadyUsed:
		return RedeemOutcomeAlreadyUsed
	case RedeemCodeNotFound:
		return RedeemOutcomeInvalid
	case RedeemCodePlatformNotAllowed:
		return RedeemOutcomePlatformNotAllowed
	default:
		return RedeemOutcomeFailed
	}
}

func (c *Client) RedeemGiftCode(ctx context.Context, opts RedeemRequest) (*RedeemResponse, RawResponse, error) {
	endpoint := BaseURLGameHub + "/giftcode/api/redeem"
	if opts.Platform == "" {
		opts.Platform = "iOS"
	}

	if opts.SendPreflight {
		preReq, err := http.NewRequestWithContext(ctx, http.MethodOptions, endpoint, nil)
		if err != nil {
			return nil, RawResponse{}, err
		}
		preReq.Header.Set("Origin", "https://ef-webview.gryphline.com")
		preReq.Header.Set("Referer", "https://ef-webview.gryphline.com/")
		preReq.Header.Set("Access-Control-Request-Method", http.MethodPost)
		preReq.Header.Set("Access-Control-Request-Headers", "content-type")
		preReq.Header.Set("User-Agent", GameHubUserAgent)
		if _, err := c.do(preReq); err != nil {
			return nil, RawResponse{}, fmt.Errorf("preflight OPTIONS failed: %w", err)
		}
	}

	payload := map[string]any{
		"channelId": opts.ChannelID,
		"code":      opts.Code,
		"confirm":   opts.Confirm,
		"platform":  opts.Platform,
		"serverId":  opts.ServerID,
		"token":     opts.U8Token,
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, RawResponse{}, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, RawResponse{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/plain, */*")
	req.Header.Set("Origin", "https://ef-webview.gryphline.com")
	req.Header.Set("Referer", "https://ef-webview.gryphline.com/")
	req.Header.Set("User-Agent", GameHubUserAgent)

	raw, err := c.do(req)
	if err != nil {
		return nil, raw, err
	}

	var resp RedeemResponse
	if err := json.Unmarshal(raw.Body, &resp); err != nil {
		return nil, raw, fmt.Errorf("parse redeem response (http %d): %w", raw.StatusCode, err)
	}
	resp.HTTPStatus = raw.StatusCode
	return &resp, raw, nil
}
