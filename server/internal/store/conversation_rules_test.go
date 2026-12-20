package store

import (
	"testing"

	"github.com/modern-day-team/modern-chat-new/server/internal/model"
)

// IsPublicGroup 决定「默认公共聊天室」的识别口径：它是自动加入与 MuteAll 豁免的
// 判定入口，认错会把普通群当公共群，或者反之。
func TestIsPublicGroup(t *testing.T) {
	name := DefaultGroupName
	other := "别的群"
	cases := []struct {
		name string
		conv *model.Conversation
		want bool
	}{
		{name: "nil 不算公共群", conv: nil, want: false},
		{name: "单聊不算公共群", conv: &model.Conversation{Type: 1, Name: &name}, want: false},
		{name: "群聊无名字不算", conv: &model.Conversation{Type: 2}, want: false},
		{name: "群聊名字不同不算", conv: &model.Conversation{Type: 2, Name: &other}, want: false},
		{name: "默认群名字且为群聊", conv: &model.Conversation{Type: 2, Name: &name}, want: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := IsPublicGroup(tc.conv); got != tc.want {
				t.Fatalf("IsPublicGroup() = %v，期望 %v", got, tc.want)
			}
		})
	}
}

// CanBypassMuteAll 是「全员禁言」的豁免判定，判错等于给普通成员开后门。
// 这里覆盖不需要查库的分支：群里 owner/admin 直接放行，其余成员在非公共群一律不放行。
func TestCanBypassMuteAllWithoutDB(t *testing.T) {
	s := &ConversationStore{} // 这些分支在触库之前就返回，nil db 是安全的
	publicName := DefaultGroupName
	public := &model.Conversation{Type: 2, Name: &publicName}
	normal := &model.Conversation{Type: 2, Name: strPtr("普通群")}

	cases := []struct {
		name   string
		conv   *model.Conversation
		member *model.ConversationMember
		want   bool
	}{
		{name: "群主豁免", conv: normal, member: &model.ConversationMember{Role: "owner"}, want: true},
		{name: "管理员豁免", conv: normal, member: &model.ConversationMember{Role: "admin"}, want: true},
		{name: "普通成员在普通群不豁免", conv: normal, member: &model.ConversationMember{Role: "member"}, want: false},
		{name: "成员行缺失不豁免", conv: normal, member: nil, want: false},
		{name: "公共群的成员行缺失也不豁免", conv: public, member: nil, want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := s.CanBypassMuteAll(tc.conv, tc.member); got != tc.want {
				t.Fatalf("CanBypassMuteAll() = %v，期望 %v", got, tc.want)
			}
		})
	}
}

func strPtr(s string) *string { return &s }
