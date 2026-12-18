CREATE TABLE IF NOT EXISTS `e2ee_conv_secrets` (
  `conversation_id` BIGINT UNSIGNED NOT NULL,
  `wrapped_key` TEXT NOT NULL,
  `created_at` DATETIME(3) NULL,
  `updated_at` DATETIME(3) NULL,
  PRIMARY KEY (`conversation_id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

-- 端到端加密改为默认开启：现有会话一并启用。
ALTER TABLE `conversations` MODIFY COLUMN `e2ee_enabled` TINYINT(1) NOT NULL DEFAULT 1;
UPDATE `conversations` SET `e2ee_enabled` = 1 WHERE `e2ee_enabled` = 0;
