-- 语音/视频通话配额拆分：已用时长按媒体类型分开统计（语音 used_seconds，视频 video_used_seconds）。
-- 视频通话配额默认 60 分钟（站点默认值），语音仍为 300 分钟。
ALTER TABLE `call_quota`
  ADD COLUMN `video_used_seconds` INT UNSIGNED NOT NULL DEFAULT 0 AFTER `used_seconds`;
