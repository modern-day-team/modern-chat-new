-- Agent 审计链（P1 第一批）：每条审计带 prev_hash/hash，链头按 Agent 维护。
-- 存量 P0 审计行 hash 为空，校验时跳过；从第一条带 hash 的行开始建链。

ALTER TABLE `agent_audits`
    ADD COLUMN `prev_hash` CHAR(64) NOT NULL DEFAULT '' AFTER `output_hash`,
    ADD COLUMN `hash` CHAR(64) NOT NULL DEFAULT '' AFTER `prev_hash`,
    ADD KEY `idx_agent_audits_hash` (`hash`);

CREATE TABLE IF NOT EXISTS `agent_audit_heads` (
    `agent_id`    BIGINT UNSIGNED NOT NULL,
    `last_hash`   CHAR(64) NOT NULL DEFAULT '',
    `last_id`     BIGINT UNSIGNED NOT NULL DEFAULT 0,
    `updated_at`  DATETIME(3) NULL,
    PRIMARY KEY (`agent_id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;