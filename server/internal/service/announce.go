package service

import (
	"errors"
	"strings"

	"github.com/modern-day-team/modern-chat-new/server/internal/model"
	"github.com/modern-day-team/modern-chat-new/server/internal/store"
)

// 公告域哨兵错误（handler 映射 HTTP 状态码）。
var (
	ErrAnnounceContent = errors.New("公告内容需为 1-1000 字")
	ErrAnnounceNoUsers = errors.New("还没有用户")
)

// announceRepo 消费方定义的窄接口（由 store.ConversationStore 实现）。
type announceRepo interface {
	Announce(adminID uint, content string) (*model.Conversation, *model.Message, []uint, error)
}

// AnnounceService 全站公告业务规则内核。
type AnnounceService struct {
	convs announceRepo
}

func NewAnnounceService(convs announceRepo) *AnnounceService {
	return &AnnounceService{convs: convs}
}

// Publish 校验并发布公告：内容 trim 后 1-1000 字；无用户时返回业务错误。
func (s *AnnounceService) Publish(adminID uint, rawContent string) (*model.Conversation, *model.Message, []uint, error) {
	content := strings.TrimSpace(rawContent)
	if n := len([]rune(content)); n < 1 || n > 1000 {
		return nil, nil, nil, ErrAnnounceContent
	}
	conv, msg, userIDs, err := s.convs.Announce(adminID, content)
	if err != nil {
		if errors.Is(err, store.ErrNoUsers) {
			return nil, nil, nil, ErrAnnounceNoUsers
		}
		return nil, nil, nil, err
	}
	return conv, msg, userIDs, nil
}
