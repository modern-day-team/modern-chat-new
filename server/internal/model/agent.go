package model

import "time"

// Agent 是用户创建的会话 Agent。它不是 users 行、不进好友/搜索体系，
// 通过 conversation_agents 绑定到会话；会话成员校验仍以人类成员为准。
type Agent struct {
	ID      uint64 `gorm:"primaryKey" json:"id"`
	OwnerID uint   `gorm:"not null;uniqueIndex:uk_agents_owner_name,priority:1" json:"ownerId"`
	// Name 同一 owner 下唯一；长度与昵称口径一致，便于气泡展示。
	Name        string `gorm:"size:30;not null;uniqueIndex:uk_agents_owner_name,priority:2" json:"name"`
	AvatarColor string `gorm:"size:16;not null;default:'#0052D9'" json:"avatarColor"`
	// Model 空串表示使用服务端 AI_MODEL。
	Model string `gorm:"size:64;not null;default:''" json:"model"`
	// SystemPrompt 仅 owner 可见；不下发给会话其他成员。
	SystemPrompt string `gorm:"type:text;not null" json:"systemPrompt"`
	Enabled      bool   `gorm:"not null;default:1" json:"enabled"`
	// RatePerMin / DailyLimit 按「调用者」计数，不是按 Agent owner。
	RatePerMin int       `gorm:"not null;default:6" json:"ratePerMin"`
	DailyLimit int       `gorm:"not null;default:200" json:"dailyLimit"`
	MaxTokens  int       `gorm:"not null;default:2048" json:"maxTokens"`
	CreatedAt  time.Time `json:"createdAt"`
	UpdatedAt  time.Time `json:"-"`
}

func (Agent) TableName() string { return "agents" }

// AgentBrief 是会话成员可见的 Agent 摘要，不含 system_prompt、model 与配额。
type AgentBrief struct {
	ID          uint64 `json:"id"`
	OwnerID     uint   `json:"ownerId"`
	Name        string `json:"name"`
	AvatarColor string `json:"avatarColor"`
	Enabled     bool   `json:"enabled"`
}

// ConversationAgent 会话与 Agent 的绑定。同一会话重复绑定幂等；
// Agent owner 或群主/管理员可解绑，解绑不删除历史消息。
type ConversationAgent struct {
	ID             uint64    `gorm:"primaryKey" json:"-"`
	ConversationID uint      `gorm:"not null;uniqueIndex:uk_conversation_agent,priority:1" json:"conversationId"`
	AgentID        uint64    `gorm:"not null;uniqueIndex:uk_conversation_agent,priority:2;index:idx_conversation_agents_agent" json:"agentId"`
	AddedBy        uint      `gorm:"not null" json:"addedBy"`
	CreatedAt      time.Time `json:"createdAt"`
}

func (ConversationAgent) TableName() string { return "conversation_agents" }

// AgentRunStatus 是 run 的终态/运行态。completed 统一叫 done，避免与前端
// 其他域的 status 语义混淆。
const (
	AgentRunRunning  = "running"
	AgentRunDone     = "done"
	AgentRunFailed   = "failed"
	AgentRunCanceled = "canceled"
	AgentRunTimeout  = "timeout"
)

// AgentRun 一次 Agent 调用。同一 prompt 消息最多一个 run（唯一索引保证），
// 重试不会重复调用模型。
type AgentRun struct {
	ID                 uint64 `gorm:"primaryKey" json:"id"`
	ConversationID     uint   `gorm:"not null;uniqueIndex:uk_agent_runs_trigger,priority:1;index:idx_agent_runs_conv" json:"convId"`
	AgentID            uint64 `gorm:"not null;index:idx_agent_runs_agent;index:idx_agent_runs_quota,priority:1" json:"agentId"`
	UserID             uint   `gorm:"not null;index:idx_agent_runs_quota,priority:2" json:"userId"`
	TriggerMessageID   uint64 `gorm:"not null;uniqueIndex:uk_agent_runs_trigger,priority:2" json:"triggerMessageId"`
	TriggerClientMsgID string `gorm:"size:36;not null;default:''" json:"-"`
	Status             string `gorm:"size:16;not null;default:running;index" json:"status"`
	LastSeq            int    `gorm:"not null;default:0" json:"lastSeq"`
	// MessageID 成功结束时落库的回复消息 id；失败但保存了部分回复时也可能有值。
	MessageID *uint64    `json:"messageId,omitempty"`
	Error     string     `gorm:"size:500;not null;default:''" json:"error,omitempty"`
	StartedAt *time.Time `gorm:"type:datetime(3)" json:"startedAt"`
	EndedAt   *time.Time `gorm:"type:datetime(3)" json:"endedAt,omitempty"`
	CreatedAt time.Time  `gorm:"type:datetime(3);index:idx_agent_runs_quota,priority:3" json:"-"`
}

func (AgentRun) TableName() string { return "agent_runs" }

// AgentRunEvent 流式增量事件。P0 只有 delta；tool_call / approval 预留。
// Payload 是 JSON，delta 为 {"text":"..."}；不直接存正文列，便于后续扩展字段。
type AgentRunEvent struct {
	RunID     uint64    `gorm:"primaryKey;autoIncrement:false" json:"-"`
	Seq       int       `gorm:"primaryKey;autoIncrement:false" json:"seq"`
	Kind      string    `gorm:"size:16;not null" json:"kind"`
	Payload   string    `gorm:"type:mediumtext;not null" json:"-"`
	CreatedAt time.Time `gorm:"type:datetime(3)" json:"createdAt"`
}

func (AgentRunEvent) TableName() string { return "agent_run_events" }

// AgentAudit 每次 run 开始/结束/失败/取消各一行。
// P0 只存 prompt/回复的 sha256，不存正文；P1 再补 prev_hash 链式校验。
type AgentAudit struct {
	ID             uint64 `gorm:"primaryKey" json:"id"`
	RunID          uint64 `gorm:"not null;index:idx_agent_audits_run" json:"runId"`
	AgentID        uint64 `gorm:"not null;index:idx_agent_audits_agent" json:"agentId"`
	OwnerID        uint   `gorm:"not null" json:"-"`
	ConversationID uint   `gorm:"not null" json:"conversationId"`
	ActorID        uint   `gorm:"not null" json:"actorId"`
	Action         string `gorm:"size:32;not null" json:"action"`
	Risk           string `gorm:"size:16;not null;default:read" json:"risk"`
	Status         string `gorm:"size:16;not null;default:''" json:"status"`
	InputHash      string `gorm:"size:64;not null;default:''" json:"inputHash"`
	OutputHash     string `gorm:"size:64;not null;default:''" json:"outputHash"`
	// P1 审计链：PrevHash 是上一条审计（同 Agent）的 Hash；空串表示链首或 P0 存量行。
	PrevHash  string    `gorm:"size:64;not null;default:''" json:"prevHash"`
	Hash      string    `gorm:"size:64;not null;default:'';index:idx_agent_audits_hash" json:"hash"`
	Detail    string    `gorm:"size:500;not null;default:''" json:"detail"`
	CreatedAt time.Time `gorm:"type:datetime(3);index:idx_agent_audits_created" json:"createdAt"`
}

func (AgentAudit) TableName() string { return "agent_audits" }

// AgentAuditHead 每个 Agent 的审计链头：追加时行锁串行化，避免并发写分叉。
type AgentAuditHead struct {
	AgentID   uint64    `gorm:"primaryKey;autoIncrement:false" json:"-"`
	LastHash  string    `gorm:"size:64;not null;default:''" json:"-"`
	LastID    uint64    `gorm:"not null;default:0" json:"-"`
	UpdatedAt time.Time `gorm:"type:datetime(3)" json:"-"`
}

func (AgentAuditHead) TableName() string { return "agent_audit_heads" }

// Agent 工具审批状态。pending 是唯一可决策状态；其余均为终态。
const (
	AgentApprovalPending  = "pending"
	AgentApprovalApproved = "approved"
	AgentApprovalRejected = "rejected"
	AgentApprovalTimeout  = "timeout"
	AgentApprovalCanceled = "canceled"
)

// AgentApproval 写/外部副作用工具执行前的人类审批行。
// Args 是模型原始参数的快照（可能含用户内容），只给审批人/owner；审批结果进审计链。
type AgentApproval struct {
	ID             uint64     `gorm:"primaryKey" json:"id"`
	RunID          uint64     `gorm:"not null;index:idx_agent_approvals_run" json:"runId"`
	AgentID        uint64     `gorm:"not null" json:"agentId"`
	ConversationID uint       `gorm:"not null" json:"conversationId"`
	RequesterID    uint       `gorm:"not null" json:"requesterId"`
	Tool           string     `gorm:"size:64;not null" json:"tool"`
	Risk           string     `gorm:"size:16;not null" json:"risk"`
	Args           string     `gorm:"type:mediumtext;not null" json:"-"`
	Status         string     `gorm:"size:16;not null;default:pending;index:idx_agent_approvals_status" json:"status"`
	DecidedBy      *uint      `json:"decidedBy,omitempty"`
	CreatedAt      time.Time  `gorm:"type:datetime(3)" json:"createdAt"`
	DecidedAt      *time.Time `gorm:"type:datetime(3)" json:"decidedAt,omitempty"`
	ExpiresAt      *time.Time `gorm:"type:datetime(3)" json:"expiresAt,omitempty"`
}

func (AgentApproval) TableName() string { return "agent_approvals" }

// AgentWorkflow 跨会话定时任务：按间隔把 Prompt 作为 owner 的普通消息发送，
// 再启动一次 Agent run；写工具仍需审批（无人审批会超时，不执行）。
type AgentWorkflow struct {
	ID              uint64     `gorm:"primaryKey" json:"id"`
	OwnerID         uint       `gorm:"not null;uniqueIndex:uk_agent_workflows_name,priority:1;index:idx_agent_workflows_owner,priority:1" json:"ownerId"`
	AgentID         uint64     `gorm:"not null" json:"agentId"`
	ConversationID  uint       `gorm:"not null" json:"convId"`
	Name            string     `gorm:"size:30;not null;uniqueIndex:uk_agent_workflows_name,priority:2" json:"name"`
	Prompt          string     `gorm:"type:text;not null" json:"prompt"`
	IntervalMinutes int        `gorm:"not null;default:60" json:"intervalMinutes"`
	Enabled         bool       `gorm:"not null;default:1;index:idx_agent_workflows_due,priority:1" json:"enabled"`
	NextRunAt       time.Time  `gorm:"type:datetime(3);not null;index:idx_agent_workflows_due,priority:2" json:"nextRunAt"`
	LastRunAt       *time.Time `gorm:"type:datetime(3)" json:"lastRunAt,omitempty"`
	LastError       string     `gorm:"size:500;not null;default:''" json:"lastError,omitempty"`
	CreatedAt       time.Time  `gorm:"type:datetime(3)" json:"createdAt"`
	UpdatedAt       time.Time  `gorm:"type:datetime(3)" json:"-"`
}

func (AgentWorkflow) TableName() string { return "agent_workflows" }
