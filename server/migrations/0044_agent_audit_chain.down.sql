ALTER TABLE `agent_audits`
    DROP INDEX `idx_agent_audits_hash`,
    DROP COLUMN `hash`,
    DROP COLUMN `prev_hash`;

DROP TABLE IF EXISTS `agent_audit_heads`;