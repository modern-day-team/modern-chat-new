package ws

import (
	"encoding/json"
	"sort"
	"strings"
)

// agentToolCallDelta 是 OpenAI 兼容流式响应里 delta.tool_calls 的单条增量。
// arguments 会分多个 chunk 到达，必须按 index 聚合后再解析 JSON。
type agentToolCallDelta struct {
	Index    int    `json:"index"`
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

type agentStreamChunk struct {
	Content      string
	ToolCalls    []agentToolCallDelta
	FinishReason string
	Role         string
}

type agentSSEChoice struct {
	Delta struct {
		Role      string               `json:"role"`
		Content   string               `json:"content"`
		ToolCalls []agentToolCallDelta `json:"tool_calls"`
	} `json:"delta"`
	Message struct {
		Content string `json:"content"`
	} `json:"message"`
	FinishReason string `json:"finish_reason"`
}

// parseAgentSSEChunk 解析一条 SSE data JSON，同时支持内容增量与工具调用增量；
// 解析失败返回零值（keepalive/usage 帧或非 OpenAI 兼容载荷）。
func parseAgentSSEChunk(raw []byte) agentStreamChunk {
	var payload struct {
		Choices []agentSSEChoice `json:"choices"`
	}
	if json.Unmarshal(raw, &payload) != nil || len(payload.Choices) == 0 {
		return agentStreamChunk{}
	}
	ch := payload.Choices[0]
	content := ch.Delta.Content
	if content == "" {
		content = ch.Message.Content
	}
	return agentStreamChunk{
		Content:      content,
		ToolCalls:    ch.Delta.ToolCalls,
		FinishReason: ch.FinishReason,
		Role:         ch.Delta.Role,
	}
}

// agentToolCall 聚合后的工具调用：Arguments 是完整 JSON 字符串。
type agentToolCall struct {
	ID        string
	Name      string
	Arguments string
}

type agentToolCallAccumulator struct {
	byIndex map[int]*struct {
		id        string
		name      string
		arguments strings.Builder
	}
	order []int
}

func newAgentToolCallAccumulator() *agentToolCallAccumulator {
	return &agentToolCallAccumulator{byIndex: make(map[int]*struct {
		id        string
		name      string
		arguments strings.Builder
	})}
}

func (a *agentToolCallAccumulator) Add(deltas []agentToolCallDelta) {
	for _, d := range deltas {
		cur, ok := a.byIndex[d.Index]
		if !ok {
			cur = &struct {
				id        string
				name      string
				arguments strings.Builder
			}{}
			a.byIndex[d.Index] = cur
			a.order = append(a.order, d.Index)
		}
		if d.ID != "" {
			cur.id = d.ID
		}
		if d.Function.Name != "" {
			cur.name = d.Function.Name
		}
		cur.arguments.WriteString(d.Function.Arguments)
	}
}

func (a *agentToolCallAccumulator) Empty() bool {
	for _, cur := range a.byIndex {
		if cur.name != "" {
			return false
		}
	}
	return true
}

// Calls 按首次出现的 index 顺序返回聚合结果，参数 JSON 原样返回给调用方校验。
func (a *agentToolCallAccumulator) Calls() []agentToolCall {
	indices := append([]int(nil), a.order...)
	sort.Ints(indices)
	out := make([]agentToolCall, 0, len(indices))
	for _, idx := range indices {
		cur := a.byIndex[idx]
		out = append(out, agentToolCall{
			ID: cur.id, Name: cur.name, Arguments: cur.arguments.String(),
		})
	}
	return out
}
