-- 聚合登录统一身份：users.sso_sub 保存聚合中心 userinfo 的 sub（当前就是聚合侧用户名）。
-- 可空 + 唯一：本站自建账号保持 NULL（MySQL 唯一索引允许并列 NULL），
-- 走聚合登录时写入映射，之后即使聚合侧改名也能认出同一个本站账号，
-- 也不会因为「同名不同人」而顶替别人的账号。
ALTER TABLE users
    ADD COLUMN sso_sub VARCHAR(64) NULL AFTER email_verified,
    ADD UNIQUE KEY uk_users_sso_sub (sso_sub);
