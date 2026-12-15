-- Agent 工具审批（P1 第三批）：写/外部副作用工具在执行前落审批行，等待人类批准。
CREATE TABLE IF NOT EXISTS `agent_approvals` (
    `id`               BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    `run_id`           BIGINT UNSIGNED NOT NULL,
    `agent_id`         BIGINT UNSIGNED NOT NULL,
    `conversation_id`  BIGINT UNSIGNED NOT NULL,
    `requester_id`     BIGINT UNSIGNED NOT NULL,
    `tool`             VARCHAR(64) NOT NULL,
    `risk`             VARCHAR(16) NOT NULL,
    `args`             MEDIUMTEXT NOT NULL,
    `status`           VARCHAR(16) NOT NULL DEFAULT 'pending',
    `decided_by`       BIGINT UNSIGNED NULL,
    `created_at`       DATETIME(3) NULL,
    `decided_at`       DATETIME(3) NULL,
    `expires_at`       DATETIME(3) NULL,
    PRIMARY KEY (`id`),
    KEY `idx_agent_approvals_run` (`run_id`),
    KEY `idx_agent_approvals_status` (`status`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;