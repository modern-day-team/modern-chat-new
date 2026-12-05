-- 站长转让请求：站长发起，目标账号确认后才真正换人（双向确认）。
-- 角色仍保存在 users.role（站长唯一为 'owner'），本表只记录「转让过程」，不冗余角色。
CREATE TABLE IF NOT EXISTS ownership_transfers (
    id           BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    created_at   DATETIME(3)     NULL,
    from_user_id BIGINT UNSIGNED NOT NULL,
    to_user_id   BIGINT UNSIGNED NOT NULL,
    status       VARCHAR(16)     NOT NULL DEFAULT 'pending',
    note         VARCHAR(200)    NOT NULL DEFAULT '',
    expires_at   DATETIME(3)     NULL,
    decided_at   DATETIME(3)     NULL,
    PRIMARY KEY (id),
    KEY idx_ownership_from_status (from_user_id, status),
    KEY idx_ownership_to_status (to_user_id, status),
    KEY idx_ownership_expires (expires_at)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_unicode_ci;