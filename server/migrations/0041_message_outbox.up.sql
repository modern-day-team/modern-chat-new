-- 消息可靠分发：消息与 outbox 事件同事务写入，worker 用 SKIP LOCKED 消费。
CREATE TABLE message_outbox (
    id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    message_id BIGINT UNSIGNED NOT NULL,
    conversation_id BIGINT UNSIGNED NOT NULL,
    sender_id BIGINT UNSIGNED NOT NULL,
    client_msg_id VARCHAR(36) NOT NULL DEFAULT '',
    recipients_json TEXT NOT NULL,
    plugin_payload LONGTEXT NULL,
    status VARCHAR(16) NOT NULL DEFAULT 'pending',
    attempts INT NOT NULL DEFAULT 0,
    next_attempt_at DATETIME(3) NOT NULL,
    claimed_at DATETIME(3) NULL,
    last_error TEXT NULL,
    created_at DATETIME(3) NULL,
    updated_at DATETIME(3) NULL,
    PRIMARY KEY (id),
    KEY idx_outbox_claim (status, next_attempt_at, claimed_at),
    KEY idx_outbox_message (message_id),
    KEY idx_outbox_conversation (conversation_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;