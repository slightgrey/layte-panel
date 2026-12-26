-- How a static or Node.js site runs (JSON), and the app's own port: two apps
-- can never get the same one.
ALTER TABLE sites ADD COLUMN app_json TEXT NOT NULL DEFAULT '{}';
ALTER TABLE sites ADD COLUMN app_port INTEGER;
CREATE UNIQUE INDEX sites_app_port ON sites(app_port);
