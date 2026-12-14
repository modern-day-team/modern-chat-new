package ws

import "testing"

func TestParseAgentSSEChunkContentAndToolCalls(t *testing.T) {
	ch := parseAgentSSEChunk([]byte(`{"choices":[{"delta":{"role":"assistant","content":"先查一下","tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"conv_search","arguments":"{\"query\":"}}]},"finish_reason":"tool_calls"}]}`))
	if ch.Content != "先查一下" || len(ch.ToolCalls) != 1 || ch.ToolCalls[0].Function.Name != "conv_search" || ch.FinishReason != "tool_calls" {
		t.Fatalf("chunk 解析错误: %#v", ch)
	}
	// message.content 兜底（部分兼容实现）
	if got := parseAgentSSEChunk([]byte(`{"choices":[{"message":{"content":"兜底"}}]}`)); got.Content != "兜底" {
		t.Fatalf("message.content 兜底失败: %#v", got)
	}
	// 非法/空 choices 返回零值
	if got := parseAgentSSEChunk([]byte(`not-json`)); got.Content != "" || len(got.ToolCalls) != 0 {
		t.Fatalf("坏 JSON 应返回零值: %#v", got)
	}
}

func TestAgentToolCallAccumulatorFragments(t *testing.T) {
	acc := newAgentToolCallAccumulator()
	for _, raw := range []string{
		`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_a","function":{"name":"conv_search","arguments":"{\"que"}}]}}]}`,
		`{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"ry\":\"部署\"}"}}]}}]}`,
		`{"choices":[{"delta":{"tool_calls":[{"index":1,"id":"call_b","function":{"name":"conv_send","arguments":"{\"content\":\"好\"}"}}]}}]}`,
	} {
		acc.Add(parseAgentSSEChunk([]byte(raw)).ToolCalls)
	}
	if acc.Empty() {
		t.Fatal("accumulator 不应为空")
	}
	calls := acc.Calls()
	if len(calls) != 2 {
		t.Fatalf("calls len=%d", len(calls))
	}
	if calls[0].ID != "call_a" || calls[0].Name != "conv_search" || calls[0].Arguments != `{"query":"部署"}` {
		t.Fatalf("call_a 聚合错误: %#v", calls[0])
	}
	if calls[1].ID != "call_b" || calls[1].Name != "conv_send" || calls[1].Arguments != `{"content":"好"}` {
		t.Fatalf("call_b 聚合错误: %#v", calls[1])
	}
}

func TestAgentToolCallAccumulatorEmpty(t *testing.T) {
	acc := newAgentToolCallAccumulator()
	acc.Add(parseAgentSSEChunk([]byte(`{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"{}"}}]}}]}`)).ToolCalls)
	if !acc.Empty() {
		t.Fatal("无 name 的 slot 应视为空")
	}
}
