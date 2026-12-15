-- 跨会话 Agent 定时任务（P5）：按会话 + Agent 周期触发 prompt，Agent 回复走正常运行链路。
CREATE TABLE IF NOT EXISTS `agent_workflows` (
    `id`                BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    `owner_id`          BIGINT UNSIGNED NOT NULL,
    `agent_id`          BIGINT UNSIGNED NOT NULL,
    `conversation_id`   BIGINT UNSIGNED NOT NULL,
    `name`              VARCHAR(30) NOT NULL,
    `prompt`            TEXT NOT NULL,
    `interval_minutes`  INT NOT NULL DEFAULT 60,
    `enabled`           TINYINT(1) NOT NULL DEFAULT 1,
    `next_run_at`       DATETIME(3) NOT NULL,
    `last_run_at`       DATETIME(3) NULL,
    `last_error`        VARCHAR(500) NOT NULL DEFAULT '',
    `created_at`        DATETIME(3) NULL,
    `updated_at`        DATETIME(3) NULL,
    PRIMARY KEY (`id`),
    UNIQUE KEY `uk_agent_workflows_name` (`owner_id`, `name`),
    KEY `idx_agent_workflows_owner` (`owner_id`, `id`),
    KEY `idx_agent_workflows_due` (`enabled`, `next_run_at`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;
