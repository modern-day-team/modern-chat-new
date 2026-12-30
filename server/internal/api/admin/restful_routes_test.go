package admin

import (
	"os"
	"strings"
	"testing"
)

// RESTful 资源端点必须与旧动作端点并存，避免新规范上线时旧客户端 404。
func TestAdminRESTfulRoutesRegistered(t *testing.T) {
	b, err := os.ReadFile("../../router/router.go")
	if err != nil {
		t.Fatalf("read router.go: %v", err)
	}
	src := string(b)

	canonical := []string{
		`admin.PATCH("/users/:id"`,
		`admin.PUT("/users/:id/ban"`,
		`admin.DELETE("/users/:id/ban"`,
		`admin.PUT("/users/:id/role"`,
		`admin.GET("/users/:id/call-quota"`,
		`admin.PUT("/users/:id/call-quota"`,
		`admin.DELETE("/users/:id/sessions"`,
		`admin.POST("/users/:id/password-resets"`,
		`admin.PATCH("/plugins/:name"`,
		`admin.DELETE("/plugins/:name/installations"`,
		`admin.PATCH("/invites/:id"`,
		`admin.POST("/announcements"`,
		`admin.DELETE("/storage/orphans"`,
		`admin.POST("/update-jobs"`,
		`admin.PUT("/update/watch"`,
		`admin.DELETE("/update/watch"`,
		`admin.PATCH("/update-settings"`,
		`admin.PUT("/update/auto"`,
		`admin.DELETE("/update/auto"`,
		`admin.GET("/ownership-transfers"`,
		`admin.POST("/ownership-transfers"`,
		`admin.PATCH("/ownership-transfers/:id"`,
		`admin.GET("/ownership-transfers/staff"`,
		`admin.GET("/outbox/failed"`,
		`admin.POST("/outbox/:id/replay"`,
	}
	for _, route := range canonical {
		if !strings.Contains(src, route) {
			t.Fatalf("missing canonical RESTful route: %s", route)
		}
	}

	deprecated := []string{
		`admin.POST("/users/:id/ban"`,
		`admin.POST("/users/:id/unban"`,
		`admin.POST("/users/:id/kick"`,
		`admin.POST("/users/:id/reset-password"`,
		`admin.POST("/plugins/global-disable"`,
		`admin.POST("/plugins/purge"`,
		`admin.POST("/invites/:id/disable"`,
		`admin.POST("/announce"`,
		`admin.POST("/storage/gc"`,
		`admin.POST("/update/start"`,
		`admin.POST("/update/watch/enable"`,
		`admin.POST("/update/watch/disable"`,
		`admin.POST("/update/mode"`,
		`admin.POST("/update/auto/enable"`,
		`admin.POST("/update/auto/disable"`,
		`admin.GET("/ownership/pending"`,
		`admin.POST("/ownership/transfer"`,
		`admin.POST("/ownership/respond"`,
		`admin.POST("/ownership/cancel"`,
	}
	for _, route := range deprecated {
		if !strings.Contains(src, route) {
			t.Fatalf("missing deprecated compatibility route: %s", route)
		}
	}
}

// 规范端点必须落在 Admin 鉴权组内（字符串检查足以防止被挪到公开 / authed 组）。
func TestAdminRESTfulRoutesStayInAdminGroup(t *testing.T) {
	b, err := os.ReadFile("../../router/router.go")
	if err != nil {
		t.Fatalf("read router.go: %v", err)
	}
	src := string(b)
	start := strings.Index(src, `admin := api.Group("/admin"`)
	end := strings.Index(src, "// WebSocket")
	if start < 0 || end < 0 || end <= start {
		t.Fatal("cannot locate admin route group")
	}
	group := src[start:end]
	for _, route := range []string{
		`admin.PUT("/users/:id/ban"`,
		`admin.DELETE("/users/:id/sessions"`,
		`admin.PATCH("/plugins/:name"`,
	} {
		if !strings.Contains(group, route) {
			t.Fatalf("route %s is not inside the admin group", route)
		}
	}
}
