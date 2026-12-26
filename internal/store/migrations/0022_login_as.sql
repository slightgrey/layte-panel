-- "Login as": an admin's session can be viewing the panel as a site login.
-- The session stays the admin's own; view_as_user_id only narrows its rights.
ALTER TABLE sessions ADD COLUMN view_as_user_id INTEGER;

-- When the viewed login is deleted (also when its site is, through the
-- foreign key), the view ends. The CSRF token changes too, so a tab that
-- still shows the login's panel can't act with the admin's rights.
CREATE TRIGGER sessions_view_as_deleted AFTER DELETE ON users
BEGIN
    UPDATE sessions SET view_as_user_id = NULL, csrf_token = lower(hex(randomblob(32)))
     WHERE view_as_user_id = OLD.id;
END;

-- The admin behind an action done while viewing as a site login ('' = the
-- user did it themselves).
ALTER TABLE audit_log ADD COLUMN admin TEXT NOT NULL DEFAULT '';
