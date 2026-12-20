-- E2EE 会话密钥版本化轮换：主表记录当前 key_id，旧密钥封存到版本表。
ALTER TABLE `e2ee_conv_secrets`
  ADD COLUMN `key_id` INT UNSIGNED NOT NULL DEFAULT 1 AFTER `conversation_id`;

CREATE TABLE IF NOT EXISTS `e2ee_conv_secret_versions` (
  `conversation_id` BIGINT UNSIGNED NOT NULL,
  `key_id` INT UNSIGNED NOT NULL,
  `wrapped_key` TEXT NOT NULL,
  `created_at` DATETIME(3) NULL,
  PRIMARY KEY (`conversation_id`, `key_id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;
