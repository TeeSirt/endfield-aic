# endfield-aic

[![License: MITNC-1.0](https://img.shields.io/badge/License-MITNC--1.0-red.svg)](LICENSE)

[English](README.md) | 繁體中文

輕量級 **《明日方舟：終末地》（Arknights: Endfield）** Go 背景自動化工具（Gryphline / SKPort）：支援每日自動簽到、自動領取禮包碼與 Discord Webhook 通知，並提供極簡多架構 Docker 映像檔。

> **免責聲明**：本專案為非官方社群工具，與鷹角網路（Hypergryph）、Gryphline 或 SKPort 無任何關聯。《明日方舟：終末地》（Arknights: Endfield）、Gryphline、SKPort 等名稱與相關商標均歸鷹角網路／Gryphline 所有。使用第三方自動化工具可能違反遊戲服務條款，請自行評估並承擔風險。

---

## 功能特色

- **每日自動簽到（`checkIn`）**：使用 V2 簽名依排程自動領取 SKPort 每日簽到獎勵。
- **自動兌換禮包碼（`codeRedeem`）**：每小時（含隨機 jitter，可自訂來源網址與排程）禮貌輪詢 [`api.ennead.cc/codes/endfield`](https://api.ennead.cc/codes/endfield)，偵測到新禮包碼時自動兌換。
- **平台自動備援**：預設 `platforms: ["iOS", "Windows"]`，遇到平台限定碼（如 `ENDFIELD4PC` 回傳 `11009`）會自動切換下一個平台重試。
- **模組化開關與多帳號**：簽到與禮包碼可於全域或單一帳號分別開關，單一容器即可管理多個帳號。
- **狀態持久化（`data/cache.json`）**：依帳號與角色記錄已處理過的禮包碼；沒有新碼時不會向 Gryphline 發送任何請求，也不會盲目重試。
- **Discord Webhook 通知**：回報簽到結果（`all` / `failures` / `none`）、禮包碼兌換結果，以及去重的 Token 過期與錯誤告警。
- **極簡容器**：單一 Go 靜態執行檔，非 root 權限，支援 `linux/amd64` 與 `linux/arm64`（約 15 MB）。

---

## 快速開始（Docker Compose）

### 方式 A：直接拉取預建映像檔（推薦）

```bash
mkdir -p endfield-aic/data
cd endfield-aic
curl -fsSLO https://raw.githubusercontent.com/UnderLotus/endfield-aic/main/docker-compose.yml
curl -fsSL https://raw.githubusercontent.com/UnderLotus/endfield-aic/main/example.config.json -o config.json
```

編輯 `config.json` 填入 `ACCOUNT_TOKEN`（取得步驟見下方）與選填的 Discord Webhook 網址後啟動：

```bash
docker compose up -d
docker compose logs -f
```

### 方式 B：從 GitHub 原始碼自行建置

```bash
git clone https://github.com/UnderLotus/endfield-aic.git
cd endfield-aic
cp example.config.json config.json
# 編輯 config.json
```

將 `docker-compose.yml` 中的 `build: .` 取消註解（並註解掉 `image:`），接著執行：

```bash
docker compose up -d --build
```

### 目錄權限說明

容器以非 root 使用者（`UID 1000`）執行，請確保掛載的 `./data` 目錄允許 UID `1000` 寫入（例如 `chown 1000:1000 data`），以保存 `cache.json`。

---

## 如何取得 `ACCOUNT_TOKEN`

`game.skport.com` 的 `ACCOUNT_TOKEN` 是受保護的 `HttpOnly` Cookie，無法用網頁 Console 指令讀取，請直接從瀏覽器「開發者工具」複製一次即可。

> **注意事項**：
> - 請確認複製的是 **`ACCOUNT_TOKEN`**，**不要複製 `SK_OAUTH_CRED_KEY`**（後者只是短期 SKPort 工作階段憑證，無法續期也無法兌換禮包碼）。
> - 複製完成後**請勿在網頁上按「登出」**，否則該 Token 會立刻失效。
> - **請妥善保管** `ACCOUNT_TOKEN`，不要截圖或外流，它等同於你的帳號登入憑證。
> - **不需要手動解碼**：複製出來的值就算含有 `%2F`、`%2B`、`%3D` 等字元，直接原樣貼上即可，程式會自動處理 URL Decode。

### Chrome / Edge / Brave

1. 開啟 [https://game.skport.com/endfield/sign-in](https://game.skport.com/endfield/sign-in) 並登入你的 Gryphline / SKPort 帳號。
2. 開啟**開發者工具（DevTools）**：
   - **Windows / Linux**：按 `F12`（或 `Ctrl + Shift + I`）
   - **macOS**：按 `Cmd + Option + I`
3. 保持開發者工具開啟狀態，**重新整理頁面**（`F5` / `Cmd + R`），確保完整載入 Cookie。
4. 點選上方分頁的 **Application（應用程式）**（若被隱藏可點右側 `>>` 展開）。
5. 在左側欄找到 **Storage（儲存空間）** → 展開 **Cookies** → 點選 **`https://game.skport.com`**（或 `.skport.com`）。
6. 在列表中找到 **`ACCOUNT_TOKEN`**（可直接在上方 Filter 篩選欄輸入 `ACCOUNT_TOKEN`）。
7. 點一下 **`ACCOUNT_TOKEN`** 那一列，在下方 **Cookie Value** 區複製完整內容（或雙擊 **Value** 欄位按 `Ctrl+C` / `Cmd+C`）。

> **在 Application → Cookies 裡找不到 `ACCOUNT_TOKEN`？**
> 1. 改看 **Network（網路）** 分頁：保持開發者工具開啟並重整頁面（`F5` / `Cmd + R`），在篩選框輸入 `account_token`，點開該請求，從 **Request Headers → `Cookie`** 裡複製 `ACCOUNT_TOKEN=` 後面到分號 `;` 為止的值。
> 2. 如果只看到 `SK_OAUTH_CRED_KEY`、完全沒有 `ACCOUNT_TOKEN`，代表先前的 `ACCOUNT_TOKEN` 已失效或未在當前網域寫入；在網頁上**登出後重新登入**就會重新核發一個新的 `ACCOUNT_TOKEN`。

### Firefox

1. 開啟 [https://game.skport.com/endfield/sign-in](https://game.skport.com/endfield/sign-in) 並登入帳號。
2. 按 `F12`（macOS 為 `Cmd + Option + I`）開啟開發者工具並重整頁面。
3. 切換到 **Storage（儲存空間）** 分頁 → 展開 **Cookies** → 點選 **`https://game.skport.com`**。
4. 找到 **`ACCOUNT_TOKEN`**，點選後複製其 **Value（值）**。

### Safari（macOS）

1. 若尚未啟用開發者工具：打開 **Safari → 設定 → 進階**，勾選 **「顯示網頁開發者的功能」**。
2. 開啟 [https://game.skport.com/endfield/sign-in](https://game.skport.com/endfield/sign-in) 並登入帳號。
3. 點選上方選單列的 **開發 → 顯示網頁檢閱器**（`Cmd + Option + I`）並重整頁面。
4. 切換到 **儲存空間（Storage）** → **Cookies** → 點選 **`game.skport.com`**（或 `skport.com`）。
5. 找到 **`ACCOUNT_TOKEN`** 並複製其 **值（Value）**。

---

## 設定檔說明（`config.json`）

完整範例請參考 [`example.config.json`](example.config.json)。`accountToken` 與 `webhookUrl` 皆支援 `${ENV_VAR}` 環境變數替換語法。

| 欄位 | 預設值 | 說明 |
|---|---|---|
| `timezone` | `"Asia/Taipei"` | 排程使用的 IANA 時區（未填時讀取 `TZ` 環境變數）。 |
| `logLevel` | `"info"` | 日誌等級：`debug`、`info`、`warn`、`error`。 |
| `dataDir` | `"/data"`（Docker）／`"./data"` | 存放 `cache.json` 的目錄。 |
| `runOnStartup` | `true` | 啟動容器時立即執行一次已啟用的任務。 |
| `checkIn.enabled` | `true` | 每日簽到總開關。 |
| `checkIn.cron` | `"5 0 * * *"` | 標準 5 欄 cron 表達式（亦支援 `@every ...`）。 |
| `checkIn.jitterSeconds` | `60` | 排程觸發時的隨機延遲秒數（0..N）。 |
| `codeRedeem.enabled` | `true` | 自動兌換禮包碼總開關。 |
| `codeRedeem.cron` | `"0 * * * *"` | 禮包碼輪詢排程（請保持禮貌，建議 30–60 分鐘）。 |
| `codeRedeem.codesApiUrl` | `"https://api.ennead.cc/codes/endfield"` | 禮包碼公開 API 網址。 |
| `codeRedeem.platforms` | `["iOS", "Windows"]` | 依序嘗試的兌換平台（遇到平台限定碼 `11009` 會自動換下一個）。 |
| `notifications.discord.enabled` | `false` | 是否啟用 Discord Webhook 通知。 |
| `notifications.discord.webhookUrl` | `""` | Discord Webhook 網址（支援 `${ENV_VAR}`）。 |
| `notifications.discord.mode` | `"all"` | 全域通知模式：`"all"`（全部通知）、`"failures"`（僅通知失敗與 Token 過期）、`"none"`（關閉）。 |
| `notifications.discord.checkInMode` | `""` | 選填：單獨覆寫簽到通知模式（`"all"` / `"failures"` / `"none"`），留空則繼承 `mode`。 |
| `notifications.discord.codeRedeemMode` | `""` | 選填：單獨覆寫禮包碼通知模式（`"all"` / `"failures"` / `"none"`），留空則繼承 `mode`。 |
| `notifications.discord.notifyAlreadyCheckedIn` | `false` | 今日已簽到過時是否仍送通知。 |
| `notifications.discord.mentionUserId` | `""` | 選填：發生錯誤或 Token 過期時要 tag 的 Discord 使用者 ID。 |
| `accounts[]` | 必填 | 帳號陣列：`{ name, accountToken, checkIn?, codeRedeem?, platforms? }`。 |

---

## 本機 CLI 指令

```bash
# 編譯
go build -o endfield-aic ./cmd/endfield-aic

# 啟動排程常駐模式（預設）
./endfield-aic daemon -config config.json

# 單次執行後結束（適合系統排程或 GitHub Actions）
./endfield-aic run -config config.json
./endfield-aic run -config config.json --check-in
./endfield-aic run -config config.json --code-redeem

# 連線實測（會自動讀取環境變數或 .env 中的 ACCOUNT_TOKEN / DISCORD_WEBHOOK_URL）
ACCOUNT_TOKEN="..." ./endfield-aic smoke --claim --redeem ENDFIELDGIFT
```

---

## 參考來源

- 禮包碼公開 API：[`api.ennead.cc`](https://api.ennead.cc/codes/endfield)（[OpenGachaCodes](https://github.com/torikushiii/OpenGachaCodes)）
- 協議研究參考：[ScobbleQ/Endvoyant](https://github.com/ScobbleQ/Endvoyant)、[AixLnyt/skport-api-docs](https://github.com/AixLnyt/skport-api-docs)（本專案為獨立重寫實作，未複製任何上游程式碼）

## 授權條款

本專案採用 [MIT + NO CLAUDE License (MITNC-1.0)](LICENSE)（`SPDX-License-Identifier: LicenseRef-MITNC-1.0`）授權。
