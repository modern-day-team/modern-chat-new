package model

import "testing"

// TestE2EETableNamesMatchMigrations 防止 GORM 默认命名把 E2EE 拆成 e2_ee_*，
// 与生产迁移 0042 的 e2ee_* 表名分叉。
func TestE2EETableNamesMatchMigrations(t *testing.T) {
	cases := []struct {
		name string
		got  string
		want string
	}{
		{"identity", E2EEIdentity{}.TableName(), "e2ee_identities"},
		{"conv_key", E2EEConvKey{}.TableName(), "e2ee_conv_keys"},
		{"protected_url", E2EEProtectedURL{}.TableName(), "e2ee_protected_urls"},
		{"conv_secret", E2EEConvSecret{}.TableName(), "e2ee_conv_secrets"},
	}
	for _, tc := range cases {
		if tc.got != tc.want {
			t.Errorf("%s table = %q, want %q", tc.name, tc.got, tc.want)
		}
	}
}
