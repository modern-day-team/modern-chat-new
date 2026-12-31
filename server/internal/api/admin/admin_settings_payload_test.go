package admin

import (
	"encoding/json"
	"testing"

	"github.com/modern-day-team/modern-chat-new/server/internal/store"
)

// TestCollectSettingsUpdatesPresence 锁定「存在性感知」语义：
// 请求中缺失的分区不产生任何键，从而不会把库里已有配置覆盖成零值。
func TestCollectSettingsUpdatesPresence(t *testing.T) {
	// 1) 空 payload：完全不写库（老版本/残缺请求的安全底线）
	if got := collectSettingsUpdates(settingsPayload{}); len(got) != 0 {
		t.Fatalf("empty payload should produce no updates, got %d: %v", len(got), got)
	}

	// 2) 只带 storage：只能出现 storage.* 键，其它分区一个都不能有
	// AccessKey/SecretKey 是「留空表示不改」的写入字段：空提交不产生键。
	only := collectSettingsUpdates(settingsPayload{
		Storage: &storageSetting{Provider: "cos", Bucket: "b", PublicBase: "https://cdn.example.com"},
	})
	if only[store.KeyStorageBucket] != "b" {
		t.Fatalf("storage bucket not written: %v", only)
	}
	if len(only) != 5 {
		t.Fatalf("storage section should write exactly 5 keys, got %d: %v", len(only), only)
	}
	for _, k := range []string{store.KeyStorageAccessKey, store.KeyStorageSecretKey} {
		if _, ok := only[k]; ok {
			t.Fatalf("empty credential %q must not be written (it means unchanged)", k)
		}
	}
	for _, k := range []string{
		store.KeySMTPHost, store.KeyRedisAddr, store.KeySiteName,
		store.KeyChatMaxMessageLen, store.KeyUploadMaxImageMB,
		store.KeySecurityLoginMaxAttempts,
	} {
		if _, ok := only[k]; ok {
			t.Fatalf("foreign section key %q must not be written when only storage is sent", k)
		}
	}

	// 3) 显式提交空字符串仍写入：允许清空 CDN 前缀等非敏感项
	cleared := collectSettingsUpdates(settingsPayload{Storage: &storageSetting{}})
	if v, ok := cleared[store.KeyStoragePublicBase]; !ok || v != "" {
		t.Fatalf("explicit empty publicBase should be written to clear CDN, got %q ok=%v", v, ok)
	}

	// 3b) 凭证写入语义：非空 AccessKey 写入；SecretKey 留空不写
	cred := collectSettingsUpdates(settingsPayload{Storage: &storageSetting{AccessKey: "AKID123", SecretKey: "  "}})
	if cred[store.KeyStorageAccessKey] != "AKID123" {
		t.Fatalf("non-empty accessKey should be written, got %v", cred)
	}
	if _, ok := cred[store.KeyStorageSecretKey]; ok {
		t.Fatalf("blank secretKey must not be written, got %v", cred)
	}
	// 3c) 老客户端回传的掩码值丢弃，避免覆盖真实 AccessKey
	masked := collectSettingsUpdates(settingsPayload{Storage: &storageSetting{AccessKey: "****abcd"}})
	if _, ok := masked[store.KeyStorageAccessKey]; ok {
		t.Fatalf("legacy mask value must be dropped, got %v", masked)
	}

	// 4) site 未带 callEnabled 时不写该键（避免误关通话）
	site := collectSettingsUpdates(settingsPayload{Site: &siteSetting{Name: "x"}})
	if _, ok := site[store.KeySiteCallEnabled]; ok {
		t.Fatal("callEnabled must be skipped when absent")
	}

	// 5) site 显式 callEnabled=false 时写入
	f := false
	siteOff := collectSettingsUpdates(settingsPayload{Site: &siteSetting{Name: "x", CallEnabled: &f}})
	if v, ok := siteOff[store.KeySiteCallEnabled]; !ok || v != "false" {
		t.Fatalf("explicit callEnabled=false should be written, got %q ok=%v", v, ok)
	}
}

// TestCollectSettingsUpdatesFieldPresence 锁定「字段级」存在性：
// 分区出现但只提交部分字段时，未提交的字段不得被写成零值。
// 这是 PR #40 评审指出的残留缺陷：只做到分区级仍会清空 SES 模板 ID 等可选字段。
func TestCollectSettingsUpdatesFieldPresence(t *testing.T) {
	var req settingsPayload
	body := []byte(`{"smtp":{"host":"smtp.example.com","port":"465"},"storage":{"bucket":"b"}}`)
	if err := json.Unmarshal(body, &req); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	got := collectSettingsUpdates(req)
	if len(got) != 3 {
		t.Fatalf("partial submit should write exactly 3 keys, got %d: %v", len(got), got)
	}
	if got[store.KeySMTPHost] != "smtp.example.com" || got[store.KeySMTPPort] != "465" || got[store.KeyStorageBucket] != "b" {
		t.Fatalf("submitted fields missing: %v", got)
	}
	for _, k := range []string{
		store.KeyMailProvider, store.KeyMailAPIURL, store.KeyMailSESRegion,
		store.KeyMailSESTemplateID, store.KeyMailSESResetTemplateID,
		store.KeyMailSESNoticeTemplateID, store.KeyMailSESLoginTemplateID,
		store.KeyMailSESAnnounceTemplateID,
		store.KeySMTPUser, store.KeySMTPFrom, store.KeySMTPPass,
		store.KeyStorageProvider, store.KeyStorageEndpoint, store.KeyStoragePublicBase,
		store.KeyStorageSecretKey,
	} {
		if _, ok := got[k]; ok {
			t.Fatalf("absent field %q must not be written (it would clobber the stored value)", k)
		}
	}

	// 显式空字符串仍然清空：字段「出现」即可写
	var req2 settingsPayload
	if err := json.Unmarshal([]byte(`{"storage":{"publicBase":""}}`), &req2); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	got2 := collectSettingsUpdates(req2)
	if v, ok := got2[store.KeyStoragePublicBase]; !ok || v != "" {
		t.Fatalf("explicit empty publicBase should still clear, got %q ok=%v", v, ok)
	}
	if len(got2) != 1 {
		t.Fatalf("only publicBase should be written, got %d: %v", len(got2), got2)
	}
}

// TestValidHTTPURL 语音网关地址必须是带主机名的 http/https 绝对地址：
// 裸主机名（如站长误填的 "xmh"）会导致 voicegw 拼出无协议头的 URL 签不出 TURN 凭据。
func TestValidHTTPURL(t *testing.T) {
	ok := []string{
		"http://154.36.163.110:8099",
		"https://voice.example.com",
		"http://host:8099/",
	}
	for _, s := range ok {
		if !validHTTPURL(s) {
			t.Errorf("validHTTPURL(%q) = false, want true", s)
		}
	}
	bad := []string{"xmh", "", "  ", "154.36.163.110:8099", "ftp://host/x", "http://", "/relative", "http:/host"}
	for _, s := range bad {
		if validHTTPURL(s) {
			t.Errorf("validHTTPURL(%q) = true, want false", s)
		}
	}
}

// TestValidWSURL 视频 SFU 地址必须是 ws:// 或 wss://（浏览器 new WebSocket 只认这两种协议）：
// 填成 https:// 或裸主机名时连接会直接抛错。
func TestValidWSURL(t *testing.T) {
	ok := []string{"wss://video.modern-chat.top/websocket", "ws://127.0.0.1:8080/websocket", "wss://host"}
	for _, s := range ok {
		if !validWSURL(s) {
			t.Errorf("validWSURL(%q) = false, want true", s)
		}
	}
	bad := []string{"", "  ", "video.modern-chat.top", "https://video.modern-chat.top/websocket", "http://host", "wss://", "/ws"}
	for _, s := range bad {
		if validWSURL(s) {
			t.Errorf("validWSURL(%q) = true, want false", s)
		}
	}
}
