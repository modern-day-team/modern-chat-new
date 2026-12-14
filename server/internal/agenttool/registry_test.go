package agenttool

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestRegistryRejectsInvalidNames(t *testing.T) {
	r := NewRegistry()
	for _, name := range []string{"", "has space", "工具", "a/b", strings.Repeat("a", 65)} {
		if err := r.Register(Tool{
			Name: name, Description: "x", Risk: RiskRead,
			Parameters: map[string]any{"type": "object"},
		}); err == nil {
			t.Fatalf("非法工具名被接受: %q", name)
		}
	}
	if err := r.Register(Tool{
		Name: "ok_name-1", Description: "x", Risk: RiskRead,
		Parameters: map[string]any{"type": "object"},
	}); err != nil {
		t.Fatalf("合法工具名被拒: %v", err)
	}
	if err := r.Register(Tool{
		Name: "ok_name-1", Description: "x", Risk: RiskRead,
		Parameters: map[string]any{"type": "object"},
	}); err == nil {
		t.Fatal("重复注册应报错")
	}
}

func TestRegistryRejectsInvalidRisk(t *testing.T) {
	r := NewRegistry()
	if err := r.Register(Tool{
		Name: "x", Description: "x", Risk: "danger",
		Parameters: map[string]any{"type": "object"},
	}); err == nil {
		t.Fatal("非法风险等级应报错")
	}
}

func TestBuiltinDefinitions(t *testing.T) {
	r := Builtin()
	list := r.List()
	if len(list) != 3 || list[0].Name != "conv_search" || list[1].Name != "sandbox_echo" || list[2].Name != "conv_send" {
		t.Fatalf("内置工具顺序/名称错误: %#v", list)
	}
	if list[0].Risk != RiskRead || list[1].Risk != RiskExternal || list[2].Risk != RiskWrite {
		t.Fatalf("风险等级错误: %s / %s / %s", list[0].Risk, list[1].Risk, list[2].Risk)
	}
	defs := r.Definitions()
	raw, err := json.Marshal(defs)
	if err != nil {
		t.Fatalf("definitions 不可序列化: %v", err)
	}
	if !strings.Contains(string(raw), `"type":"function"`) || !strings.Contains(string(raw), `"conv_search"`) {
		t.Fatalf("definitions 形状错误: %s", raw)
	}
	// 参数 schema 必须是对象，且 conv_search 的 query 必填
	params, _ := json.Marshal(list[0].Parameters)
	if !strings.Contains(string(params), `"required":["query"]`) {
		t.Fatalf("conv_search 参数 schema 错误: %s", params)
	}
}

func TestParseArgs(t *testing.T) {
	tool, ok := Builtin().Get("conv_search")
	if !ok {
		t.Fatal("conv_search 未注册")
	}
	args, err := tool.ParseArgs(`{"query":"部署","limit":5}`)
	if err != nil || args["query"] != "部署" {
		t.Fatalf("ParseArgs: %#v err=%v", args, err)
	}
	if args, err := tool.ParseArgs(""); err != nil || args == nil || len(args) != 0 {
		t.Fatalf("空参数应返回空对象: %#v err=%v", args, err)
	}
	if _, err := tool.ParseArgs("[]"); err == nil {
		t.Fatal("数组参数应被拒绝")
	}
	if _, err := tool.ParseArgs("null"); err != nil {
		t.Fatal("null 应按空对象处理")
	}
}
