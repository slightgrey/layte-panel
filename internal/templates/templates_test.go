package templates

import (
	"bytes"
	"flag"
	"os"
	"path/filepath"
	"testing"

	"github.com/slightgrey/layte-panel/internal/pagecache"
	"github.com/slightgrey/layte-panel/internal/phpini"
	"github.com/slightgrey/layte-panel/internal/redirects"
	"github.com/slightgrey/layte-panel/internal/system"
)

// Run `go test ./internal/templates -update` to rewrite the golden files after
// an intentional template change, then review the diff.
var update = flag.Bool("update", false, "rewrite testdata/*.golden")

func TestGolden(t *testing.T) {
	site := Site{Domain: "example.com", Aliases: []string{"www.example.com"}, User: "examplecom", PHPVersion: "8.3"}
	sslSite := site
	sslSite.SSL = true
	cached := sslSite
	cached.Cache = pagecache.Settings{Enabled: true, TTLMinutes: 30}
	// An adopted site Layte took over: its files stay in their own web root.
	adopted := cached
	adopted.WebRoot = "/var/www/example"
	redirected := sslSite
	redirected.Redirects = []redirects.Redirect{{From: "/hire-vince", To: "/hire/", Code: 301}, {From: "/old", To: "https://example.org/new?a=1&b=2", Code: 302}}
	http2On := sslSite // nginx 1.25.1+
	http2On.HTTP2On = true
	tuned := site
	tuned.PHP = phpini.Settings{MemoryLimit: "512M", UploadMax: "1G", MaxExecutionTime: 600, MaxInputVars: 5000}
	noShell := site // a site login's site
	noShell.BlockShell = true
	laravel := sslSite
	laravel.Kind = KindLaravel
	static := sslSite
	static.Kind, static.PHPVersion, static.SPA = KindStatic, "", true
	pages := site // not a single-page app
	pages.Kind, pages.PHPVersion, pages.Redirects = KindStatic, "", redirected.Redirects
	node := sslSite
	node.Kind, node.PHPVersion, node.Port = KindNode, "", 21000
	tests := []struct {
		golden string
		render func(Site) ([]byte, error)
	}{
		{"nginx-site.golden", Vhost},
		{"nginx-site-ssl.golden", func(Site) ([]byte, error) { return Vhost(sslSite) }},
		{"nginx-site-ssl-http2on.golden", func(Site) ([]byte, error) { return Vhost(http2On) }},
		{"nginx-site-laravel.golden", func(Site) ([]byte, error) { return Vhost(laravel) }},
		{"nginx-static-spa-ssl.golden", func(Site) ([]byte, error) { return Vhost(static) }},
		{"nginx-static.golden", func(Site) ([]byte, error) { return Vhost(pages) }},
		{"nginx-node-ssl.golden", func(Site) ([]byte, error) { return Vhost(node) }},
		{"fpm-pool.golden", Pool},
		{"fpm-pool-php-settings.golden", func(Site) ([]byte, error) { return Pool(tuned) }},
		{"nginx-site-php-settings.golden", func(Site) ([]byte, error) { return Vhost(tuned) }},
		{"nginx-site-cache.golden", func(Site) ([]byte, error) { return Vhost(cached) }},
		{"nginx-site-adopted.golden", func(Site) ([]byte, error) { return Vhost(adopted) }},
		{"fpm-pool-adopted.golden", func(Site) ([]byte, error) { return Pool(adopted) }},
		{"fpm-pool-no-shell.golden", func(Site) ([]byte, error) { return Pool(noShell) }},
		{"nginx-site-redirects.golden", func(Site) ([]byte, error) { return Vhost(redirected) }},
		{"nginx-redirects.golden", func(Site) ([]byte, error) { return Redirects(redirected) }},
	}
	for _, tt := range tests {
		t.Run(tt.golden, func(t *testing.T) {
			got, err := tt.render(site)
			if err != nil {
				t.Fatal(err)
			}
			if !system.IsManaged(got) {
				t.Error("rendered file lacks the Layte marker")
			}
			path := filepath.Join("testdata", tt.golden)
			if *update {
				os.MkdirAll("testdata", 0o755)
				if err := os.WriteFile(path, got, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			want, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("%v (run with -update to create)", err)
			}
			if !bytes.Equal(got, want) {
				t.Errorf("%s differs from golden file; run with -update if intended.\n--- got ---\n%s", tt.golden, got)
			}
		})
	}
}

func TestPaths(t *testing.T) {
	s := Site{Domain: "a.test", User: "atest", PHPVersion: "8.2"}
	if s.Dir() != "/home/atest/a.test" || s.Socket() != "/run/php/layte-a.test-php8.2.sock" {
		t.Errorf("dir=%s socket=%s", s.Dir(), s.Socket())
	}
	if PoolPath("8.2", "a.test") != "/etc/php/8.2/fpm/pool.d/layte-a.test.conf" {
		t.Error(PoolPath("8.2", "a.test"))
	}
	for name, x := range map[string]Site{
		"no user":           {Domain: "x.test"},
		"PHP, no version":   {Domain: "x.test", User: "xtest"},
		"Node.js, no port":  {Domain: "x.test", User: "xtest", Kind: KindNode},
		"Node.js, bad port": {Domain: "x.test", User: "xtest", Kind: KindNode, Port: 22},
	} {
		if _, err := Vhost(x); err == nil {
			t.Errorf("%s: incomplete site rendered", name)
		}
	}
	if _, err := Pool(Site{Domain: "x.test", User: "xtest", PHPVersion: "8.3", Kind: KindNode, Port: 21000}); err == nil {
		t.Error("PHP pool rendered for a Node.js site")
	}
}
