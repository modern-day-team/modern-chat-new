-- 登录来源留存：用于「同一 IP 段再登录不重复提醒 / 换 IP 段发异地登录提醒」。
-- 只记 IP 与时间，不记设备指纹；两列都不进任何接口的 JSON。
ALTER TABLE users
  ADD COLUMN last_login_ip VARCHAR(64) NULL AFTER ban_reason,
  ADD COLUMN last_login_at DATETIME(3) NULL AFTER last_login_ip;