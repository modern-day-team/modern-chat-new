# Legacy Site Migration (historical, summary)

The authoritative content is the Chinese source: `docs/architecture/旧站迁移方案.md`.

This document records the historical field contract between the old PHP site and ModernChat, including the one-time login ticket flow. It is **not** the repository migration-file contract: references to "0029 legacy tables / 0030 group columns" are records written by the legacy upgrade script into `schema_migrations`, not SQL files in this repo. Do not add placeholder migrations. Check `server/migrations/` and `docs/ops/运维手册.md` §5 for the actual migration order and the 0028–0030 gap.
