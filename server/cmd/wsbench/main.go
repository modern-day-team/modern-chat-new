// Command wsbench 是单机 WebSocket 性能基线工具：按账号/来源 IP 的准入配额
// 分发连接，测量握手耗时、稳态 ping RTT 与消息分发 P99，用于对比不同构建
// （main 与待合并分支）。它不替代分布式压测（k6），而是让「1 万连接」在
// 单机回环 + X-Forwarded-For 模拟多来源时也可复现。
//
// 默认服务端信任 127.0.0.1，因此可用 XFF 模拟大量来源 IP；若部署显式关闭了
// TRUSTED_PROXIES，本工具只能跑到 maxConnsPerIP 的上限，会直接报握手失败。
//
// 用法示例（先启动一个已迁移的 server，默认 :8080）：
//
//	go run ./cmd/wsbench -dsn 'root:@tcp(127.0.0.1:3306)/modernchat_test?...' \
//	  -secret "$JWT_SECRET" -conns 10000 -ips 600 -hold 20s -msgs 10
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"math/rand"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
	"gorm.io/gorm"

	"github.com/modern-day-team/modern-chat-new/server/internal/middleware"
	"github.com/modern-day-team/modern-chat-new/server/internal/model"
	"github.com/modern-day-team/modern-chat-new/server/internal/store"
)

type options struct {
	dsn     string
	secret  string
	base    string
	conns   int
	users   int
	ips     int
	ramp    int
	hold    time.Duration
	ping    time.Duration
	msgs    int
	pairs   int
	gap     time.Duration
	keep    bool
	timeout time.Duration
}

func main() {
	var o options
	flag.StringVar(&o.dsn, "dsn", os.Getenv("DB_DSN"), "MySQL DSN（仅用于播种账号/会话/测试会话）")
	flag.StringVar(&o.secret, "secret", os.Getenv("JWT_SECRET"), "JWT_SECRET（与 server 一致）")
	flag.StringVar(&o.base, "base", "ws://127.0.0.1:8080", "server 地址（http 会被转成 ws）")
	flag.IntVar(&o.conns, "conns", 10000, "目标连接数")
	flag.IntVar(&o.users, "users", 0, "账号数；0=按 8 条/账号自动计算")
	flag.IntVar(&o.ips, "ips", 600, "模拟来源 IP 数（X-Forwarded-For）")
	flag.IntVar(&o.ramp, "ramp", 0, "每秒建连数；0=来源 IP 数×2（服务端 2 次/秒/IP）")
	flag.DurationVar(&o.hold, "hold", 20*time.Second, "建连完成后保持时长")
	flag.DurationVar(&o.ping, "ping", 5*time.Second, "心跳间隔")
	flag.IntVar(&o.msgs, "msgs", 10, "压力保持期间每个会话发送的消息数（0=跳过消息延迟）")
	flag.IntVar(&o.pairs, "pairs", 1, "并发收发会话对数（每对独立两个账号，合计 samples=pairs×msgs）")
	flag.DurationVar(&o.gap, "gap", 3*time.Second, "消息间隔（避开 20 条/分钟限流）")
	flag.BoolVar(&o.keep, "keep", false, "保留播种数据（排查用）")
	flag.DurationVar(&o.timeout, "timeout", 10*time.Second, "单次握手超时")
	flag.Parse()

	if o.dsn == "" || o.secret == "" {
		fmt.Fprintln(os.Stderr, "必须提供 -dsn 与 -secret（或 DB_DSN / JWT_SECRET）")
		os.Exit(2)
	}
	if o.users <= 0 {
		o.users = (o.conns + 7) / 8
	}
	if o.users < 2 {
		o.users = 2
	}
	if o.ips <= 0 {
		o.ips = 1
	}
	if o.ramp <= 0 {
		o.ramp = o.ips * 2
	}
	if o.ramp < 1 {
		o.ramp = 1
	}

	runID := time.Now().UnixNano() % 1_000_000_000
	prefix := fmt.Sprintf("wsb%09d", runID)

	db, err := store.Open(o.dsn, 3, time.Second)
	if err != nil {
		fmt.Fprintf(os.Stderr, "连接数据库失败: %v\n", err)
		os.Exit(1)
	}
	seed, err := seedUsers(db, prefix, o.users, o.secret)
	if err != nil {
		fmt.Fprintf(os.Stderr, "播种账号失败: %v\n", err)
		os.Exit(1)
	}
	if o.pairs*2 > len(seed) {
		o.pairs = len(seed) / 2
	}
	convIDs, err := seedConversations(db, seed, o.pairs)
	if err != nil {
		fmt.Fprintf(os.Stderr, "播种测试会话失败: %v\n", err)
		os.Exit(1)
	}
	if !o.keep {
		defer cleanup(db, seed, prefix, convIDs)
	}

	base := strings.ReplaceAll(strings.ReplaceAll(o.base, "http://", "ws://"), "https://", "wss://")

	bench := &runner{
		opts: o, wsURL: base + "/ws", convIDs: convIDs,
		ips: spreadIPs(o.ips), seed: seed,
	}
	if err := bench.run(); err != nil {
		fmt.Fprintf(os.Stderr, "压测失败: %v\n", err)
		os.Exit(1)
	}
}

type seededUser struct {
	uid   uint
	sid   string
	token string
}

func seedUsers(db *gorm.DB, prefix string, n int, secret string) ([]seededUser, error) {
	now := time.Now()
	users := make([]model.User, 0, n)
	for i := 0; i < n; i++ {
		users = append(users, model.User{
			Username:     fmt.Sprintf("%s%05d", prefix, i),
			Nickname:     fmt.Sprintf("压测%05d", i),
			Role:         "user",
			TokenVersion: 1,
			CreatedAt:    now,
			UpdatedAt:    now,
		})
	}
	if err := db.CreateInBatches(users, 200).Error; err != nil {
		return nil, err
	}
	out := make([]seededUser, 0, n)
	sessions := make([]model.UserSession, 0, n)
	for i := range users {
		sid := fmt.Sprintf("sid-%s-%05d", prefix, i)
		sessions = append(sessions, model.UserSession{
			UserID: users[i].ID, SID: sid, Platform: "bench", ClientType: "Chrome",
			AppVersion: "wsbench", IP: "127.0.0.1", CreatedAt: now, LastSeenAt: now,
		})
		out = append(out, seededUser{uid: users[i].ID, sid: sid})
	}
	if err := db.CreateInBatches(sessions, 200).Error; err != nil {
		return nil, err
	}
	for i := range out {
		token, err := middleware.IssueTokenWithSID(out[i].uid, 1, secret, out[i].sid)
		if err != nil {
			return nil, err
		}
		out[i].token = token
	}
	return out, nil
}

func seedConversations(db *gorm.DB, seed []seededUser, pairs int) ([]uint, error) {
	convs := store.NewConversationStore(db)
	out := make([]uint, 0, pairs)
	for i := 0; i < pairs; i++ {
		a, b := seed[2*i].uid, seed[2*i+1].uid
		name := "wsbench"
		direct := fmt.Sprintf("%d:%d", a, b)
		conv := &model.Conversation{Type: 1, Name: &name, DirectKey: &direct, CreatedAt: time.Now()}
		if err := convs.Create(conv); err != nil {
			return nil, err
		}
		if err := convs.AddMembers([]model.ConversationMember{
			{ConversationID: conv.ID, UserID: a, Role: "member", JoinedAt: time.Now()},
			{ConversationID: conv.ID, UserID: b, Role: "member", JoinedAt: time.Now()},
		}); err != nil {
			return nil, err
		}
		out = append(out, conv.ID)
	}
	return out, nil
}

func cleanup(db *gorm.DB, seed []seededUser, prefix string, convIDs []uint) {
	ids := make([]uint, 0, len(seed))
	for _, u := range seed {
		ids = append(ids, u.uid)
	}
	for _, convID := range convIDs {
		_ = db.Exec("DELETE FROM message_outbox WHERE conversation_id = ?", convID).Error
		_ = db.Exec("DELETE FROM messages WHERE conversation_id = ?", convID).Error
		_ = db.Exec("DELETE FROM user_conversations WHERE conversation_id = ?", convID).Error
		_ = db.Exec("DELETE FROM conversation_members WHERE conversation_id = ?", convID).Error
		_ = db.Exec("DELETE FROM conversations WHERE id = ?", convID).Error
	}
	_ = db.Exec("DELETE FROM user_sessions WHERE user_id IN (?)", ids).Error
	_ = db.Exec("DELETE FROM users WHERE username LIKE ?", prefix+"%").Error
}

func spreadIPs(n int) []string {
	out := make([]string, 0, n)
	for i := 0; i < n; i++ {
		out = append(out, fmt.Sprintf("10.%d.%d.%d", (i/65536)%256, (i/256)%256, i%256))
	}
	return out
}

type connState struct {
	ws       *websocket.Conn
	mu       sync.Mutex
	lastPing time.Time
	uid      uint
	ip       string
}

type runner struct {
	opts    options
	wsURL   string
	convIDs []uint
	ips     []string
	seed    []seededUser

	handshake    []time.Duration
	rtt          []time.Duration
	msgLatency   []time.Duration
	handshakeOK  atomic.Int64
	handshakeNG  atomic.Int64
	msgSent      atomic.Int64
	msgGot       atomic.Int64
	conns        []*connState
	readWG       sync.WaitGroup
	sends        map[string]time.Time
	mu           sync.Mutex
	receiverUIDs map[uint]bool
}

func (r *runner) run() error {
	r.sends = map[string]time.Time{}
	r.receiverUIDs = map[uint]bool{}
	for i := 0; i < r.opts.pairs && 2*i+1 < len(r.seed); i++ {
		r.receiverUIDs[r.seed[2*i+1].uid] = true
	}
	start := time.Now()
	interval := time.Second / time.Duration(r.opts.ramp)
	if interval <= 0 {
		interval = time.Microsecond
	}
	next := start
	for i := 0; i < r.opts.conns; i++ {
		if wait := time.Until(next); wait > 0 {
			time.Sleep(wait)
		}
		next = next.Add(interval)
		owner := r.seed[(i/8)%len(r.seed)]
		ip := r.ips[i%len(r.ips)]
		started := time.Now()
		dialer := *websocket.DefaultDialer
		dialer.HandshakeTimeout = r.opts.timeout
		ws, resp, err := dialer.Dial(r.wsURL+"?"+url.Values{
			"platform": {"bench"}, "clientType": {"Chrome"}, "appVersion": {"wsbench"}, "token": {owner.token},
		}.Encode(), http.Header{"X-Forwarded-For": {ip}})
		if err != nil {
			r.handshakeNG.Add(1)
			if r.handshakeNG.Load() <= 5 {
				status := 0
				if resp != nil {
					status = resp.StatusCode
				}
				fmt.Fprintf(os.Stderr, "握手失败(%d): %v\n", status, err)
			}
			continue
		}
		ws.SetReadLimit(1 << 20)
		r.handshake = append(r.handshake, time.Since(started))
		r.handshakeOK.Add(1)
		c := &connState{ws: ws, uid: owner.uid, ip: ip}
		r.conns = append(r.conns, c)
		r.readWG.Add(1)
		go r.readLoop(c)
		go r.pingLoop(c)
		if r.handshakeOK.Load()%1000 == 0 {
			fmt.Printf("已建连 %d（失败 %d，%.0fs）\n", r.handshakeOK.Load(), r.handshakeNG.Load(), time.Since(start).Seconds())
		}
	}
	rampDur := time.Since(start)
	fmt.Printf("建连完成：成功 %d / 失败 %d，用时 %.1fs\n", r.handshakeOK.Load(), r.handshakeNG.Load(), rampDur.Seconds())
	if r.handshakeOK.Load() == 0 {
		return fmt.Errorf("没有任何连接建立成功")
	}

	if r.opts.msgs > 0 {
		r.sendMessages()
	}
	time.Sleep(r.opts.hold)
	r.closeAll()
	r.readWG.Wait()
	r.report()
	return nil
}

func (r *runner) pingLoop(c *connState) {
	time.Sleep(time.Duration(rand.Int63n(int64(r.opts.ping))))
	for {
		c.mu.Lock()
		c.lastPing = time.Now()
		err := c.ws.WriteJSON(map[string]any{"type": "ping"})
		c.mu.Unlock()
		if err != nil {
			return
		}
		time.Sleep(r.opts.ping)
	}
}

func (r *runner) readLoop(c *connState) {
	defer r.readWG.Done()
	for {
		_, data, err := c.ws.ReadMessage()
		if err != nil {
			return
		}
		var f struct {
			Type    string `json:"type"`
			Content string `json:"content"`
		}
		if json.Unmarshal(data, &f) != nil {
			continue
		}
		switch f.Type {
		case "pong":
			c.mu.Lock()
			sent := c.lastPing
			c.mu.Unlock()
			if !sent.IsZero() {
				r.mu.Lock()
				r.rtt = append(r.rtt, time.Since(sent))
				r.mu.Unlock()
			}
		case "message":
			// 只统计接收方连接的到达时间；发送方自己也会收到广播，不能混算。
			if !r.receiverUIDs[c.uid] || !strings.HasPrefix(f.Content, "wsbench-msg-") {
				continue
			}
			r.mu.Lock()
			sent, ok := r.sends[f.Content]
			if ok {
				delete(r.sends, f.Content)
			}
			r.mu.Unlock()
			if ok {
				r.mu.Lock()
				r.msgLatency = append(r.msgLatency, time.Since(sent))
				r.mu.Unlock()
				r.msgGot.Add(1)
			}
		}
	}
}

func (r *runner) sendMessages() {
	byUID := map[uint][]*connState{}
	for _, c := range r.conns {
		byUID[c.uid] = append(byUID[c.uid], c)
	}
	type pair struct {
		convID uint
		sender *connState
	}
	pairs := make([]pair, 0, r.opts.pairs)
	for i := 0; i < r.opts.pairs && i < len(r.convIDs) && 2*i+1 < len(r.seed); i++ {
		senders := byUID[r.seed[2*i].uid]
		if len(senders) == 0 {
			continue
		}
		pairs = append(pairs, pair{convID: r.convIDs[i], sender: senders[0]})
	}
	if len(pairs) == 0 {
		fmt.Println("缺少发送连接，跳过消息延迟")
		return
	}
	var wg sync.WaitGroup
	for pi := range pairs {
		wg.Add(1)
		go func(p pair, idx int) {
			defer wg.Done()
			for i := 0; i < r.opts.msgs; i++ {
				content := fmt.Sprintf("wsbench-msg-%d-%d-%d", p.convID, idx, i)
				r.mu.Lock()
				r.sends[content] = time.Now()
				r.mu.Unlock()
				p.sender.mu.Lock()
				err := p.sender.ws.WriteJSON(map[string]any{
					"type": "chat", "convId": p.convID,
					"clientMsgId": fmt.Sprintf("bench-%d-%d-%d", p.convID, idx, i),
					"content":     content, "msgType": "text",
				})
				p.sender.mu.Unlock()
				if err != nil {
					return
				}
				r.msgSent.Add(1)
				time.Sleep(r.opts.gap)
			}
		}(pairs[pi], pi)
	}
	wg.Wait()
	// 等消息到达（限流窗口内消息可能被拒，未到达的不计入）
	deadline := time.Now().Add(5 * time.Second)
	for r.msgGot.Load() < r.msgSent.Load() && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
}

func (r *runner) closeAll() {
	for _, c := range r.conns {
		_ = c.ws.Close()
	}
}

func (r *runner) report() {
	p := func(list []time.Duration) map[string]float64 {
		if len(list) == 0 {
			return map[string]float64{}
		}
		s := append([]time.Duration(nil), list...)
		sort.Slice(s, func(i, j int) bool { return s[i] < s[j] })
		at := func(q float64) float64 {
			idx := int(q * float64(len(s)-1))
			return float64(s[idx].Microseconds()) / 1000
		}
		return map[string]float64{"p50": at(0.50), "p95": at(0.95), "p99": at(0.99), "max": float64(s[len(s)-1].Microseconds()) / 1000, "n": float64(len(s))}
	}
	out := map[string]any{
		"conns":            r.opts.conns,
		"users":            r.opts.users,
		"ips":              r.opts.ips,
		"rampPerSec":       r.opts.ramp,
		"handshakeOK":      r.handshakeOK.Load(),
		"handshakeFailed":  r.handshakeNG.Load(),
		"handshakeMs":      p(r.handshake),
		"pingRTTms":        p(r.rtt),
		"messageSent":      r.msgSent.Load(),
		"messageReceived":  r.msgGot.Load(),
		"messageLatencyMs": p(r.msgLatency),
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(out)
}
