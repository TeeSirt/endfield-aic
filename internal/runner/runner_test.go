package runner

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/UnderLotus/endfield-aic/internal/cache"
	"github.com/UnderLotus/endfield-aic/internal/codes"
	"github.com/UnderLotus/endfield-aic/internal/config"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func jsonResp(status int, body string) *http.Response {
	return &http.Response{
		StatusCode: status,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}

func newTestRunner(t *testing.T, rawCfg string, transport roundTripFunc) (*Runner, *cache.Store) {
	t.Helper()
	cfg, err := config.Parse([]byte(rawCfg))
	if err != nil {
		t.Fatalf("Parse config: %v", err)
	}
	store, err := cache.Open(filepath.Join(t.TempDir(), "cache.json"))
	if err != nil {
		t.Fatalf("Open cache: %v", err)
	}
	r := New(cfg, store, slog.New(slog.NewTextHandler(io.Discard, nil)))
	r.Client.HTTP = &http.Client{Transport: transport}
	if r.Discord != nil {
		r.Discord.HTTP = &http.Client{Transport: transport}
	}
	return r, store
}

func TestMultiRolePartialFailureRetriesUnfinishedRole(t *testing.T) {
	var roleBRedeemAttempts atomic.Int32

	transport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch req.URL.Path {
		case "/user/oauth2/v2/grant":
			return jsonResp(200, `{"status":0,"data":{"code":"oauth-code"}}`), nil
		case "/web/v1/user/auth/generate_cred_by_code":
			return jsonResp(200, `{"code":0,"data":{"cred":"cred-1","token":"salt-1","userId":"u1"}}`), nil
		case "/api/v1/game/player/binding":
			return jsonResp(200, `{"code":0,"data":{"list":[{"appCode":"endfield","bindingList":[{"uid":"1","channelMasterId":"6","roles":[{"roleId":"100","serverId":"2","nickname":"RoleA","serverName":"Asia"},{"roleId":"200","serverId":"3","nickname":"RoleB","serverName":"US"}]}]}]}}`), nil
		case "/u8/user/auth/v2/token_by_channel_token":
			return jsonResp(200, `{"status":0,"data":{"token":"u8-tok"}}`), nil
		case "/giftcode/api/redeem":
			var body map[string]any
			_ = json.NewDecoder(req.Body).Decode(&body)
			if body["serverId"] == "3" {
				if roleBRedeemAttempts.Add(1) == 1 {
					return nil, errors.New("temporary timeout")
				}
			}
			return jsonResp(200, `{"code":0,"data":{"claimType":"mail"},"msg":""}`), nil
		default:
			return jsonResp(404, `{}`), nil
		}
	})

	r, store := newTestRunner(t, `{"codeRedeem":{"platforms":["iOS"]},"accounts":[{"name":"Main","accountToken":"tok"}]}`, transport)
	r.FetchCodes = func(ctx context.Context, _ string) ([]codes.GiftCode, error) {
		return []codes.GiftCode{{Code: "TESTCODE"}}, nil
	}

	// Pass 1: RoleA succeeds, RoleB times out -> returns error, RoleB stays pending.
	if err := r.RunCodeRedeem(context.Background()); err == nil {
		t.Fatal("expected error from RoleB timeout on pass 1")
	}
	if !store.IsCodeProcessed("Main", "3_100_2", "TESTCODE", []string{"iOS"}) {
		t.Fatal("expected RoleA cached")
	}
	if store.IsCodeProcessed("Main", "3_200_3", "TESTCODE", []string{"iOS"}) {
		t.Fatal("expected RoleB NOT cached after transient failure")
	}

	// Pass 2: must NOT skip Gryphline, retries RoleB and succeeds!
	if err := r.RunCodeRedeem(context.Background()); err != nil {
		t.Fatalf("expected pass 2 to succeed, got: %v", err)
	}
	if roleBRedeemAttempts.Load() != 2 {
		t.Fatalf("roleBRedeemAttempts = %d, want 2", roleBRedeemAttempts.Load())
	}
	if !store.IsCodeProcessed("Main", "3_200_3", "TESTCODE", []string{"iOS"}) {
		t.Fatal("expected RoleB cached after retry")
	}
}

func TestPlatformRejectedCodeRetriesWhenNewPlatformAdded(t *testing.T) {
	var iosCalls, winCalls atomic.Int32

	transport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch req.URL.Path {
		case "/user/oauth2/v2/grant":
			return jsonResp(200, `{"status":0,"data":{"code":"oauth-code"}}`), nil
		case "/web/v1/user/auth/generate_cred_by_code":
			return jsonResp(200, `{"code":0,"data":{"cred":"cred-1","token":"salt-1","userId":"u1"}}`), nil
		case "/api/v1/game/player/binding":
			return jsonResp(200, `{"code":0,"data":{"list":[{"appCode":"endfield","bindingList":[{"uid":"1","channelMasterId":"6","defaultRole":{"roleId":"100","serverId":"2","nickname":"RoleA","serverName":"Asia"}}]}]}}`), nil
		case "/u8/user/auth/v2/token_by_channel_token":
			return jsonResp(200, `{"status":0,"data":{"token":"u8-tok"}}`), nil
		case "/giftcode/api/redeem":
			var body map[string]any
			_ = json.NewDecoder(req.Body).Decode(&body)
			if body["platform"] == "iOS" {
				iosCalls.Add(1)
				return jsonResp(200, `{"code":11009,"msg":"Platform iOS is not allowed","data":{}}`), nil
			}
			winCalls.Add(1)
			return jsonResp(200, `{"code":0,"data":{"claimType":"mail"},"msg":""}`), nil
		default:
			return jsonResp(404, `{}`), nil
		}
	})

	r, _ := newTestRunner(t, `{"codeRedeem":{"platforms":["iOS"]},"accounts":[{"name":"Main","accountToken":"tok"}]}`, transport)
	r.FetchCodes = func(ctx context.Context, _ string) ([]codes.GiftCode, error) {
		return []codes.GiftCode{{Code: "ENDFIELD4PC"}}, nil
	}

	if err := r.RunCodeRedeem(context.Background()); err != nil {
		t.Fatalf("pass 1: %v", err)
	}
	if iosCalls.Load() != 1 || winCalls.Load() != 0 {
		t.Fatalf("after pass 1: ios=%d win=%d, want 1/0", iosCalls.Load(), winCalls.Load())
	}

	// User adds Windows later -> should retry ONLY Windows, NOT iOS.
	r.Cfg.CodeRedeem.Platforms = []string{"iOS", "Windows"}
	if err := r.RunCodeRedeem(context.Background()); err != nil {
		t.Fatalf("pass 2: %v", err)
	}
	if iosCalls.Load() != 1 || winCalls.Load() != 1 {
		t.Fatalf("after pass 2: ios=%d win=%d, want 1/1", iosCalls.Load(), winCalls.Load())
	}
}

func TestDiscordFailureCooldownOnlyRecordedAfterDelivery(t *testing.T) {
	var discordCalls atomic.Int32
	var failDiscord atomic.Bool
	failDiscord.Store(true)

	transport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if strings.Contains(req.URL.Host, "discord") {
			discordCalls.Add(1)
			if failDiscord.Load() {
				return jsonResp(500, `{"message":"discord down"}`), nil
			}
			return jsonResp(204, ``), nil
		}
		return jsonResp(502, `{"message":"bad gateway"}`), nil
	})

	r, _ := newTestRunner(t, `{
		"notifications": {
			"discord": {
				"enabled": true,
				"webhookUrl": "https://discord.example/api/webhooks/1/secret",
				"mode": "failures"
			}
		},
		"accounts": [{"name":"Main","accountToken":"tok"}]
	}`, transport)

	// Pass 1: checkIn fails AND Discord fails -> cooldown must NOT be recorded.
	if err := r.RunCheckIn(context.Background()); err == nil {
		t.Fatal("expected checkIn error")
	}
	if discordCalls.Load() != 1 {
		t.Fatalf("discordCalls = %d, want 1", discordCalls.Load())
	}

	// Pass 2: Discord recovers -> failure alert MUST fire now.
	failDiscord.Store(false)
	if err := r.RunCheckIn(context.Background()); err == nil {
		t.Fatal("expected checkIn error on pass 2")
	}
	if discordCalls.Load() != 2 {
		t.Fatalf("discordCalls = %d, want 2", discordCalls.Load())
	}

	// Pass 3: same error within cooldown -> suppressed.
	if err := r.RunCheckIn(context.Background()); err == nil {
		t.Fatal("expected checkIn error on pass 3")
	}
	if discordCalls.Load() != 2 {
		t.Fatalf("discordCalls = %d, want 2 (suppressed by cooldown)", discordCalls.Load())
	}
}

func TestBinding401DoesNotSpamAuthAlertAcrossRuns(t *testing.T) {
	var discordCalls atomic.Int32
	var bindingOK atomic.Bool

	transport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if strings.Contains(req.URL.Host, "discord") {
			discordCalls.Add(1)
			return jsonResp(204, ``), nil
		}
		switch req.URL.Path {
		case "/user/oauth2/v2/grant":
			return jsonResp(200, `{"status":0,"data":{"code":"oauth-code"}}`), nil
		case "/web/v1/user/auth/generate_cred_by_code":
			return jsonResp(200, `{"code":0,"data":{"cred":"cred-1","token":"salt-1","userId":"u1"}}`), nil
		case "/api/v1/game/player/binding":
			if !bindingOK.Load() {
				return jsonResp(401, `{"code":10002,"message":"unauthorized"}`), nil
			}
			return jsonResp(200, `{"code":0,"data":{"list":[{"appCode":"endfield","bindingList":[{"uid":"1","channelMasterId":"6","defaultRole":{"roleId":"100","serverId":"2","nickname":"RoleA","serverName":"Asia"}}]}]}}`), nil
		case "/web/v1/game/endfield/attendance":
			return jsonResp(200, `{"code":0,"message":"OK","data":{"hasToday":true}}`), nil
		default:
			return jsonResp(404, `{}`), nil
		}
	})

	r, _ := newTestRunner(t, `{
		"notifications": {
			"discord": {
				"enabled": true,
				"webhookUrl": "https://discord.example/api/webhooks/1/secret",
				"mode": "failures"
			}
		},
		"accounts": [{"name":"Main","accountToken":"tok"}]
	}`, transport)

	// Two consecutive binding 401 runs -> only ONE auth alert!
	_ = r.RunCheckIn(context.Background())
	_ = r.RunCheckIn(context.Background())
	if discordCalls.Load() != 1 {
		t.Fatalf("discordCalls after two binding 401s = %d, want 1", discordCalls.Load())
	}

	// Recover -> clears alert; fail again -> fires a new alert.
	bindingOK.Store(true)
	if err := r.RunCheckIn(context.Background()); err != nil {
		t.Fatalf("expected recovery pass to succeed: %v", err)
	}
	bindingOK.Store(false)
	_ = r.RunCheckIn(context.Background())
	if discordCalls.Load() != 2 {
		t.Fatalf("discordCalls after recovery + new 401 = %d, want 2", discordCalls.Load())
	}
}
