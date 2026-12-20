package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/UnderLotus/endfield-aic/internal/cache"
	"github.com/UnderLotus/endfield-aic/internal/codes"
	"github.com/UnderLotus/endfield-aic/internal/config"
	"github.com/UnderLotus/endfield-aic/internal/gryphline"
	"github.com/UnderLotus/endfield-aic/internal/notify"
	"github.com/UnderLotus/endfield-aic/internal/runner"
)

var version = "dev"

func main() {
	args := os.Args[1:]
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		// Default subcommand is daemon so `endfield-aic -config /config/config.json` works cleanly in Docker.
		if len(args) > 0 && (args[0] == "-h" || args[0] == "--help") {
			printUsage()
			return
		}
		if err := runDaemon(args); err != nil {
			fmt.Fprintf(os.Stderr, "ERROR: %v\n", err)
			os.Exit(1)
		}
		return
	}

	var err error
	switch args[0] {
	case "daemon":
		err = runDaemon(args[1:])
	case "run":
		err = runOnce(args[1:])
	case "smoke":
		err = runSmoke(args[1:])
	case "version", "-v", "--version":
		fmt.Printf("endfield-aic %s\n", version)
		return
	case "help", "-h", "--help":
		printUsage()
		return
	default:
		fmt.Fprintf(os.Stderr, "unknown command: %s\n\n", args[0])
		printUsage()
		os.Exit(2)
	}

	if err != nil {
		fmt.Fprintf(os.Stderr, "ERROR: %v\n", err)
		os.Exit(1)
	}
}

func printUsage() {
	fmt.Printf(`endfield-aic %s - Arknights: Endfield automation daemon

Usage:
  endfield-aic [daemon] [-config path]        Run scheduled daemon (default)
  endfield-aic run [-config path] [flags]     Run one cycle and exit
  endfield-aic smoke [flags]                  Live protocol smoke test (uses ACCOUNT_TOKEN env/.env)
  endfield-aic version                        Print version

Config resolution order:
  1. -config flag
  2. ENDFIELD_CONFIG environment variable
  3. /config/config.json (if present)
  4. ./config.json

Run flags:
  -config string      Path to config.json
  --check-in          Run check-in only (combine with --code-redeem to run both)
  --code-redeem       Run gift-code redemption only

Smoke flags:
  --claim             Execute POST /web/v1/game/endfield/attendance
  --claim-body string POST body for attendance claim (default "{}")
  --probe-sign        Test V2, V1-cred, and V1-salt on GET /attendance
  --redeem string     Test redeeming a gift code via 3-step game-hub flow
  --platform string   Platform value for gift code redemption (default "iOS")
  --preflight         Send OPTIONS preflight before POST /giftcode/api/redeem
  --channel-id string Override channelId / channelMasterId for redeem test
  --server-id string  Override serverId for redeem test
  --codes-url string  Public gift codes feed URL (default %q)
  --skip-codes        Skip fetching the public gift codes feed
  --test-discord      Send a test embed to DISCORD_WEBHOOK_URL (from env/.env)
`, version, codes.DefaultFeedURL)
}

func resolveConfigPath(flagVal string) string {
	if flagVal != "" {
		return flagVal
	}
	if env := os.Getenv("ENDFIELD_CONFIG"); env != "" {
		return env
	}
	if _, err := os.Stat("/config/config.json"); err == nil {
		return "/config/config.json"
	}
	return "config.json"
}

func newLogger(level string) *slog.Logger {
	var lvl slog.Level
	switch strings.ToLower(strings.TrimSpace(level)) {
	case "debug":
		lvl = slog.LevelDebug
	case "warn", "warning":
		lvl = slog.LevelWarn
	case "error":
		lvl = slog.LevelError
	default:
		lvl = slog.LevelInfo
	}
	return slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: lvl}))
}

func buildRunner(cfgPath string) (*runner.Runner, error) {
	loadDotEnv(".env")

	cfg, err := config.Load(cfgPath)
	if err != nil {
		return nil, err
	}
	logger := newLogger(cfg.LogLevel)

	cachePath := filepath.Join(cfg.DataDir, "cache.json")
	store, err := cache.Open(cachePath)
	if err != nil {
		return nil, err
	}
	return runner.New(cfg, store, logger), nil
}

func runDaemon(args []string) error {
	fs := flag.NewFlagSet("daemon", flag.ExitOnError)
	cfgFlag := fs.String("config", "", "Path to config.json")
	if err := fs.Parse(args); err != nil {
		return err
	}

	r, err := buildRunner(resolveConfigPath(*cfgFlag))
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	return r.RunDaemon(ctx)
}

func runOnce(args []string) error {
	fs := flag.NewFlagSet("run", flag.ExitOnError)
	cfgFlag := fs.String("config", "", "Path to config.json")
	onlyCheckIn := fs.Bool("check-in", false, "Run check-in")
	onlyRedeem := fs.Bool("code-redeem", false, "Run code redemption")
	if err := fs.Parse(args); err != nil {
		return err
	}

	r, err := buildRunner(resolveConfigPath(*cfgFlag))
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	runCheck := *onlyCheckIn || (!*onlyCheckIn && !*onlyRedeem)
	runRedeem := *onlyRedeem || (!*onlyCheckIn && !*onlyRedeem)

	var errs []error
	if runCheck {
		if err := r.RunCheckIn(ctx); err != nil {
			errs = append(errs, err)
		}
	}
	if runRedeem {
		if err := r.RunCodeRedeem(ctx); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func runSmoke(args []string) error {
	fs := flag.NewFlagSet("smoke", flag.ExitOnError)
	claim := fs.Bool("claim", false, "Execute POST /web/v1/game/endfield/attendance")
	claimBody := fs.String("claim-body", "{}", "POST body for attendance claim")
	probeSign := fs.Bool("probe-sign", false, "Test V2, V1-cred, and V1-salt on GET /attendance")
	redeemCode := fs.String("redeem", "", "Test redeeming a gift code")
	platform := fs.String("platform", "iOS", "Platform for gift code redemption")
	preflight := fs.Bool("preflight", false, "Send OPTIONS preflight before redeem POST")
	channelOverride := fs.String("channel-id", "", "Override channelId/channelMasterId")
	serverOverride := fs.String("server-id", "", "Override serverId")
	codesURL := fs.String("codes-url", codes.DefaultFeedURL, "Gift codes feed URL")
	skipCodes := fs.Bool("skip-codes", false, "Skip fetching gift codes feed")
	testDiscord := fs.Bool("test-discord", false, "Send a test embed to DISCORD_WEBHOOK_URL")
	if err := fs.Parse(args); err != nil {
		return err
	}

	loadDotEnv(".env")

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	if *testDiscord {
		webhookURL := strings.TrimSpace(os.Getenv("DISCORD_WEBHOOK_URL"))
		if webhookURL == "" {
			return fmt.Errorf("DISCORD_WEBHOOK_URL is required for --test-discord (set in env or .env)")
		}
		fmt.Println("[Discord] Sending test embed to DISCORD_WEBHOOK_URL...")
		if err := notify.NewDiscord(webhookURL, "").SendTest(ctx); err != nil {
			return fmt.Errorf("discord test failed: %w", err)
		}
		fmt.Println("[Discord] OK")
		if os.Getenv("ACCOUNT_TOKEN") == "" {
			return nil
		}
		fmt.Println()
	}

	token := gryphline.NormalizeAccountToken(os.Getenv("ACCOUNT_TOKEN"))
	if token == "" {
		return fmt.Errorf("ACCOUNT_TOKEN is required (set in env or .env)")
	}

	client := gryphline.NewClient()
	fmt.Printf("== endfield-aic smoke test ==\n")
	fmt.Printf("ACCOUNT_TOKEN: %s (len=%d)\n\n", gryphline.Redact(token), len(token))

	if !*skipCodes {
		fmt.Printf("[0] Codes feed: GET %s\n", *codesURL)
		list, err := codes.Fetch(ctx, client.HTTP, *codesURL)
		if err != nil {
			fmt.Printf("    FAIL: %v\n\n", err)
		} else {
			fmt.Printf("    OK: %d active code(s)\n", len(list))
			for _, item := range list {
				fmt.Printf("      - %s (rewards: %s)\n", item.Code, strings.Join(item.Rewards, ", "))
			}
			fmt.Println()
		}
	}

	fmt.Println("[1] Basic user info: GET /user/info/v1/basic")
	basic, rawBasic, err := client.BasicUserInfo(ctx, token)
	if err != nil {
		fmt.Printf("    HTTP %d | FAIL: %v\n", rawBasic.StatusCode, err)
		return err
	}
	fmt.Printf("    HTTP %d | OK: hgId=%s nickname=%q\n\n", rawBasic.StatusCode, basic.HgID, basic.Nickname)

	fmt.Printf("[2] SKPort OAuth grant (appCode=%s) + generate_cred_by_code\n", gryphline.AppCodeSKPort)
	skOAuthCode, rawGrant, err := client.OAuthGrant(ctx, token, gryphline.AppCodeSKPort)
	if err != nil {
		fmt.Printf("    HTTP %d | FAIL: %v\n", rawGrant.StatusCode, err)
		return err
	}
	fmt.Printf("    OAuth code: %s (len=%d)\n", gryphline.Redact(skOAuthCode), len(skOAuthCode))

	session, rawCred, err := client.GenerateSKPortCred(ctx, skOAuthCode)
	if err != nil {
		fmt.Printf("    HTTP %d | FAIL: %v\n", rawCred.StatusCode, err)
		return err
	}
	fmt.Printf("    HTTP %d | OK: userId=%s cred=%s salt=%s (len=%d)\n",
		rawCred.StatusCode, session.UserID, gryphline.Redact(session.Cred), gryphline.Redact(session.Salt), len(session.Salt))
	if session.Salt == "" {
		fmt.Println("    salt empty from generate_cred_by_code; trying GET /web/v1/auth/refresh...")
		salt, rawRef, err := client.RefreshSKPortSalt(ctx, session.Cred)
		if err != nil {
			fmt.Printf("    HTTP %d | FAIL: %v\n", rawRef.StatusCode, err)
			return err
		}
		session.Salt = salt
		fmt.Printf("    HTTP %d | OK: refreshed salt=%s (len=%d)\n", rawRef.StatusCode, gryphline.Redact(salt), len(salt))
	}
	fmt.Println()

	fmt.Println("[3] Player bindings: GET /api/v1/game/player/binding (V2)")
	apps, rawBind, err := client.GetBindings(ctx, session)
	if err != nil {
		fmt.Printf("    HTTP %d | FAIL: %v\n", rawBind.StatusCode, err)
		fmt.Printf("    raw: %s\n", truncate(string(rawBind.Body), 600))
		return err
	}
	fmt.Printf("    HTTP %d | OK: %d app(s)\n", rawBind.StatusCode, len(apps))

	var (
		detectedRole      *gryphline.GameRole
		detectedChannelID string
	)
	for _, app := range apps {
		fmt.Printf("    - appCode=%q appName=%q bindings=%d\n", app.AppCode, app.AppName, len(app.BindingList))
		if app.AppCode != "endfield" {
			continue
		}
		for _, b := range app.BindingList {
			fmt.Printf("      binding: uid=%s channelMasterId=%q channelName=%q gameId=%d isOfficial=%v isDefault=%v\n",
				b.UID, b.ChannelMasterID, b.ChannelName, b.GameID, b.IsOfficial, b.IsDefault)
			if b.DefaultRole != nil {
				fmt.Printf("        defaultRole: roleId=%s serverId=%s serverName=%q nickname=%q level=%d sk-game-role=%q\n",
					b.DefaultRole.RoleID, b.DefaultRole.ServerID, b.DefaultRole.ServerName, b.DefaultRole.Nickname, b.DefaultRole.Level, b.DefaultRole.SKGameRoleHeader())
				if detectedRole == nil {
					r := *b.DefaultRole
					detectedRole = &r
					detectedChannelID = b.ChannelMasterID
				}
			}
			for _, r := range b.Roles {
				fmt.Printf("        role: roleId=%s serverId=%s serverName=%q nickname=%q level=%d default=%v\n",
					r.RoleID, r.ServerID, r.ServerName, r.Nickname, r.Level, r.IsDefault)
				if detectedRole == nil {
					rc := r
					detectedRole = &rc
					detectedChannelID = b.ChannelMasterID
				}
			}
		}
	}
	fmt.Println()

	if detectedRole == nil {
		return fmt.Errorf("no endfield role found in binding response")
	}

	gameRole := detectedRole.SKGameRoleHeader()
	modes := []gryphline.SignMode{gryphline.SignModeV2}
	if *probeSign {
		modes = []gryphline.SignMode{gryphline.SignModeV2, gryphline.SignModeV1Cred, gryphline.SignModeV1Salt}
	}

	var workingMode gryphline.SignMode
	fmt.Printf("[4] Attendance status: GET /web/v1/game/endfield/attendance (sk-game-role=%s)\n", gameRole)
	for _, mode := range modes {
		resp, rawAtt, err := client.GetAttendance(ctx, session, gameRole, mode)
		if err != nil {
			fmt.Printf("    [%s] HTTP %d | ERR: %v | raw=%s\n", mode, rawAtt.StatusCode, err, truncate(string(rawAtt.Body), 300))
			continue
		}
		fmt.Printf("    [%s] HTTP %d | code=%d message=%q\n", mode, rawAtt.StatusCode, resp.CodeValue(), resp.Message)
		if resp.Code != nil && *resp.Code == 0 {
			if workingMode == "" {
				workingMode = mode
			}
			fmt.Printf("        data preview: %s\n", summarizeAttendanceData(resp.Data))
		} else {
			fmt.Printf("        raw: %s\n", truncate(string(rawAtt.Body), 300))
		}
	}
	fmt.Println()

	if *claim {
		mode := workingMode
		if mode == "" {
			mode = gryphline.SignModeV2
		}
		fmt.Printf("[5] Attendance claim: POST /web/v1/game/endfield/attendance (mode=%s body=%q)\n", mode, *claimBody)
		resp, rawClaim, err := client.ClaimAttendance(ctx, session, gameRole, mode, *claimBody)
		if err != nil {
			fmt.Printf("    HTTP %d | ERR: %v | raw=%s\n\n", rawClaim.StatusCode, err, truncate(string(rawClaim.Body), 400))
		} else {
			fmt.Printf("    HTTP %d | code=%d message=%q\n", rawClaim.StatusCode, resp.CodeValue(), resp.Message)
			fmt.Printf("    raw: %s\n\n", truncate(string(rawClaim.Body), 500))
		}
	} else {
		fmt.Println("[5] Attendance claim: skipped (pass --claim to test POST /attendance)")
		fmt.Println()
	}

	if *redeemCode != "" {
		channelID := detectedChannelID
		if *channelOverride != "" {
			channelID = *channelOverride
		}
		serverID := detectedRole.ServerID
		if *serverOverride != "" {
			serverID = *serverOverride
		}
		fmt.Printf("[6] Gift code redeem: code=%q platform=%q channelId=%q serverId=%q preflight=%v\n",
			*redeemCode, *platform, channelID, serverID, *preflight)

		giftOAuthCode, rawGiftGrant, err := client.OAuthGrant(ctx, token, gryphline.AppCodeGiftCode)
		if err != nil {
			fmt.Printf("    Step 1 (oauth %s) HTTP %d | FAIL: %v\n", gryphline.AppCodeGiftCode, rawGiftGrant.StatusCode, err)
			return err
		}
		fmt.Printf("    Step 1 OK: gift oauth code=%s\n", gryphline.Redact(giftOAuthCode))

		u8Token, rawU8, err := client.GetU8Token(ctx, giftOAuthCode, channelID)
		if err != nil {
			fmt.Printf("    Step 2 (u8) HTTP %d | FAIL: %v | raw=%s\n", rawU8.StatusCode, err, truncate(string(rawU8.Body), 400))
			return err
		}
		fmt.Printf("    Step 2 OK: u8 token=%s (len=%d)\n", gryphline.Redact(u8Token), len(u8Token))

		redeemResp, rawRedeem, err := client.RedeemGiftCode(ctx, gryphline.RedeemRequest{
			ChannelID:     channelID,
			ServerID:      serverID,
			Code:          *redeemCode,
			Platform:      *platform,
			U8Token:       u8Token,
			Confirm:       false,
			SendPreflight: *preflight,
		})
		if err != nil {
			fmt.Printf("    Step 3 (redeem) HTTP %d | ERR: %v | raw=%s\n", rawRedeem.StatusCode, err, truncate(string(rawRedeem.Body), 500))
			return err
		}
		fmt.Printf("    Step 3 HTTP %d | code=%d outcome=%s msg=%q\n", rawRedeem.StatusCode, redeemResp.CodeValue(), redeemResp.Outcome(), redeemResp.Text())
		fmt.Printf("    raw: %s\n", truncate(string(rawRedeem.Body), 600))
	} else {
		fmt.Println("[6] Gift code redeem: skipped (pass --redeem <CODE> to test)")
	}

	return nil
}

func summarizeAttendanceData(data json.RawMessage) string {
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		return truncate(string(data), 200)
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	return fmt.Sprintf("keys=%v hasToday=%v", keys, m["hasToday"])
}

func truncate(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max] + "...(truncated)"
}

func loadDotEnv(path string) {
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()

	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimPrefix(line, "export ")
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		if len(v) >= 2 && ((v[0] == '"' && v[len(v)-1] == '"') || (v[0] == '\'' && v[len(v)-1] == '\'')) {
			v = v[1 : len(v)-1]
		}
		if k != "" && os.Getenv(k) == "" {
			_ = os.Setenv(k, v)
		}
	}
}
