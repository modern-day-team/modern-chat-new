package chat

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"github.com/modern-day-team/modern-chat-new/server/internal/httpx"
	"github.com/modern-day-team/modern-chat-new/server/internal/middleware"
	"github.com/modern-day-team/modern-chat-new/server/internal/model"
	"github.com/modern-day-team/modern-chat-new/server/internal/store"
)

// ConvNotifier 是 AgentHandler 对 Hub 的窄依赖：只用于广播 conv_change。
// 不直接依赖 ws 包，便于测试与后续把 Agent 管理拆成独立服务。
type ConvNotifier interface {
	ToUsers(userIDs []uint, frame any)
}

// AgentHandler Agent 管理、会话绑定与运行重放 REST（§3.2.2）。
// 发消息入口只走 WS agent.invoke；这里不提供 REST 发送接口。
type AgentHandler struct {
	agents *store.AgentStore
	convs  *store.ConversationStore
	notify ConvNotifier
}

func NewAgentHandler(agents *store.AgentStore, convs *store.ConversationStore, notify ConvNotifier) *AgentHandler {
	return &AgentHandler{agents: agents, convs: convs, notify: notify}
}

var agentAvatarColors = []string{"#0052D9", "#7B61FF", "#00A870", "#ED7B2F", "#D54941", "#0594FA"}

func defaultAgentColor(ownerID uint) string {
	if len(agentAvatarColors) == 0 {
		return "#0052D9"
	}
	return agentAvatarColors[int(ownerID)%len(agentAvatarColors)]
}

func validAvatarColor(s string) bool {
	if len(s) != 7 || s[0] != '#' {
		return false
	}
	for i := 1; i < len(s); i++ {
		c := s[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') && (c < 'A' || c > 'F') {
			return false
		}
	}
	return true
}

func parseAgentID(c *gin.Context, param string) (uint64, bool) {
	id := httpx.ParseUint64(c.Param(param))
	if id == 0 {
		httpx.Fail(c, http.StatusNotFound, "Agent 不存在")
		return 0, false
	}
	return id, true
}

func parseRunID(c *gin.Context, param string) (uint64, bool) {
	id := httpx.ParseUint64(c.Param(param))
	if id == 0 {
		httpx.Fail(c, http.StatusNotFound, "运行记录不存在")
		return 0, false
	}
	return id, true
}

// member 校验会话存在且调用者是成员。
func (h *AgentHandler) member(c *gin.Context, convID uint) (*model.ConversationMember, bool) {
	conv, err := h.convs.ByID(convID)
	if err != nil {
		httpx.Internal(c, err)
		return nil, false
	}
	if conv == nil {
		httpx.Fail(c, http.StatusNotFound, "会话不存在")
		return nil, false
	}
	me := middleware.UserFrom(c)
	if me == nil {
		httpx.Fail(c, http.StatusUnauthorized, "请先登录")
		return nil, false
	}
	m, err := h.convs.MemberOf(convID, me.ID)
	if err != nil {
		httpx.Internal(c, err)
		return nil, false
	}
	if m == nil {
		httpx.Fail(c, http.StatusForbidden, "无权访问该会话")
		return nil, false
	}
	return m, true
}

// List GET /api/agents —— 我创建的 Agent。
func (h *AgentHandler) List(c *gin.Context) {
	me := middleware.UserFrom(c)
	rows, err := h.agents.ByOwner(me.ID)
	if err != nil {
		httpx.Internal(c, err)
		return
	}
	if rows == nil {
		rows = []model.Agent{}
	}
	c.JSON(http.StatusOK, rows)
}

type agentCreateReq struct {
	Name         string `json:"name"`
	Model        string `json:"model"`
	SystemPrompt string `json:"systemPrompt"`
	AvatarColor  string `json:"avatarColor"`
	RatePerMin   *int   `json:"ratePerMin"`
	DailyLimit   *int   `json:"dailyLimit"`
	MaxTokens    *int   `json:"maxTokens"`
}

func validateAgentName(raw string) (string, bool) {
	name := strings.TrimSpace(raw)
	if n := utf8.RuneCountInString(name); n < 1 || n > 30 {
		return "", false
	}
	return name, true
}

// Create POST /api/agents
func (h *AgentHandler) Create(c *gin.Context) {
	me := middleware.UserFrom(c)
	var req agentCreateReq
	if !httpx.Bind(c, &req) {
		return
	}
	name, ok := validateAgentName(req.Name)
	if !ok {
		httpx.Fail(c, http.StatusBadRequest, "Agent 名称需为 1-30 个字符")
		return
	}
	modelName := strings.TrimSpace(req.Model)
	if utf8.RuneCountInString(modelName) > 64 {
		httpx.Fail(c, http.StatusBadRequest, "模型名称不能超过 64 个字符")
		return
	}
	if utf8.RuneCountInString(req.SystemPrompt) > 4000 {
		httpx.Fail(c, http.StatusBadRequest, "系统提示词不能超过 4000 个字符")
		return
	}
	color := strings.TrimSpace(req.AvatarColor)
	if color == "" {
		color = defaultAgentColor(me.ID)
	} else if !validAvatarColor(color) {
		httpx.Fail(c, http.StatusBadRequest, "头像颜色格式应为 #RRGGBB")
		return
	}
	rate, daily, maxTokens := 6, 200, 2048
	if req.RatePerMin != nil {
		rate = *req.RatePerMin
	}
	if req.DailyLimit != nil {
		daily = *req.DailyLimit
	}
	if req.MaxTokens != nil {
		maxTokens = *req.MaxTokens
	}
	if rate < 1 || rate > 60 {
		httpx.Fail(c, http.StatusBadRequest, "每分钟调用次数需为 1-60")
		return
	}
	if daily < 1 || daily > 10000 {
		httpx.Fail(c, http.StatusBadRequest, "每日调用上限需为 1-10000")
		return
	}
	if maxTokens < 128 || maxTokens > 8192 {
		httpx.Fail(c, http.StatusBadRequest, "单次最大 token 需为 128-8192")
		return
	}
	a := &model.Agent{
		OwnerID:      me.ID,
		Name:         name,
		AvatarColor:  color,
		Model:        modelName,
		SystemPrompt: req.SystemPrompt,
		Enabled:      true,
		RatePerMin:   rate,
		DailyLimit:   daily,
		MaxTokens:    maxTokens,
		CreatedAt:    time.Now(),
		UpdatedAt:    time.Now(),
	}
	if err := h.agents.Create(a); err != nil {
		if errors.Is(err, gorm.ErrDuplicatedKey) {
			httpx.Fail(c, http.StatusConflict, "同名 Agent 已存在")
			return
		}
		httpx.Internal(c, err)
		return
	}
	c.JSON(http.StatusCreated, a)
}

// Get GET /api/agents/:id —— 仅 owner。
func (h *AgentHandler) Get(c *gin.Context) {
	me := middleware.UserFrom(c)
	id, ok := parseAgentID(c, "id")
	if !ok {
		return
	}
	a, err := h.agents.ByID(id)
	if err != nil {
		httpx.Internal(c, err)
		return
	}
	if a == nil || a.OwnerID != me.ID {
		httpx.Fail(c, http.StatusNotFound, "Agent 不存在")
		return
	}
	c.JSON(http.StatusOK, a)
}

type agentUpdateReq struct {
	Name         *string `json:"name"`
	Model        *string `json:"model"`
	SystemPrompt *string `json:"systemPrompt"`
	AvatarColor  *string `json:"avatarColor"`
	Enabled      *bool   `json:"enabled"`
	RatePerMin   *int    `json:"ratePerMin"`
	DailyLimit   *int    `json:"dailyLimit"`
	MaxTokens    *int    `json:"maxTokens"`
}

// Update PATCH /api/agents/:id —— 仅 owner。
func (h *AgentHandler) Update(c *gin.Context) {
	me := middleware.UserFrom(c)
	id, ok := parseAgentID(c, "id")
	if !ok {
		return
	}
	a, err := h.agents.ByID(id)
	if err != nil {
		httpx.Internal(c, err)
		return
	}
	if a == nil || a.OwnerID != me.ID {
		httpx.Fail(c, http.StatusNotFound, "Agent 不存在")
		return
	}
	var req agentUpdateReq
	if !httpx.Bind(c, &req) {
		return
	}
	if req.Name != nil {
		name, valid := validateAgentName(*req.Name)
		if !valid {
			httpx.Fail(c, http.StatusBadRequest, "Agent 名称需为 1-30 个字符")
			return
		}
		a.Name = name
	}
	if req.Model != nil {
		modelName := strings.TrimSpace(*req.Model)
		if utf8.RuneCountInString(modelName) > 64 {
			httpx.Fail(c, http.StatusBadRequest, "模型名称不能超过 64 个字符")
			return
		}
		a.Model = modelName
	}
	if req.SystemPrompt != nil {
		if utf8.RuneCountInString(*req.SystemPrompt) > 4000 {
			httpx.Fail(c, http.StatusBadRequest, "系统提示词不能超过 4000 个字符")
			return
		}
		a.SystemPrompt = *req.SystemPrompt
	}
	if req.AvatarColor != nil {
		color := strings.TrimSpace(*req.AvatarColor)
		if color == "" {
			color = defaultAgentColor(me.ID)
		} else if !validAvatarColor(color) {
			httpx.Fail(c, http.StatusBadRequest, "头像颜色格式应为 #RRGGBB")
			return
		}
		a.AvatarColor = color
	}
	if req.RatePerMin != nil {
		if *req.RatePerMin < 1 || *req.RatePerMin > 60 {
			httpx.Fail(c, http.StatusBadRequest, "每分钟调用次数需为 1-60")
			return
		}
		a.RatePerMin = *req.RatePerMin
	}
	if req.DailyLimit != nil {
		if *req.DailyLimit < 1 || *req.DailyLimit > 10000 {
			httpx.Fail(c, http.StatusBadRequest, "每日调用上限需为 1-10000")
			return
		}
		a.DailyLimit = *req.DailyLimit
	}
	if req.MaxTokens != nil {
		if *req.MaxTokens < 128 || *req.MaxTokens > 8192 {
			httpx.Fail(c, http.StatusBadRequest, "单次最大 token 需为 128-8192")
			return
		}
		a.MaxTokens = *req.MaxTokens
	}
	if req.Enabled != nil {
		a.Enabled = *req.Enabled
	}
	a.UpdatedAt = time.Now()
	if err := h.agents.Update(a); err != nil {
		if errors.Is(err, gorm.ErrDuplicatedKey) {
			httpx.Fail(c, http.StatusConflict, "同名 Agent 已存在")
			return
		}
		httpx.Internal(c, err)
		return
	}
	c.JSON(http.StatusOK, a)
}

// Delete DELETE /api/agents/:id —— 软删除：停用并解除全部会话绑定。
func (h *AgentHandler) Delete(c *gin.Context) {
	me := middleware.UserFrom(c)
	id, ok := parseAgentID(c, "id")
	if !ok {
		return
	}
	a, err := h.agents.ByID(id)
	if err != nil {
		httpx.Internal(c, err)
		return
	}
	if a == nil || a.OwnerID != me.ID {
		httpx.Fail(c, http.StatusNotFound, "Agent 不存在")
		return
	}
	affected, err := h.agents.Disable(id, me.ID)
	if err != nil {
		httpx.Internal(c, err)
		return
	}
	if !affected {
		httpx.Fail(c, http.StatusNotFound, "Agent 不存在")
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

func briefAgents(rows []model.Agent) []model.AgentBrief {
	out := make([]model.AgentBrief, 0, len(rows))
	for _, a := range rows {
		out = append(out, model.AgentBrief{
			ID:          a.ID,
			OwnerID:     a.OwnerID,
			Name:        a.Name,
			AvatarColor: a.AvatarColor,
			Enabled:     a.Enabled,
		})
	}
	return out
}

// ConversationAgents GET /api/conversations/:id/agents
func (h *AgentHandler) ConversationAgents(c *gin.Context) {
	convID, ok := httpx.ParseConvID(c)
	if !ok {
		return
	}
	if _, ok := h.member(c, convID); !ok {
		return
	}
	rows, err := h.agents.Bound(convID)
	if err != nil {
		httpx.Internal(c, err)
		return
	}
	c.JSON(http.StatusOK, briefAgents(rows))
}

// Bind POST /api/conversations/:id/agents
func (h *AgentHandler) Bind(c *gin.Context) {
	convID, ok := httpx.ParseConvID(c)
	if !ok {
		return
	}
	if _, ok := h.member(c, convID); !ok {
		return
	}
	me := middleware.UserFrom(c)
	var req struct {
		AgentID uint64 `json:"agentId"`
	}
	if !httpx.Bind(c, &req) {
		return
	}
	if req.AgentID == 0 {
		httpx.Fail(c, http.StatusBadRequest, "请选择 Agent")
		return
	}
	a, err := h.agents.ByID(req.AgentID)
	if err != nil {
		httpx.Internal(c, err)
		return
	}
	if a == nil {
		httpx.Fail(c, http.StatusNotFound, "Agent 不存在")
		return
	}
	if a.OwnerID != me.ID {
		httpx.Fail(c, http.StatusForbidden, "只能绑定自己创建的 Agent")
		return
	}
	if !a.Enabled {
		httpx.Fail(c, http.StatusUnprocessableEntity, "Agent 已停用")
		return
	}
	if err := h.agents.Bind(convID, req.AgentID, me.ID); err != nil {
		httpx.Internal(c, err)
		return
	}
	h.broadcastConvChange(convID)
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// Unbind DELETE /api/conversations/:id/agents/:agentId
func (h *AgentHandler) Unbind(c *gin.Context) {
	convID, ok := httpx.ParseConvID(c)
	if !ok {
		return
	}
	member, ok := h.member(c, convID)
	if !ok {
		return
	}
	me := middleware.UserFrom(c)
	agentID, ok := parseAgentID(c, "agentId")
	if !ok {
		return
	}
	a, err := h.agents.ByID(agentID)
	if err != nil {
		httpx.Internal(c, err)
		return
	}
	if a == nil {
		httpx.Fail(c, http.StatusNotFound, "Agent 不存在")
		return
	}
	allowed := a.OwnerID == me.ID || member.Role == "owner" || member.Role == "admin"
	if !allowed {
		httpx.Fail(c, http.StatusForbidden, "无权解绑该 Agent")
		return
	}
	if _, err := h.agents.Unbind(convID, agentID); err != nil {
		httpx.Internal(c, err)
		return
	}
	h.broadcastConvChange(convID)
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

func (h *AgentHandler) broadcastConvChange(convID uint) {
	if h.notify == nil {
		return
	}
	members, err := h.convs.MemberUserIDs(convID)
	if err != nil || len(members) == 0 {
		return
	}
	h.notify.ToUsers(members, gin.H{"type": "conv_change", "convId": convID, "meta": true})
}

// Runs GET /api/conversations/:id/agent-runs?limit=
func (h *AgentHandler) Runs(c *gin.Context) {
	convID, ok := httpx.ParseConvID(c)
	if !ok {
		return
	}
	if _, ok := h.member(c, convID); !ok {
		return
	}
	limit := httpx.ParseUint64Default(c.Query("limit"), 20)
	rows, err := h.agents.RecentRuns(convID, limit)
	if err != nil {
		httpx.Internal(c, err)
		return
	}
	if rows == nil {
		rows = []model.AgentRun{}
	}
	c.JSON(http.StatusOK, rows)
}

type agentRunEventView struct {
	Seq       int             `json:"seq"`
	Kind      string          `json:"kind"`
	Text      string          `json:"text,omitempty"`
	Payload   json.RawMessage `json:"payload,omitempty"`
	CreatedAt time.Time       `json:"createdAt"`
}

// canViewApprovalArgs 判断当前用户能否看到工具调用的参数快照：触发者本人或 owner/admin。
func canViewApprovalArgs(run *model.AgentRun, member *model.ConversationMember) bool {
	if run == nil || member == nil {
		return false
	}
	if run.UserID == member.UserID {
		return true
	}
	return member.Role == "owner" || member.Role == "admin"
}

// redactApprovalPayloads 复制事件并抹掉 tool_call.argsSummary，DB 行本身不改。
func redactApprovalPayloads(rows []model.AgentRunEvent) []model.AgentRunEvent {
	out := make([]model.AgentRunEvent, len(rows))
	for i, e := range rows {
		if e.Kind != "tool_call" || len(e.Payload) == 0 {
			out[i] = e
			continue
		}
		var p map[string]any
		if json.Unmarshal([]byte(e.Payload), &p) != nil {
			out[i] = e
			continue
		}
		if _, ok := p["argsSummary"]; ok {
			p["argsSummary"] = ""
			if raw, mErr := json.Marshal(p); mErr == nil {
				e.Payload = string(raw)
			}
		}
		out[i] = e
	}
	return out
}

func eventViews(rows []model.AgentRunEvent) []agentRunEventView {
	out := make([]agentRunEventView, 0, len(rows))
	for _, e := range rows {
		v := agentRunEventView{Seq: e.Seq, Kind: e.Kind, CreatedAt: e.CreatedAt}
		if e.Kind == "delta" {
			var p struct {
				Text string `json:"text"`
			}
			if json.Unmarshal([]byte(e.Payload), &p) == nil {
				v.Text = p.Text
			}
		} else if json.Valid([]byte(e.Payload)) {
			v.Payload = json.RawMessage(e.Payload)
		}
		out = append(out, v)
	}
	return out
}

// RunDetail GET /api/conversations/:id/agent-runs/:runId?afterSeq=
func (h *AgentHandler) RunDetail(c *gin.Context) {
	convID, ok := httpx.ParseConvID(c)
	if !ok {
		return
	}
	viewerMember, ok := h.member(c, convID)
	if !ok {
		return
	}
	runID, ok := parseRunID(c, "runId")
	if !ok {
		return
	}
	run, err := h.agents.RunByID(runID)
	if err != nil {
		httpx.Internal(c, err)
		return
	}
	if run == nil || run.ConversationID != convID {
		httpx.Fail(c, http.StatusNotFound, "运行记录不存在")
		return
	}
	afterSeq := httpx.ParseUint64Default(c.Query("afterSeq"), 0)
	events, err := h.agents.EventsAfter(runID, afterSeq)
	if err != nil {
		httpx.Internal(c, err)
		return
	}
	// 审批参数快照（argsSummary）只对可审批人可见：触发者本人或 owner/admin。
	// 普通成员重放 run 时抹掉，避免提前看到待发送正文摘要。
	if !canViewApprovalArgs(run, viewerMember) {
		events = redactApprovalPayloads(events)
	}
	c.JSON(http.StatusOK, gin.H{"run": run, "events": eventViews(events)})
}

// Audits GET /api/agents/:id/audits?limit=
func (h *AgentHandler) Audits(c *gin.Context) {
	me := middleware.UserFrom(c)
	agentID, ok := parseAgentID(c, "id")
	if !ok {
		return
	}
	a, err := h.agents.ByID(agentID)
	if err != nil {
		httpx.Internal(c, err)
		return
	}
	if a == nil || a.OwnerID != me.ID {
		httpx.Fail(c, http.StatusNotFound, "Agent 不存在")
		return
	}
	limit := httpx.ParseUint64Default(c.Query("limit"), 50)
	rows, err := h.agents.Audits(agentID, me.ID, limit)
	if err != nil {
		httpx.Internal(c, err)
		return
	}
	if rows == nil {
		rows = []model.AgentAudit{}
	}
	c.JSON(http.StatusOK, gin.H{"audits": rows})
}

// VerifyAudits GET /api/agents/:id/audits/verify —— 校验 append-only 哈希链。
func (h *AgentHandler) VerifyAudits(c *gin.Context) {
	me := middleware.UserFrom(c)
	agentID, ok := parseAgentID(c, "id")
	if !ok {
		return
	}
	a, err := h.agents.ByID(agentID)
	if err != nil {
		httpx.Internal(c, err)
		return
	}
	if a == nil || a.OwnerID != me.ID {
		httpx.Fail(c, http.StatusNotFound, "Agent 不存在")
		return
	}
	count, brokenAt, valid, err := h.agents.VerifyAudits(agentID, me.ID)
	if err != nil {
		httpx.Internal(c, err)
		return
	}
	resp := gin.H{"ok": valid, "count": count}
	if brokenAt > 0 {
		resp["brokenAt"] = brokenAt
	}
	c.JSON(http.StatusOK, resp)
}
