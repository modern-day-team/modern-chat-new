package mcp

import (
	"context"
	"fmt"
	"log/slog"
	"regexp"
	"strings"
	"time"
)

var modelNameRe = regexp.MustCompile(`[^a-z0-9_]+`)

type Tool struct {
	// ModelName 是模型可见的 OpenAI tools 名（mcp_<server>_<tool>，已清洗/去重）。
	ModelName   string
	Server      string
	RemoteName  string
	Description string
	InputSchema map[string]any
	Risk        string
}

// Manager 管理多个 MCP server 的客户端与已发现工具；启动时发现失败只跳过该
// server，不阻塞主服务（MCP 不可用不应让聊天不可用）。
type Manager struct {
	clients map[string]*Client
	tools   []Tool
	byModel map[string]Tool
}

func Discover(ctx context.Context, cfg *Config) *Manager {
	m := &Manager{clients: map[string]*Client{}, byModel: map[string]Tool{}}
	if cfg == nil {
		return m
	}
	used := map[string]bool{}
	for _, sc := range cfg.Servers {
		client := NewClient(sc)
		dctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		err := client.Initialize(dctx)
		if err != nil {
			cancel()
			slog.Warn("mcp initialize failed", "server", sc.Name, "err", err.Error())
			continue
		}
		tools, err := client.ListTools(dctx)
		cancel()
		if err != nil {
			slog.Warn("mcp tools/list failed", "server", sc.Name, "err", err.Error())
			continue
		}
		m.clients[sc.Name] = client
		for _, t := range tools {
			model := modelName(sc.Name, t.Name)
			for used[model] {
				model += "_2"
			}
			used[model] = true
			tool := Tool{
				ModelName: model, Server: sc.Name, RemoteName: t.Name,
				Description: t.Description, InputSchema: t.InputSchema, Risk: sc.Risk,
			}
			m.tools = append(m.tools, tool)
			m.byModel[model] = tool
		}
	}
	return m
}

func modelName(server, tool string) string {
	clean := func(s string) string {
		s = strings.ToLower(strings.TrimSpace(s))
		s = modelNameRe.ReplaceAllString(s, "_")
		s = strings.Trim(s, "_")
		return s
	}
	name := "mcp_" + clean(server) + "_" + clean(tool)
	if len(name) > 64 {
		name = name[:64]
	}
	return name
}

func (m *Manager) Tools() []Tool {
	if m == nil {
		return nil
	}
	return m.tools
}

func (m *Manager) Call(ctx context.Context, modelName string, args map[string]any) (string, error) {
	if m == nil {
		return "", fmt.Errorf("MCP 未配置")
	}
	tool, ok := m.byModel[modelName]
	if !ok {
		return "", fmt.Errorf("MCP 工具不存在")
	}
	client := m.clients[tool.Server]
	if client == nil {
		return "", fmt.Errorf("MCP server 不可用")
	}
	return client.CallTool(ctx, tool.RemoteName, args)
}
