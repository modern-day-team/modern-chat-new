-- 回滚到 60 字符。注意：库中若已存在 Argon2id 哈希（$argon2id$ 前缀，约 97 字符），
-- 严格模式下本语句会失败；回滚前应先把这些账号的口令重置为 bcrypt，
-- 否则只能靠逻辑导出/导入绕开。保留此说明，避免有人以为回滚永远安全。
ALTER TABLE `users` MODIFY COLUMN `password_hash` VARCHAR(60) NOT NULL;
