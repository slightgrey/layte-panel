// Package templates renders the config files Layte Panel writes for a site
// (nginx vhost, PHP-FPM pool) and knows where each one lives.
package templates

import (
	"bytes"
	"embed"
	"fmt"
	"text/template"

	"github.com/slightgrey/layte-panel/internal/pagecache"
	"github.com/slightgrey/layte-panel/internal/phpini"
	"github.com/slightgrey/layte-panel/internal/redirects"
)

//go:embed *.tmpl
var files embed.FS

var tmpl = template.Must(template.ParseFS(files, "*.tmpl"))

// Site is everything the templates need. All fields must already be validated
// (domain, username, PHP version) — templates don't escape anything.
type Site struct {
	Domain     string
	Aliases    []string
	User       string
	PHPVersion string
	// Kind is what runs the site: one of the Kind constants ("" = KindPHP).
	Kind    string
	SSL     bool   // serve HTTPS with the Let's Encrypt cert CertName()
	WebUser string // nginx's worker user, owns the FPM socket ("" = www-data)
	PHP     phpini.Settings
	Cache   pagecache.Settings // page cache (nginx FastCGI cache)
	// Redirects are exact-path redirects (validated by redirects.Clean).
	Redirects []redirects.Redirect
	// OwnCert is a certbot live folder to use instead of the Layte
	// certificate's: an adopted site keeps its own certificate until it has
	// a Layte one. "" = CertDir(Domain).
	OwnCert string
	// WebRoot is an adopted site's own web root (its files stay where they
	// were). "" for sites Layte created: Dir()/public.
	WebRoot string
	// HTTP2On: nginx 1.25.1+ turns HTTP/2 on with "http2 on;" and warns
	// about the older "listen … http2" form (which 1.24 and older need).
	HTTP2On bool
	// BlockShell disables PHP's shell functions in the pool.
	BlockShell bool
	// OwnFPM: the site belongs to a site login, whose PHP runs in its own
	// PHP-FPM master (and resource limits); its pool and socket live there.
	OwnFPM bool
	// Port is a Node.js app's port on 127.0.0.1.
	Port int
	// SPA: a static site whose unknown addresses open index.html (a
	// single-page app does its own routing).
	SPA bool
}

// Site kinds (sites.kind in the database). WordPress is a KindPHP site.
const (
	KindPHP     = "php"
	KindLaravel = "laravel"
	KindStatic  = "static" // files only (a built React, Vue or Angular app)
	KindNode    = "node"   // a Node.js app behind nginx
)

// ValidKind reports whether kind is one of the constants ("" counts as PHP).
func ValidKind(kind string) bool {
	switch kind {
	case "", KindPHP, KindLaravel, KindStatic, KindNode:
		return true
	}
	return false
}

// UsesPHP reports whether sites of this kind have a PHP version and pool.
func UsesPHP(kind string) bool { return kind != KindStatic && kind != KindNode }

// A Node.js app's port, one per app.
const (
	MinAppPort = 21000
	MaxAppPort = 21999
)

// AccountPoolPath is a site login's pool, in its own PHP-FPM master.
func AccountPoolPath(user, version, domain string) string {
	return "/etc/layte/fpm/" + user + "/" + version + "/pool.d/layte-" + domain + ".conf"
}

// ShellFunctions are the PHP functions BlockShell disables: they run
// programs, which aren't bound by open_basedir.
func (s Site) ShellFunctions() string { return "exec,passthru,shell_exec,system,proc_open,popen" }

// CacheDir is the site's page cache folder; CacheZone its nginx zone name.
func (s Site) CacheDir() string  { return pagecache.Dir(s.Domain) }
func (s Site) CacheZone() string { return pagecache.Zone(s.Domain) }

// CertName is the certbot certificate name Layte uses for the site. The
// "layte-" prefix keeps it apart from certificates the admin made by hand.
func (s Site) CertName() string { return CertName(s.Domain) }

// CertLive is the certbot live folder the vhost's HTTPS block uses.
func (s Site) CertLive() string {
	if s.OwnCert != "" {
		return s.OwnCert
	}
	return CertDir(s.Domain)
}

// CertName for a domain.
func CertName(domain string) string { return "layte-" + domain }

// CertDir is where certbot puts the live certificate files.
func CertDir(domain string) string { return "/etc/letsencrypt/live/" + CertName(domain) }

// Home is the site user's home directory.
func (s Site) Home() string { return "/home/" + s.User }

// Dir is the site's directory: public/, logs/, tmp/ live under it.
func (s Site) Dir() string { return s.Home() + "/" + s.Domain }

// Public is the folder nginx serves.
func (s Site) Public() string {
	if s.WebRoot != "" {
		return s.WebRoot
	}
	return s.Dir() + "/public"
}

// DataDir holds the site's logs/ and tmp/: Dir() for sites Layte created,
// the user's home for adopted ones (outside the web root, never served).
func (s Site) DataDir() string {
	if s.WebRoot != "" {
		return s.Home()
	}
	return s.Dir()
}

// NginxLogDir is nginx's own log folder. Only root can change it, and the
// nginx package's logrotate rule covers every *.log in it.
const NginxLogDir = "/var/log/nginx"

// AccessLog and ErrorLog are the site's nginx logs. nginx opens them as root,
// so they can't be in the site's logs/ folder: its user could swap the file
// for a link and have root write anywhere.
func (s Site) AccessLog() string { return NginxLogDir + "/layte-" + s.Domain + ".access.log" }
func (s Site) ErrorLog() string  { return NginxLogDir + "/layte-" + s.Domain + ".error.log" }

// BaseDirs is PHP's open_basedir: the folders the site's PHP may open.
func (s Site) BaseDirs() string {
	if s.WebRoot != "" {
		return s.WebRoot + "/:" + s.Home() + "/"
	}
	return s.Dir() + "/"
}

// Socket is the PHP-FPM socket. It includes the PHP version so that while
// switching versions the old and new pools never fight over one socket.
func (s Site) Socket() string {
	if s.OwnFPM {
		return fmt.Sprintf("/run/layte-fpm/%s/%s-php%s.sock", s.User, s.Domain, s.PHPVersion)
	}
	return fmt.Sprintf("/run/php/layte-%s-php%s.sock", s.Domain, s.PHPVersion)
}

// Config file locations. A vhost normally lives in sites-available with a
// sites-enabled link; on servers whose nginx.conf only includes conf.d it
// lives at VhostConfD instead (the agent picks, see actions.vhostFiles).
func VhostPath(domain string) string  { return "/etc/nginx/sites-available/layte-" + domain + ".conf" }
func VhostLink(domain string) string  { return "/etc/nginx/sites-enabled/layte-" + domain + ".conf" }
func VhostConfD(domain string) string { return "/etc/nginx/conf.d/layte-" + domain + ".conf" }
func PoolPath(phpVersion, domain string) string {
	return fmt.Sprintf("/etc/php/%s/fpm/pool.d/layte-%s.conf", phpVersion, domain)
}

// RedirectsDir holds one file of redirects per site, included by its vhost
// (outside conf.d and sites-enabled, so nginx never loads them on their own).
const RedirectsDir = "/etc/nginx/layte-redirects"

// RedirectsPath is the site's redirects file.
func RedirectsPath(domain string) string { return RedirectsDir + "/" + domain + ".conf" }

// RedirectsFile is the site's redirects file (for the vhost's include).
func (s Site) RedirectsFile() string { return RedirectsPath(s.Domain) }

// Redirects renders the site's redirects file (location blocks).
func Redirects(s Site) ([]byte, error) { return render("nginx-redirects.conf.tmpl", s) }

// Vhost renders the nginx server block.
func Vhost(s Site) ([]byte, error) {
	switch s.Kind {
	case KindStatic:
		return render("nginx-static.conf.tmpl", s)
	case KindNode:
		return render("nginx-node.conf.tmpl", s)
	}
	return render("nginx-site.conf.tmpl", s)
}

// Pool renders the PHP-FPM pool.
func Pool(s Site) ([]byte, error) {
	if !UsesPHP(s.Kind) {
		return nil, fmt.Errorf("%s has no PHP (it is a %s site)", s.Domain, s.Kind)
	}
	return render("fpm-pool.conf.tmpl", s)
}

func render(name string, s Site) ([]byte, error) {
	incomplete := s.Domain == "" || s.User == ""
	incomplete = incomplete || (UsesPHP(s.Kind) && s.PHPVersion == "")
	incomplete = incomplete || (s.Kind == KindNode && (s.Port < MinAppPort || s.Port > MaxAppPort))
	if incomplete {
		return nil, fmt.Errorf("render %s: incomplete site %+v", name, s)
	}
	var buf bytes.Buffer
	if err := tmpl.ExecuteTemplate(&buf, name, s); err != nil {
		return nil, fmt.Errorf("render %s for %s: %w", name, s.Domain, err)
	}
	return buf.Bytes(), nil
}
