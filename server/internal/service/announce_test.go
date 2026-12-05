package service

import (
	"errors"
	"strings"
	"testing"

	"github.com/modern-day-team/modern-chat-new/server/internal/model"
	"github.com/modern-day-team/modern-chat-new/server/internal/store"
)

type fakeAnnounce struct {
	content string
	ids     []uint
	err     error
}

func (f *fakeAnnounce) Announce(_ uint, content string) (*model.Conversation, *model.Message, []uint, error) {
	f.content = content
	if f.err != nil {
		return nil, nil, nil, f.err
	}
	return &model.Conversation{ID: 9}, &model.Message{ID: 11}, f.ids, nil
}

func TestAnnouncePublishValidation(t *testing.T) {
	svc := NewAnnounceService(&fakeAnnounce{})
	if _, _, _, err := svc.Publish(1, "   "); !errors.Is(err, ErrAnnounceContent) {
		t.Fatalf("empty content: want ErrAnnounceContent, got %v", err)
	}
	if _, _, _, err := svc.Publish(1, strings.Repeat("a", 1001)); !errors.Is(err, ErrAnnounceContent) {
		t.Fatalf("too long: want ErrAnnounceContent, got %v", err)
	}
}

func TestAnnouncePublishTrimsAndPassesRecipients(t *testing.T) {
	fake := &fakeAnnounce{ids: []uint{2, 3}}
	svc := NewAnnounceService(fake)
	conv, msg, ids, err := svc.Publish(1, "  你好  ")
	if err != nil {
		t.Fatalf("unexpected: %v", err)
	}
	if fake.content != "你好" || conv.ID != 9 || msg.ID != 11 || len(ids) != 2 {
		t.Fatalf("unexpected result: content=%q conv=%d msg=%d ids=%v", fake.content, conv.ID, msg.ID, ids)
	}
}

func TestAnnouncePublishMapsNoUsers(t *testing.T) {
	svc := NewAnnounceService(&fakeAnnounce{err: store.ErrNoUsers})
	if _, _, _, err := svc.Publish(1, "公告"); !errors.Is(err, ErrAnnounceNoUsers) {
		t.Fatalf("want ErrAnnounceNoUsers, got %v", err)
	}
}
