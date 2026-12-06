package service

import "testing"

func TestClassifyChangedFiles(t *testing.T) {
	cases := []struct {
		name     string
		files    []string
		backend  bool
		frontend bool
	}{
		{"后端 go 文件", []string{"server/internal/service/updater.go"}, true, false},
		{"迁移 sql 打进二进制", []string{"server/migrations/0039_ownership_transfers.sql"}, true, false},
		{"server go.mod", []string{"server/go.mod", "server/go.sum"}, true, false},
		{"前端 vue", []string{"web/src/views/AdminView.vue"}, false, true},
		{"前端 lock", []string{"web/package-lock.json"}, false, true},
		{"前后端混合", []string{"server/x.go", "web/src/main.ts"}, true, true},
		{"仅文档", []string{"docs/后端需求规格.md", "CHANGELOG.md", "README.md"}, false, false},
		{"官网与契约", []string{"website/public/content/docs/api-spec.md", "contracts/rest-samples.json"}, false, false},
		{"CI 与部署脚本", []string{".github/workflows/go.yml", "deploy/install.sh", "scripts/check-contracts.mjs"}, false, false},
		{"插件示例不参与构建", []string{"plugins/examples/bot.plugin.js", "plugins/server-examples/host-kit/main.go"}, false, false},
		{"测试目录", []string{"tests/e2e/login.spec.ts"}, false, false},
		{"前端加文档", []string{"web/src/a.ts", "docs/b.md"}, false, true},
		{"反斜杠路径", []string{`web\src\main.ts`}, false, true},
		{"未知路径保守全编", []string{"tools/gen.sh"}, true, true},
		{"空列表", nil, false, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			b, f := classifyChangedFiles(c.files)
			if b != c.backend || f != c.frontend {
				t.Fatalf("classify(%v) = backend=%v frontend=%v，期望 backend=%v frontend=%v",
					c.files, b, f, c.backend, c.frontend)
			}
		})
	}
}

func TestDecideBuildScopeShortCircuits(t *testing.T) {
	u := NewUpdater(t.TempDir(), "0", ReleaseSource{})

	// 缺少构建记录：保守全量编译（不联网，不读 git）。
	if s := u.decideBuildScope(t.TempDir(), "", "abc123"); !s.Backend || !s.Frontend {
		t.Fatalf("空基线应全量编译，得到 %+v", s)
	}
	// 基线即目标：不编译。
	if s := u.decideBuildScope(t.TempDir(), "same", "same"); s.Backend || s.Frontend {
		t.Fatalf("基线即目标不应编译，得到 %+v", s)
	}
	// 无法确定目标：保守全量编译。
	if s := u.decideBuildScope(t.TempDir(), "base", ""); !s.Backend || !s.Frontend {
		t.Fatalf("空目标应全量编译，得到 %+v", s)
	}
}
