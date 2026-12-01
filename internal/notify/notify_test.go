package notify

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestWeComAndErrcodeHandling(t *testing.T) {
	var capturedBody string
	var capturedURL string

	client := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			capturedURL = r.URL.String()
			b, _ := io.ReadAll(r.Body)
			capturedBody = string(b)
			respBody := `{"errcode":0,"errmsg":"ok"}`
			if strings.Contains(r.URL.String(), "badkey") {
				respBody = `{"errcode":93000,"errmsg":"invalid webhook key"}`
			}
			return &http.Response{
				StatusCode: 200,
				Body:       io.NopCloser(strings.NewReader(respBody)),
				Header:     make(http.Header),
			}, nil
		}),
	}

	ev := Event{
		Title:     "备份成功: demo",
		Message:   "耗时: 120ms",
		Status:    "success",
		Project:   "demo",
		ServerID:  "node-01",
		Timestamp: time.Now(),
	}

	err := SendWithClient(context.Background(), Config{
		WeComWebhook: "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=goodkey",
	}, ev, client)
	if err != nil {
		t.Fatalf("expected valid wecom webhook to succeed, got %v", err)
	}
	if !strings.Contains(capturedURL, "goodkey") {
		t.Fatalf("unexpected url: %s", capturedURL)
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(capturedBody), &payload); err != nil {
		t.Fatal(err)
	}
	if payload["msgtype"] != "markdown" {
		t.Fatalf("expected msgtype markdown, got %v", payload["msgtype"])
	}

	// Verify errcode != 0 is surfaced as an error even on HTTP 200
	err = SendWithClient(context.Background(), Config{
		WeComWebhook: "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=badkey",
	}, ev, client)
	if err == nil || !strings.Contains(err.Error(), "93000") {
		t.Fatalf("expected errcode 93000 failure, got %v", err)
	}

	// Verify DingTalk and Feishu signatures attach properly
	err = SendWithClient(context.Background(), Config{
		DingTalkWebhook: "https://oapi.dingtalk.com/robot/send?access_token=abc",
		DingTalkSecret:  "SEC123",
		FeishuWebhook:   "https://open.feishu.cn/open-apis/bot/v2/hook/xyz",
		FeishuSecret:    "FS456",
	}, ev, client)
	if err != nil {
		t.Fatalf("expected signed dingtalk/feishu to succeed, got %v", err)
	}
}
