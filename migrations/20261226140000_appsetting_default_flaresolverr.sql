-- +goose Up
UPDATE `app_settings` SET `flaresolverr_url` = 'http://flaresolverr:8191/v1' WHERE `flaresolverr_url` = '';

-- +goose Down
UPDATE `app_settings` SET `flaresolverr_url` = '' WHERE `flaresolverr_url` = 'http://flaresolverr:8191/v1';
