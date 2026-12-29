-- 语音通话月度配额：每个用户每月一行，记录已用秒数
CREATE TABLE IF NOT EXISTS `call_quota` (
  `user_id` BIGINT UNSIGNED NOT NULL,
  `period` CHAR(7) NOT NULL,
  `used_seconds` INT UNSIGNED NOT NULL DEFAULT 0,
  `updated_at` DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  PRIMARY KEY (`user_id`, `period`),
  INDEX `idx_call_quota_period` (`period`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci COMMENT='语音通话月度时长';
