-- 口令哈希从 bcrypt（固定 60 字符）改为 Argon2id PHC 字符串（约 97 字符）。
-- 列宽必须同步放宽：MySQL 8 默认严格模式下超长值会直接报错，
-- 非严格模式下会被静默截断——截断后的哈希永远验不过，等于把新注册用户锁在门外。
-- 存量 bcrypt 哈希本身不超过 60 字符，放宽列宽不改动任何既有数据。
ALTER TABLE `users` MODIFY COLUMN `password_hash` VARCHAR(255) NOT NULL;
