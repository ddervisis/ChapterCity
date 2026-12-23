-- +goose Up
-- create "blocklist_items" table
CREATE TABLE `blocklist_items` (
  `id` uuid NOT NULL,
  `created_at` datetime NOT NULL,
  `updated_at` datetime NOT NULL,
  `release_title` text NOT NULL,
  `indexer_name` text NOT NULL DEFAULT '',
  `protocol` text NOT NULL,
  `source_url` text NOT NULL DEFAULT '',
  `reason` text NOT NULL DEFAULT '',
  `blocked_at` datetime NOT NULL,
  `series_id` uuid NOT NULL,
  PRIMARY KEY (`id`),
  CONSTRAINT `blocklist_items_series_blocklist_items` FOREIGN KEY (`series_id`) REFERENCES `series` (`id`) ON UPDATE NO ACTION ON DELETE CASCADE
);
-- create index "blocklistitem_series_id_release_title" to table: "blocklist_items"
CREATE INDEX `blocklistitem_series_id_release_title` ON `blocklist_items` (`series_id`, `release_title`);
-- create "chapters" table
CREATE TABLE `chapters` (
  `id` uuid NOT NULL,
  `created_at` datetime NOT NULL,
  `updated_at` datetime NOT NULL,
  `chapter_kind` text NOT NULL DEFAULT 'main',
  `number_numeric` real NOT NULL,
  `number_display` text NOT NULL,
  `title` text NOT NULL DEFAULT '',
  `monitored` bool NOT NULL DEFAULT true,
  `released_at` datetime NULL,
  `metadata_source` text NOT NULL DEFAULT 'mangadex',
  `media_file_id` uuid NULL,
  `series_id` uuid NOT NULL,
  `volume_id` uuid NULL,
  PRIMARY KEY (`id`),
  CONSTRAINT `chapters_volumes_chapters` FOREIGN KEY (`volume_id`) REFERENCES `volumes` (`id`) ON UPDATE NO ACTION ON DELETE SET NULL,
  CONSTRAINT `chapters_series_chapters` FOREIGN KEY (`series_id`) REFERENCES `series` (`id`) ON UPDATE NO ACTION ON DELETE CASCADE,
  CONSTRAINT `chapters_media_files_chapters` FOREIGN KEY (`media_file_id`) REFERENCES `media_files` (`id`) ON UPDATE NO ACTION ON DELETE SET NULL
);
-- create index "chapter_series_id_chapter_kind_number_numeric" to table: "chapters"
CREATE UNIQUE INDEX `chapter_series_id_chapter_kind_number_numeric` ON `chapters` (`series_id`, `chapter_kind`, `number_numeric`);
-- create index "chapter_series_id_monitored" to table: "chapters"
CREATE INDEX `chapter_series_id_monitored` ON `chapters` (`series_id`, `monitored`);
-- create index "chapter_volume_id" to table: "chapters"
CREATE INDEX `chapter_volume_id` ON `chapters` (`volume_id`);
-- create index "chapter_media_file_id" to table: "chapters"
CREATE INDEX `chapter_media_file_id` ON `chapters` (`media_file_id`);
-- create "commands" table
CREATE TABLE `commands` (
  `id` uuid NOT NULL,
  `created_at` datetime NOT NULL,
  `updated_at` datetime NOT NULL,
  `name` text NOT NULL,
  `lane` text NOT NULL,
  `dedup_key` text NOT NULL DEFAULT '',
  `body_json` json NULL,
  `status` text NOT NULL DEFAULT 'queued',
  `message` text NOT NULL DEFAULT '',
  `started_at` datetime NULL,
  `ended_at` datetime NULL,
  PRIMARY KEY (`id`)
);
-- create index "command_status_lane" to table: "commands"
CREATE INDEX `command_status_lane` ON `commands` (`status`, `lane`);
-- create index "command_dedup_key" to table: "commands"
CREATE INDEX `command_dedup_key` ON `commands` (`dedup_key`);
-- create "connections" table
CREATE TABLE `connections` (
  `id` uuid NOT NULL,
  `created_at` datetime NOT NULL,
  `updated_at` datetime NOT NULL,
  `name` text NOT NULL,
  `kind` text NOT NULL,
  `enabled` bool NOT NULL DEFAULT true,
  `on_grab` bool NOT NULL DEFAULT false,
  `on_import` bool NOT NULL DEFAULT true,
  `on_upgrade` bool NOT NULL DEFAULT true,
  `on_health_issue` bool NOT NULL DEFAULT false,
  `config_json` json NULL,
  `secrets_enc` text NOT NULL DEFAULT '',
  PRIMARY KEY (`id`)
);
-- create index "connections_name_key" to table: "connections"
CREATE UNIQUE INDEX `connections_name_key` ON `connections` (`name`);
-- create "download_clients" table
CREATE TABLE `download_clients` (
  `id` uuid NOT NULL,
  `created_at` datetime NOT NULL,
  `updated_at` datetime NOT NULL,
  `name` text NOT NULL,
  `kind` text NOT NULL,
  `enabled` bool NOT NULL DEFAULT true,
  `priority` integer NOT NULL DEFAULT 1,
  `host` text NOT NULL DEFAULT '',
  `port` integer NOT NULL DEFAULT 0,
  `use_ssl` bool NOT NULL DEFAULT false,
  `url_base` text NOT NULL DEFAULT '',
  `username` text NOT NULL DEFAULT '',
  `password_enc` text NOT NULL DEFAULT '',
  `api_key_enc` text NOT NULL DEFAULT '',
  `category` text NOT NULL DEFAULT 'chaptercity',
  `remote_path_mapping_from` text NOT NULL DEFAULT '',
  `remote_path_mapping_to` text NOT NULL DEFAULT '',
  `max_concurrent_downloads` integer NOT NULL DEFAULT 2,
  `page_delay_ms` integer NOT NULL DEFAULT 400,
  PRIMARY KEY (`id`)
);
-- create index "download_clients_name_key" to table: "download_clients"
CREATE UNIQUE INDEX `download_clients_name_key` ON `download_clients` (`name`);
-- create "history_events" table
CREATE TABLE `history_events` (
  `id` uuid NOT NULL,
  `created_at` datetime NOT NULL,
  `updated_at` datetime NOT NULL,
  `event_type` text NOT NULL,
  `release_title` text NOT NULL DEFAULT '',
  `source_name` text NOT NULL DEFAULT '',
  `quality_tier` text NOT NULL DEFAULT '',
  `language_code` text NOT NULL DEFAULT 'en',
  `details_json` json NULL,
  `occurred_at` datetime NOT NULL,
  `chapter_id` uuid NULL,
  `series_id` uuid NOT NULL,
  `volume_id` uuid NULL,
  PRIMARY KEY (`id`),
  CONSTRAINT `history_events_volumes_history_events` FOREIGN KEY (`volume_id`) REFERENCES `volumes` (`id`) ON UPDATE NO ACTION ON DELETE SET NULL,
  CONSTRAINT `history_events_series_history_events` FOREIGN KEY (`series_id`) REFERENCES `series` (`id`) ON UPDATE NO ACTION ON DELETE CASCADE,
  CONSTRAINT `history_events_chapters_history_events` FOREIGN KEY (`chapter_id`) REFERENCES `chapters` (`id`) ON UPDATE NO ACTION ON DELETE SET NULL
);
-- create index "historyevent_series_id_occurred_at" to table: "history_events"
CREATE INDEX `historyevent_series_id_occurred_at` ON `history_events` (`series_id`, `occurred_at`);
-- create index "historyevent_event_type" to table: "history_events"
CREATE INDEX `historyevent_event_type` ON `history_events` (`event_type`);
-- create "indexers" table
CREATE TABLE `indexers` (
  `id` uuid NOT NULL,
  `created_at` datetime NOT NULL,
  `updated_at` datetime NOT NULL,
  `name` text NOT NULL,
  `kind` text NOT NULL,
  `enabled` bool NOT NULL DEFAULT true,
  `enable_rss` bool NOT NULL DEFAULT true,
  `enable_interactive_search` bool NOT NULL DEFAULT true,
  `enable_auto_search` bool NOT NULL DEFAULT true,
  `base_url` text NOT NULL DEFAULT '',
  `api_key_enc` text NOT NULL DEFAULT '',
  `categories_json` json NOT NULL,
  `rate_limit_rpm` integer NOT NULL DEFAULT 30,
  `priority` integer NOT NULL DEFAULT 25,
  `use_flaresolverr` bool NOT NULL DEFAULT false,
  `last_error` text NOT NULL DEFAULT '',
  `last_checked_at` datetime NULL,
  PRIMARY KEY (`id`)
);
-- create index "indexers_name_key" to table: "indexers"
CREATE UNIQUE INDEX `indexers_name_key` ON `indexers` (`name`);
-- create "libraries" table
CREATE TABLE `libraries` (
  `id` uuid NOT NULL,
  `created_at` datetime NOT NULL,
  `updated_at` datetime NOT NULL,
  `name` text NOT NULL,
  `root_path` text NOT NULL,
  `naming_template` text NOT NULL DEFAULT '{Series Title}/Vol.{Volume:00} Ch.{Chapter:000} - {Chapter Title} [{Group}].cbz',
  `volume_naming_template` text NOT NULL DEFAULT '{Series Title}/{Series Title} - Vol.{Volume:00} [{Group}].cbz',
  `transcode_webp` bool NOT NULL DEFAULT false,
  `webp_quality` integer NOT NULL DEFAULT 85,
  `write_sidecar_metadata` bool NOT NULL DEFAULT false,
  `default_quality_profile_id` uuid NOT NULL,
  `default_release_profile_id` uuid NULL,
  PRIMARY KEY (`id`),
  CONSTRAINT `libraries_release_profiles_default_libraries` FOREIGN KEY (`default_release_profile_id`) REFERENCES `release_profiles` (`id`) ON UPDATE NO ACTION ON DELETE SET NULL,
  CONSTRAINT `libraries_quality_profiles_default_libraries` FOREIGN KEY (`default_quality_profile_id`) REFERENCES `quality_profiles` (`id`) ON UPDATE NO ACTION ON DELETE NO ACTION
);
-- create index "libraries_name_key" to table: "libraries"
CREATE UNIQUE INDEX `libraries_name_key` ON `libraries` (`name`);
-- create index "libraries_root_path_key" to table: "libraries"
CREATE UNIQUE INDEX `libraries_root_path_key` ON `libraries` (`root_path`);
-- create "media_files" table
CREATE TABLE `media_files` (
  `id` uuid NOT NULL,
  `created_at` datetime NOT NULL,
  `updated_at` datetime NOT NULL,
  `relative_path` text NOT NULL,
  `file_format` text NOT NULL DEFAULT 'cbz',
  `size_bytes` integer NOT NULL DEFAULT 0,
  `page_count` integer NOT NULL DEFAULT 0,
  `quality_tier` text NOT NULL DEFAULT 'direct_web_chapter',
  `language_code` text NOT NULL DEFAULT 'en',
  `scanlator_group` text NOT NULL DEFAULT '',
  `is_volume_pack` bool NOT NULL DEFAULT false,
  `volume_number` real NULL,
  `chapter_start` real NULL,
  `chapter_end` real NULL,
  `release_title` text NOT NULL DEFAULT '',
  `imported_at` datetime NOT NULL,
  `series_id` uuid NOT NULL,
  PRIMARY KEY (`id`),
  CONSTRAINT `media_files_series_media_files` FOREIGN KEY (`series_id`) REFERENCES `series` (`id`) ON UPDATE NO ACTION ON DELETE CASCADE
);
-- create index "mediafile_series_id_relative_path" to table: "media_files"
CREATE UNIQUE INDEX `mediafile_series_id_relative_path` ON `media_files` (`series_id`, `relative_path`);
-- create "quality_profiles" table
CREATE TABLE `quality_profiles` (
  `id` uuid NOT NULL,
  `created_at` datetime NOT NULL,
  `updated_at` datetime NOT NULL,
  `name` text NOT NULL,
  `upgrade_allowed` bool NOT NULL DEFAULT true,
  `upgrade_volume_over_chapters` bool NOT NULL DEFAULT true,
  `cutoff_tier` text NOT NULL DEFAULT 'official_digital_volume',
  `tier_order_json` json NOT NULL,
  PRIMARY KEY (`id`)
);
-- create index "quality_profiles_name_key" to table: "quality_profiles"
CREATE UNIQUE INDEX `quality_profiles_name_key` ON `quality_profiles` (`name`);
-- create "release_profiles" table
CREATE TABLE `release_profiles` (
  `id` uuid NOT NULL,
  `created_at` datetime NOT NULL,
  `updated_at` datetime NOT NULL,
  `name` text NOT NULL,
  `preferred_languages_json` json NOT NULL,
  `preferred_groups_json` json NOT NULL,
  `ignored_groups_json` json NOT NULL,
  `must_contain_json` json NOT NULL,
  `must_not_contain_json` json NOT NULL,
  `prefer_protocol` text NOT NULL DEFAULT 'any',
  PRIMARY KEY (`id`)
);
-- create index "release_profiles_name_key" to table: "release_profiles"
CREATE UNIQUE INDEX `release_profiles_name_key` ON `release_profiles` (`name`);
-- create "scheduled_tasks" table
CREATE TABLE `scheduled_tasks` (
  `id` uuid NOT NULL,
  `created_at` datetime NOT NULL,
  `updated_at` datetime NOT NULL,
  `name` text NOT NULL,
  `interval_minutes` integer NOT NULL,
  `last_execution_at` datetime NULL,
  `last_duration_ms` integer NOT NULL DEFAULT 0,
  `next_execution_at` datetime NULL,
  PRIMARY KEY (`id`)
);
-- create index "scheduled_tasks_name_key" to table: "scheduled_tasks"
CREATE UNIQUE INDEX `scheduled_tasks_name_key` ON `scheduled_tasks` (`name`);
-- create "series" table
CREATE TABLE `series` (
  `id` uuid NOT NULL,
  `created_at` datetime NOT NULL,
  `updated_at` datetime NOT NULL,
  `slug` text NOT NULL,
  `folder_name` text NOT NULL,
  `title_canonical` text NOT NULL,
  `title_canonical_locked` bool NOT NULL DEFAULT false,
  `title_romaji` text NOT NULL DEFAULT '',
  `title_native` text NOT NULL DEFAULT '',
  `anilist_id` integer NULL,
  `mangadex_id` text NULL,
  `mangaupdates_id` integer NULL,
  `mal_id` integer NULL,
  `media_type` text NOT NULL DEFAULT 'manga',
  `reading_mode` text NOT NULL DEFAULT 'rtl',
  `publication_status` text NOT NULL DEFAULT 'releasing',
  `is_adult` bool NOT NULL DEFAULT false,
  `monitored` bool NOT NULL DEFAULT true,
  `monitor_new_chapters` bool NOT NULL DEFAULT true,
  `synopsis_html` text NOT NULL DEFAULT '',
  `cover_key` text NOT NULL DEFAULT '',
  `cover_source_url` text NOT NULL DEFAULT '',
  `start_year` integer NULL,
  `start_date` text NOT NULL DEFAULT '',
  `genres_json` json NOT NULL,
  `extra_meta_json` json NOT NULL,
  `last_metadata_sync_at` datetime NULL,
  `last_disk_scan_at` datetime NULL,
  `library_id` uuid NOT NULL,
  `quality_profile_id` uuid NOT NULL,
  `release_profile_id` uuid NULL,
  PRIMARY KEY (`id`),
  CONSTRAINT `series_release_profiles_series` FOREIGN KEY (`release_profile_id`) REFERENCES `release_profiles` (`id`) ON UPDATE NO ACTION ON DELETE SET NULL,
  CONSTRAINT `series_quality_profiles_series` FOREIGN KEY (`quality_profile_id`) REFERENCES `quality_profiles` (`id`) ON UPDATE NO ACTION ON DELETE NO ACTION,
  CONSTRAINT `series_libraries_series` FOREIGN KEY (`library_id`) REFERENCES `libraries` (`id`) ON UPDATE NO ACTION ON DELETE NO ACTION
);
-- create index "series_slug_key" to table: "series"
CREATE UNIQUE INDEX `series_slug_key` ON `series` (`slug`);
-- create index "series_anilist_id_key" to table: "series"
CREATE UNIQUE INDEX `series_anilist_id_key` ON `series` (`anilist_id`);
-- create index "series_mangadex_id_key" to table: "series"
CREATE UNIQUE INDEX `series_mangadex_id_key` ON `series` (`mangadex_id`);
-- create index "series_mangaupdates_id_key" to table: "series"
CREATE UNIQUE INDEX `series_mangaupdates_id_key` ON `series` (`mangaupdates_id`);
-- create index "series_mal_id_key" to table: "series"
CREATE UNIQUE INDEX `series_mal_id_key` ON `series` (`mal_id`);
-- create index "series_library_id" to table: "series"
CREATE INDEX `series_library_id` ON `series` (`library_id`);
-- create index "series_library_id_folder_name" to table: "series"
CREATE UNIQUE INDEX `series_library_id_folder_name` ON `series` (`library_id`, `folder_name`);
-- create index "series_monitored" to table: "series"
CREATE INDEX `series_monitored` ON `series` (`monitored`);
-- create index "series_publication_status" to table: "series"
CREATE INDEX `series_publication_status` ON `series` (`publication_status`);
-- create "series_alias" table
CREATE TABLE `series_alias` (
  `id` uuid NOT NULL,
  `created_at` datetime NOT NULL,
  `updated_at` datetime NOT NULL,
  `alias` text NOT NULL,
  `alias_normalized` text NOT NULL,
  `source` text NOT NULL DEFAULT 'anilist',
  `series_id` uuid NOT NULL,
  PRIMARY KEY (`id`),
  CONSTRAINT `series_alias_series_aliases` FOREIGN KEY (`series_id`) REFERENCES `series` (`id`) ON UPDATE NO ACTION ON DELETE CASCADE
);
-- create index "seriesalias_series_id_alias_normalized" to table: "series_alias"
CREATE UNIQUE INDEX `seriesalias_series_id_alias_normalized` ON `series_alias` (`series_id`, `alias_normalized`);
-- create index "seriesalias_alias_normalized" to table: "series_alias"
CREATE INDEX `seriesalias_alias_normalized` ON `series_alias` (`alias_normalized`);
-- create "series_source_links" table
CREATE TABLE `series_source_links` (
  `id` uuid NOT NULL,
  `created_at` datetime NOT NULL,
  `updated_at` datetime NOT NULL,
  `remote_id` text NOT NULL,
  `remote_url` text NOT NULL DEFAULT '',
  `season_chapter_offset` integer NOT NULL DEFAULT 0,
  `indexer_id` uuid NOT NULL,
  `series_id` uuid NOT NULL,
  PRIMARY KEY (`id`),
  CONSTRAINT `series_source_links_series_source_links` FOREIGN KEY (`series_id`) REFERENCES `series` (`id`) ON UPDATE NO ACTION ON DELETE CASCADE,
  CONSTRAINT `series_source_links_indexers_source_links` FOREIGN KEY (`indexer_id`) REFERENCES `indexers` (`id`) ON UPDATE NO ACTION ON DELETE CASCADE
);
-- create index "seriessourcelink_series_id_indexer_id" to table: "series_source_links"
CREATE UNIQUE INDEX `seriessourcelink_series_id_indexer_id` ON `series_source_links` (`series_id`, `indexer_id`);
-- create "tracked_downloads" table
CREATE TABLE `tracked_downloads` (
  `id` uuid NOT NULL,
  `created_at` datetime NOT NULL,
  `updated_at` datetime NOT NULL,
  `external_id` text NOT NULL,
  `release_title` text NOT NULL,
  `protocol` text NOT NULL,
  `quality_tier` text NOT NULL DEFAULT 'direct_web_chapter',
  `language_code` text NOT NULL DEFAULT 'en',
  `scanlator_group` text NOT NULL DEFAULT '',
  `source_url` text NOT NULL DEFAULT '',
  `state` text NOT NULL DEFAULT 'queued',
  `progress_pct` real NOT NULL DEFAULT 0,
  `pages_done` integer NOT NULL DEFAULT 0,
  `pages_total` integer NOT NULL DEFAULT 0,
  `size_bytes` integer NOT NULL DEFAULT 0,
  `output_path` text NOT NULL DEFAULT '',
  `status_message` text NOT NULL DEFAULT '',
  `grabbed_at` datetime NOT NULL,
  `chapter_id` uuid NULL,
  `download_client_id` uuid NOT NULL,
  `indexer_id` uuid NULL,
  `series_id` uuid NOT NULL,
  `volume_id` uuid NULL,
  PRIMARY KEY (`id`),
  CONSTRAINT `tracked_downloads_volumes_tracked_downloads` FOREIGN KEY (`volume_id`) REFERENCES `volumes` (`id`) ON UPDATE NO ACTION ON DELETE SET NULL,
  CONSTRAINT `tracked_downloads_series_tracked_downloads` FOREIGN KEY (`series_id`) REFERENCES `series` (`id`) ON UPDATE NO ACTION ON DELETE CASCADE,
  CONSTRAINT `tracked_downloads_indexers_tracked_downloads` FOREIGN KEY (`indexer_id`) REFERENCES `indexers` (`id`) ON UPDATE NO ACTION ON DELETE SET NULL,
  CONSTRAINT `tracked_downloads_download_clients_tracked_downloads` FOREIGN KEY (`download_client_id`) REFERENCES `download_clients` (`id`) ON UPDATE NO ACTION ON DELETE CASCADE,
  CONSTRAINT `tracked_downloads_chapters_tracked_downloads` FOREIGN KEY (`chapter_id`) REFERENCES `chapters` (`id`) ON UPDATE NO ACTION ON DELETE SET NULL
);
-- create index "trackeddownload_download_client_id_external_id" to table: "tracked_downloads"
CREATE UNIQUE INDEX `trackeddownload_download_client_id_external_id` ON `tracked_downloads` (`download_client_id`, `external_id`);
-- create index "trackeddownload_state" to table: "tracked_downloads"
CREATE INDEX `trackeddownload_state` ON `tracked_downloads` (`state`);
-- create index "trackeddownload_series_id" to table: "tracked_downloads"
CREATE INDEX `trackeddownload_series_id` ON `tracked_downloads` (`series_id`);
-- create "volumes" table
CREATE TABLE `volumes` (
  `id` uuid NOT NULL,
  `created_at` datetime NOT NULL,
  `updated_at` datetime NOT NULL,
  `volume_number` real NOT NULL,
  `volume_display` text NOT NULL,
  `title` text NOT NULL DEFAULT '',
  `monitored` bool NOT NULL DEFAULT true,
  `release_date` datetime NULL,
  `series_id` uuid NOT NULL,
  PRIMARY KEY (`id`),
  CONSTRAINT `volumes_series_volumes` FOREIGN KEY (`series_id`) REFERENCES `series` (`id`) ON UPDATE NO ACTION ON DELETE CASCADE
);
-- create index "volume_series_id_volume_number" to table: "volumes"
CREATE UNIQUE INDEX `volume_series_id_volume_number` ON `volumes` (`series_id`, `volume_number`);

-- +goose Down
-- reverse: create index "volume_series_id_volume_number" to table: "volumes"
DROP INDEX `volume_series_id_volume_number`;
-- reverse: create "volumes" table
DROP TABLE `volumes`;
-- reverse: create index "trackeddownload_series_id" to table: "tracked_downloads"
DROP INDEX `trackeddownload_series_id`;
-- reverse: create index "trackeddownload_state" to table: "tracked_downloads"
DROP INDEX `trackeddownload_state`;
-- reverse: create index "trackeddownload_download_client_id_external_id" to table: "tracked_downloads"
DROP INDEX `trackeddownload_download_client_id_external_id`;
-- reverse: create "tracked_downloads" table
DROP TABLE `tracked_downloads`;
-- reverse: create index "seriessourcelink_series_id_indexer_id" to table: "series_source_links"
DROP INDEX `seriessourcelink_series_id_indexer_id`;
-- reverse: create "series_source_links" table
DROP TABLE `series_source_links`;
-- reverse: create index "seriesalias_alias_normalized" to table: "series_alias"
DROP INDEX `seriesalias_alias_normalized`;
-- reverse: create index "seriesalias_series_id_alias_normalized" to table: "series_alias"
DROP INDEX `seriesalias_series_id_alias_normalized`;
-- reverse: create "series_alias" table
DROP TABLE `series_alias`;
-- reverse: create index "series_publication_status" to table: "series"
DROP INDEX `series_publication_status`;
-- reverse: create index "series_monitored" to table: "series"
DROP INDEX `series_monitored`;
-- reverse: create index "series_library_id_folder_name" to table: "series"
DROP INDEX `series_library_id_folder_name`;
-- reverse: create index "series_library_id" to table: "series"
DROP INDEX `series_library_id`;
-- reverse: create index "series_mal_id_key" to table: "series"
DROP INDEX `series_mal_id_key`;
-- reverse: create index "series_mangaupdates_id_key" to table: "series"
DROP INDEX `series_mangaupdates_id_key`;
-- reverse: create index "series_mangadex_id_key" to table: "series"
DROP INDEX `series_mangadex_id_key`;
-- reverse: create index "series_anilist_id_key" to table: "series"
DROP INDEX `series_anilist_id_key`;
-- reverse: create index "series_slug_key" to table: "series"
DROP INDEX `series_slug_key`;
-- reverse: create "series" table
DROP TABLE `series`;
-- reverse: create index "scheduled_tasks_name_key" to table: "scheduled_tasks"
DROP INDEX `scheduled_tasks_name_key`;
-- reverse: create "scheduled_tasks" table
DROP TABLE `scheduled_tasks`;
-- reverse: create index "release_profiles_name_key" to table: "release_profiles"
DROP INDEX `release_profiles_name_key`;
-- reverse: create "release_profiles" table
DROP TABLE `release_profiles`;
-- reverse: create index "quality_profiles_name_key" to table: "quality_profiles"
DROP INDEX `quality_profiles_name_key`;
-- reverse: create "quality_profiles" table
DROP TABLE `quality_profiles`;
-- reverse: create index "mediafile_series_id_relative_path" to table: "media_files"
DROP INDEX `mediafile_series_id_relative_path`;
-- reverse: create "media_files" table
DROP TABLE `media_files`;
-- reverse: create index "libraries_root_path_key" to table: "libraries"
DROP INDEX `libraries_root_path_key`;
-- reverse: create index "libraries_name_key" to table: "libraries"
DROP INDEX `libraries_name_key`;
-- reverse: create "libraries" table
DROP TABLE `libraries`;
-- reverse: create index "indexers_name_key" to table: "indexers"
DROP INDEX `indexers_name_key`;
-- reverse: create "indexers" table
DROP TABLE `indexers`;
-- reverse: create index "historyevent_event_type" to table: "history_events"
DROP INDEX `historyevent_event_type`;
-- reverse: create index "historyevent_series_id_occurred_at" to table: "history_events"
DROP INDEX `historyevent_series_id_occurred_at`;
-- reverse: create "history_events" table
DROP TABLE `history_events`;
-- reverse: create index "download_clients_name_key" to table: "download_clients"
DROP INDEX `download_clients_name_key`;
-- reverse: create "download_clients" table
DROP TABLE `download_clients`;
-- reverse: create index "connections_name_key" to table: "connections"
DROP INDEX `connections_name_key`;
-- reverse: create "connections" table
DROP TABLE `connections`;
-- reverse: create index "command_dedup_key" to table: "commands"
DROP INDEX `command_dedup_key`;
-- reverse: create index "command_status_lane" to table: "commands"
DROP INDEX `command_status_lane`;
-- reverse: create "commands" table
DROP TABLE `commands`;
-- reverse: create index "chapter_media_file_id" to table: "chapters"
DROP INDEX `chapter_media_file_id`;
-- reverse: create index "chapter_volume_id" to table: "chapters"
DROP INDEX `chapter_volume_id`;
-- reverse: create index "chapter_series_id_monitored" to table: "chapters"
DROP INDEX `chapter_series_id_monitored`;
-- reverse: create index "chapter_series_id_chapter_kind_number_numeric" to table: "chapters"
DROP INDEX `chapter_series_id_chapter_kind_number_numeric`;
-- reverse: create "chapters" table
DROP TABLE `chapters`;
-- reverse: create index "blocklistitem_series_id_release_title" to table: "blocklist_items"
DROP INDEX `blocklistitem_series_id_release_title`;
-- reverse: create "blocklist_items" table
DROP TABLE `blocklist_items`;
