DROP TABLE IF EXISTS e2ee_protected_urls;
DROP TABLE IF EXISTS e2ee_conv_keys;
DROP TABLE IF EXISTS e2ee_identities;
ALTER TABLE conversations DROP COLUMN e2ee_enabled;
