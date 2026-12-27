// Package actions implements the agent's allowlisted actions, one file per domain.
package actions

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"os"
	"time"

	"github.com/slightgrey/layte-panel/internal/agent"
	"github.com/slightgrey/layte-panel/internal/selfupdate"
	"github.com/slightgrey/layte-panel/internal/system"
)

// Deps are the host interfaces actions use. Real ones in production,
// fakes in tests and `agent --dev`.
type Deps struct {
	Runner   system.Runner
	FS       system.FS
	Users    system.Users
	WPCLI    Tool
	Composer Tool
	Node     NodeInstaller
	FileOps  FileOps
	Now      func() time.Time
	// SiteCheck returns a site's HTTP status (nil = real request over
	// loopback). Used by adoption to verify the site still works.
	SiteCheck func(ctx context.Context, domain string, https bool) (int, error)
	// AppCheck returns the HTTP status of a Node.js app's home page (nil = a
	// real request to its port).
	AppCheck func(ctx context.Context, domain string, port int) (int, error)
	// WaitSocket waits until a unix socket accepts connections (nil = don't
	// wait: dev and tests have no real PHP-FPM).
	WaitSocket func(ctx context.Context, path string) error
	// SelfBin is this binary (cron lines of a site login call `layte cron-exec`).
	SelfBin string
	// Version is the running Layte Panel version, and Releases finds newer ones.
	Version  string
	Releases ReleaseFinder
	// InterfaceAddrs lists the machine's IP addresses (nil = none: tests).
	InterfaceAddrs func() ([]net.Addr, error)
}

// HostDeps returns dependencies that operate on the real machine.
func HostDeps() (Deps, error) {
	root, err := system.OpenRootFS("/")
	if err != nil {
		return Deps{}, err
	}
	self, err := os.Executable()
	if err != nil {
		return Deps{}, fmt.Errorf("find own binary for the file helper: %w", err)
	}
	return Deps{
		Runner:         system.ExecRunner{},
		FS:             root,
		Users:          system.HostUsers{},
		WPCLI:          download{wpCLI, root, &http.Client{Timeout: 2 * time.Minute}},
		Composer:       download{composer, root, &http.Client{Timeout: 2 * time.Minute}},
		Node:           newNodeDownload(),
		FileOps:        helperFileOps{bin: self, runner: system.ExecRunner{}},
		Now:            time.Now,
		WaitSocket:     waitUnixSocket,
		SelfBin:        self,
		Releases:       selfupdate.NewGitHub(),
		InterfaceAddrs: net.InterfaceAddrs,
	}, nil
}

// Register adds every action to the registry. The second argument of
// agent.Def says whether the action is read-only; everything else is
// written to the audit log.
func Register(reg *agent.Registry, d Deps) {
	if d.Now == nil {
		d.Now = time.Now
	}
	u := &updates{deps: d}
	pu := &panelUpdates{deps: d}
	reg.Register(
		// Read-only.
		agent.Def("system.info", true, 5*time.Second, d.systemInfo),
		agent.Def("services.status", true, 10*time.Second, d.servicesStatus),
		agent.Def("versions.get", true, 20*time.Second, d.versions),
		agent.Def("updates.pending", true, 60*time.Second, u.pending),
		agent.Def("updates.plan", true, 2*time.Minute, u.updatesPlan),
		agent.Def("sites.discover", true, 20*time.Second, d.sitesDiscover),
		agent.Def("nginx.server_names", true, 20*time.Second, d.nginxServerNames),
		agent.Def("quota.status", true, 15*time.Second, d.quotaStatus),
		agent.Def("services.detail", true, 15*time.Second, d.servicesDetail),
		agent.Def("reboot.status", true, 5*time.Second, d.rebootStatus),
		agent.Def("account.usage", true, 60*time.Second, d.accountUsage),
		agent.Def("php.versions", true, 5*time.Second, d.phpVersionsAction),
		agent.Def("nginx.vhost_read", true, 5*time.Second, d.vhostRead),
		agent.Def("ssl.list", true, 10*time.Second, d.sslList),
		agent.Def("db.list", true, 15*time.Second, d.dbList),
		agent.Def("logs.sources", true, 10*time.Second, d.logsSources),
		agent.Def("logs.read", true, 10*time.Second, d.logsRead).WithQuiet(),
		agent.Def("fs.read", true, 30*time.Second, d.fsRead),
		agent.Def("security.overview", true, 15*time.Second, d.securityOverview),
		agent.Def("site.disk_usage", true, 60*time.Second, d.siteDiskUsage),
		agent.Def("site.adopt_preview", true, 30*time.Second, d.adoptPreview),
		agent.Def("site.takeover_preview", true, 30*time.Second, d.takeoverPreview),
		agent.Def("system.processes", true, 15*time.Second, d.systemProcesses),
		agent.Def("system.disk_breakdown", true, 3*time.Minute, d.diskBreakdown),
		agent.Def("wp.debug_get", true, 30*time.Second, d.wpDebugGet),
		agent.Def("laravel.check", true, 15*time.Second, d.laravelCheck),
		agent.Def("laravel.admin", true, 15*time.Second, d.laravelAdmin),
		agent.Def("node.info", true, 5*time.Second, d.nodeInfo),
		agent.Def("app.status", true, 20*time.Second, d.appStatus),
		agent.Def("object_cache.status", true, 15*time.Second, d.objectCacheStatus),
		agent.Def("panel.update_status", true, 15*time.Second, pu.status).WithQuiet(),
		agent.Def("panel.update_check", true, 30*time.Second, pu.check),

		// Mutating (audited).
		agent.Def("site.user_create", false, 30*time.Second, d.siteUserCreate),
		agent.Def("site.user_remove", false, 60*time.Second, d.siteUserRemove),
		agent.Def("site.dirs_create", false, 15*time.Second, d.siteDirsCreate),
		agent.Def("site.dirs_remove", false, 60*time.Second, d.siteDirsRemove),
		agent.Def("account.apply", false, 30*time.Second, d.accountApply),
		agent.Def("account.remove", false, 60*time.Second, d.accountRemove),
		agent.Def("quota.enable", false, 25*time.Minute, d.quotaEnable),
		agent.Def("quota.disable", false, 2*time.Minute, d.quotaDisable),
		agent.Def("service.control", false, 2*time.Minute, d.serviceControl),
		agent.Def("system.reboot", false, 30*time.Second, d.systemReboot),
		agent.Def("system.reboot_cancel", false, 30*time.Second, d.systemRebootCancel),
		agent.Def("quota.set", false, 30*time.Second, d.quotaSet),
		agent.Def("php.pool_write", false, time.Minute, d.phpPoolWrite),
		agent.Def("php.pool_remove", false, 30*time.Second, d.phpPoolRemove),
		agent.Def("nginx.vhost_write", false, 30*time.Second, d.nginxVhostWrite),
		agent.Def("nginx.vhost_remove", false, 30*time.Second, d.nginxVhostRemove),
		agent.Def("db.create", false, 30*time.Second, d.dbCreate),
		agent.Def("db.drop", false, 30*time.Second, d.dbDrop),
		agent.Def("db.password_reset", false, 30*time.Second, d.dbPasswordReset),
		agent.Def("db.wp_password", false, 2*time.Minute, d.wpDBPassword),
		agent.Def("db.export", false, 30*time.Minute, d.dbExport),
		agent.Def("db.import", false, 30*time.Minute, d.dbImport),
		agent.Def("wp.install", false, 5*time.Minute, d.wpInstall),
		agent.Def("laravel.install", false, 10*time.Minute, d.laravelInstall),
		agent.Def("laravel.set_url", false, time.Minute, d.laravelSetURL),
		agent.Def("laravel.admin_user", false, time.Minute, d.laravelAdminUser),
		agent.Def("laravel.build", false, AppBuildTimeout, d.laravelBuild),
		agent.Def("laravel.deploy", false, LaravelDeployTimeout, d.laravelDeploy),
		agent.Def("wp.set_url", false, time.Minute, d.wpSetURL),
		agent.Def("wp.login_token", false, time.Minute, d.wpLoginToken),
		agent.Def("wp.debug_set", false, 2*time.Minute, d.wpDebugSet),
		agent.Def("app.write", false, 10*time.Minute, d.appWrite),
		agent.Def("app.remove", false, 2*time.Minute, d.appRemove),
		agent.Def("app.control", false, 2*time.Minute, d.appControl),
		agent.Def("app.env_set", false, 30*time.Second, d.appEnvSet),
		agent.Def("app.packages", false, AppBuildTimeout, d.appPackages),
		agent.Def("deploy.key", false, 30*time.Second, d.deployKey),
		agent.Def("deploy.fetch", false, DeployFetchTimeout, d.deployFetch),
		agent.Def("deploy.build", false, AppBuildTimeout, d.deployBuild),
		agent.Def("deploy.static", false, time.Minute, d.deployStatic),
		agent.Def("deploy.clean", false, 3*time.Minute, d.deployClean),
		agent.Def("cache.purge", false, time.Minute, d.cachePurge),
		agent.Def("cache.plugin", false, 30*time.Second, d.cachePlugin),
		agent.Def("ssl.issue", false, 3*time.Minute, d.sslIssue),
		agent.Def("ssl.revoke", false, time.Minute, d.sslRevoke),
		agent.Def("ssl.renew", false, 3*time.Minute, d.sslRenew),
		agent.Def("ssl.delete_unused", false, time.Minute, d.sslDeleteUnused),
		agent.Def("sftp.set", false, time.Minute, d.sftpSet),
		agent.Def("sftp.disable", false, time.Minute, d.sftpDisable),
		agent.Def("sftp.password", false, 30*time.Second, d.sftpPassword),
		agent.Def("object_cache.enable", false, 10*time.Minute, d.objectCacheEnable),
		agent.Def("object_cache.disable", false, 2*time.Minute, d.objectCacheDisable),
		agent.Def("object_cache.flush", false, 30*time.Second, d.objectCacheFlush),
		agent.Def("object_cache.prepare", false, 10*time.Minute, d.objectCachePrepare),
		agent.Def("object_cache.resume", false, 30*time.Second, d.objectCacheResume),
		agent.Def("cron.write", false, 15*time.Second, d.cronWrite),
		agent.Def("fs.write", false, 30*time.Second, d.fsWrite).WithAuditSkip(auditFirstChunk),
		agent.Def("fs.unpack", false, unpackTimeout, d.fsUnpack),
		agent.Def("ufw.allow", false, 20*time.Second, d.ufwAllow),
		agent.Def("ufw.delete", false, 20*time.Second, d.ufwDelete),
		agent.Def("ufw.set_enabled", false, 30*time.Second, d.ufwSetEnabled),
		agent.Def("cloudflare.set_realip", false, 30*time.Second, d.cloudflareSet),
		agent.Def("updates.install", false, 30*time.Minute, u.install),
		agent.Def("updates.refresh", false, 5*time.Minute, u.updatesRefresh),
		agent.Def("updates.apply", false, 45*time.Minute, u.updatesApply),
		agent.Def("panel.update", false, time.Minute, pu.start),
		agent.Def("site.adopt", false, 5*time.Minute, d.siteAdopt),
		agent.Def("site.nginx_takeover", false, 5*time.Minute, d.siteNginxTakeover),
	)
}
