package admin

import (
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
	only := collectSettingsUpdates(settingsPayload{
		Storage: &storageSetting{Provider: "cos", Bucket: "b", PublicBase: "https://cdn.example.com"},
	})
	if only[store.KeyStorageBucket] != "b" {
		t.Fatalf("storage bucket not written: %v", only)
	}
	if len(only) != 7 {
		t.Fatalf("storage section should write exactly 7 keys, got %d: %v", len(only), only)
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
