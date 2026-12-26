-- What runs the site: php (WordPress too), laravel, and later static and node.
ALTER TABLE sites ADD COLUMN kind TEXT NOT NULL DEFAULT 'php';
