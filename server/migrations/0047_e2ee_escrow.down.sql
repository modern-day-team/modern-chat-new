DROP TABLE IF EXISTS `e2ee_conv_secrets`;

ALTER TABLE `conversations` MODIFY COLUMN `e2ee_enabled` TINYINT(1) NOT NULL DEFAULT 0;
