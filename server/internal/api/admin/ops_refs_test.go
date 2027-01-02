package admin

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/modern-day-team/modern-chat-new/server/internal/model"
)

func TestCollectMessageUploadRefsMatchesLegacy(t *testing.T) {
	// 构造跨 3 页（500 + 500 + 250）的数据：覆盖纯 URL、JSON 卡片、正文内嵌 URL、
	// 空正文与不含 /uploads/ 的普通消息，以及非连续 ID（模拟主键空洞）。
	all := make([]model.Message, 0, 1250)
	for i := 1; i <= 1250; i++ {
		id := uint(i * 2)
		var content string
		switch i % 5 {
		case 0:
			content = fmt.Sprintf("/uploads/2027/01/v-%d.mp4", i)
		case 1:
			content = fmt.Sprintf(`{"type":"chatcard","items":[{"c":"/uploads/2027/01/pic-%d.webp"}]}`, i)
		case 2:
			content = fmt.Sprintf("看这个文件 /uploads/2027/01/doc-%d.pdf 以及 https://example.com/a", i)
		case 3:
			content = fmt.Sprintf("/uploads/2027/01/a-%d.mp3", i)
		default:
			if i%2 == 0 {
				content = "普通文本消息，不含附件"
			}
		}
		all = append(all, model.Message{ID: id, Content: content})
	}

	// 旧算法（全量内存过滤 + addUploadRefs + extractUploadRefs）的结果作为基准。
	legacyURLs := make([]string, 0)
	for _, m := range all {
		if strings.Contains(m.Content, "/uploads/") {
			legacyURLs = append(legacyURLs, m.Content)
		}
	}
	want := map[string]bool{}
	addUploadRefs(want, legacyURLs)
	for _, content := range legacyURLs {
		for _, ref := range extractUploadRefs(content) {
			want[ref] = true
		}
	}

	calls := 0
	got := map[string]bool{}
	err := collectMessageUploadRefs(got, func(lastID uint, limit int) ([]model.Message, error) {
		calls++
		page := make([]model.Message, 0, limit)
		for _, m := range all {
			// 与生产 SQL 的 WHERE id > ? AND content LIKE '%/uploads/%' 保持一致。
			if m.ID > lastID && strings.Contains(m.Content, "/uploads/") {
				page = append(page, m)
				if len(page) == limit {
					break
				}
			}
		}
		return page, nil
	})
	if err != nil {
		t.Fatalf("collectMessageUploadRefs: %v", err)
	}
	if calls != 3 {
		t.Fatalf("expected 3 pages for 1000 matched rows (500/500/0-tail), got %d calls", calls)
	}
	if len(got) != len(want) {
		t.Fatalf("map size mismatch: got %d, want %d", len(got), len(want))
	}
	for k := range want {
		if !got[k] {
			t.Fatalf("missing key %q in paginated result", k)
		}
	}
	if !got["/uploads/2027/01/v-1245.mp4"] || !got["/uploads/2027/01/pic-1246.webp"] {
		t.Fatal("tail-page references must be present")
	}
}

func TestCollectMessageUploadRefsAbortsOnPageError(t *testing.T) {
	boom := errors.New("db connection lost")
	calls := 0
	got := map[string]bool{}
	err := collectMessageUploadRefs(got, func(_ uint, limit int) ([]model.Message, error) {
		calls++
		if calls == 2 {
			return nil, boom
		}
		rows := make([]model.Message, limit)
		for i := range rows {
			rows[i] = model.Message{ID: uint(i + 1), Content: "/uploads/a.png"}
		}
		return rows, nil
	})
	if !errors.Is(err, boom) {
		t.Fatalf("expected page error %v, got %v", boom, err)
	}
}
