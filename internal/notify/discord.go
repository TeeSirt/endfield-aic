package notify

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
	ColorGreen  = 0x2ECC71
	ColorBlue   = 0x3498DB
	ColorOrange = 0xF39C12
	ColorRed    = 0xE74C3C
)

type EmbedField struct {
	Name   string `json:"name"`
	Value  string `json:"value"`
	Inline bool   `json:"inline,omitempty"`
}

type EmbedFooter struct {
	Text string `json:"text"`
}

type Embed struct {
	Title       string       `json:"title,omitempty"`
	Description string       `json:"description,omitempty"`
	Color       int          `json:"color,omitempty"`
	Fields      []EmbedField `json:"fields,omitempty"`
	Footer      *EmbedFooter `json:"footer,omitempty"`
	Timestamp   string       `json:"timestamp,omitempty"`
}

type webhookPayload struct {
	Username string  `json:"username,omitempty"`
	Content  string  `json:"content,omitempty"`
	Embeds   []Embed `json:"embeds,omitempty"`
}

type Discord struct {
	WebhookURL    string
	MentionUserID string
	HTTP          *http.Client
}

func NewDiscord(webhookURL, mentionUserID string) *Discord {
	return &Discord{
		WebhookURL:    strings.TrimSpace(webhookURL),
		MentionUserID: strings.TrimSpace(mentionUserID),
		HTTP:          &http.Client{Timeout: 15 * time.Second},
	}
}

func (d *Discord) Enabled() bool {
	return d != nil && d.WebhookURL != ""
}

func (d *Discord) mention() string {
	if d.MentionUserID == "" {
		return ""
	}
	return fmt.Sprintf("<@%s>", d.MentionUserID)
}

func (d *Discord) SendEmbed(ctx context.Context, ping bool, embed Embed) error {
	if !d.Enabled() {
		return nil
	}
	if embed.Timestamp == "" {
		embed.Timestamp = time.Now().UTC().Format(time.RFC3339)
	}
	if embed.Footer == nil {
		embed.Footer = &EmbedFooter{Text: "endfield-aic"}
	}
	if len(embed.Description) > 4000 {
		embed.Description = embed.Description[:3997] + "..."
	}
	for i := range embed.Fields {
		if len(embed.Fields[i].Value) > 1000 {
			embed.Fields[i].Value = embed.Fields[i].Value[:997] + "..."
		}
		if embed.Fields[i].Value == "" {
			embed.Fields[i].Value = "-"
		}
	}

	payload := webhookPayload{
		Username: "endfield-aic",
		Embeds:   []Embed{embed},
	}
	if ping {
		payload.Content = d.mention()
	}

	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}

	return d.postWithRetry(ctx, body)
}

func (d *Discord) SendCheckInSuccess(ctx context.Context, account, roleLabel string, alreadyClaimed bool, rewards []string) error {
	title := "Endfield Daily Check-In Claimed"
	color := ColorGreen
	desc := "Daily attendance reward claimed."
	if alreadyClaimed {
		title = "Endfield Daily Check-In (Already Claimed)"
		color = ColorBlue
		desc = "Already checked in today."
	}

	fields := []EmbedField{
		{Name: "Account", Value: account, Inline: true},
		{Name: "Role", Value: roleLabel, Inline: true},
	}
	if len(rewards) > 0 {
		fields = append(fields, EmbedField{
			Name:  "Rewards",
			Value: strings.Join(rewards, "\n"),
		})
	}

	return d.SendEmbed(ctx, false, Embed{
		Title:       title,
		Description: desc,
		Color:       color,
		Fields:      fields,
	})
}

func (d *Discord) SendCodeRedeem(ctx context.Context, account, roleLabel, code, platform, status, detail string, rewards []string, isSuccess bool) error {
	title := fmt.Sprintf("Gift Code Redeemed: %s", code)
	color := ColorGreen
	ping := false
	if !isSuccess {
		title = fmt.Sprintf("Gift Code Failed: %s", code)
		color = ColorOrange
	}

	fields := []EmbedField{
		{Name: "Account", Value: account, Inline: true},
		{Name: "Role", Value: roleLabel, Inline: true},
		{Name: "Platform", Value: platform, Inline: true},
		{Name: "Result", Value: status, Inline: true},
	}
	if len(rewards) > 0 {
		fields = append(fields, EmbedField{
			Name:  "Rewards",
			Value: strings.Join(rewards, ", "),
		})
	}
	if detail != "" {
		fields = append(fields, EmbedField{
			Name:  "Detail",
			Value: detail,
		})
	}

	return d.SendEmbed(ctx, ping, Embed{
		Title:  title,
		Color:  color,
		Fields: fields,
	})
}

func (d *Discord) SendAuthExpired(ctx context.Context, account, errDetail string) error {
	return d.SendEmbed(ctx, true, Embed{
		Title:       "ACCOUNT_TOKEN Expired / Invalid",
		Description: "Please copy a fresh `ACCOUNT_TOKEN` from SKPort and update `config.json`.",
		Color:       ColorRed,
		Fields: []EmbedField{
			{Name: "Account", Value: account, Inline: true},
			{Name: "Error", Value: errDetail},
		},
	})
}

func (d *Discord) SendFailure(ctx context.Context, account, task, errDetail string) error {
	return d.SendEmbed(ctx, true, Embed{
		Title: fmt.Sprintf("Endfield %s Failed", task),
		Color: ColorRed,
		Fields: []EmbedField{
			{Name: "Account", Value: account, Inline: true},
			{Name: "Task", Value: task, Inline: true},
			{Name: "Error", Value: errDetail},
		},
	})
}

func (d *Discord) SendTest(ctx context.Context) error {
	return d.SendEmbed(ctx, false, Embed{
		Title:       "endfield-aic Webhook Test",
		Description: "Discord Webhook connection verified.",
		Color:       ColorGreen,
	})
}

func (d *Discord) postWithRetry(ctx context.Context, body []byte) error {
	httpClient := d.HTTP
	if httpClient == nil {
		httpClient = http.DefaultClient
	}

	for attempt := 0; attempt < 2; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, d.WebhookURL, bytes.NewReader(body))
		if err != nil {
			return fmt.Errorf("discord webhook request failed: invalid webhook URL")
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("User-Agent", "endfield-aic/0.1")

		resp, err := httpClient.Do(req)
		if err != nil {
			var uerr *url.Error
			if errors.As(err, &uerr) {
				return fmt.Errorf("discord webhook %s failed: %w", uerr.Op, uerr.Err)
			}
			return fmt.Errorf("discord webhook request failed: %w", err)
		}
		respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		resp.Body.Close()

		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			return nil
		}
		if resp.StatusCode == http.StatusTooManyRequests && attempt == 0 {
			wait := 2 * time.Second
			if ra := resp.Header.Get("Retry-After"); ra != "" {
				if sec, err := strconv.ParseFloat(ra, 64); err == nil && sec > 0 && sec <= 30 {
					wait = time.Duration(sec * float64(time.Second))
				}
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(wait):
				continue
			}
		}
		return fmt.Errorf("discord webhook HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(respBody)))
	}
	return nil
}
