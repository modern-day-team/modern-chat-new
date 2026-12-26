package store

import (
	"reflect"
	"testing"

	"gorm.io/gorm"

	"github.com/modern-day-team/modern-chat-new/server/internal/model"
)

// 这条用例守住 MemberWithConversation 里手写 JOIN 与 GORM 查询链语义等价的前提：
// 两个模型都不含软删除字段，裸 SQL 不需要额外补 deleted_at IS NULL。
// 一旦将来给它们加上 gorm.DeletedAt，这里会失败，提醒同步修改 JOIN 的作用域条件。
func TestConversationModelsHaveNoSoftDelete(t *testing.T) {
	deletedAt := reflect.TypeOf(gorm.DeletedAt{})
	for _, tc := range []struct {
		name  string
		value any
	}{
		{"ConversationMember", model.ConversationMember{}},
		{"Conversation", model.Conversation{}},
	} {
		rt := reflect.TypeOf(tc.value)
		for i := 0; i < rt.NumField(); i++ {
			f := rt.Field(i)
			if f.Type == deletedAt {
				t.Fatalf("%s 含软删除字段 %s：MemberWithConversation 的 JOIN 需补 deleted_at IS NULL", tc.name, f.Name)
			}
		}
	}
}
