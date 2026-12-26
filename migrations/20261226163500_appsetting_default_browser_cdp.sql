-- +goose Up
UPDATE `app_settings` SET `browser_cdp_url` = 'http://browser:9222' WHERE `browser_cdp_url` = '';

-- +goose Down
UPDATE `app_settings` SET `browser_cdp_url` = '' WHERE `browser_cdp_url` = 'http://browser:9222';
