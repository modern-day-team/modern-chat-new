package service

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"strings"
	"time"

	"github.com/tencentyun/cos-go-sdk-v5"
)

// ProviderTencentCOS 腾讯云 COS 在 S3 兼容厂商预设表里的 id。
const ProviderTencentCOS = "cos"

// COSStorage 腾讯云 COS 存储，基于官方 SDK（cos-go-sdk-v5）。
//
// 为什么不复用 S3Storage：COS 的鉴权与对象寻址虽然大体兼容 S3 协议，
// 但若干细节（key 的 URL 编码、地域域名解析、错误码语义）与 minio-go 的
// 默认行为并不一致，套用会在部分对象名上莫名 403。厂商官方客户端更稳。
// 其余 S3 兼容厂商仍走 minio-go（storage.go 的 newS3Storage），互不影响。
type COSStorage struct {
	client     *cos.Client
	bucket     string
	region     string
	publicBase string
	host       string // 桶域名（虚拟主机风格 host），用于历史直连地址改写
	secretID   string // 仅用于签发浏览器直传凭据（POST policy / 预签名 URL）
	secretKey  string
	// uploadBase 是浏览器直传（POST 表单）的目标域名：配置了加速域名
	// （publicBase）就用加速域名，没配则回退桶默认域名，避免把桶源站域名
	// 暴露给浏览器。POST 表单签名只覆盖 policy，换域名不影响验签；
	// 预签名 PUT 的签名覆盖 host，仍只能打桶域名。
	uploadBase string
	now        func() time.Time // 可注入时钟，单测断言固定时间下的签名
}

func newCOSStorage(cfg StorageConfig) (*COSStorage, error) {
	region := ResolveRegion(cfg.Provider, cfg.Region)
	bucket := strings.TrimSpace(cfg.Bucket)
	if bucket == "" {
		return nil, fmt.Errorf("对象存储 bucket 为空")
	}
	// endpoint：既接受框架预设的「桶域名」（bucket.cos.region.myqcloud.com），
	// 也接受只填 cos.region.myqcloud.com 的裸端点，统一归一化成桶域名。
	raw := strings.TrimSpace(ResolveEndpoint(cfg.Provider, cfg.Endpoint, region))
	if raw == "" {
		raw = fmt.Sprintf("cos.%s.myqcloud.com", region)
	}
	raw = strings.TrimPrefix(strings.TrimPrefix(raw, "https://"), "http://")
	raw = strings.TrimSuffix(raw, "/")
	host := raw
	if !strings.HasPrefix(host, bucket+".") {
		host = bucket + "." + raw
	}
	bucketURL, err := url.Parse("https://" + host)
	if err != nil {
		return nil, fmt.Errorf("对象存储 endpoint 无效: %w", err)
	}

	client := cos.NewClient(
		&cos.BaseURL{BucketURL: bucketURL},
		&http.Client{
			// 复用默认 Transport 的拨号/代理/TLS 配置，只替换签名。
			Transport: &cos.AuthorizationTransport{
				SecretID:  cfg.AccessKey,
				SecretKey: cfg.SecretKey,
			},
		},
	)

	base := strings.TrimSuffix(strings.TrimSpace(cfg.PublicBase), "/")
	if base == "" {
		base = "https://" + host
	} else if !strings.HasPrefix(base, "http://") && !strings.HasPrefix(base, "https://") {
		// 后台常把 CDN 域名填成 cdn.example.com；补全协议，避免消息里出现不可点击的相对地址。
		base = "https://" + base
	}

	// 直传目标域名：base 已包含「配了加速域名用加速域名、没配用桶域名」的
	// 兜底逻辑（见上），浏览器直传沿用同一域名。
	uploadBase := base

	return &COSStorage{
		client: client, bucket: bucket, region: region, publicBase: base, host: host,
		// 凭据只用于签发浏览器直传凭据；日常读写仍由 AuthorizationTransport 现签。
		secretID: cfg.AccessKey, secretKey: cfg.SecretKey, now: time.Now,
		uploadBase: uploadBase,
	}, nil
}

func (s *COSStorage) Kind() string { return ProviderTencentCOS }

// Probe 连接自检：只读一次桶属性（HEAD Bucket），不写任何对象，
// 避免"测试连接"在桶里留下垃圾文件。
func (s *COSStorage) Probe() error {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	_, err := s.client.Bucket.Head(ctx)
	if err != nil {
		return fmt.Errorf("连接对象存储失败: %w", err)
	}
	return nil
}

// NormalizeURL 把桶直连地址改写为对外地址（CDN / 自定义域名）。
// 与 S3Storage.NormalizeURL 同一语义：历史客户端把预签名直传地址去掉查询
// 参数后写进了消息正文，桶私有时这些直连地址永远 403。
func (s *COSStorage) NormalizeURL(raw string) string {
	if raw == "" || s.publicBase == "" || s.host == "" {
		return raw
	}
	out := raw
	for _, p := range []string{
		"https://" + s.host + "/",
		"http://" + s.host + "/",
	} {
		out = strings.ReplaceAll(out, p, s.publicBase+"/")
	}
	return out
}

// Owns 判断一段 URL 是否由本存储托管（转发/引用时需要确认归属）。
func (s *COSStorage) Owns(u string) bool {
	if s.publicBase == "" && s.host == "" {
		return false
	}
	u = strings.TrimSpace(u)
	if strings.Contains(u, "..") {
		return false
	}
	// 也接受历史本地地址：切到对象存储之前上传的图片/语音仍挂在本地。
	if strings.HasPrefix(u, "/uploads/") {
		return true
	}
	if s.publicBase != "" && strings.HasPrefix(u, s.publicBase+"/") {
		return true
	}
	return s.host != "" && (strings.HasPrefix(u, "https://"+s.host+"/") || strings.HasPrefix(u, "http://"+s.host+"/"))
}

func (s *COSStorage) Save(kind string, data []byte, maxBytes int64) (string, error) {
	ext, err := detectType(kind, data, maxBytes)
	if err != nil {
		return "", err
	}
	key := path.Join(time.Now().Format("2006"), time.Now().Format("01"), randomName()+ext)

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	contentType := mimeOfExt(kind, ext)
	if _, err := s.client.Object.Put(ctx, key, bytes.NewReader(data), &cos.ObjectPutOptions{
		ObjectPutHeaderOptions: &cos.ObjectPutHeaderOptions{ContentType: contentType},
	}); err != nil {
		// 明确报错而不是回退本地：否则会出现"配置了云端、文件却在本机"的隐性数据分裂
		return "", fmt.Errorf("上传到对象存储失败: %w", err)
	}
	return s.publicBase + "/" + key, nil
}

// SaveStream 流式保存到对象存储：先落一个本地临时文件（限制大小、校验类型），
// 再以已知长度上传——直接把未知长度的 reader 交给 COS 会退化成分块上传且
// 无法在超限时中止。语义与 S3Storage.SaveStream 保持一致。
func (s *COSStorage) SaveStream(kind string, r io.Reader, maxBytes int64) (string, error) {
	head := make([]byte, 512)
	hn, err := io.ReadFull(r, head)
	if err != nil && err != io.ErrUnexpectedEOF && err != io.EOF {
		return "", err
	}
	head = head[:hn]
	if hn == 0 {
		return "", ErrUploadEmpty
	}
	mime := sniffMime(head)
	ext, ok := extFor(kind, mime, head)
	if !ok {
		return "", fmt.Errorf("%w（检测为 %s）", ErrUploadFormat, mime)
	}

	tmp, err := os.CreateTemp("", "mc-upload-*")
	if err != nil {
		return "", err
	}
	tmpName := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
	}

	// 嗅探用掉的头部必须写回临时文件（否则上传内容缺前 512 字节）。
	if _, err := tmp.Write(head); err != nil {
		cleanup()
		return "", err
	}

	remain := maxBytes + 1 - int64(hn)
	n, err := io.Copy(tmp, io.LimitReader(r, remain))
	if err != nil {
		cleanup()
		return "", err
	}
	total := int64(hn) + n
	if total == 0 {
		cleanup()
		return "", ErrUploadEmpty
	}
	if total > maxBytes {
		cleanup()
		return "", fmt.Errorf("%w（%d MB）", ErrUploadTooLarge, maxBytes>>20)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return "", err
	}
	// 与本地存储一致：图片统一转 WebP，ContentType 由 mimeOfExt(kind, ext) 决定。
	ext = convertToWebP(tmpName, kind, ext)

	f, err := os.Open(tmpName)
	if err != nil {
		_ = os.Remove(tmpName)
		return "", err
	}
	defer func() {
		_ = f.Close()
		_ = os.Remove(tmpName)
	}()

	st, err := f.Stat()
	if err != nil {
		return "", err
	}
	key := path.Join(time.Now().Format("2006"), time.Now().Format("01"), randomName()+ext)

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	// size 用临时文件的真实长度：转码后长度会变，不能用嗅探阶段的 total。
	if _, err := s.client.Object.Put(ctx, key, f, &cos.ObjectPutOptions{
		ObjectPutHeaderOptions: &cos.ObjectPutHeaderOptions{
			ContentLength: st.Size(),
			ContentType:   mimeOfExt(kind, ext),
		},
	}); err != nil {
		return "", fmt.Errorf("上传到对象存储失败: %w", err)
	}
	// 每张图只存一份：不再派生缩略图（原因见 LocalStorage.SaveStream 的注释）。
	return s.publicBase + "/" + key, nil
}
