// Package qrsession 提供扫码登录的一次性会话状态机。
// handler 与 serverplugin 共用同一份进程内状态：插件启动的二维码可由本站
// 手机确认页完成确认，再由桌面轮询取走登录态。
package qrsession

import (
	"crypto/rand"
	"encoding/base64"
	"sync"
	"time"
)

// TTL 二维码有效期（与既有扫码登录保持一致）。
const TTL = 5 * time.Minute

// 状态常量：0=待确认 1=已确认 2=已消费/失效。
const (
	Pending = iota
	Confirmed
	Expired
)

type entry struct {
	status int
	userID uint
	// sid/tv 是确认者当时的登录凭据。桌面端签发前必须复核该会话仍有效、
	// token_version 未变，否则「退出所有设备 / 单设备下线」挡不住已经确认的扫码。
	// bound 为 false 表示插件确认路径（当前只拿到用户，无会话上下文）。
	bound bool
	sid   string
	tv    int64
	// bind 发起扫码的浏览器绑定串；status 必须携带同值才可换登录态。
	bind    string
	expires time.Time
}

// Result Take 的结果：状态、用户，以及确认时绑定的会话信息。
type Result struct {
	State  int
	UserID uint
	Bound  bool
	SID    string
	TV     int64
	Bind   string
}

// Store 进程内一次性扫码会话表；单实例部署，重启后自然作废。
type Store struct {
	mu sync.Mutex
	m  map[string]*entry
}

// NewStore 构造空会话表。
func NewStore() *Store { return &Store{m: map[string]*entry{}} }

var defaultStore = NewStore()

// Default 返回 handler 与 serverplugin 共用的全局会话表。
func Default() *Store { return defaultStore }

// Issue 生成 256 位随机票据与过期时间，并顺手清理过期/已消费会话。
func (s *Store) Issue() (string, time.Time, error) {
	return s.IssueBound("")
}

// IssueBound 签发时绑定发起浏览器；桌面 status 必须带同一 bind 才允许换登录态。
func (s *Store) IssueBound(bind string) (string, time.Time, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", time.Time{}, err
	}
	token := base64.RawURLEncoding.EncodeToString(raw)
	expires := time.Now().Add(TTL)
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	for k, v := range s.m {
		if now.After(v.expires) || v.status == Expired {
			delete(s.m, k)
		}
	}
	s.m[token] = &entry{expires: expires, bind: bind}
	return token, expires, nil
}

// Confirm 手机端确认：待确认 → 已确认并绑定用户；其余返回 false。
// 不绑定会话（插件等无法提供 sid 的调用方使用）；handler 应优先用 ConfirmBound。
func (s *Store) Confirm(token string, userID uint) bool {
	return s.ConfirmBound(token, userID, "", 0)
}

// ConfirmBound 与 Confirm 相同，同时记录确认者的 sid 与 token_version，
// 供桌面轮询签发前复核（会话被撤销或 tv 变化后不允许继续完成登录）。
func (s *Store) ConfirmBound(token string, userID uint, sid string, tv int64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.m[token]
	if !ok || e.status != Pending || time.Now().After(e.expires) {
		return false
	}
	e.status = Confirmed
	e.userID = userID
	if sid != "" {
		e.bound = true
		e.sid = sid
		e.tv = tv
	}
	return true
}

// Take 桌面轮询取走登录态（一次性）：返回状态与用户 ID。
func (s *Store) Take(token string) (state int, userID uint) {
	r := s.TakeResult(token)
	return r.State, r.UserID
}

// TakeResult 取走登录态并带回确认时绑定的会话信息（一次性）。
func (s *Store) TakeResult(token string) Result {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.m[token]
	if !ok {
		return Result{State: Expired}
	}
	if time.Now().After(e.expires) {
		delete(s.m, token)
		return Result{State: Expired}
	}
	if e.status == Pending {
		return Result{State: Pending}
	}
	if e.status == Confirmed {
		e.status = Expired
		return Result{State: Confirmed, UserID: e.userID, Bound: e.bound, SID: e.sid, TV: e.tv, Bind: e.bind}
	}
	return Result{State: Expired}
}

// Invalidate 立即作废票据。
func (s *Store) Invalidate(token string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.m, token)
}

// ExpireForTest 将票据改为已过期；仅测试使用。
func (s *Store) ExpireForTest(token string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if e, ok := s.m[token]; ok {
		e.expires = time.Now().Add(-time.Minute)
	}
}
