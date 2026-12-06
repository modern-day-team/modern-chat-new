package service

import (
	"testing"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
)

func newTestS3Storage(t *testing.T) *S3Storage {
	t.Helper()
	c, err := minio.New("cos.ap-chengdu.myqcloud.com", &minio.Options{
		Creds:  credentials.NewStaticV4("ak", "sk", ""),
		Secure: true,
	})
	if err != nil {
		t.Fatalf("minio.New: %v", err)
	}
	return &S3Storage{client: c, bucket: "modern-chat-1437544649", publicBase: "https://modern-chat.chenfei.tech"}
}

func TestS3NormalizeURL(t *testing.T) {
	s := newTestS3Storage(t)
	cases := []struct{ name, raw, want string }{
		{
			name: "virtual-host style",
			raw:  "https://modern-chat-1437544649.cos.ap-chengdu.myqcloud.com/2026/12/a.webm",
			want: "https://modern-chat.chenfei.tech/2026/12/a.webm",
		},
		{
			name: "path style with http",
			raw:  "http://cos.ap-chengdu.myqcloud.com/modern-chat-1437544649/2026/12/a.webm",
			want: "https://modern-chat.chenfei.tech/2026/12/a.webm",
		},
		{
			name: "already public",
			raw:  "https://modern-chat.chenfei.tech/2026/12/a.webm",
			want: "https://modern-chat.chenfei.tech/2026/12/a.webm",
		},
		{
			name: "unrelated host untouched",
			raw:  "https://example.com/a.png",
			want: "https://example.com/a.png",
		},
		{
			name: "json embedded urls",
			raw:  `{"url":"https://modern-chat-1437544649.cos.ap-chengdu.myqcloud.com/2026/12/b.png","thumb":"http://cos.ap-chengdu.myqcloud.com/modern-chat-1437544649/2026/12/c.png"}`,
			want: `{"url":"https://modern-chat.chenfei.tech/2026/12/b.png","thumb":"https://modern-chat.chenfei.tech/2026/12/c.png"}`,
		},
		{name: "empty", raw: "", want: ""},
	}
	for _, c := range cases {
		if got := s.NormalizeURL(c.raw); got != c.want {
			t.Errorf("%s: got %q want %q", c.name, got, c.want)
		}
	}
}

// plainStorage 模拟不实现 URLNormalizer 的存储（本地存储就是这样），
// 保证归一化 helper 遇到它时原样返回，不改动消息内容。
type plainStorage struct{}

func (plainStorage) Save(string, []byte, int64) (string, error) { return "", nil }
func (plainStorage) Owns(string) bool                           { return false }
func (plainStorage) Kind() string                               { return "plain" }

func TestNormalizeStorageURLPassthrough(t *testing.T) {
	const raw = "https://modern-chat-1437544649.cos.ap-chengdu.myqcloud.com/2026/12/a.webm"
	if got := NormalizeStorageURL(nil, raw); got != raw {
		t.Errorf("nil storage changed text: %q", got)
	}
	if got := NormalizeStorageURL(plainStorage{}, raw); got != raw {
		t.Errorf("storage without normalizer changed text: %q", got)
	}
	if got := NormalizeStorageURL(newTestS3Storage(t), raw); got == raw {
		t.Errorf("s3 storage should rewrite direct address, got %q", got)
	}
}
