# endfield-aic

[![License: MITNC-1.0](https://img.shields.io/badge/License-MITNC--1.0-red.svg)](LICENSE)

English | [繁體中文](README.zh-TW.md)

Lightweight Go daemon for **Arknights: Endfield** (Gryphline / SKPort): automated daily check-in, gift-code redemption, and Discord Webhook notifications, packaged as a minimal multi-arch Docker image.

> **Disclaimer**: This is an unofficial community tool and is not affiliated with Hypergryph, Gryphline, or SKPort. *Arknights: Endfield*, *Gryphline*, *SKPort*, and related names/trademarks belong to Hypergryph / Gryphline. Using third-party automation may violate the game's Terms of Service. Use at your own risk.

---

## Features

- **Automated Daily Check-In (`checkIn`)**: Claims SKPort daily attendance rewards on schedule using V2 signing.
- **Automated Gift-Code Redemption (`codeRedeem`)**: Politely polls [`api.ennead.cc/codes/endfield`](https://api.ennead.cc/codes/endfield) (default every hour with random jitter; configurable URL & schedule) and redeems unseen codes automatically.
- **Automatic Platform Fallback**: Default `platforms: ["iOS", "Windows"]` automatically retries platform-locked codes (such as `ENDFIELD4PC`) on the next configured platform when rejected (`code 11009`).
- **Modular Switches & Multi-Account**: Toggle `checkIn` and `codeRedeem` globally or per account; run multiple accounts in one container.
- **Persistent State (`data/cache.json`)**: Tracks processed codes per account & role so idle polls make zero requests to Gryphline and codes are never retried blindly.
- **Discord Webhook Notifications**: Reports check-in results (`all` / `failures` / `none`), gift-code redemptions, and deduplicated token-expiry / failure alerts.
- **Minimal Container**: Single static Go binary in a non-root `linux/amd64` + `linux/arm64` Alpine image (~15 MB).

---

## Quick Start (Docker Compose)

### Option A: Pull Prebuilt Image (Recommended)

```bash
mkdir -p endfield-aic/data
cd endfield-aic
curl -fsSLO https://raw.githubusercontent.com/UnderLotus/endfield-aic/main/docker-compose.yml
curl -fsSL https://raw.githubusercontent.com/UnderLotus/endfield-aic/main/example.config.json -o config.json
```

Edit `config.json` with your `ACCOUNT_TOKEN` (see [Obtaining Your `ACCOUNT_TOKEN`](#obtaining-your-account_token)) and optional Discord Webhook URL, then start:

```bash
docker compose up -d
docker compose logs -f
```

### Option B: Build from Source

```bash
git clone https://github.com/UnderLotus/endfield-aic.git
cd endfield-aic
cp example.config.json config.json
# Edit config.json
```

In `docker-compose.yml`, uncomment `build: .` (and comment out `image: ...`), then run:

```bash
docker compose up -d --build
```

### Volume Permissions Note

The container runs as a non-root user (`UID 1000`). Make sure the mounted `./data` directory is writable by UID `1000` (e.g. `chown 1000:1000 data`) so `cache.json` can be persisted.

---

## Obtaining Your `ACCOUNT_TOKEN`

`ACCOUNT_TOKEN` is stored as an `HttpOnly` cookie on `game.skport.com`, so browser console scripts cannot read it directly — copy it once from Developer Tools.

> **Important**:
> - Look specifically for **`ACCOUNT_TOKEN`** — do **not** copy `SK_OAUTH_CRED_KEY` (that is only a short-lived SKPort session credential and cannot refresh sessions or redeem gift codes).
> - **Do not click "Log out"** on SKPort after copying, or the token will be invalidated.
> - **Do not share** your `ACCOUNT_TOKEN` with anyone — it grants access to your Gryphline / SKPort session.
> - **No manual URL-decoding needed**: if the copied value contains `%2F`, `%2B`, or `%3D`, paste it as-is; `endfield-aic` decodes it automatically.

### Chrome / Edge / Brave

1. Open [https://game.skport.com/endfield/sign-in](https://game.skport.com/endfield/sign-in) and log in to your Gryphline / SKPort account.
2. Open **Developer Tools**:
   - **Windows / Linux**: Press `F12` (or `Ctrl + Shift + I`)
   - **macOS**: Press `Cmd + Option + I`
3. **Reload the page** (`F5` / `Cmd + R`) with DevTools open so all cookies populate.
4. Click the **Application** tab in the top bar of DevTools (click `>>` if hidden).
5. In the left sidebar under **Storage**, expand **Cookies** and click **`https://game.skport.com`** (or `.skport.com`).
6. Find the row named **`ACCOUNT_TOKEN`** (you can type `ACCOUNT_TOKEN` in the **Filter** box).
7. Click the **`ACCOUNT_TOKEN`** row, then copy the full text from **Cookie Value** at the bottom (or double-click the **Value** column and press `Ctrl+C` / `Cmd+C`).

> **Can't find `ACCOUNT_TOKEN` in Application → Cookies?**
> 1. Try the **Network** tab instead: keep DevTools open on **Network**, reload the page (`F5` / `Cmd + R`), type `account_token` in the filter box, click the matching request, and copy the value after `ACCOUNT_TOKEN=` in **Request Headers → `Cookie`** (up to the `;`).
> 2. If you only see `SK_OAUTH_CRED_KEY` and no `ACCOUNT_TOKEN` anywhere, log out and log back in on the sign-in page — a fresh `ACCOUNT_TOKEN` cookie is issued at login.

### Firefox

1. Open [https://game.skport.com/endfield/sign-in](https://game.skport.com/endfield/sign-in) and log in.
2. Open **Developer Tools** (`F12` / `Cmd + Option + I`) and reload the page.
3. Click the **Storage** tab → expand **Cookies** → click **`https://game.skport.com`**.
4. Find **`ACCOUNT_TOKEN`**, select the row, and copy its **Value**.

### Safari (macOS)

1. Enable developer tools once: **Safari → Settings → Advanced →** check **"Show features for web developers"**.
2. Open [https://game.skport.com/endfield/sign-in](https://game.skport.com/endfield/sign-in) and log in.
3. In the menu bar click **Develop → Show Web Inspector** (`Cmd + Option + I`) and reload the page.
4. Open the **Storage** tab → **Cookies** → select **`game.skport.com`** (or `skport.com`).
5. Find **`ACCOUNT_TOKEN`** and copy its **Value**.

---

## Configuration (`config.json`)

See [`example.config.json`](example.config.json). Both `accountToken` and `webhookUrl` support explicit `${ENV_VAR}` placeholders if you prefer passing secrets through environment variables.

| Key | Default | Description |
|---|---|---|
| `timezone` | `"Asia/Taipei"` | IANA timezone for cron schedules (`TZ` env fallback). |
| `logLevel` | `"info"` | `debug`, `info`, `warn`, or `error`. |
| `dataDir` | `"/data"` (Docker) / `"./data"` | Directory where `cache.json` is persisted. |
| `runOnStartup` | `true` | Run enabled tasks immediately when the daemon starts. |
| `checkIn.enabled` | `true` | Master toggle for daily check-in. |
| `checkIn.cron` | `"5 0 * * *"` | 5-field cron expression (or `@every ...`). |
| `checkIn.jitterSeconds` | `60` | Random delay (0..N seconds) on scheduled triggers. |
| `codeRedeem.enabled` | `true` | Master toggle for gift-code redemption. |
| `codeRedeem.cron` | `"0 * * * *"` | Poll schedule (keep polite, e.g. 30–60 min). |
| `codeRedeem.codesApiUrl` | `"https://api.ennead.cc/codes/endfield"` | Public gift-code JSON feed URL. |
| `codeRedeem.platforms` | `["iOS", "Windows"]` | Platforms tried in order if a code is platform-locked (`11009`). |
| `notifications.discord.enabled` | `false` | Enable Discord Webhook notifications. |
| `notifications.discord.webhookUrl` | `""` | Discord Webhook URL (supports `${ENV_VAR}`). |
| `notifications.discord.mode` | `"all"` | Default notification mode: `"all"` (successes + failures), `"failures"` (only failures & expired tokens), or `"none"`. |
| `notifications.discord.checkInMode` | `""` | Optional override for check-in (`"all"`, `"failures"`, `"none"`); inherits `mode` when empty. |
| `notifications.discord.codeRedeemMode` | `""` | Optional override for code redemption (`"all"`, `"failures"`, `"none"`); inherits `mode` when empty. |
| `notifications.discord.notifyAlreadyCheckedIn` | `false` | Send embed even when today's check-in was already claimed. |
| `notifications.discord.mentionUserId` | `""` | Optional Discord user ID pinged on failures / expired tokens. |
| `accounts[]` | required | Array of `{ name, accountToken, checkIn?, codeRedeem?, platforms? }`. |

---

## CLI Usage (Local Go Binary)

```bash
# Build
go build -o endfield-aic ./cmd/endfield-aic

# Run scheduled daemon (default)
./endfield-aic daemon -config config.json

# Run a single pass and exit (useful for cron / GitHub Actions)
./endfield-aic run -config config.json
./endfield-aic run -config config.json --check-in
./endfield-aic run -config config.json --code-redeem

# Live smoke test (reads ACCOUNT_TOKEN / DISCORD_WEBHOOK_URL from env or .env)
ACCOUNT_TOKEN="..." ./endfield-aic smoke --claim --redeem ENDFIELDGIFT
```

---

## References

- Gift code API: [`api.ennead.cc`](https://api.ennead.cc/codes/endfield) ([OpenGachaCodes](https://github.com/torikushiii/OpenGachaCodes))
- Protocol research: [ScobbleQ/Endvoyant](https://github.com/ScobbleQ/Endvoyant), [AixLnyt/skport-api-docs](https://github.com/AixLnyt/skport-api-docs) (clean-room reimplementation; no upstream code copied)

## License

Licensed under the [MIT + NO CLAUDE License (MITNC-1.0)](LICENSE) (`SPDX-License-Identifier: LicenseRef-MITNC-1.0`).
