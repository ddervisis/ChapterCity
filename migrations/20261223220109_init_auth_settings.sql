-- +goose Up
-- create "app_settings" table
CREATE TABLE `app_settings` (
  `id` uuid NOT NULL,
  `created_at` datetime NOT NULL,
  `updated_at` datetime NOT NULL,
  `singleton_key` text NOT NULL,
  `auth_username` text NOT NULL DEFAULT '',
  `auth_password_hash` text NOT NULL DEFAULT '',
  `nsfw_enabled` bool NOT NULL DEFAULT false,
  `flaresolverr_url` text NOT NULL DEFAULT '',
  `recycle_bin_path` text NOT NULL DEFAULT '',
  `recycle_bin_cleanup_days` integer NOT NULL DEFAULT 7,
  `use_hardlinks` bool NOT NULL DEFAULT true,
  `backup_interval_days` integer NOT NULL DEFAULT 7,
  `backup_retention_count` integer NOT NULL DEFAULT 10,
  PRIMARY KEY (`id`)
);
-- create index "app_settings_singleton_key_key" to table: "app_settings"
CREATE UNIQUE INDEX `app_settings_singleton_key_key` ON `app_settings` (`singleton_key`);
-- create "user_sessions" table
CREATE TABLE `user_sessions` (
  `id` uuid NOT NULL,
  `created_at` datetime NOT NULL,
  `updated_at` datetime NOT NULL,
  `token_hash` text NOT NULL,
  `username` text NOT NULL,
  `user_agent` text NOT NULL DEFAULT '',
  `expires_at` datetime NOT NULL,
  PRIMARY KEY (`id`)
);
-- create index "user_sessions_token_hash_key" to table: "user_sessions"
CREATE UNIQUE INDEX `user_sessions_token_hash_key` ON `user_sessions` (`token_hash`);
-- create index "usersession_expires_at" to table: "user_sessions"
CREATE INDEX `usersession_expires_at` ON `user_sessions` (`expires_at`);

-- +goose Down
-- reverse: create index "usersession_expires_at" to table: "user_sessions"
DROP INDEX `usersession_expires_at`;
-- reverse: create index "user_sessions_token_hash_key" to table: "user_sessions"
DROP INDEX `user_sessions_token_hash_key`;
-- reverse: create "user_sessions" table
DROP TABLE `user_sessions`;
-- reverse: create index "app_settings_singleton_key_key" to table: "app_settings"
DROP INDEX `app_settings_singleton_key_key`;
-- reverse: create "app_settings" table
DROP TABLE `app_settings`;
