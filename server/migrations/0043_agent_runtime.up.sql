-- Agent 会话运行时 P0：身份、会话绑定、运行记录、流式事件与审计。
-- Agent 不是 users 行，也不进 conversation_members；会话访问控制仍以人类成员为准。

CREATE TABLE IF NOT EXISTS `agents` (
    `id`             BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    `owner_id`       BIGINT UNSIGNED NOT NULL,
    `name`           VARCHAR(30) NOT NULL,
    `avatar_color`   VARCHAR(16) NOT NULL DEFAULT '#0052D9',
    `model`          VARCHAR(64) NOT NULL DEFAULT '',
    `system_prompt`  TEXT NOT NULL,
    `enabled`        TINYINT(1) NOT NULL DEFAULT 1,
    `rate_per_min`   INT NOT NULL DEFAULT 6,
    `daily_limit`    INT NOT NULL DEFAULT 200,
    `max_tokens`     INT NOT NULL DEFAULT 2048,
    `created_at`     DATETIME(3) NULL,
    `updated_at`     DATETIME(3) NULL,
    PRIMARY KEY (`id`),
    UNIQUE KEY `uk_agents_owner_name` (`owner_id`, `name`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS `conversation_agents` (
    `id`               BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    `conversation_id`  BIGINT UNSIGNED NOT NULL,
    `agent_id`         BIGINT UNSIGNED NOT NULL,
    `added_by`         BIGINT UNSIGNED NOT NULL,
    `created_at`       DATETIME(3) NULL,
    PRIMARY KEY (`id`),
    UNIQUE KEY `uk_conversation_agent` (`conversation_id`, `agent_id`),
    KEY `idx_conversation_agents_agent` (`agent_id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS `agent_runs` (
    `id`                     BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    `conversation_id`        BIGINT UNSIGNED NOT NULL,
    `agent_id`               BIGINT UNSIGNED NOT NULL,
    `user_id`                BIGINT UNSIGNED NOT NULL,
    `trigger_message_id`     BIGINT UNSIGNED NOT NULL,
    `trigger_client_msg_id`  VARCHAR(36) NOT NULL DEFAULT '',
    `status`                 VARCHAR(16) NOT NULL DEFAULT 'running',
    `last_seq`               INT NOT NULL DEFAULT 0,
    `message_id`             BIGINT UNSIGNED NULL,
    `error`                  VARCHAR(500) NOT NULL DEFAULT '',
    `started_at`             DATETIME(3) NULL,
    `ended_at`               DATETIME(3) NULL,
    `created_at`             DATETIME(3) NULL,
    PRIMARY KEY (`id`),
    UNIQUE KEY `uk_agent_runs_trigger` (`conversation_id`, `trigger_message_id`),
    KEY `idx_agent_runs_conv` (`conversation_id`),
    KEY `idx_agent_runs_agent` (`agent_id`),
    KEY `idx_agent_runs_quota` (`agent_id`, `user_id`, `created_at`),
    KEY `idx_agent_runs_status` (`status`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS `agent_run_events` (
    `run_id`      BIGINT UNSIGNED NOT NULL,
    `seq`         INT NOT NULL,
    `kind`        VARCHAR(16) NOT NULL,
    `payload`     MEDIUMTEXT NOT NULL,
    `created_at`  DATETIME(3) NULL,
    PRIMARY KEY (`run_id`, `seq`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS `agent_audits` (
    `id`               BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    `run_id`           BIGINT UNSIGNED NOT NULL,
    `agent_id`         BIGINT UNSIGNED NOT NULL,
    `owner_id`         BIGINT UNSIGNED NOT NULL,
    `conversation_id`  BIGINT UNSIGNED NOT NULL,
    `actor_id`         BIGINT UNSIGNED NOT NULL,
    `action`           VARCHAR(32) NOT NULL,
    `risk`             VARCHAR(16) NOT NULL DEFAULT 'read',
    `status`           VARCHAR(16) NOT NULL DEFAULT '',
    `input_hash`       CHAR(64) NOT NULL DEFAULT '',
    `output_hash`      CHAR(64) NOT NULL DEFAULT '',
    `detail`           VARCHAR(500) NOT NULL DEFAULT '',
    `created_at`       DATETIME(3) NULL,
    PRIMARY KEY (`id`),
    KEY `idx_agent_audits_run` (`run_id`),
    KEY `idx_agent_audits_agent` (`agent_id`),
    KEY `idx_agent_audits_created` (`created_at`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

ALTER TABLE `messages`
    ADD COLUMN `sender_kind` VARCHAR(8) NOT NULL DEFAULT 'user' AFTER `sender_id`,
    ADD COLUMN `sender_agent_id` BIGINT UNSIGNED NULL AFTER `sender_kind`,
    ADD COLUMN `sender_agent_name` VARCHAR(30) NOT NULL DEFAULT '' AFTER `sender_agent_id`,
    ADD COLUMN `sender_agent_avatar_color` VARCHAR(16) NOT NULL DEFAULT '' AFTER `sender_agent_name`,
    ADD KEY `idx_messages_sender_agent` (`sender_agent_id`);