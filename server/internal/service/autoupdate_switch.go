package service

import (
	"os"
	"path/filepath"
	"strings"
)

// autoEnabledFile 站长在后台启用/关闭自动更新的持久化标记（落在 DATA_DIR/logs）。
const autoEnabledFile = "update-auto"

// SetDefaultEnabled 设置配置默认开关（AUTO_UPDATE）。持久化偏好存在时以偏好为准，
// 让站长在后台做的选择在重启后仍然生效。
func (s *AutoScheduler) SetDefaultEnabled(on bool) {
	s.mu.Lock()
	s.defaultOn = on
	s.mu.Unlock()
}

// enabledPrefPath 自动更新偏好文件路径；无日志目录时返回空（无法持久化）。
func (s *AutoScheduler) enabledPrefPath() string {
	if s.updater == nil {
		return ""
	}
	dir := s.updater.effectiveLogDir()
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, autoEnabledFile)
}

// readEnabledPref 读取偏好；文件缺失或内容非法时返回 nil（按配置默认处理）。
func (s *AutoScheduler) readEnabledPref() *bool {
	p := s.enabledPrefPath()
	if p == "" {
		return nil
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return nil
	}
	v := strings.ToLower(strings.TrimSpace(string(data)))
	switch v {
	case "1", "true", "on":
		on := true
		return &on
	case "0", "false", "off":
		on := false
		return &on
	}
	return nil
}

// writeEnabledPref 原子持久化偏好（临时文件 + rename）。无目录时不报错（内存生效）。
func (s *AutoScheduler) writeEnabledPref(on bool) {
	p := s.enabledPrefPath()
	if p == "" {
		return
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return
	}
	val := "0"
	if on {
		val = "1"
	}
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, []byte(val+"\n"), 0o644); err != nil {
		return
	}
	_ = os.Rename(tmp, p)
}

// wantEnabled 站长显式选择优先；未选择时按配置默认（AUTO_UPDATE）。
func (s *AutoScheduler) wantEnabled() bool {
	if p := s.readEnabledPref(); p != nil {
		return *p
	}
	s.mu.Lock()
	def := s.defaultOn
	s.mu.Unlock()
	return def
}

// pinnedMode 本次调度固定的更新方式（Start 时写入）。
func (s *AutoScheduler) pinnedMode() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.mode
}

// SetEnabled 站长在后台启停自动更新（持久化，重启后仍生效）。
// 返回是否已运行，以及未运行时面向运维的原因。
func (s *AutoScheduler) SetEnabled(on bool) (bool, string) {
	s.writeEnabledPref(on)
	if !on {
		s.Stop()
		s.setState(func(st *AutoUpdateState) {
			st.Enabled = false
			st.Result = "idle"
			st.NextCheck = ""
			st.SkipReason = "自动更新已关闭（站长可在后台开启）"
		})
		return false, ""
	}
	if s.Start() {
		return true, ""
	}
	return false, s.State().SkipReason
}

// Reapply 更新方式切换后重新评估调度：保持站长「已开启」的意图，
// 只按新方式重新判定能否运行（例如切到源码方式时转为跳过并给出提示）。
func (s *AutoScheduler) Reapply() {
	if !s.wantEnabled() {
		return
	}
	s.Stop()
	s.setState(func(st *AutoUpdateState) { st.Enabled = false })
	s.Start()
}
