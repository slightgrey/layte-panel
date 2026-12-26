package sites

import (
	"bytes"
	"cmp"
	"context"
	"regexp"
	"slices"
	"strings"

	"github.com/slightgrey/layte-panel/internal/actions"
	"github.com/slightgrey/layte-panel/internal/agent"
	"github.com/slightgrey/layte-panel/internal/fileops"
	"github.com/slightgrey/layte-panel/internal/store"
	"github.com/slightgrey/layte-panel/internal/templates"
)

// wpDefineRe matches define( 'DB_NAME', 'value' ) in wp-config.php, with
// either quote style and any spacing.
var wpDefineRe = regexp.MustCompile(`define\(\s*['"](DB_NAME|DB_USER)['"]\s*,\s*['"]([^'"]*)['"]\s*\)`)

// wpDBConfig is the database a WordPress site's wp-config.php names.
type wpDBConfig struct {
	Name, User string
}

// parseWPConfig reads DB_NAME and DB_USER (never the password). Like PHP, it
// takes the first define of each that isn't commented out.
func parseWPConfig(src []byte) wpDBConfig {
	var c wpDBConfig
	for _, m := range wpDefineRe.FindAllSubmatchIndex(src, -1) {
		if commented(src, m[0]) {
			continue
		}
		value := string(src[m[4]:m[5]])
		switch string(src[m[2]:m[3]]) {
		case "DB_NAME":
			c.Name = cmp.Or(c.Name, value)
		case "DB_USER":
			c.User = cmp.Or(c.User, value)
		}
	}
	return c
}

// commented reports whether the line that holds src[at] starts as a comment.
func commented(src []byte, at int) bool {
	line := strings.TrimSpace(string(src[bytes.LastIndexByte(src[:at], '\n')+1 : at]))
	return strings.HasPrefix(line, "//") || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "*") || strings.HasPrefix(line, "/*")
}

// envDatabaseRe matches DB_DATABASE=value in a Laravel .env.
var envDatabaseRe = regexp.MustCompile(`(?m)^[ \t]*DB_DATABASE[ \t]*=[ \t]*["']?([^"'\s#]+)`)

// siteDatabase is what a site's own config says about its database.
type siteDatabase struct {
	name  string // the one it uses; "" if the config doesn't tell
	named string // the config file, for messages
	// mentions are all names in the config, also commented out ones.
	mentions []string
}

// configDatabase reads which database a site uses: from wp-config.php or a
// Laravel .env. For other sites Layte can't know.
func (s *Service) configDatabase(ctx context.Context, actor agent.Actor, site store.Site) (siteDatabase, error) {
	var out siteDatabase
	switch {
	case site.WordPress:
		out.named = "wp-config.php"
		src, ok, err := s.readSiteConfig(ctx, actor, site, wpConfigPath(site))
		if err != nil || !ok {
			return out, err
		}
		out.name = parseWPConfig(src).Name
		for _, m := range wpDefineRe.FindAllSubmatch(src, -1) {
			if string(m[1]) == "DB_NAME" {
				out.mentions = append(out.mentions, string(m[2]))
			}
		}
	case site.Kind == templates.KindLaravel:
		out.named = ".env"
		src, ok, err := s.readSiteConfig(ctx, actor, site, ".env")
		if err != nil || !ok {
			return out, err
		}
		for _, m := range envDatabaseRe.FindAllSubmatch(src, -1) {
			out.mentions = append(out.mentions, string(m[1]))
		}
		if len(out.mentions) > 0 {
			out.name = out.mentions[0]
		}
	}
	return out, nil
}

// uses reports whether the config names the database at all.
func (d siteDatabase) uses(name string) bool { return slices.Contains(d.mentions, name) }

// wpConfigPath is wp-config.php from the folder readSiteConfig reads in.
func wpConfigPath(site store.Site) string {
	if site.Managed {
		return "public/wp-config.php"
	}
	return "wp-config.php"
}

// readWPConfig reads a WordPress site's wp-config.php. ok is false if there
// is none (WordPress also allows it one level up, outside the web root).
func (s *Service) readWPConfig(ctx context.Context, actor agent.Actor, site store.Site) (cfg wpDBConfig, ok bool, err error) {
	src, ok, err := s.readSiteConfig(ctx, actor, site, wpConfigPath(site))
	if err != nil || !ok {
		return cfg, false, err
	}
	return parseWPConfig(src), true, nil
}

// readSiteConfig reads a file from a site's folder (adopted sites: its web
// root), as the site user through the agent's checked file access. ok is
// false if it can't be read.
func (s *Service) readSiteConfig(ctx context.Context, actor agent.Actor, site store.Site, path string) (src []byte, ok bool, err error) {
	p := actions.FSReadParams{Domain: site.Domain, Username: site.SystemUser, WebRoot: adoptedRoot(site), Op: "read", Path: path, Length: 256 << 10}
	var res fileops.Response
	if err := s.Agent.Call(ctx, "fs.read", actor, p, &res); err != nil {
		if agent.IsCode(err, "fs_error") || agent.IsCode(err, agent.CodeNotFound) {
			return nil, false, nil
		}
		return nil, false, err
	}
	return res.Data, true, nil
}
