package config

import (
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/robfig/cron/v3"

	"github.com/UnderLotus/endfield-aic/internal/codes"
	"github.com/UnderLotus/endfield-aic/internal/gryphline"
)

type Config struct {
	Timezone      string              `json:"timezone"`
	LogLevel      string              `json:"logLevel"`
	DataDir       string              `json:"dataDir"`
	RunOnStartup  *bool               `json:"runOnStartup"`
	CheckIn       CheckInConfig       `json:"checkIn"`
	CodeRedeem    CodeRedeemConfig    `json:"codeRedeem"`
	Notifications NotificationsConfig `json:"notifications"`
	Accounts      []AccountConfig     `json:"accounts"`

	location *time.Location
}

type CheckInConfig struct {
	Enabled       *bool  `json:"enabled"`
	Cron          string `json:"cron"`
	JitterSeconds int    `json:"jitterSeconds"`
	Language      string `json:"language"`
}

type CodeRedeemConfig struct {
	Enabled       *bool    `json:"enabled"`
	Cron          string   `json:"cron"`
	JitterSeconds int      `json:"jitterSeconds"`
	CodesAPIURL   string   `json:"codesApiUrl"`
	Platforms     []string `json:"platforms"`
}

type NotificationsConfig struct {
	Discord DiscordConfig `json:"discord"`
}

type DiscordConfig struct {
	Enabled                bool   `json:"enabled"`
	WebhookURL             string `json:"webhookUrl"`
	Mode                   string `json:"mode"`                   // "all", "failures", "none"
	CheckInMode            string `json:"checkInMode,omitempty"`  // optional override: "all", "failures", "none"
	CodeRedeemMode         string `json:"codeRedeemMode,omitempty"` // optional override: "all", "failures", "none"
	NotifyAlreadyCheckedIn bool   `json:"notifyAlreadyCheckedIn"`
	MentionUserID          string `json:"mentionUserId"`
}

type AccountConfig struct {
	Name         string   `json:"name"`
	AccountToken string   `json:"accountToken"`
	CheckIn      *bool    `json:"checkIn"`
	CodeRedeem   *bool    `json:"codeRedeem"`
	Platforms    []string `json:"platforms"`
}

func (c *Config) Location() *time.Location {
	if c.location != nil {
		return c.location
	}
	return time.Local
}

func (c *Config) ShouldRunOnStartup() bool {
	return c.RunOnStartup == nil || *c.RunOnStartup
}

func (c *CheckInConfig) IsEnabled() bool {
	return c.Enabled == nil || *c.Enabled
}

func (c *CodeRedeemConfig) IsEnabled() bool {
	return c.Enabled == nil || *c.Enabled
}

func (d *DiscordConfig) EffectiveCheckInMode() string {
	if d.CheckInMode != "" {
		return d.CheckInMode
	}
	return d.Mode
}

func (d *DiscordConfig) EffectiveCodeRedeemMode() string {
	if d.CodeRedeemMode != "" {
		return d.CodeRedeemMode
	}
	return d.Mode
}

func (a *AccountConfig) CheckInEnabled(global bool) bool {
	if !global {
		return false
	}
	return a.CheckIn == nil || *a.CheckIn
}

func (a *AccountConfig) CodeRedeemEnabled(global bool) bool {
	if !global {
		return false
	}
	return a.CodeRedeem == nil || *a.CodeRedeem
}

func (a *AccountConfig) EffectivePlatforms(global []string) []string {
	if len(a.Platforms) > 0 {
		return a.Platforms
	}
	return global
}

var envBraceRe = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)\}`)

// ExpandEnvBraces replaces only explicit ${VAR} placeholders so literal '$'
// characters inside secrets are preserved untouched.
func ExpandEnvBraces(s string) string {
	return envBraceRe.ReplaceAllStringFunc(s, func(match string) string {
		name := match[2 : len(match)-1]
		if val, ok := os.LookupEnv(name); ok {
			return val
		}
		return match
	})
}

func Load(path string) (*Config, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read config %q: %w", path, err)
	}
	return Parse(raw)
}

func Parse(data []byte) (*Config, error) {
	var cfg Config
	if err := json.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("parse config JSON: %w", err)
	}

	applyDefaults(&cfg)
	if err := validate(&cfg); err != nil {
		return nil, err
	}
	return &cfg, nil
}

func applyDefaults(cfg *Config) {
	if cfg.Timezone == "" {
		if tz := os.Getenv("TZ"); tz != "" {
			cfg.Timezone = tz
		} else {
			cfg.Timezone = "Asia/Taipei"
		}
	}
	if cfg.LogLevel == "" {
		cfg.LogLevel = "info"
	}
	if cfg.DataDir == "" {
		if envDir := strings.TrimSpace(os.Getenv("ENDFIELD_DATA_DIR")); envDir != "" {
			cfg.DataDir = envDir
		} else {
			cfg.DataDir = "./data"
		}
	}

	if cfg.CheckIn.Cron == "" {
		cfg.CheckIn.Cron = "5 0 * * *"
	}
	if cfg.CheckIn.Language == "" {
		cfg.CheckIn.Language = gryphline.DefaultLanguage
	}

	if cfg.CodeRedeem.Cron == "" {
		cfg.CodeRedeem.Cron = "0 * * * *"
	}
	if cfg.CodeRedeem.CodesAPIURL == "" {
		cfg.CodeRedeem.CodesAPIURL = codes.DefaultFeedURL
	}
	if len(cfg.CodeRedeem.Platforms) == 0 {
		cfg.CodeRedeem.Platforms = []string{"iOS", "Windows"}
	}

	cfg.Notifications.Discord.WebhookURL = strings.TrimSpace(ExpandEnvBraces(cfg.Notifications.Discord.WebhookURL))
	if cfg.Notifications.Discord.Mode == "" {
		cfg.Notifications.Discord.Mode = "all"
	}

	for i := range cfg.Accounts {
		acc := &cfg.Accounts[i]
		if strings.TrimSpace(acc.Name) == "" {
			acc.Name = fmt.Sprintf("account-%d", i+1)
		}
		acc.AccountToken = gryphline.NormalizeAccountToken(ExpandEnvBraces(acc.AccountToken))
	}
}

func validate(cfg *Config) error {
	loc, err := time.LoadLocation(cfg.Timezone)
	if err != nil {
		return fmt.Errorf("invalid timezone %q: %w", cfg.Timezone, err)
	}
	cfg.location = loc

	parser := cron.NewParser(cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow | cron.Descriptor)
	if cfg.CheckIn.IsEnabled() {
		if _, err := parser.Parse(cfg.CheckIn.Cron); err != nil {
			return fmt.Errorf("invalid checkIn.cron %q: %w", cfg.CheckIn.Cron, err)
		}
		if cfg.CheckIn.JitterSeconds < 0 {
			return fmt.Errorf("checkIn.jitterSeconds must be >= 0")
		}
	}
	if cfg.CodeRedeem.IsEnabled() {
		if _, err := parser.Parse(cfg.CodeRedeem.Cron); err != nil {
			return fmt.Errorf("invalid codeRedeem.cron %q: %w", cfg.CodeRedeem.Cron, err)
		}
		if cfg.CodeRedeem.JitterSeconds < 0 {
			return fmt.Errorf("codeRedeem.jitterSeconds must be >= 0")
		}
	}

	if err := normalizeNotifyMode(&cfg.Notifications.Discord.Mode, "notifications.discord.mode", false); err != nil {
		return err
	}
	if err := normalizeNotifyMode(&cfg.Notifications.Discord.CheckInMode, "notifications.discord.checkInMode", true); err != nil {
		return err
	}
	if err := normalizeNotifyMode(&cfg.Notifications.Discord.CodeRedeemMode, "notifications.discord.codeRedeemMode", true); err != nil {
		return err
	}

	if cfg.Notifications.Discord.Enabled && cfg.Notifications.Discord.WebhookURL == "" {
		return fmt.Errorf("notifications.discord.webhookUrl is required when discord notifications are enabled")
	}

	if len(cfg.Accounts) == 0 {
		return fmt.Errorf("at least one account must be configured")
	}

	seenNames := make(map[string]struct{}, len(cfg.Accounts))
	for i, acc := range cfg.Accounts {
		if acc.AccountToken == "" || strings.HasPrefix(acc.AccountToken, "${") {
			return fmt.Errorf("accounts[%d] (%s): accountToken is empty or unresolved", i, acc.Name)
		}
		if _, dup := seenNames[acc.Name]; dup {
			return fmt.Errorf("duplicate account name %q", acc.Name)
		}
		seenNames[acc.Name] = struct{}{}
	}

	return nil
}

func normalizeNotifyMode(val *string, field string, allowEmpty bool) error {
	v := strings.ToLower(strings.TrimSpace(*val))
	if v == "" && allowEmpty {
		*val = ""
		return nil
	}
	switch v {
	case "all", "failures", "none":
		*val = v
		return nil
	default:
		return fmt.Errorf("invalid %s %q (want all, failures, or none)", field, *val)
	}
}
