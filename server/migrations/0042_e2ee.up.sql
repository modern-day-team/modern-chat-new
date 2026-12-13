-- E2EE 会话级加密：身份公钥 + 口令加密私钥备份、逐成员会话密钥封装、加密媒体引用保护。
ALTER TABLE conversations
    ADD COLUMN e2ee_enabled TINYINT(1) NOT NULL DEFAULT 0 AFTER announcement_by;

CREATE TABLE e2ee_identities (
    user_id BIGINT UNSIGNED NOT NULL,
    public_key VARCHAR(64) NOT NULL,
    backup TEXT NOT NULL,
    created_at DATETIME(3) NULL,
    updated_at DATETIME(3) NULL,
    PRIMARY KEY (user_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE e2ee_conv_keys (
    id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    conversation_id BIGINT UNSIGNED NOT NULL,
    to_user_id BIGINT UNSIGNED NOT NULL,
    from_public_key VARCHAR(64) NOT NULL,
    wrapped_key TEXT NOT NULL,
    created_at DATETIME(3) NULL,
    PRIMARY KEY (id),
    UNIQUE KEY uk_e2ee_conv_key (conversation_id, to_user_id),
    KEY idx_e2ee_conv_key_user (to_user_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE e2ee_protected_urls (
    url VARCHAR(512) NOT NULL,
    conversation_id BIGINT UNSIGNED NOT NULL,
    created_at DATETIME(3) NULL,
    PRIMARY KEY (url),
    KEY idx_e2ee_protected_conv (conversation_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;
