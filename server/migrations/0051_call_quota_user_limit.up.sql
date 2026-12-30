-- 语音通话月度配额的按用户上限：0 表示沿用站点默认值，-1 表示不限，
-- 正整数表示该用户本月可用的分钟数（由站长在用户管理里单独配置）。
ALTER TABLE `call_quota`
  ADD COLUMN `limit_minutes` INT NOT NULL DEFAULT 0 AFTER `used_seconds`;
