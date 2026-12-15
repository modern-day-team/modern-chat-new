// Package agenttool 定义 Agent 可调用的工具元数据与风险等级。
//
// P1 只做「注册表 + 参数校验」：工具执行仍由 ws 的 Agent 运行链路负责，
// 审批与沙箱在后续切片接入。工具名必须符合 OpenAI tools 的命名约束，
// 否则上游会直接拒绝整个请求。
package agenttool

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
)

// Risk 工具风险等级：只读自动执行；写操作与外部副作用必须经人类审批。
type Risk string

const (
	RiskRead     Risk = "read"
	RiskWrite    Risk = "write"
	RiskExternal Risk = "external"
)

var nameRe = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)

// Tool 是一个可注册工具的元数据。Parameters 直接作为 OpenAI tools 的 JSON Schema。
type Tool struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Risk        Risk           `json:"-"`
	Parameters  map[string]any `json:"parameters"`
	// Source 是执行来源：空/builtin 由 ws 内置 switch 执行；mcp 由 MCP 管理器执行。
	Source string `json:"-"`
	Server string `json:"-"`
}

// Valid 校验工具名与风险等级。
func (t Tool) Valid() error {
	if !nameRe.MatchString(t.Name) {
		return fmt.Errorf("工具名 %q 非法：仅允许字母/数字/下划线/连字符，长度 1-64", t.Name)
	}
	if strings.TrimSpace(t.Description) == "" {
		return fmt.Errorf("工具 %s 缺少描述", t.Name)
	}
	switch t.Risk {
	case RiskRead, RiskWrite, RiskExternal:
	default:
		return fmt.Errorf("工具 %s 风险等级 %q 非法", t.Name, t.Risk)
	}
	if t.Parameters == nil {
		return fmt.Errorf("工具 %s 缺少参数 schema", t.Name)
	}
	return nil
}

// ParseArgs 把模型返回的 arguments 字符串解析为对象；非对象/非法 JSON 一律拒绝。
func (t Tool) ParseArgs(raw string) (map[string]any, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return map[string]any{}, nil
	}
	var args map[string]any
	if err := json.Unmarshal([]byte(raw), &args); err != nil {
		return nil, fmt.Errorf("工具 %s 参数不是合法 JSON 对象: %w", t.Name, err)
	}
	if args == nil {
		return map[string]any{}, nil
	}
	return args, nil
}

// Registry 保持注册顺序（上游 tools 数组顺序稳定，便于测试与缓存）。
type Registry struct {
	tools map[string]Tool
	order []string
}

func NewRegistry() *Registry {
	return &Registry{tools: make(map[string]Tool)}
}

func (r *Registry) Register(t Tool) error {
	if err := t.Valid(); err != nil {
		return err
	}
	if _, exists := r.tools[t.Name]; exists {
		return fmt.Errorf("工具 %s 重复注册", t.Name)
	}
	r.tools[t.Name] = t
	r.order = append(r.order, t.Name)
	return nil
}

func (r *Registry) Get(name string) (Tool, bool) {
	t, ok := r.tools[name]
	return t, ok
}

func (r *Registry) List() []Tool {
	out := make([]Tool, 0, len(r.order))
	for _, name := range r.order {
		out = append(out, r.tools[name])
	}
	return out
}

// Definitions 返回 OpenAI chat/completions 的 tools 数组形状。
func (r *Registry) Definitions() []map[string]any {
	list := r.List()
	out := make([]map[string]any, 0, len(list))
	for _, t := range list {
		out = append(out, map[string]any{
			"type": "function",
			"function": map[string]any{
				"name":        t.Name,
				"description": t.Description,
				"parameters":  t.Parameters,
			},
		})
	}
	return out
}

// Builtin 返回 P1 内置工具：会话内检索（只读）与会话内发消息（写，需审批）。
// 执行语义在 ws/agent.go 中按名字分派，这里只提供统一的元数据与风险等级。
func Builtin() *Registry {
	r := NewRegistry()
	_ = r.Register(Tool{
		Name: "conv_search", Source: "builtin",
		Description: "在当前会话内搜索消息，返回命中的消息摘要；只读，不需要审批。",
		Risk:        RiskRead,
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"query": map[string]any{"type": "string", "description": "关键词，1-50 字符"},
				"limit": map[string]any{"type": "integer", "minimum": 1, "maximum": 20, "description": "最多返回条数，默认 10"},
			},
			"required": []string{"query"},
		},
	})
	_ = r.Register(Tool{
		Name:        "sandbox_echo",
		Description: "在独立 agentd 进程的 WASM 沙箱中回显输入；外部副作用，必须经人类批准后执行。",
		Risk:        RiskExternal,
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"input": map[string]any{"type": "string", "description": "要传入沙箱的文本，1-4000 字符"},
			},
			"required": []string{"input"},
		},
	})
	_ = r.Register(Tool{
		Name:        "conv_send",
		Description: "以 Agent 身份向当前会话发送一条文本消息；写操作，必须经人类批准后执行。",
		Risk:        RiskWrite,
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"content": map[string]any{"type": "string", "description": "要发送的正文，1-5000 字符"},
			},
			"required": []string{"content"},
		},
	})
	return r
}
