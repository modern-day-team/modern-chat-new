package chat

import (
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

// AgentWorkflowHandler 跨会话 Agent 定时任务（P5）。
type AgentWorkflowHandler struct {
	workflows *store.AgentWorkflowStore
	agents    *store.AgentStore
	convs     *store.ConversationStore
}

func NewAgentWorkflowHandler(w *store.AgentWorkflowStore, a *store.AgentStore, c *store.ConversationStore) *AgentWorkflowHandler {
	return &AgentWorkflowHandler{workflows: w, agents: a, convs: c}
}

func parseWorkflowID(c *gin.Context) (uint64, bool) {
	id := httpx.ParseUint64(c.Param("id"))
	if id == 0 {
		httpx.Fail(c, http.StatusNotFound, "定时任务不存在")
		return 0, false
	}
	return id, true
}

func validWorkflowName(raw string) (string, bool) {
	name := strings.TrimSpace(raw)
	n := utf8.RuneCountInString(name)
	return name, n >= 1 && n <= 30
}

func validWorkflowPrompt(raw string) (string, bool) {
	p := strings.TrimSpace(raw)
	n := utf8.RuneCountInString(p)
	return p, n >= 1 && n <= 4000
}

// List GET /api/agent-workflows?convId=
func (h *AgentWorkflowHandler) List(c *gin.Context) {
	me := middleware.UserFrom(c)
	convID := uint(httpx.ParseUint64(c.Query("convId")))
	if convID > 0 {
		if m, _ := h.convs.MemberOf(convID, me.ID); m == nil {
			httpx.Fail(c, http.StatusForbidden, "无权访问该会话")
			return
		}
	}
	rows, err := h.workflows.List(me.ID, convID)
	if err != nil {
		httpx.Internal(c, err)
		return
	}
	if rows == nil {
		rows = []model.AgentWorkflow{}
	}
	c.JSON(http.StatusOK, rows)
}

type workflowCreateReq struct {
	Name            string `json:"name"`
	AgentID         uint64 `json:"agentId"`
	ConvID          uint   `json:"convId"`
	Prompt          string `json:"prompt"`
	IntervalMinutes int    `json:"intervalMinutes"`
	Enabled         *bool  `json:"enabled"`
}

// Create POST /api/agent-workflows
func (h *AgentWorkflowHandler) Create(c *gin.Context) {
	me := middleware.UserFrom(c)
	var req workflowCreateReq
	if !httpx.Bind(c, &req) {
		return
	}
	name, ok := validWorkflowName(req.Name)
	if !ok {
		httpx.Fail(c, http.StatusBadRequest, "任务名称需为 1-30 个字符")
		return
	}
	prompt, ok := validWorkflowPrompt(req.Prompt)
	if !ok {
		httpx.Fail(c, http.StatusBadRequest, "Prompt 需为 1-4000 个字符")
		return
	}
	if req.IntervalMinutes < 5 || req.IntervalMinutes > 10080 {
		httpx.Fail(c, http.StatusBadRequest, "执行间隔需为 5-10080 分钟")
		return
	}
	if req.AgentID == 0 || req.ConvID == 0 {
		httpx.Fail(c, http.StatusBadRequest, "请选择 Agent 与会话")
		return
	}
	member, err := h.convs.MemberOf(req.ConvID, me.ID)
	if err != nil || member == nil {
		httpx.Fail(c, http.StatusForbidden, "无权访问该会话")
		return
	}
	agent, err := h.agents.ByID(req.AgentID)
	if err != nil {
		httpx.Internal(c, err)
		return
	}
	if agent == nil || agent.OwnerID != me.ID || !agent.Enabled {
		httpx.Fail(c, http.StatusUnprocessableEntity, "Agent 不存在、已停用或不属于你")
		return
	}
	bound, err := h.agents.IsBound(req.ConvID, req.AgentID)
	if err != nil || !bound {
		httpx.Fail(c, http.StatusUnprocessableEntity, "Agent 未绑定到该会话")
		return
	}
	now := time.Now()
	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	w := &model.AgentWorkflow{
		OwnerID: me.ID, AgentID: req.AgentID, ConversationID: req.ConvID,
		Name: name, Prompt: prompt, IntervalMinutes: req.IntervalMinutes,
		Enabled: enabled, NextRunAt: now.Add(time.Duration(req.IntervalMinutes) * time.Minute),
		CreatedAt: now, UpdatedAt: now,
	}
	if err := h.workflows.Create(w); err != nil {
		if errors.Is(err, gorm.ErrDuplicatedKey) {
			httpx.Fail(c, http.StatusConflict, "同名定时任务已存在")
			return
		}
		httpx.Internal(c, err)
		return
	}
	c.JSON(http.StatusCreated, w)
}

type workflowUpdateReq struct {
	Name            *string `json:"name"`
	Prompt          *string `json:"prompt"`
	IntervalMinutes *int    `json:"intervalMinutes"`
	Enabled         *bool   `json:"enabled"`
}

// Update PATCH /api/agent-workflows/:id
func (h *AgentWorkflowHandler) Update(c *gin.Context) {
	me := middleware.UserFrom(c)
	id, ok := parseWorkflowID(c)
	if !ok {
		return
	}
	w, err := h.workflows.ByID(id)
	if err != nil {
		httpx.Internal(c, err)
		return
	}
	if w == nil || w.OwnerID != me.ID {
		httpx.Fail(c, http.StatusNotFound, "定时任务不存在")
		return
	}
	var req workflowUpdateReq
	if !httpx.Bind(c, &req) {
		return
	}
	if req.Name != nil {
		name, valid := validWorkflowName(*req.Name)
		if !valid {
			httpx.Fail(c, http.StatusBadRequest, "任务名称需为 1-30 个字符")
			return
		}
		w.Name = name
	}
	if req.Prompt != nil {
		prompt, valid := validWorkflowPrompt(*req.Prompt)
		if !valid {
			httpx.Fail(c, http.StatusBadRequest, "Prompt 需为 1-4000 个字符")
			return
		}
		w.Prompt = prompt
	}
	if req.IntervalMinutes != nil {
		if *req.IntervalMinutes < 5 || *req.IntervalMinutes > 10080 {
			httpx.Fail(c, http.StatusBadRequest, "执行间隔需为 5-10080 分钟")
			return
		}
		w.IntervalMinutes = *req.IntervalMinutes
		w.NextRunAt = time.Now().Add(time.Duration(w.IntervalMinutes) * time.Minute)
	}
	if req.Enabled != nil {
		w.Enabled = *req.Enabled
		if *req.Enabled {
			w.NextRunAt = time.Now().Add(time.Duration(w.IntervalMinutes) * time.Minute)
		}
	}
	if err := h.workflows.Save(w); err != nil {
		if errors.Is(err, gorm.ErrDuplicatedKey) {
			httpx.Fail(c, http.StatusConflict, "同名定时任务已存在")
			return
		}
		httpx.Internal(c, err)
		return
	}
	c.JSON(http.StatusOK, w)
}

// Delete DELETE /api/agent-workflows/:id
func (h *AgentWorkflowHandler) Delete(c *gin.Context) {
	me := middleware.UserFrom(c)
	id, ok := parseWorkflowID(c)
	if !ok {
		return
	}
	okDel, err := h.workflows.Delete(id, me.ID)
	if err != nil {
		httpx.Internal(c, err)
		return
	}
	if !okDel {
		httpx.Fail(c, http.StatusNotFound, "定时任务不存在")
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}
