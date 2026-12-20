package gryphline

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	BaseURLAs      = "https://as.gryphline.com"
	BaseURLZonai   = "https://zonai.skport.com"
	BaseURLU8      = "https://u8.gryphline.com"
	BaseURLGameHub = "https://game-hub.gryphline.com"

	DefaultWebUA    = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/145.0.0.0 Safari/537.36"
	DefaultLanguage = "en"

	AttendanceAlreadyClaimedCode = 10001
)

// APIError represents an upstream HTTP or protocol error from Gryphline / SKPort.
type APIError struct {
	Endpoint   string
	HTTPStatus int
	Code       int
	Message    string
	IsAuth     bool
}

func (e *APIError) Error() string {
	if e.Code != 0 {
		return fmt.Sprintf("%s failed (http=%d code=%d): %s", e.Endpoint, e.HTTPStatus, e.Code, e.Message)
	}
	return fmt.Sprintf("%s failed (http=%d): %s", e.Endpoint, e.HTTPStatus, e.Message)
}

// IsAuthError reports whether err indicates an expired, revoked, or malformed ACCOUNT_TOKEN / session.
func IsAuthError(err error) bool {
	var apiErr *APIError
	return errors.As(err, &apiErr) && apiErr.IsAuth
}

type Client struct {
	HTTP     *http.Client
	Now      func() time.Time
	Language string
}

func NewClient() *Client {
	return &Client{
		HTTP:     &http.Client{Timeout: 20 * time.Second},
		Now:      time.Now,
		Language: DefaultLanguage,
	}
}

func (c *Client) lang() string {
	if strings.TrimSpace(c.Language) == "" {
		return DefaultLanguage
	}
	return c.Language
}

func (c *Client) timestamp() string {
	now := time.Now
	if c.Now != nil {
		now = c.Now
	}
	return strconv.FormatInt(now().Unix(), 10)
}

type RawResponse struct {
	StatusCode int
	Body       []byte
}

type BasicUser struct {
	HgID     string `json:"hgId"`
	Nickname string `json:"nickname"`
	Email    string `json:"email,omitempty"`
}

type asStatusEnvelope struct {
	Status  *int            `json:"status"`
	Msg     string          `json:"msg"`
	Message string          `json:"message"`
	Type    string          `json:"type"`
	Data    json.RawMessage `json:"data"`
}

func (e asStatusEnvelope) text() string {
	if e.Msg != "" {
		return e.Msg
	}
	return e.Message
}

type skportCodeEnvelope struct {
	Code    *int            `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data"`
}

func (c *Client) BasicUserInfo(ctx context.Context, accountToken string) (*BasicUser, RawResponse, error) {
	token := NormalizeAccountToken(accountToken)
	endpoint := fmt.Sprintf("%s/user/info/v1/basic?token=%s", BaseURLAs, url.QueryEscape(token))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, RawResponse{}, err
	}
	req.Header.Set("User-Agent", DefaultWebUA)

	raw, err := c.do(req)
	if err != nil {
		return nil, raw, err
	}

	var env asStatusEnvelope
	_ = json.Unmarshal(raw.Body, &env)
	if err := checkASEnvelope("/user/info/v1/basic", raw.StatusCode, env); err != nil {
		return nil, raw, err
	}

	var user BasicUser
	if err := json.Unmarshal(env.Data, &user); err != nil {
		return nil, raw, fmt.Errorf("parse basic user data: %w", err)
	}
	return &user, raw, nil
}

func (c *Client) OAuthGrant(ctx context.Context, accountToken, appCode string) (string, RawResponse, error) {
	payload := map[string]any{
		"appCode": appCode,
		"token":   NormalizeAccountToken(accountToken),
		"type":    0,
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return "", RawResponse{}, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, BaseURLAs+"/user/oauth2/v2/grant", bytes.NewReader(body))
	if err != nil {
		return "", RawResponse{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", DefaultWebUA)

	raw, err := c.do(req)
	if err != nil {
		return "", raw, err
	}

	var env asStatusEnvelope
	_ = json.Unmarshal(raw.Body, &env)
	if err := checkASEnvelope("/user/oauth2/v2/grant", raw.StatusCode, env); err != nil {
		return "", raw, err
	}

	var data struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(env.Data, &data); err != nil {
		return "", raw, fmt.Errorf("parse oauth grant data: %w", err)
	}
	if data.Code == "" {
		return "", raw, fmt.Errorf("oauth grant returned empty code")
	}
	return data.Code, raw, nil
}

func checkASEnvelope(endpoint string, httpStatus int, env asStatusEnvelope) error {
	statusVal := -1
	if env.Status != nil {
		statusVal = *env.Status
	}
	if httpStatus == http.StatusOK && statusVal == 0 {
		return nil
	}

	msg := env.text()
	if msg == "" {
		msg = http.StatusText(httpStatus)
	}
	isAuth := httpStatus == http.StatusUnauthorized ||
		statusVal == 3 ||
		(httpStatus == http.StatusBadRequest && strings.Contains(strings.ToLower(msg), "token"))

	return &APIError{
		Endpoint:   endpoint,
		HTTPStatus: httpStatus,
		Code:       max(statusVal, 0),
		Message:    msg,
		IsAuth:     isAuth,
	}
}

type SKPortSession struct {
	Cred   string
	Salt   string
	UserID string
}

func (c *Client) GenerateSKPortCred(ctx context.Context, oauthCode string) (*SKPortSession, RawResponse, error) {
	payload := map[string]any{
		"code": oauthCode,
		"kind": 1,
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, RawResponse{}, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, BaseURLZonai+"/web/v1/user/auth/generate_cred_by_code", bytes.NewReader(body))
	if err != nil {
		return nil, RawResponse{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("platform", SKPortPlatform)
	req.Header.Set("Origin", "https://www.skport.com")
	req.Header.Set("Referer", "https://www.skport.com/")
	req.Header.Set("User-Agent", DefaultWebUA)

	raw, err := c.do(req)
	if err != nil {
		return nil, raw, err
	}

	var env skportCodeEnvelope
	_ = json.Unmarshal(raw.Body, &env)
	if err := checkSKPortEnvelope("/web/v1/user/auth/generate_cred_by_code", raw.StatusCode, env); err != nil {
		return nil, raw, err
	}

	var data struct {
		Cred   string `json:"cred"`
		Token  string `json:"token"`
		UserID string `json:"userId"`
	}
	if err := json.Unmarshal(env.Data, &data); err != nil {
		return nil, raw, fmt.Errorf("parse generate_cred data: %w", err)
	}
	if data.Cred == "" {
		return nil, raw, fmt.Errorf("generate_cred returned empty cred")
	}
	return &SKPortSession{
		Cred:   data.Cred,
		Salt:   data.Token,
		UserID: data.UserID,
	}, raw, nil
}

func (c *Client) RefreshSKPortSalt(ctx context.Context, cred string) (string, RawResponse, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, BaseURLZonai+"/web/v1/auth/refresh", nil)
	if err != nil {
		return "", RawResponse{}, err
	}
	req.Header.Set("cred", cred)
	req.Header.Set("platform", SKPortPlatform)
	req.Header.Set("Origin", "https://game.skport.com")
	req.Header.Set("Referer", "https://game.skport.com/")
	req.Header.Set("User-Agent", DefaultWebUA)

	raw, err := c.do(req)
	if err != nil {
		return "", raw, err
	}

	var env skportCodeEnvelope
	_ = json.Unmarshal(raw.Body, &env)
	if err := checkSKPortEnvelope("/web/v1/auth/refresh", raw.StatusCode, env); err != nil {
		return "", raw, err
	}

	var data struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(env.Data, &data); err != nil {
		return "", raw, fmt.Errorf("parse auth refresh data: %w", err)
	}
	return data.Token, raw, nil
}

// CreateSKPortSession exchanges ACCOUNT_TOKEN for an authenticated SKPort session (cred + salt).
func (c *Client) CreateSKPortSession(ctx context.Context, accountToken string) (*SKPortSession, error) {
	oauthCode, _, err := c.OAuthGrant(ctx, accountToken, AppCodeSKPort)
	if err != nil {
		return nil, err
	}
	session, _, err := c.GenerateSKPortCred(ctx, oauthCode)
	if err != nil {
		return nil, err
	}
	if session.Salt == "" {
		salt, _, err := c.RefreshSKPortSalt(ctx, session.Cred)
		if err != nil {
			return nil, err
		}
		session.Salt = salt
	}
	return session, nil
}

func checkSKPortEnvelope(endpoint string, httpStatus int, env skportCodeEnvelope) error {
	codeVal := -1
	if env.Code != nil {
		codeVal = *env.Code
	}
	if httpStatus == http.StatusOK && codeVal == 0 {
		return nil
	}

	msg := env.Message
	if msg == "" {
		msg = http.StatusText(httpStatus)
	}
	isAuth := httpStatus == http.StatusUnauthorized || codeVal == 10002 || codeVal == 1000
	return &APIError{
		Endpoint:   endpoint,
		HTTPStatus: httpStatus,
		Code:       max(codeVal, 0),
		Message:    msg,
		IsAuth:     isAuth,
	}
}

type GameRole struct {
	RoleID     string `json:"roleId"`
	ServerID   string `json:"serverId"`
	Nickname   string `json:"nickname"`
	Level      int    `json:"level"`
	ServerName string `json:"serverName"`
	IsDefault  bool   `json:"isDefault,omitempty"`
}

func (r GameRole) SKGameRoleHeader() string {
	return fmt.Sprintf("%s_%s_%s", SKPortPlatform, r.RoleID, r.ServerID)
}

type BindingItem struct {
	UID             string     `json:"uid"`
	IsOfficial      bool       `json:"isOfficial"`
	IsDefault       bool       `json:"isDefault"`
	ChannelMasterID string     `json:"channelMasterId"`
	ChannelName     string     `json:"channelName"`
	GameID          int        `json:"gameId"`
	GameName        string     `json:"gameName"`
	DefaultRole     *GameRole  `json:"defaultRole"`
	Roles           []GameRole `json:"roles"`
}

type BindingApp struct {
	AppCode     string        `json:"appCode"`
	AppName     string        `json:"appName"`
	BindingList []BindingItem `json:"bindingList"`
}

type EndfieldBinding struct {
	UID       string
	ChannelID string
	Role      GameRole
}

func (c *Client) GetBindings(ctx context.Context, session *SKPortSession) ([]BindingApp, RawResponse, error) {
	path := "/api/v1/game/player/binding"
	req, err := c.newSignedZonaiRequest(ctx, http.MethodGet, path, "", "", session, "", SignModeV2)
	if err != nil {
		return nil, RawResponse{}, err
	}

	raw, err := c.do(req)
	if err != nil {
		return nil, raw, err
	}

	var env skportCodeEnvelope
	_ = json.Unmarshal(raw.Body, &env)
	if err := checkSKPortEnvelope(path, raw.StatusCode, env); err != nil {
		return nil, raw, err
	}

	var data struct {
		List []BindingApp `json:"list"`
	}
	if err := json.Unmarshal(env.Data, &data); err != nil {
		return nil, raw, fmt.Errorf("parse binding data: %w", err)
	}
	return data.List, raw, nil
}

// ExtractEndfieldBindings returns all Endfield roles found in binding apps,
// preferring defaultRole when roles is empty.
func ExtractEndfieldBindings(apps []BindingApp) []EndfieldBinding {
	var out []EndfieldBinding
	seen := make(map[string]struct{})

	for _, app := range apps {
		if app.AppCode != "endfield" {
			continue
		}
		for _, item := range app.BindingList {
			add := func(r GameRole) {
				key := r.RoleID + ":" + r.ServerID
				if _, ok := seen[key]; ok {
					return
				}
				seen[key] = struct{}{}
				out = append(out, EndfieldBinding{
					UID:       item.UID,
					ChannelID: item.ChannelMasterID,
					Role:      r,
				})
			}
			if item.DefaultRole != nil {
				add(*item.DefaultRole)
			}
			for _, r := range item.Roles {
				add(r)
			}
		}
	}
	return out
}

type AttendanceResponse struct {
	Code    *int            `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data"`
}

func (r AttendanceResponse) CodeValue() int {
	if r.Code == nil {
		return -1
	}
	return *r.Code
}

type AttendanceResource struct {
	ID    string `json:"id"`
	Count int    `json:"count"`
	Name  string `json:"name"`
	Icon  string `json:"icon"`
}

type AttendanceStatus struct {
	HasToday        bool                          `json:"hasToday"`
	CurrentTs       string                        `json:"currentTs"`
	ResourceInfoMap map[string]AttendanceResource `json:"resourceInfoMap"`
}

type AttendanceAward struct {
	ID    string
	Name  string
	Count int
}

type AttendanceClaimResult struct {
	AlreadyClaimed bool
	Awards         []AttendanceAward
	Message        string
}

func (c *Client) GetAttendance(ctx context.Context, session *SKPortSession, gameRole string, mode SignMode) (*AttendanceResponse, RawResponse, error) {
	path := "/web/v1/game/endfield/attendance"
	req, err := c.newSignedZonaiRequest(ctx, http.MethodGet, path, "", "", session, gameRole, mode)
	if err != nil {
		return nil, RawResponse{}, err
	}
	return c.doAttendance(req)
}

func (c *Client) GetAttendanceStatus(ctx context.Context, session *SKPortSession, gameRole string) (*AttendanceStatus, error) {
	resp, raw, err := c.GetAttendance(ctx, session, gameRole, SignModeV2)
	if err != nil {
		return nil, err
	}
	if err := checkSKPortEnvelope("/web/v1/game/endfield/attendance", raw.StatusCode, skportCodeEnvelope{
		Code:    resp.Code,
		Message: resp.Message,
		Data:    resp.Data,
	}); err != nil {
		return nil, err
	}
	var status AttendanceStatus
	if err := json.Unmarshal(resp.Data, &status); err != nil {
		return nil, fmt.Errorf("parse attendance status: %w", err)
	}
	return &status, nil
}

func (c *Client) ClaimAttendance(ctx context.Context, session *SKPortSession, gameRole string, mode SignMode, body string) (*AttendanceResponse, RawResponse, error) {
	path := "/web/v1/game/endfield/attendance"
	req, err := c.newSignedZonaiRequest(ctx, http.MethodPost, path, "", body, session, gameRole, mode)
	if err != nil {
		return nil, RawResponse{}, err
	}
	return c.doAttendance(req)
}

func (c *Client) ClaimAttendanceV2(ctx context.Context, session *SKPortSession, gameRole string) (*AttendanceClaimResult, error) {
	resp, raw, err := c.ClaimAttendance(ctx, session, gameRole, SignModeV2, "{}")
	if err != nil {
		return nil, err
	}
	if resp.Code != nil && *resp.Code == AttendanceAlreadyClaimedCode {
		return &AttendanceClaimResult{
			AlreadyClaimed: true,
			Message:        resp.Message,
		}, nil
	}
	if err := checkSKPortEnvelope("/web/v1/game/endfield/attendance", raw.StatusCode, skportCodeEnvelope{
		Code:    resp.Code,
		Message: resp.Message,
		Data:    resp.Data,
	}); err != nil {
		return nil, err
	}

	var data struct {
		AwardIDs []struct {
			ID   string `json:"id"`
			Type int    `json:"type"`
		} `json:"awardIds"`
		ResourceInfoMap map[string]AttendanceResource `json:"resourceInfoMap"`
	}
	var awards []AttendanceAward
	if len(resp.Data) > 0 && json.Unmarshal(resp.Data, &data) == nil {
		awards = make([]AttendanceAward, 0, len(data.AwardIDs))
		for _, a := range data.AwardIDs {
			res := data.ResourceInfoMap[a.ID]
			awards = append(awards, AttendanceAward{
				ID:    a.ID,
				Name:  res.Name,
				Count: res.Count,
			})
		}
	}
	return &AttendanceClaimResult{
		AlreadyClaimed: false,
		Awards:         awards,
		Message:        resp.Message,
	}, nil
}

func (c *Client) doAttendance(req *http.Request) (*AttendanceResponse, RawResponse, error) {
	raw, err := c.do(req)
	if err != nil {
		return nil, raw, err
	}
	var resp AttendanceResponse
	if err := json.Unmarshal(raw.Body, &resp); err != nil {
		return nil, raw, fmt.Errorf("parse attendance response (http %d): %w", raw.StatusCode, err)
	}
	return &resp, raw, nil
}

func (c *Client) newSignedZonaiRequest(
	ctx context.Context,
	method, path, query, body string,
	session *SKPortSession,
	gameRole string,
	mode SignMode,
) (*http.Request, error) {
	fullURL := BaseURLZonai + path
	if query != "" {
		fullURL += "?" + query
	}

	var bodyReader io.Reader
	if body != "" {
		bodyReader = bytes.NewBufferString(body)
	}

	req, err := http.NewRequestWithContext(ctx, method, fullURL, bodyReader)
	if err != nil {
		return nil, err
	}

	ts := c.timestamp()
	bodyOrQuery := body
	if method == http.MethodGet {
		bodyOrQuery = query
	}

	var sign string
	switch mode {
	case SignModeV2:
		sign, _ = SignV2(path, bodyOrQuery, ts, session.Salt)
		req.Header.Set("dId", "")
		req.Header.Set("vName", SKPortVersion)
	case SignModeV1Cred:
		sign = SignV1Cred(ts, session.Cred)
	case SignModeV1Salt:
		sign = SignV1Salt(path, query, ts, session.Salt)
	default:
		return nil, fmt.Errorf("unknown sign mode: %q", mode)
	}

	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", DefaultWebUA)
	req.Header.Set("Origin", "https://game.skport.com")
	req.Header.Set("Referer", "https://game.skport.com/")
	req.Header.Set("sk-language", c.lang())
	req.Header.Set("platform", SKPortPlatform)
	req.Header.Set("timestamp", ts)
	req.Header.Set("cred", session.Cred)
	req.Header.Set("sign", sign)
	if gameRole != "" {
		req.Header.Set("sk-game-role", gameRole)
	}

	return req, nil
}

func (c *Client) do(req *http.Request) (RawResponse, error) {
	httpClient := c.HTTP
	if httpClient == nil {
		httpClient = http.DefaultClient
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		var uerr *url.Error
		if errors.As(err, &uerr) {
			if parsed, perr := url.Parse(uerr.URL); perr == nil && parsed.RawQuery != "" {
				parsed.RawQuery = "REDACTED"
				uerr.URL = parsed.String()
			}
		}
		return RawResponse{}, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return RawResponse{StatusCode: resp.StatusCode}, err
	}
	return RawResponse{
		StatusCode: resp.StatusCode,
		Body:       body,
	}, nil
}
