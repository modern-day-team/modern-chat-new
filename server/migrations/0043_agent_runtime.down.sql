ALTER TABLE `messages`
    DROP INDEX `idx_messages_sender_agent`,
    DROP COLUMN `sender_agent_avatar_color`,
    DROP COLUMN `sender_agent_name`,
    DROP COLUMN `sender_agent_id`,
    DROP COLUMN `sender_kind`;

DROP TABLE IF EXISTS `agent_audits`;
DROP TABLE IF EXISTS `agent_run_events`;
DROP TABLE IF EXISTS `agent_runs`;
DROP TABLE IF EXISTS `conversation_agents`;
DROP TABLE IF EXISTS `agents`;