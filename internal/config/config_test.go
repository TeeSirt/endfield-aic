package config

import (
	"testing"
)

func TestParseDefaultsAndEnvExpansion(t *testing.T) {
	t.Setenv("TEST_ENDFIELD_TOKEN", "abc%2Fdef%2B123%3D")
	t.Setenv("TEST_DISCORD_URL", "https://discord.com/api/webhooks/123/abc")

	raw := `{
		"notifications": {
			"discord": {
				"enabled": true,
				"webhookUrl": "${TEST_DISCORD_URL}"
			}
		},
		"accounts": [
			{
				"name": "Main",
				"accountToken": "${TEST_ENDFIELD_TOKEN}"
			}
		]
	}`

	cfg, err := Parse([]byte(raw))
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}

	if cfg.Timezone != "Asia/Taipei" {
		t.Fatalf("Timezone = %q, want Asia/Taipei", cfg.Timezone)
	}
	if cfg.CheckIn.Cron != "5 0 * * *" {
		t.Fatalf("CheckIn.Cron = %q, want 5 0 * * *", cfg.CheckIn.Cron)
	}
	if cfg.CodeRedeem.Cron != "0 * * * *" {
		t.Fatalf("CodeRedeem.Cron = %q, want 0 * * * *", cfg.CodeRedeem.Cron)
	}
	if cfg.Accounts[0].AccountToken != "abc/def+123=" {
		t.Fatalf("AccountToken = %q, want decoded abc/def+123=", cfg.Accounts[0].AccountToken)
	}
	if cfg.Notifications.Discord.WebhookURL != "https://discord.com/api/webhooks/123/abc" {
		t.Fatalf("WebhookURL = %q", cfg.Notifications.Discord.WebhookURL)
	}
	if len(cfg.CodeRedeem.Platforms) != 2 || cfg.CodeRedeem.Platforms[0] != "iOS" || cfg.CodeRedeem.Platforms[1] != "Windows" {
		t.Fatalf("Platforms = %v", cfg.CodeRedeem.Platforms)
	}
	if cfg.Notifications.Discord.EffectiveCheckInMode() != "all" || cfg.Notifications.Discord.EffectiveCodeRedeemMode() != "all" {
		t.Fatalf("effective modes = (%q, %q), want (all, all)", cfg.Notifications.Discord.EffectiveCheckInMode(), cfg.Notifications.Discord.EffectiveCodeRedeemMode())
	}
}

func TestDiscordModeOverrides(t *testing.T) {
	raw := `{
		"notifications": {
			"discord": {
				"enabled": true,
				"webhookUrl": "https://discord.example/hook",
				"mode": "failures",
				"codeRedeemMode": "all"
			}
		},
		"accounts": [{"name": "Main", "accountToken": "tok"}]
	}`
	cfg, err := Parse([]byte(raw))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if got := cfg.Notifications.Discord.EffectiveCheckInMode(); got != "failures" {
		t.Fatalf("EffectiveCheckInMode = %q, want failures", got)
	}
	if got := cfg.Notifications.Discord.EffectiveCodeRedeemMode(); got != "all" {
		t.Fatalf("EffectiveCodeRedeemMode = %q, want all", got)
	}
}

func TestExpandEnvBracesPreservesLiteralDollar(t *testing.T) {
	got := ExpandEnvBraces("abc$def$123")
	if got != "abc$def$123" {
		t.Fatalf("ExpandEnvBraces corrupted literal $: got %q", got)
	}
}

func TestParseValidationErrors(t *testing.T) {
	cases := []struct {
		name string
		raw  string
	}{
		{
			name: "no accounts",
			raw:  `{"accounts": []}`,
		},
		{
			name: "unresolved env token",
			raw:  `{"accounts": [{"name": "A", "accountToken": "${UNSET_VAR_XYZ}"}]}`,
		},
		{
			name: "duplicate account names",
			raw:  `{"accounts": [{"name": "A", "accountToken": "tok1"}, {"name": "A", "accountToken": "tok2"}]}`,
		},
		{
			name: "discord enabled without url",
			raw:  `{"notifications":{"discord":{"enabled":true}},"accounts":[{"name":"A","accountToken":"tok1"}]}`,
		},
		{
			name: "invalid mode",
			raw:  `{"notifications":{"discord":{"mode":"invalid"}},"accounts":[{"name":"A","accountToken":"tok1"}]}`,
		},
		{
			name: "invalid checkInMode",
			raw:  `{"notifications":{"discord":{"checkInMode":"invalid"}},"accounts":[{"name":"A","accountToken":"tok1"}]}`,
		},
		{
			name: "invalid codeRedeemMode",
			raw:  `{"notifications":{"discord":{"codeRedeemMode":"invalid"}},"accounts":[{"name":"A","accountToken":"tok1"}]}`,
		},
		{
			name: "invalid cron",
			raw:  `{"checkIn":{"cron":"not a cron"},"accounts":[{"name":"A","accountToken":"tok1"}]}`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := Parse([]byte(tc.raw)); err == nil {
				t.Fatalf("expected error for %s, got nil", tc.name)
			}
		})
	}
}
