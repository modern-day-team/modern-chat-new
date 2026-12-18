package service

import (
	"context"
	"strings"

	"github.com/minio/minio-go/v7"
)

// DirectUploadMethod 表示浏览器直传使用的协议。
type DirectUploadMethod string

const (
	// DirectMethodPOST 表单直传（POST policy），长度范围签进 policy。
	DirectMethodPOST DirectUploadMethod = "POST"
	// DirectMethodPUT 预签名 PUT 直传，长度只能在上传后由 confirm 阶段校验。
	DirectMethodPUT DirectUploadMethod = "PUT"
)

// DirectUploadMethodFor 返回某服务商推荐的浏览器直传方式。
//
// AWS 风格的表单 POST policy 只有 AWS / MinIO / COS 保证实现；其余 S3 兼容厂商
// 不保证支持浏览器 POST policy，因此走预签名 PUT，并由服务端在 confirm 阶段
// 校验大小（PUT 预签名无法签入 content-length-range）。
// 空串或未知 ID 按 custom 处理，使用 POST。
func DirectUploadMethodFor(providerID string) DirectUploadMethod {
	switch strings.ToLower(strings.TrimSpace(providerID)) {
	case "oss", "obs", "bos", "tos", "ks3", "ucloud":
		return DirectMethodPUT
	case "cos", "aws", "minio", "custom":
		return DirectMethodPOST
	default:
		// 未知服务商按 custom 处理
		return DirectMethodPOST
	}
}

// DirectMethodProvider 让存储后端声明自己的浏览器直传方式。
type DirectMethodProvider interface {
	DirectUploadMethod() DirectUploadMethod
}

// S3Storage.DirectUploadMethod 按服务商能力表选择直传方式。
//
// provider 在 newS3Storage 里取的是 cfg.Provider（已去空格、转小写），
// 不是 FindS3Provider 归一化后的 ID：自定义端点按 custom 走 POST。
func (s *S3Storage) DirectUploadMethod() DirectUploadMethod {
	return DirectUploadMethodFor(s.provider)
}

// COSStorage.DirectUploadMethod COS 支持表单 POST policy（已签入 content-length-range）。
func (s *COSStorage) DirectUploadMethod() DirectUploadMethod {
	return DirectMethodPOST
}

// ObjectStat 描述对象存储中已上传对象的元信息。
type ObjectStat struct {
	Key         string
	Size        int64
	ContentType string
}

// ObjectInspector 让服务端在浏览器直传后核验对象（大小/类型）并清理非法对象。
type ObjectInspector interface {
	StatObject(ctx context.Context, key string) (ObjectStat, error)
	RemoveObject(ctx context.Context, key string) error
}

// S3Storage.StatObject 通过 HEAD 读取对象大小与 Content-Type。
func (s *S3Storage) StatObject(ctx context.Context, key string) (ObjectStat, error) {
	info, err := s.client.StatObject(ctx, s.bucket, key, minio.StatObjectOptions{})
	if err != nil {
		return ObjectStat{}, err
	}
	return ObjectStat{
		Key:         key,
		Size:        info.Size,
		ContentType: info.ContentType,
	}, nil
}

// S3Storage.RemoveObject 删除已上传的对象（用于清理超限/类型不符的直传文件）。
func (s *S3Storage) RemoveObject(ctx context.Context, key string) error {
	return s.client.RemoveObject(ctx, s.bucket, key, minio.RemoveObjectOptions{})
}

// COSStorage.StatObject 通过 HEAD 读取对象大小与 Content-Type。
//
// cos-go-sdk-v5 的 Response 内嵌 *http.Response，长度取 ContentLength；
// 拿不到内容类型时留空串，调用方按空值跳过类型校验。
func (s *COSStorage) StatObject(ctx context.Context, key string) (ObjectStat, error) {
	resp, err := s.client.Object.Head(ctx, key, nil)
	if err != nil {
		return ObjectStat{}, err
	}
	st := ObjectStat{Key: key}
	if resp != nil && resp.Response != nil {
		st.Size = resp.ContentLength
		if resp.Header != nil {
			st.ContentType = resp.Header.Get("Content-Type")
		}
	}
	return st, nil
}

// COSStorage.RemoveObject 删除已上传的对象（用于清理超限/类型不符的直传文件）。
func (s *COSStorage) RemoveObject(ctx context.Context, key string) error {
	_, err := s.client.Object.Delete(ctx, key)
	return err
}

// 编译期断言：S3 / COS 存储必须支持浏览器直传方式声明与对象核验。
var (
	_ DirectMethodProvider = (*S3Storage)(nil)
	_ DirectMethodProvider = (*COSStorage)(nil)
	_ ObjectInspector      = (*S3Storage)(nil)
	_ ObjectInspector      = (*COSStorage)(nil)
)
