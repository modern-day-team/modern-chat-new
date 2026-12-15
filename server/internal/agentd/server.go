package agentd

import (
	"crypto/subtle"
	"encoding/json"
	"log/slog"
	"net/http"
	"sync/atomic"
)

// Handler 是 agentd 的 HTTP 面：/healthz 免鉴权探活，/v1/execute 与 /metrics
// 需要 Bearer token。执行错误统一 200 + {ok:false}，避免调用方把工具失败当传输失败重试。
type Handler struct {
	executor Executor
	token    string
	allowed  map[string]bool

	total  atomic.Int64
	errors atomic.Int64
	active atomic.Int64
}

func NewHandler(executor Executor, token string, allowed []string) *Handler {
	allow := make(map[string]bool, len(allowed))
	for _, name := range allowed {
		if toolNameRe.MatchString(name) {
			allow[name] = true
		}
	}
	return &Handler{executor: executor, token: token, allowed: allow}
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/healthz":
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	case "/metrics":
		if !h.authorized(r) {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "text/plain; version=0.0.4")
		_, _ = w.Write([]byte(
			"# TYPE agentd_tool_total counter\n" +
				"agentd_tool_total " + itoa(h.total.Load()) + "\n" +
				"# TYPE agentd_tool_errors counter\n" +
				"agentd_tool_errors " + itoa(h.errors.Load()) + "\n" +
				"# TYPE agentd_active gauge\n" +
				"agentd_active " + itoa(h.active.Load()) + "\n"))
	case "/v1/execute":
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if !h.authorized(r) {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		h.execute(w, r)
	default:
		http.NotFound(w, r)
	}
}

func (h *Handler) authorized(r *http.Request) bool {
	if h.token == "" {
		return false
	}
	got := r.Header.Get("Authorization")
	want := "Bearer " + h.token
	return subtle.ConstantTimeCompare([]byte(got), []byte(want)) == 1
}

func (h *Handler) execute(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 128<<10)
	var req executeRequest
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	if !h.allowed[req.Tool] {
		http.Error(w, "tool not allowed", http.StatusForbidden)
		return
	}
	if len(req.Input) > 64<<10 {
		http.Error(w, "input too large", http.StatusRequestEntityTooLarge)
		return
	}
	h.total.Add(1)
	h.active.Add(1)
	defer h.active.Add(-1)

	out, err := h.executor.Execute(r.Context(), req.Tool, []byte(req.Input))
	w.Header().Set("Content-Type", "application/json")
	if err != nil {
		h.errors.Add(1)
		slog.Warn("agentd tool failed", "tool", req.Tool, "err", err.Error())
		_ = json.NewEncoder(w).Encode(executeResponse{OK: false, Error: err.Error()})
		return
	}
	_ = json.NewEncoder(w).Encode(executeResponse{OK: true, Output: string(out)})
}

func itoa(n int64) string {
	if n == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}
