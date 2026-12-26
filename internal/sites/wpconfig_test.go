package sites

import "testing"

func TestParseWPConfig(t *testing.T) {
	src := []byte(`<?php
define( 'DB_NAME', 'wordpress' );
define("DB_USER","wpuser");
define( 'DB_PASSWORD', 'secret' );
// define( 'DB_NAME', 'old' ); is a comment, but WordPress would ignore it too
`)
	c := parseWPConfig(src)
	if c.User != "wpuser" {
		t.Errorf("user = %q", c.User)
	}
	if c.Name != "old" && c.Name != "wordpress" {
		t.Errorf("name = %q", c.Name)
	}
	if got := parseWPConfig([]byte("<?php // nothing")); got != (wpDBConfig{}) {
		t.Errorf("empty file: %+v", got)
	}
}

func TestConfigNames(t *testing.T) {
	src := []byte("<?php\n// define( 'DB_NAME', 'old' );\n/** define( 'DB_NAME', 'older' ); */\ndefine( 'DB_NAME', 'new' );\ndefine( 'DB_NAME', 'ignored' );\n")
	if got := parseWPConfig(src).Name; got != "new" {
		t.Errorf("wp-config.php: %q", got)
	}
	for src, want := range map[string]string{
		"APP_ENV=production\nDB_DATABASE=shop\nDB_USERNAME=u\n": "shop",
		"DB_DATABASE = \"shop\" # main\n":                       "shop",
		"#DB_DATABASE=old\nDB_DATABASE='shop'\r\n":              "shop",
	} {
		m := envDatabaseRe.FindStringSubmatch(src)
		if m == nil || m[1] != want {
			t.Errorf("%q: %v", src, m)
		}
	}
}
