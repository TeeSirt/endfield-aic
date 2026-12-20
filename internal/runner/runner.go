package runner

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"strings"
	"sync"
	"time"

	"github.com/robfig/cron/v3"

	"github.com/UnderLotus/endfield-aic/internal/cache"
	"github.com/UnderLotus/endfield-aic/internal/codes"
	"github.com/UnderLotus/endfield-aic/internal/config"
	"github.com/UnderLotus/endfield-aic/internal/gryphline"
	"github.com/UnderLotus/endfield-aic/internal/notify"
)

const (
	failureAlertCooldown = 24 * time.Hour
	globalAccountKey     = "_global"
)

type Runner struct {
	Cfg     *config.Config
	Store   *cache.Store
	Client  *gryphline.Client
	Discord *notify.Discord
	Log     *slog.Logger

	FetchCodes func(ctx context.Context, feedURL string) ([]codes.GiftCode, error)

	checkInMu    sync.Mutex
	codeRedeemMu sync.Mutex
	accountMuMap sync.Map // accountName -> *sync.Mutex
}

func New(cfg *config.Config, store *cache.Store, logger *slog.Logger) *Runner {
	client := gryphline.NewClient()
	client.Language = cfg.CheckIn.Language

	var discord *notify.Discord
	if cfg.Notifications.Discord.Enabled {
		discord = notify.NewDiscord(cfg.Notifications.Discord.WebhookURL, cfg.Notifications.Discord.MentionUserID)
	}

	return &Runner{
		Cfg:     cfg,
		Store:   store,
		Client:  client,
		Discord: discord,
		Log:     logger,
		FetchCodes: func(ctx context.Context, feedURL string) ([]codes.GiftCode, error) {
			return codes.Fetch(ctx, client.HTTP, feedURL)
		},
	}
}

func (r *Runner) accountLock(name string) *sync.Mutex {
	mu, _ := r.accountMuMap.LoadOrStore(name, &sync.Mutex{})
	return mu.(*sync.Mutex)
}

// RunDaemon starts the cron scheduler and blocks until ctx is cancelled.
func (r *Runner) RunDaemon(ctx context.Context) error {
	parser := cron.NewParser(cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow | cron.Descriptor)
	sched := cron.New(
		cron.WithLocation(r.Cfg.Location()),
		cron.WithParser(parser),
		cron.WithChain(cron.SkipIfStillRunning(cron.DiscardLogger)),
	)

	if r.Cfg.CheckIn.IsEnabled() {
		if _, err := sched.AddFunc(r.Cfg.CheckIn.Cron, func() {
			if !sleepJitter(ctx, r.Cfg.CheckIn.JitterSeconds, r.Log, "checkIn") {
				return
			}
			_ = r.RunCheckIn(ctx)
		}); err != nil {
			return fmt.Errorf("schedule checkIn: %w", err)
		}
		r.Log.Info("scheduled check-in", "cron", r.Cfg.CheckIn.Cron, "tz", r.Cfg.Timezone, "jitterSeconds", r.Cfg.CheckIn.JitterSeconds)
	} else {
		r.Log.Info("check-in disabled by config")
	}

	if r.Cfg.CodeRedeem.IsEnabled() {
		if _, err := sched.AddFunc(r.Cfg.CodeRedeem.Cron, func() {
			if !sleepJitter(ctx, r.Cfg.CodeRedeem.JitterSeconds, r.Log, "codeRedeem") {
				return
			}
			_ = r.RunCodeRedeem(ctx)
		}); err != nil {
			return fmt.Errorf("schedule codeRedeem: %w", err)
		}
		r.Log.Info("scheduled code-redeem", "cron", r.Cfg.CodeRedeem.Cron, "tz", r.Cfg.Timezone, "feed", r.Cfg.CodeRedeem.CodesAPIURL, "jitterSeconds", r.Cfg.CodeRedeem.JitterSeconds)
	} else {
		r.Log.Info("code-redeem disabled by config")
	}

	// Start scheduler before startup pass so a slow startup cannot cause a cron tick
	// (e.g. 00:05 daily check-in) to be missed; per-task mutexes serialize execution.
	sched.Start()
	r.Log.Info("daemon started", "accounts", len(r.Cfg.Accounts))

	if r.Cfg.ShouldRunOnStartup() {
		r.Log.Info("running initial startup pass")
		if r.Cfg.CheckIn.IsEnabled() {
			_ = r.RunCheckIn(ctx)
		}
		if r.Cfg.CodeRedeem.IsEnabled() {
			_ = r.RunCodeRedeem(ctx)
		}
	}

	<-ctx.Done()
	r.Log.Info("shutting down scheduler")
	stopCtx := sched.Stop()
	select {
	case <-stopCtx.Done():
	case <-time.After(15 * time.Second):
		r.Log.Warn("timed out waiting for running jobs to finish")
	}
	return nil
}

func (r *Runner) RunCheckIn(ctx context.Context) error {
	if !r.Cfg.CheckIn.IsEnabled() {
		return nil
	}
	r.checkInMu.Lock()
	defer r.checkInMu.Unlock()

	today := time.Now().In(r.Cfg.Location()).Format("2006-01-02")
	var errs []error

	for _, acc := range r.Cfg.Accounts {
		if ctx.Err() != nil {
			errs = append(errs, ctx.Err())
			break
		}
		if !acc.CheckInEnabled(r.Cfg.CheckIn.IsEnabled()) {
			continue
		}
		if err := r.checkInAccount(ctx, acc, today); err != nil {
			errs = append(errs, fmt.Errorf("checkIn[%s]: %w", acc.Name, err))
		}
	}
	return errors.Join(errs...)
}

func (r *Runner) checkInAccount(ctx context.Context, acc config.AccountConfig, today string) error {
	mu := r.accountLock(acc.Name)
	mu.Lock()
	defer mu.Unlock()

	log := r.Log.With("account", acc.Name, "task", "checkIn")
	tokenHash := cache.TokenHash(acc.AccountToken)

	session, err := r.Client.CreateSKPortSession(ctx, acc.AccountToken)
	if err != nil {
		r.handleAccountError(ctx, acc.Name, tokenHash, "checkIn", err)
		return err
	}

	apps, _, err := r.Client.GetBindings(ctx, session)
	if err != nil {
		r.handleAccountError(ctx, acc.Name, tokenHash, "checkIn", err)
		return err
	}
	r.logStoreErr(log, "clear auth alert", r.Store.ClearAuthAlert(acc.Name))

	bindings := gryphline.ExtractEndfieldBindings(apps)
	if len(bindings) == 0 {
		log.Warn("no Endfield roles bound to account")
		return nil
	}
	r.logStoreErr(log, "sync known roles", r.Store.SyncKnownRoles(acc.Name, toRoleMeta(bindings)))

	var roleErrs []error
	for _, b := range bindings {
		roleHeader := b.Role.SKGameRoleHeader()
		roleLabel := formatRoleLabel(b.Role)

		status, err := r.Client.GetAttendanceStatus(ctx, session, roleHeader)
		if err != nil {
			r.handleAccountError(ctx, acc.Name, tokenHash, "checkIn", err)
			roleErrs = append(roleErrs, err)
			continue
		}

		if status.HasToday {
			log.Info("already checked in today", "role", roleLabel)
			r.logStoreErr(log, "save check-in date", r.Store.SetLastCheckInDate(acc.Name, today))
			if r.shouldNotifyCheckIn(true) {
				if err := r.Discord.SendCheckInSuccess(ctx, acc.Name, roleLabel, true, nil); err != nil {
					log.Warn("failed to send discord notification", "err", err)
				}
			}
			continue
		}

		res, err := r.Client.ClaimAttendanceV2(ctx, session, roleHeader)
		if err != nil {
			r.handleAccountError(ctx, acc.Name, tokenHash, "checkIn", err)
			roleErrs = append(roleErrs, err)
			continue
		}

		r.logStoreErr(log, "save check-in date", r.Store.SetLastCheckInDate(acc.Name, today))
		rewards := formatAwards(res.Awards)
		if res.AlreadyClaimed {
			log.Info("already checked in today (claim response)", "role", roleLabel)
		} else {
			log.Info("daily check-in claimed", "role", roleLabel, "rewards", strings.Join(rewards, ", "))
		}

		if r.shouldNotifyCheckIn(res.AlreadyClaimed) {
			if err := r.Discord.SendCheckInSuccess(ctx, acc.Name, roleLabel, res.AlreadyClaimed, rewards); err != nil {
				log.Warn("failed to send discord notification", "err", err)
			}
		}
	}

	if len(roleErrs) == 0 {
		r.logStoreErr(log, "clear checkIn failure alert", r.Store.ClearFailureAlert(acc.Name, "checkIn"))
		return nil
	}
	return errors.Join(roleErrs...)
}

func (r *Runner) RunCodeRedeem(ctx context.Context) error {
	if !r.Cfg.CodeRedeem.IsEnabled() {
		return nil
	}
	r.codeRedeemMu.Lock()
	defer r.codeRedeemMu.Unlock()

	hasEligible := false
	for _, acc := range r.Cfg.Accounts {
		if acc.CodeRedeemEnabled(r.Cfg.CodeRedeem.IsEnabled()) {
			hasEligible = true
			break
		}
	}
	if !hasEligible {
		return nil
	}

	feedCodes, err := r.FetchCodes(ctx, r.Cfg.CodeRedeem.CodesAPIURL)
	if err != nil {
		r.Log.Warn("failed to fetch gift codes feed", "url", r.Cfg.CodeRedeem.CodesAPIURL, "err", err)
		r.notifyGlobalFailure(ctx, "codesFeed", "Code Feed Fetch", err)
		return fmt.Errorf("fetch codes feed: %w", err)
	}
	r.logStoreErr(r.Log, "clear codesFeed failure alert", r.Store.ClearFailureAlert(globalAccountKey, "codesFeed"))

	if len(feedCodes) == 0 {
		r.Log.Debug("codes feed returned 0 active codes")
		return nil
	}

	r.Log.Debug("fetched active gift codes", "count", len(feedCodes))
	var errs []error
	for _, acc := range r.Cfg.Accounts {
		if ctx.Err() != nil {
			errs = append(errs, ctx.Err())
			break
		}
		if !acc.CodeRedeemEnabled(r.Cfg.CodeRedeem.IsEnabled()) {
			continue
		}
		if err := r.redeemForAccount(ctx, acc, feedCodes); err != nil {
			errs = append(errs, fmt.Errorf("codeRedeem[%s]: %w", acc.Name, err))
		}
	}
	return errors.Join(errs...)
}

func (r *Runner) redeemForAccount(ctx context.Context, acc config.AccountConfig, feedCodes []codes.GiftCode) error {
	mu := r.accountLock(acc.Name)
	mu.Lock()
	defer mu.Unlock()

	log := r.Log.With("account", acc.Name, "task", "codeRedeem")
	tokenHash := cache.TokenHash(acc.AccountToken)
	platforms := acc.EffectivePlatforms(r.Cfg.CodeRedeem.Platforms)

	// Avoid hitting Gryphline on idle hours when all active codes are already cached
	// for every known role and configured platform on this account.
	if r.Store.AllCodesProcessedForKnownRoles(acc.Name, extractCodeStrings(feedCodes), platforms) {
		log.Debug("all active codes already processed for known roles; skipping Gryphline auth")
		return nil
	}

	session, err := r.Client.CreateSKPortSession(ctx, acc.AccountToken)
	if err != nil {
		r.handleAccountError(ctx, acc.Name, tokenHash, "codeRedeem", err)
		return err
	}

	apps, _, err := r.Client.GetBindings(ctx, session)
	if err != nil {
		r.handleAccountError(ctx, acc.Name, tokenHash, "codeRedeem", err)
		return err
	}
	r.logStoreErr(log, "clear auth alert", r.Store.ClearAuthAlert(acc.Name))

	bindings := gryphline.ExtractEndfieldBindings(apps)
	if len(bindings) == 0 {
		log.Warn("no Endfield roles bound to account")
		return nil
	}
	r.logStoreErr(log, "sync known roles", r.Store.SyncKnownRoles(acc.Name, toRoleMeta(bindings)))

	u8Tokens := make(map[string]string)
	var redeemErrs []error

	for _, b := range bindings {
		roleKey := b.Role.SKGameRoleHeader()
		roleLabel := formatRoleLabel(b.Role)

		var pending []codes.GiftCode
		for _, fc := range feedCodes {
			codeStr := strings.TrimSpace(fc.Code)
			if codeStr == "" {
				continue
			}
			if r.Store.IsCodeProcessed(acc.Name, roleKey, codeStr, platforms) {
				continue
			}
			pending = append(pending, fc)
		}
		if len(pending) == 0 {
			continue
		}

		u8Token, ok := u8Tokens[b.ChannelID]
		if !ok {
			u8Token, err = r.Client.CreateU8Token(ctx, acc.AccountToken, b.ChannelID)
			if err != nil {
				r.handleAccountError(ctx, acc.Name, tokenHash, "codeRedeem", err)
				return err
			}
			u8Tokens[b.ChannelID] = u8Token
		}

		for idx, fc := range pending {
			if ctx.Err() != nil {
				redeemErrs = append(redeemErrs, ctx.Err())
				return errors.Join(redeemErrs...)
			}
			if idx > 0 {
				select {
				case <-ctx.Done():
					redeemErrs = append(redeemErrs, ctx.Err())
					return errors.Join(redeemErrs...)
				case <-time.After(1 * time.Second):
				}
			}

			if err := r.redeemSingleCode(ctx, acc, b, roleKey, roleLabel, u8Token, platforms, fc); err != nil {
				redeemErrs = append(redeemErrs, err)
			}
		}
	}

	if len(redeemErrs) == 0 {
		r.logStoreErr(log, "clear codeRedeem failure alert", r.Store.ClearFailureAlert(acc.Name, "codeRedeem"))
		return nil
	}
	return errors.Join(redeemErrs...)
}

func (r *Runner) redeemSingleCode(
	ctx context.Context,
	acc config.AccountConfig,
	b gryphline.EndfieldBinding,
	roleKey, roleLabel, u8Token string,
	platforms []string,
	fc codes.GiftCode,
) error {
	codeStr := strings.TrimSpace(fc.Code)
	log := r.Log.With("account", acc.Name, "role", roleLabel, "code", codeStr)

	toTry := r.Store.PendingPlatforms(acc.Name, roleKey, codeStr, platforms)
	if len(toTry) == 0 {
		return nil
	}

	var (
		lastResp     *gryphline.RedeemResponse
		lastPlatform string
		rejected     []string
	)

	for _, plat := range toTry {
		lastPlatform = plat
		resp, _, err := r.Client.RedeemGiftCode(ctx, gryphline.RedeemRequest{
			ChannelID: b.ChannelID,
			ServerID:  b.Role.ServerID,
			Code:      codeStr,
			Platform:  plat,
			U8Token:   u8Token,
		})
		if err != nil {
			log.Warn("gift code request failed (will retry later)", "platform", plat, "err", err)
			r.notifyRedeemFailure(ctx, acc.Name, roleLabel, codeStr, plat, "Request Failed", err.Error(), fc.Rewards)
			return err
		}
		lastResp = resp

		switch resp.Outcome() {
		case gryphline.RedeemOutcomeSuccess:
			log.Info("gift code redeemed", "platform", plat)
			r.logStoreErr(log, "mark redeemed code", r.Store.MarkCode(acc.Name, roleKey, b.Role.Nickname, b.Role.ServerName, codeStr, cache.CodeRecord{
				Status:     string(gryphline.RedeemOutcomeSuccess),
				Platform:   plat,
				CodeNumber: resp.CodeValue(),
				Message:    resp.Text(),
			}))
			r.logStoreErr(log, "clear redeem failure alert", r.Store.ClearFailureAlert(acc.Name, "redeem:"+codeStr))
			if r.shouldNotifyCodeRedeemSuccess() {
				if err := r.Discord.SendCodeRedeem(ctx, acc.Name, roleLabel, codeStr, plat, "Redeemed", "Sent to in-game mail", fc.Rewards, true); err != nil {
					log.Warn("failed to send discord notification", "err", err)
				}
			}
			return nil

		case gryphline.RedeemOutcomeAlreadyUsed:
			log.Info("gift code already used; caching", "platform", plat, "msg", resp.Text())
			r.logStoreErr(log, "mark already-used code", r.Store.MarkCode(acc.Name, roleKey, b.Role.Nickname, b.Role.ServerName, codeStr, cache.CodeRecord{
				Status:     string(gryphline.RedeemOutcomeAlreadyUsed),
				Platform:   plat,
				CodeNumber: resp.CodeValue(),
				Message:    resp.Text(),
			}))
			r.logStoreErr(log, "clear redeem failure alert", r.Store.ClearFailureAlert(acc.Name, "redeem:"+codeStr))
			return nil

		case gryphline.RedeemOutcomeInvalid:
			log.Info("gift code invalid or expired; caching", "platform", plat, "codeNum", resp.CodeValue(), "msg", resp.Text())
			r.logStoreErr(log, "mark invalid code", r.Store.MarkCode(acc.Name, roleKey, b.Role.Nickname, b.Role.ServerName, codeStr, cache.CodeRecord{
				Status:     string(gryphline.RedeemOutcomeInvalid),
				Platform:   plat,
				CodeNumber: resp.CodeValue(),
				Message:    resp.Text(),
			}))
			r.logStoreErr(log, "clear redeem failure alert", r.Store.ClearFailureAlert(acc.Name, "redeem:"+codeStr))
			return nil

		case gryphline.RedeemOutcomePlatformNotAllowed:
			log.Info("platform rejected for code; trying next platform", "platform", plat, "msg", resp.Text())
			rejected = append(rejected, plat)
			continue

		default:
			detail := resp.Text()
			if detail == "" {
				detail = fmt.Sprintf("HTTP %d (code=%d)", resp.HTTPStatus, resp.CodeValue())
			}
			log.Warn("unexpected redeem response (will retry later)", "platform", plat, "http", resp.HTTPStatus, "codeNum", resp.CodeValue(), "msg", detail)
			r.notifyRedeemFailure(ctx, acc.Name, roleLabel, codeStr, plat, fmt.Sprintf("Failed (code=%d)", resp.CodeValue()), detail, fc.Rewards)
			return fmt.Errorf("redeem %s failed (http=%d code=%d): %s", codeStr, resp.HTTPStatus, resp.CodeValue(), detail)
		}
	}

	// All tried platforms returned PlatformNotAllowed (11009).
	if lastResp != nil && len(rejected) > 0 {
		log.Warn("gift code rejected by all configured platforms; caching tried platforms", "platforms", rejected, "msg", lastResp.Text())
		r.logStoreErr(log, "mark platform-rejected code", r.Store.MarkCode(acc.Name, roleKey, b.Role.Nickname, b.Role.ServerName, codeStr, cache.CodeRecord{
			Status:            string(gryphline.RedeemOutcomePlatformNotAllowed),
			Platform:          lastPlatform,
			RejectedPlatforms: rejected,
			CodeNumber:        lastResp.CodeValue(),
			Message:           lastResp.Text(),
		}))
		if r.shouldNotifyCodeRedeemFailure() {
			if err := r.Discord.SendCodeRedeem(ctx, acc.Name, roleLabel, codeStr, strings.Join(rejected, "/"), "Platform Not Allowed", lastResp.Text(), fc.Rewards, false); err != nil {
				log.Warn("failed to send discord notification", "err", err)
			}
		}
	}
	return nil
}

func (r *Runner) notifyRedeemFailure(ctx context.Context, account, roleLabel, codeStr, platform, status, detail string, rewards []string) {
	if !r.shouldNotifyCodeRedeemFailure() {
		return
	}
	scope := "redeem:" + codeStr
	if !r.Store.ShouldAlertFailure(account, scope, detail, failureAlertCooldown) {
		return
	}
	if err := r.Discord.SendCodeRedeem(ctx, account, roleLabel, codeStr, platform, status, detail, rewards, false); err != nil {
		r.Log.Warn("failed to send discord notification", "account", account, "code", codeStr, "err", err)
		return
	}
	r.logStoreErr(r.Log, "record redeem failure alert", r.Store.RecordFailureAlert(account, scope, detail))
}

func (r *Runner) notifyGlobalFailure(ctx context.Context, scope, taskLabel string, err error) {
	if !r.shouldNotifyCodeRedeemFailure() {
		return
	}
	if !r.Store.ShouldAlertFailure(globalAccountKey, scope, err.Error(), failureAlertCooldown) {
		return
	}
	if nerr := r.Discord.SendFailure(ctx, "System", taskLabel, err.Error()); nerr != nil {
		r.Log.Warn("failed to send failure discord alert", "scope", scope, "err", nerr)
		return
	}
	r.logStoreErr(r.Log, "record global failure alert", r.Store.RecordFailureAlert(globalAccountKey, scope, err.Error()))
}

func (r *Runner) handleAccountError(ctx context.Context, accountName, tokenHash, task string, err error) {
	r.Log.Error("account task failed", "account", accountName, "task", task, "err", err)

	if gryphline.IsAuthError(err) {
		if r.shouldNotifyAuth() && r.Store.ShouldAlertAuth(accountName, tokenHash) {
			if nerr := r.Discord.SendAuthExpired(ctx, accountName, err.Error()); nerr != nil {
				r.Log.Warn("failed to send auth-expired discord alert", "account", accountName, "err", nerr)
				return
			}
			r.logStoreErr(r.Log, "record auth alert", r.Store.RecordAuthAlert(accountName, tokenHash, err.Error()))
		}
		return
	}

	if !r.shouldNotifyTaskFailure(task) {
		return
	}
	if r.Store.ShouldAlertFailure(accountName, task, err.Error(), failureAlertCooldown) {
		if nerr := r.Discord.SendFailure(ctx, accountName, task, err.Error()); nerr != nil {
			r.Log.Warn("failed to send failure discord alert", "account", accountName, "err", nerr)
			return
		}
		r.logStoreErr(r.Log, "record failure alert", r.Store.RecordFailureAlert(accountName, task, err.Error()))
	}
}

func (r *Runner) logStoreErr(log *slog.Logger, op string, err error) {
	if err != nil {
		log.Error("failed to persist cache state", "op", op, "err", err)
	}
}

func (r *Runner) shouldNotifyAuth() bool {
	if r.Discord == nil || !r.Discord.Enabled() {
		return false
	}
	d := r.Cfg.Notifications.Discord
	return d.Mode != "none" || d.EffectiveCheckInMode() != "none" || d.EffectiveCodeRedeemMode() != "none"
}

func (r *Runner) shouldNotifyTaskFailure(task string) bool {
	if r.Discord == nil || !r.Discord.Enabled() {
		return false
	}
	d := r.Cfg.Notifications.Discord
	switch task {
	case "checkIn":
		return d.EffectiveCheckInMode() != "none"
	case "codeRedeem":
		return d.EffectiveCodeRedeemMode() != "none"
	default:
		return d.Mode != "none"
	}
}

func (r *Runner) shouldNotifyCheckIn(alreadyClaimed bool) bool {
	if r.Discord == nil || !r.Discord.Enabled() {
		return false
	}
	if r.Cfg.Notifications.Discord.EffectiveCheckInMode() != "all" {
		return false
	}
	if alreadyClaimed && !r.Cfg.Notifications.Discord.NotifyAlreadyCheckedIn {
		return false
	}
	return true
}

func (r *Runner) shouldNotifyCodeRedeemSuccess() bool {
	return r.Discord != nil && r.Discord.Enabled() && r.Cfg.Notifications.Discord.EffectiveCodeRedeemMode() == "all"
}

func (r *Runner) shouldNotifyCodeRedeemFailure() bool {
	return r.Discord != nil && r.Discord.Enabled() && r.Cfg.Notifications.Discord.EffectiveCodeRedeemMode() != "none"
}

func toRoleMeta(bindings []gryphline.EndfieldBinding) []cache.RoleMeta {
	out := make([]cache.RoleMeta, 0, len(bindings))
	for _, b := range bindings {
		out = append(out, cache.RoleMeta{
			Key:      b.Role.SKGameRoleHeader(),
			Nickname: b.Role.Nickname,
			Server:   b.Role.ServerName,
		})
	}
	return out
}

func formatRoleLabel(role gryphline.GameRole) string {
	if role.Nickname != "" && role.ServerName != "" {
		return fmt.Sprintf("%s (%s)", role.Nickname, role.ServerName)
	}
	if role.Nickname != "" {
		return role.Nickname
	}
	return fmt.Sprintf("%s (%s)", role.RoleID, role.ServerID)
}

func formatAwards(awards []gryphline.AttendanceAward) []string {
	out := make([]string, 0, len(awards))
	for _, a := range awards {
		name := strings.TrimSpace(a.Name)
		if name == "" {
			name = a.ID
		}
		if a.Count > 0 {
			out = append(out, fmt.Sprintf("%s x%d", name, a.Count))
		} else {
			out = append(out, name)
		}
	}
	return out
}

func extractCodeStrings(list []codes.GiftCode) []string {
	out := make([]string, 0, len(list))
	for _, c := range list {
		if s := strings.TrimSpace(c.Code); s != "" {
			out = append(out, s)
		}
	}
	return out
}

func sleepJitter(ctx context.Context, maxSec int, log *slog.Logger, task string) bool {
	if maxSec <= 0 {
		return true
	}
	delay := time.Duration(rand.IntN(maxSec+1)) * time.Second
	if delay == 0 {
		return true
	}
	log.Debug("applying schedule jitter", "task", task, "delay", delay)
	select {
	case <-ctx.Done():
		return false
	case <-time.After(delay):
		return true
	}
}
