-- 回滚：先删唯一索引再删列。
DROP INDEX uk_users_sso_sub ON users;
ALTER TABLE users DROP COLUMN sso_sub;
