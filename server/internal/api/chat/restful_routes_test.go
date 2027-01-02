package chat

import (
	"os"
	"strings"
	"testing"
)

// 群成员 RESTful 端点与旧动作端点必须并存。
func TestConversationMemberRESTfulRoutes(t *testing.T) {
	b, err := os.ReadFile("../../router/router.go")
	if err != nil {
		t.Fatalf("read router.go: %v", err)
	}
	src := string(b)

	canonical := []string{
		`authed.POST("/conversations/:id/members"`,
		`authed.PUT("/conversations/:id/members/:userId"`,
		`authed.DELETE("/conversations/:id/members/:userId"`,
		`authed.PATCH("/conversations/:id/members/:userId"`,
		`authed.PUT("/conversations/:id/owner"`,
		`authed.POST("/conversations/:id/invite-links"`,
		`authed.DELETE("/conversations/:id/messages"`,
		`authed.PUT("/conversations/:id/mute-all"`,
		`authed.PUT("/conversations/:id/read-cursor"`,
		`authed.GET("/conversations/:id/read-cursors"`,
		`authed.DELETE("/conversations/:id/invite-links/:token"`,
		`authed.PUT("/messages/:messageId/favorite"`,
	}
	for _, route := range canonical {
		if !strings.Contains(src, route) {
			t.Fatalf("missing canonical member route: %s", route)
		}
	}

	deprecated := []string{
		`authed.POST("/conversations/:id/join"`,
		`authed.POST("/conversations/:id/invite"`,
		`authed.POST("/conversations/:id/invite-link"`,
		`authed.POST("/conversations/:id/kick"`,
		`authed.POST("/conversations/:id/admin"`,
		`authed.POST("/conversations/:id/mute"`,
		`authed.POST("/conversations/:id/transfer"`,
		`authed.POST("/conversations/:id/clear"`,
		`authed.POST("/conversations/:id/mute-all"`,
		`authed.POST("/conversations/:id/read"`,
		`authed.POST("/messages/:messageId/favorite"`,
	}
	for _, route := range deprecated {
		if !strings.Contains(src, route) {
			t.Fatalf("missing deprecated member route: %s", route)
		}
	}
}

// 规范端点必须在已登录会话组内，而不是公开组。
func TestConversationMemberRESTfulRoutesStayAuthed(t *testing.T) {
	b, err := os.ReadFile("../../router/router.go")
	if err != nil {
		t.Fatalf("read router.go: %v", err)
	}
	src := string(b)
	start := strings.Index(src, `authed := api.Group(`)
	if start < 0 {
		t.Fatal("cannot locate authed route group")
	}
	end := strings.Index(src[start:], "// 站长")
	if end < 0 {
		t.Fatal("cannot locate end of authed route group")
	}
	end += start
	group := src[start:end]
	for _, route := range []string{
		`authed.PATCH("/conversations/:id/members/:userId"`,
		`authed.DELETE("/conversations/:id/members/:userId"`,
	} {
		if !strings.Contains(group, route) {
			t.Fatalf("route %s is not inside the authed group", route)
		}
	}
}
