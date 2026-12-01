package notify

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/smtp"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Config stores notification channel credentials and endpoints.
type Config struct {
	WeComWebhook     string `json:"wecom_webhook"`
	WebhookURL       string `json:"webhook_url"`
	TelegramBotToken string `json:"telegram_bot_token"`
	TelegramChatID   string `json:"telegram_chat_id"`
	DingTalkWebhook  string `json:"dingtalk_webhook"`
	DingTalkSecret   string `json:"dingtalk_secret"`
	FeishuWebhook    string `json:"feishu_webhook"`
	FeishuSecret     string `json:"feishu_secret"`
	BarkURL          string `json:"bark_url"`
	SMTPHost         string `json:"smtp_host"`
	SMTPPort         int    `json:"smtp_port"`
	SMTPUser         string `json:"smtp_user"`
	SMTPPass         string `json:"smtp_pass"`
	SMTPTo           string `json:"smtp_to"`
}

// Event describes a backup/restore notification payload.
type Event struct {
	Title     string    `json:"title"`
	Message   string    `json:"message"`
	Status    string    `json:"status"` // success | failed | info
	Project   string    `json:"project"`
	ServerID  string    `json:"server_id"`
	Timestamp time.Time `json:"timestamp"`
}

// SecretPtrs returns pointers to every credential/webhook field that should be encrypted at rest and masked in API responses.
func (c *Config) SecretPtrs() []*string {
	return []*string{
		&c.WeComWebhook,
		&c.WebhookURL,
		&c.TelegramBotToken,
		&c.DingTalkWebhook,
		&c.DingTalkSecret,
		&c.FeishuWebhook,
		&c.FeishuSecret,
		&c.BarkURL,
		&c.SMTPPass,
	}
}

// Send dispatches an Event to every configured notification channel, returning combined errors if any fail.
func Send(ctx context.Context, cfg Config, ev Event) error {
	return SendWithClient(ctx, cfg, ev, &http.Client{Timeout: 15 * time.Second})
}

// SendWithClient dispatches an Event using a caller-provided HTTP client (useful for testing).
func SendWithClient(ctx context.Context, cfg Config, ev Event, client *http.Client) error {
	if ev.Timestamp.IsZero() {
		ev.Timestamp = time.Now()
	}
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	var errs []string

	if u := strings.TrimSpace(cfg.WeComWebhook); u != "" {
		color := "info"
		switch ev.Status {
		case "failed":
			color = "warning"
		case "info":
			color = "comment"
		}
		md := fmt.Sprintf("### <font color=\"%s\">%s</font>\n> 节点: **%s**\n> 项目: **%s**\n> 状态: `%s`\n> 时间: `%s`\n\n%s",
			color, ev.Title, ev.ServerID, ev.Project, ev.Status, ev.Timestamp.Format("2006-01-02 15:04:05"), ev.Message)
		if err := postJSON(ctx, client, u, map[string]any{
			"msgtype":  "markdown",
			"markdown": map[string]string{"content": md},
		}, checkErrcodeResponse); err != nil {
			errs = append(errs, "wecom: "+err.Error())
		}
	}

	if u := strings.TrimSpace(cfg.WebhookURL); u != "" {
		if err := postJSON(ctx, client, u, ev, nil); err != nil {
			errs = append(errs, "webhook: "+err.Error())
		}
	}

	if cfg.TelegramBotToken != "" && cfg.TelegramChatID != "" {
		apiURL := fmt.Sprintf("https://api.telegram.org/bot%s/sendMessage", cfg.TelegramBotToken)
		text := fmt.Sprintf("*%s*\nServer: `%s`\nProject: `%s`\nStatus: `%s`\n%s",
			ev.Title, ev.ServerID, ev.Project, ev.Status, ev.Message)
		if err := postJSON(ctx, client, apiURL, map[string]any{
			"chat_id":    cfg.TelegramChatID,
			"text":       text,
			"parse_mode": "Markdown",
		}, checkTelegramResponse); err != nil {
			errs = append(errs, "telegram: "+err.Error())
		}
	}

	if u := strings.TrimSpace(cfg.DingTalkWebhook); u != "" {
		targetURL := u
		if sec := strings.TrimSpace(cfg.DingTalkSecret); sec != "" {
			targetURL = signDingTalkURL(u, sec, ev.Timestamp)
		}
		content := fmt.Sprintf("[%s] %s\n服务器: %s\n项目: %s\n%s", strings.ToUpper(ev.Status), ev.Title, ev.ServerID, ev.Project, ev.Message)
		if err := postJSON(ctx, client, targetURL, map[string]any{
			"msgtype": "text",
			"text":    map[string]string{"content": content},
		}, checkErrcodeResponse); err != nil {
			errs = append(errs, "dingtalk: "+err.Error())
		}
	}

	if u := strings.TrimSpace(cfg.FeishuWebhook); u != "" {
		content := fmt.Sprintf("%s\n服务器: %s\n项目: %s\n状态: %s\n%s", ev.Title, ev.ServerID, ev.Project, ev.Status, ev.Message)
		payload := map[string]any{
			"msg_type": "text",
			"content":  map[string]string{"text": content},
		}
		if sec := strings.TrimSpace(cfg.FeishuSecret); sec != "" {
			ts := strconv.FormatInt(ev.Timestamp.Unix(), 10)
			payload["timestamp"] = ts
			payload["sign"] = signFeishu(ts, sec)
		}
		if err := postJSON(ctx, client, u, payload, checkFeishuResponse); err != nil {
			errs = append(errs, "feishu: "+err.Error())
		}
	}

	if u := strings.TrimSpace(cfg.BarkURL); u != "" {
		barkEndpoint := strings.TrimRight(u, "/") + "/" + url.PathEscape(ev.Title) + "/" + url.PathEscape(ev.Message)
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, barkEndpoint, nil)
		if err != nil {
			errs = append(errs, "bark: "+err.Error())
		} else if resp, rErr := client.Do(req); rErr != nil {
			errs = append(errs, "bark: "+rErr.Error())
		} else {
			body, _ := io.ReadAll(io.LimitReader(resp.Body, 16*1024))
			_ = resp.Body.Close()
			if resp.StatusCode >= 300 {
				errs = append(errs, fmt.Sprintf("bark: HTTP %d", resp.StatusCode))
			} else if len(body) > 0 {
				var bRes struct {
					Code    int    `json:"code"`
					Message string `json:"message"`
				}
				if json.Unmarshal(body, &bRes) == nil && bRes.Code != 0 && bRes.Code != 200 {
					errs = append(errs, fmt.Sprintf("bark: %d %s", bRes.Code, bRes.Message))
				}
			}
		}
	}

	if cfg.SMTPHost != "" && cfg.SMTPTo != "" {
		if err := sendEmail(cfg, ev); err != nil {
			errs = append(errs, "smtp: "+err.Error())
		}
	}

	if len(errs) > 0 {
		return errors.New(strings.Join(errs, "; "))
	}
	return nil
}

func postJSON(ctx context.Context, client *http.Client, targetURL string, payload any, validator func([]byte) error) error {
	b, _ := json.Marshal(payload)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, targetURL, bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	if resp.StatusCode >= 300 {
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	if validator != nil && len(body) > 0 {
		return validator(body)
	}
	return nil
}

func checkErrcodeResponse(body []byte) error {
	var res struct {
		ErrCode int    `json:"errcode"`
		ErrMsg  string `json:"errmsg"`
	}
	if json.Unmarshal(body, &res) == nil && res.ErrCode != 0 {
		return fmt.Errorf("errcode %d: %s", res.ErrCode, res.ErrMsg)
	}
	return nil
}

func checkFeishuResponse(body []byte) error {
	var res struct {
		Code       int    `json:"code"`
		Msg        string `json:"msg"`
		StatusCode int    `json:"StatusCode"`
	}
	if json.Unmarshal(body, &res) == nil {
		if res.Code != 0 {
			return fmt.Errorf("code %d: %s", res.Code, res.Msg)
		}
		if res.StatusCode != 0 {
			return fmt.Errorf("status %d: %s", res.StatusCode, res.Msg)
		}
	}
	return nil
}

func checkTelegramResponse(body []byte) error {
	var res struct {
		OK          bool   `json:"ok"`
		Description string `json:"description"`
	}
	if json.Unmarshal(body, &res) == nil && !res.OK {
		return fmt.Errorf("telegram error: %s", res.Description)
	}
	return nil
}

func signDingTalkURL(rawURL, secret string, now time.Time) string {
	ts := strconv.FormatInt(now.UnixMilli(), 10)
	strToSign := ts + "\n" + secret
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(strToSign))
	sign := url.QueryEscape(base64.StdEncoding.EncodeToString(mac.Sum(nil)))
	sep := "?"
	if strings.Contains(rawURL, "?") {
		sep = "&"
	}
	return rawURL + sep + "timestamp=" + ts + "&sign=" + sign
}

func signFeishu(ts, secret string) string {
	strToSign := ts + "\n" + secret
	mac := hmac.New(sha256.New, []byte(strToSign))
	return base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

func sendEmail(cfg Config, ev Event) error {
	port := cfg.SMTPPort
	if port <= 0 {
		port = 587
	}
	addr := fmt.Sprintf("%s:%d", cfg.SMTPHost, port)
	from := cfg.SMTPUser
	if from == "" {
		from = "dockvault@localhost"
	}
	msg := fmt.Sprintf("From: %s\r\nTo: %s\r\nSubject: [DockVault] %s\r\nContent-Type: text/plain; charset=UTF-8\r\n\r\nServer: %s\nProject: %s\nStatus: %s\nTime: %s\n\n%s\n",
		from, cfg.SMTPTo, ev.Title, ev.ServerID, ev.Project, ev.Status, ev.Timestamp.Format(time.RFC3339), ev.Message)

	var auth smtp.Auth
	if cfg.SMTPUser != "" && cfg.SMTPPass != "" {
		auth = smtp.PlainAuth("", cfg.SMTPUser, cfg.SMTPPass, cfg.SMTPHost)
	}

	if port == 465 {
		conn, err := tls.Dial("tcp", addr, &tls.Config{ServerName: cfg.SMTPHost}) //nolint:gosec
		if err != nil {
			return err
		}
		c, err := smtp.NewClient(conn, cfg.SMTPHost)
		if err != nil {
			return err
		}
		defer c.Close()
		if auth != nil {
			if err := c.Auth(auth); err != nil {
				return err
			}
		}
		if err := c.Mail(from); err != nil {
			return err
		}
		if err := c.Rcpt(cfg.SMTPTo); err != nil {
			return err
		}
		w, err := c.Data()
		if err != nil {
			return err
		}
		if _, err := w.Write([]byte(msg)); err != nil {
			return err
		}
		return w.Close()
	}

	return smtp.SendMail(addr, auth, from, []string{cfg.SMTPTo}, []byte(msg))
}
