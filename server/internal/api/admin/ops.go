package admin

import (
	"github.com/modern-day-team/modern-chat-new/server/internal/httpx"
	"log/slog"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"github.com/modern-day-team/modern-chat-new/server/internal/config"
	"github.com/modern-day-team/modern-chat-new/server/internal/model"
	"github.com/modern-day-team/modern-chat-new/server/internal/service"
)

// OpsHandler 运维：附件统计/孤儿清理与数据库备份。
type OpsHandler struct {
	cfg    config.Config
	db     *gorm.DB
	backup *service.BackupService
}

func NewOpsHandler(cfg config.Config, db *gorm.DB, backup *service.BackupService) *OpsHandler {
	return &OpsHandler{cfg: cfg, db: db, backup: backup}
}

// orphanMinAge 未被引用但刚上传的文件不当作孤儿：
// 上传成功到发出消息之间可能隔了几分钟，清理会误删用户刚传好的图。
const orphanMinAge = 24 * time.Hour

type storageStatsView struct {
	// 本地上传目录的文件总数 / 总字节
	Files int   `json:"files"`
	Bytes int64 `json:"bytes"`
	// 被消息/表情/群文件/头像引用的数量
	Referenced int `json:"referenced"`
	// 未被引用且超过 24 小时的数量与体积
	Orphans     int   `json:"orphans"`
	OrphanBytes int64 `json:"orphanBytes"`
}

// StorageStats 本地上传目录用量与孤儿文件统计。
func (h *OpsHandler) StorageStats(c *gin.Context) {
	ref, _, err := h.referencedUploads()
	if err != nil {
		httpx.Internal(c, err)
		return
	}
	root := service.UploadsDir(h.cfg.DataDir)
	var view storageStatsView
	err = filepath.Walk(root, func(p string, info os.FileInfo, walkErr error) error {
		if walkErr != nil {
			if os.IsNotExist(walkErr) {
				return nil
			}
			return walkErr
		}
		if info.IsDir() {
			return nil
		}
		view.Files++
		view.Bytes += info.Size()
		url := uploadURL(root, p)
		if ref[url] {
			view.Referenced++
			return nil
		}
		if time.Since(info.ModTime()) > orphanMinAge {
			view.Orphans++
			view.OrphanBytes += info.Size()
		}
		return nil
	})
	if err != nil {
		httpx.Internal(c, err)
		return
	}
	c.JSON(http.StatusOK, view)
}

// GC 旧动作端点：body {dryRun}。
func (h *OpsHandler) GC(c *gin.Context) {
	var req struct {
		DryRun bool `json:"dryRun"`
	}
	if c.Request.ContentLength > 0 && !httpx.Bind(c, &req) {
		return
	}
	h.gcOrphansCore(c, req.DryRun)
}

// GCOrphans RESTful 资源端点：DELETE /admin/storage/orphans?dryRun=true|false。
func (h *OpsHandler) GCOrphans(c *gin.Context) {
	dryRun := c.Query("dryRun") == "1" || c.Query("dryRun") == "true"
	h.gcOrphansCore(c, dryRun)
}

func (h *OpsHandler) gcOrphansCore(c *gin.Context, dryRun bool) {
	ref, staleProtected, err := h.referencedUploads()
	if err != nil {
		httpx.Internal(c, err)
		return
	}
	root := service.UploadsDir(h.cfg.DataDir)
	deleted, freed, err := gcOrphans(root, ref, orphanMinAge, time.Now(), dryRun)
	if err != nil {
		httpx.Internal(c, err)
		return
	}
	// 只实操 GC 时清理已确认失效的保护项（dryRun / 统计读取路径不产生写副作用）。
	if !dryRun && len(staleProtected) > 0 {
		if err := h.db.Where("url IN ?", staleProtected).Delete(&model.E2EEProtectedURL{}).Error; err != nil {
			slog.Warn("prune e2ee protected urls failed", "count", len(staleProtected), "err", err.Error())
		}
	}
	slog.Info("orphan uploads gc", "dryRun", dryRun, "deleted", deleted, "freed", freed)
	c.JSON(http.StatusOK, gin.H{"ok": true, "dryRun": dryRun, "deleted": deleted, "freedBytes": freed})
}

// gcOrphans 按引用集合清理孤儿文件，返回删除数量与释放字节数。
//
// 抽成不依赖数据库的纯函数：dryRun 与真实删除共用同一套判定，
// 便于用真实临时目录做回归测试（例如视频与其缩略图不能被误删）。
func gcOrphans(root string, ref map[string]bool, minAge time.Duration, now time.Time, dryRun bool) (deleted int, freed int64, err error) {
	err = filepath.Walk(root, func(p string, info os.FileInfo, walkErr error) error {
		if walkErr != nil {
			if os.IsNotExist(walkErr) {
				return nil
			}
			return walkErr
		}
		if info.IsDir() {
			return nil
		}
		if ref[uploadURL(root, p)] || now.Sub(info.ModTime()) <= minAge {
			return nil
		}
		if dryRun {
			deleted++
			freed += info.Size()
			return nil
		}
		if err := os.Remove(p); err != nil {
			slog.Warn("orphan file remove failed", "path", p, "err", err.Error())
			return nil
		}
		deleted++
		freed += info.Size()
		return nil
	})
	return deleted, freed, err
}

// referencedUploads 收集仍被业务数据引用的 /uploads/ URL。
//
// 不按 msg_type 枚举：任何消息内容以 /uploads/ 开头都算引用。
// 之前只认 image/audio/sticker，前端已支持发送视频（content 就是上传地址），
// 结果每次 GC 都会把仍在使用的视频当孤儿删掉。
func (h *OpsHandler) referencedUploads() (map[string]bool, []string, error) {
	var stickerURLs []string
	if err := h.db.Model(&model.Sticker{}).Pluck("url", &stickerURLs).Error; err != nil {
		return nil, nil, err
	}
	var fileURLs []string
	if err := h.db.Model(&model.ConversationFile{}).Pluck("url", &fileURLs).Error; err != nil {
		return nil, nil, err
	}
	var convAvatars []string
	if err := h.db.Model(&model.Conversation{}).
		Where("avatar LIKE '/uploads/%'").Pluck("avatar", &convAvatars).Error; err != nil {
		return nil, nil, err
	}
	var userAvatars []string
	if err := h.db.Model(&model.User{}).
		Where("avatar LIKE '/uploads/%'").Pluck("avatar", &userAvatars).Error; err != nil {
		return nil, nil, err
	}
	var userAvatarThumbs []string
	if err := h.db.Model(&model.User{}).
		Where("avatar_thumb LIKE '/uploads/%'").Pluck("avatar_thumb", &userAvatarThumbs).Error; err != nil {
		return nil, nil, err
	}

	out := make(map[string]bool, len(stickerURLs)+len(fileURLs)+len(convAvatars)+len(userAvatars)+len(userAvatarThumbs)+256)
	for _, list := range [][]string{stickerURLs, fileURLs, convAvatars, userAvatars, userAvatarThumbs} {
		addUploadRefs(out, list)
	}
	// 合并转发卡片是 JSON，媒体地址在 items[].c 里，内容不以 /uploads/ 开头，
	// 所以仍按 "%/uploads/%" 匹配。但不再一次性 Pluck 全部正文到内存，
	// 改为按主键游标分批读取并逐批提取引用，处理完即丢弃正文。
	if err := collectMessageUploadRefs(out, func(lastID uint, limit int) ([]model.Message, error) {
		var rows []model.Message
		err := h.db.Model(&model.Message{}).
			Select("id, content").
			Where("id > ? AND content LIKE ?", lastID, "%/uploads/%").
			Order("id ASC").Limit(limit).Find(&rows).Error
		return rows, err
	}); err != nil {
		return nil, nil, err
	}
	// E2EE 加密会话的媒体 URL 藏在密文里，服务端抽不到；客户端已上报到保护集，
	// GC 一并保留，避免加密会话的图片/文件在孤儿清理时被误删。
	var protected []string
	if err := h.db.Model(&model.E2EEProtectedURL{}).Pluck("url", &protected).Error; err != nil {
		// 保护集读取失败时必须中止引用收集：否则 GC 会把仍在使用的 E2EE 密文媒体当孤儿误删。
		return nil, nil, err
	}
	var stale []string
	if len(protected) > 0 {
		root := service.UploadsDir(h.cfg.DataDir)
		if !uploadsRootUsable(root) {
			// 上传根目录不可用（未创建/挂载失败/配置错误）时无法判断文件是否存在：
			// 全部保留，绝不把保护项当失效清理，避免误删仍被密文引用的媒体保护。
			slog.Warn("protected url prune skipped: uploads root unusable", "root", root)
			for _, u := range protected {
				out[u] = true
			}
		} else {
			for _, u := range protected {
				keep, isStale := protectedUploadState(root, u)
				if keep {
					out[u] = true
				} else if isStale {
					stale = append(stale, u)
				}
			}
		}
	}
	return out, stale, nil
}

const messageRefBatchSize = 500

// collectMessageUploadRefs 按主键游标分批扫描含 /uploads/ 的消息正文并写入 out。
// fetch 必须返回 id > lastID 且按 id 升序的行（不超过 limit 条）。
// 与「先 Pluck 全部 content 再逐条 addUploadRefs + extractUploadRefs」结果完全等价，
// 但内存峰值只与单批大小相关，且任一批出错立即返回错误、不交付部分结果给 GC。
func collectMessageUploadRefs(
	out map[string]bool,
	fetch func(lastID uint, limit int) ([]model.Message, error),
) error {
	var lastID uint
	for {
		rows, err := fetch(lastID, messageRefBatchSize)
		if err != nil {
			return err
		}
		for i := range rows {
			content := rows[i].Content
			// 纯文本消息 content 就是 URL（保持原 addUploadRefs 语义）；
			// 卡片/富文本则把 URL 包在 JSON 里，需逐条抽取。
			if content != "" {
				out[content] = true
			}
			for _, ref := range extractUploadRefs(content) {
				out[ref] = true
			}
		}
		if len(rows) < messageRefBatchSize {
			return nil
		}
		lastID = rows[len(rows)-1].ID
	}
}

// uploadsRootUsable 上传根目录存在且确实是目录（对象存储部署下本地目录可能为空/不存在）。
func uploadsRootUsable(root string) bool {
	info, err := os.Stat(root)
	return err == nil && info.IsDir()
}

// protectedUploadState 校验保护集中的 URL 对应本地文件状态：
// keep=true 表示保守保留；stale=true 仅当确定文件不存在或路径非法。
func protectedUploadState(root, u string) (keep bool, stale bool) {
	if !strings.HasPrefix(u, "/uploads/") || strings.Contains(u, "..") || strings.Contains(u, "//") {
		return false, true
	}
	rel := strings.TrimPrefix(u, "/uploads/")
	if rel == "" {
		return false, true
	}
	info, err := os.Stat(filepath.Join(root, filepath.FromSlash(rel)))
	if err == nil {
		if info.IsDir() {
			return false, true
		}
		return true, false
	}
	if os.IsNotExist(err) {
		return false, true
	}
	// 权限不足 / IO 错误等无法确定：保守保留，避免误删保护项
	slog.Warn("protected url stat uncertain, keeping entry", "url", u, "err", err.Error())
	return true, false
}

// uploadRefRe 从任意文本（含 chatcard JSON）中抽取 /uploads/ 文件路径。
// 字符集限定到路径常用字符，遇到引号、括号、问号即停止。
var uploadRefRe = regexp.MustCompile(`/uploads/[A-Za-z0-9._~%/-]+`)

func extractUploadRefs(content string) []string {
	return uploadRefRe.FindAllString(content, -1)
}

// addUploadRefs 把业务引用的 URL 加入集合。
//
// 历史遗留的派生缩略图（旧版本生成的 xxx_t.jpg）**故意不标记为引用**：
// 现在每张图只存一份主图，前端也不再派生 _t.jpg 地址，这些残留文件不会
// 再被任何消息引用。让它们按普通孤儿走 GC（受 orphanMinAge 24 小时保护）
// 就能自动回收，不必单独写迁移脚本清理。
func addUploadRefs(dst map[string]bool, urls []string) {
	for _, u := range urls {
		if u == "" {
			continue
		}
		dst[u] = true
	}
}

// uploadURL 磁盘路径 → 对外 URL（统一正斜杠）。
func uploadURL(root, p string) string {
	rel, err := filepath.Rel(root, p)
	if err != nil {
		return ""
	}
	return path.Join("/uploads", filepath.ToSlash(rel))
}

// Backups 备份文件列表。
func (h *OpsHandler) Backups(c *gin.Context) {
	if h.backup == nil {
		c.JSON(http.StatusOK, gin.H{"backups": []service.BackupFile{}, "dir": ""})
		return
	}
	files, err := h.backup.List()
	if err != nil {
		httpx.Internal(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"backups": files, "dir": h.backup.Dir()})
}

// RunBackup 立即执行一次数据库备份。
func (h *OpsHandler) RunBackup(c *gin.Context) {
	if h.backup == nil {
		httpx.Fail(c, http.StatusServiceUnavailable, "未启用备份功能")
		return
	}
	file, err := h.backup.RunOnce()
	if err != nil {
		slog.Error("manual backup failed", "err", err.Error())
		httpx.Internal(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true, "file": filepath.Base(file)})
}
