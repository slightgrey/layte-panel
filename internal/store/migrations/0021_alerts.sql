-- Email alerts: what each check last saw, so an email goes out when
-- something breaks or recovers (and a daily reminder), not on every check.
CREATE TABLE alert_state (
    key         TEXT PRIMARY KEY, -- "service:nginx", "disk:/", "ssl:<cert name>", "updates", "agent"
    state       TEXT NOT NULL,    -- ok | warn | bad
    fails       INTEGER NOT NULL DEFAULT 0, -- problem checks in a row (services need 2)
    detail      TEXT NOT NULL DEFAULT '',
    changed_at  INTEGER NOT NULL, -- unix seconds
    notified_at INTEGER NOT NULL DEFAULT 0
);
