package actions

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/slightgrey/layte-panel/internal/agent"
	"github.com/slightgrey/layte-panel/internal/fileops"
	"github.com/slightgrey/layte-panel/internal/system"
	"github.com/slightgrey/layte-panel/internal/templates"
	"github.com/slightgrey/layte-panel/internal/validate"
)

// Deploying a static or Node.js site from a Git repository:
//
//	deploy.fetch   clones it into releases/<id>
//	deploy.build   installs the packages and runs the build script there
//	deploy.static  puts a static site's build in place of public/
//	app.write      (Node.js) points the service at the new folder
//	deploy.clean   deletes the versions that aren't needed any more
//
// The repository's code is the user's: git and the build run as the site's
// user in the app's sandbox, never as root.

const (
	gitBin       = "/usr/bin/git"
	deployKeyDir = "/etc/layte/deploy" // <domain>: a site's private deploy key, root only
	releasesDir  = "releases"
	// staticPrevious is the public/ a static site had before the last deploy.
	staticPrevious = releasesDir + "/previous"
	fetchTimeout   = 5 * time.Minute
	// DeployFetchTimeout leaves time to install git first.
	DeployFetchTimeout = 12 * time.Minute
)

func deployKeyPath(domain string) string { return deployKeyDir + "/" + domain }

var (
	gitPathRe   = regexp.MustCompile(`^[A-Za-z0-9_~][A-Za-z0-9._~/-]{0,250}$`)
	gitBranchRe = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._/@+-]{0,199}$`)
	relPartRe   = regexp.MustCompile(`^[A-Za-z0-9_.@][A-Za-z0-9_.@-]*$`)
	releaseRe   = regexp.MustCompile(`^[0-9]{14}$`)
	commitRe    = regexp.MustCompile(`^[0-9a-f]{40,64}$`)
)

// ValidateRepo allows two kinds of address only: https://host/path and
// git@host:path. Git itself knows more (ext:: runs a program, file:// reads
// this server's files).
func ValidateRepo(repo string) error {
	bad := errors.New("the repository's address looks like https://github.com/you/project.git or git@github.com:you/project.git")
	var host, p string
	if rest, ok := strings.CutPrefix(repo, "https://"); ok {
		if strings.ContainsAny(rest, "@") {
			return errors.New("leave the username, password or token out of the address; for a private repository use its git@… address and the deploy key")
		}
		host, p, _ = strings.Cut(rest, "/")
	} else if rest, ok := strings.CutPrefix(repo, "git@"); ok {
		host, p, _ = strings.Cut(rest, ":")
	} else {
		return bad
	}
	if d, err := validate.Domain(host); err != nil || d != host || !gitPathRe.MatchString(p) || slices.Contains(strings.Split(p, "/"), "..") {
		return bad
	}
	return nil
}

func validBranch(b string) error {
	if b != "" && (!gitBranchRe.MatchString(b) || strings.Contains(b, "..")) {
		return errors.New("that isn't a branch name")
	}
	return nil
}

// validRelDir: a folder inside the project, "" = the project itself.
func validRelDir(what, dir string) error {
	if dir == "" {
		return nil
	}
	ok := len(dir) <= 200
	for _, part := range strings.Split(dir, "/") {
		ok = ok && relPartRe.MatchString(part) && part != "." && part != ".." && part != ".git"
	}
	if !ok {
		return fmt.Errorf("the %s is a folder in the repository, like apps/web", what)
	}
	return nil
}

// ValidateSource checks where a site is deployed from.
func ValidateSource(repo, branch, subdir, output, setup string) error {
	if setup != "" && !npmScriptRe.MatchString(setup) {
		return errors.New("the setup script is a script name from package.json")
	}
	return errors.Join(ValidateRepo(repo), validBranch(branch), validRelDir("subfolder", subdir), validRelDir("build folder", output))
}

// validReleaseDir: releases/<id>, or a folder in it.
func validReleaseDir(dir string) error {
	rest, ok := strings.CutPrefix(dir, releasesDir+"/")
	id, sub, _ := strings.Cut(rest, "/")
	if !ok || !releaseRe.MatchString(id) || strings.HasSuffix(dir, "/") {
		return fmt.Errorf("%q is not a deployed version", dir)
	}
	return validRelDir("subfolder", sub)
}

// ReleaseDir is the folder of a version, with the project's subfolder.
func ReleaseDir(id, subdir string) string { return path.Join(releasesDir, id, subdir) }

// deployKey returns the site's public deploy key; it makes the pair first if
// there is none. The private half never leaves the server, and only root and
// git (while it fetches) can read it.
func (d Deps) deployKey(_ context.Context, _ agent.Actor, p AppRef) (any, error) {
	if err := d.requireSiteUser(p.Username); err != nil {
		return nil, err
	}
	if pub := d.publicDeployKey(p.Domain); pub != "" {
		return map[string]string{"public_key": pub}, nil
	}
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	comment := "layte-" + p.Domain
	block, err := ssh.MarshalPrivateKey(private, comment)
	if err != nil {
		return nil, err
	}
	sshPub, err := ssh.NewPublicKey(public)
	if err != nil {
		return nil, err
	}
	line := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(sshPub))) + " " + comment
	if err := d.FS.MkdirAll(deployKeyDir, 0o700); err != nil {
		return nil, err
	}
	if err := d.FS.WriteFileAtomic(deployKeyPath(p.Domain), pem.EncodeToMemory(block), 0o600); err != nil {
		return nil, errors.New("the deploy key couldn't be saved")
	}
	if err := d.FS.WriteFileAtomic(deployKeyPath(p.Domain)+".pub", []byte(line+"\n"), 0o600); err != nil {
		return nil, errors.New("the deploy key couldn't be saved")
	}
	return map[string]string{"public_key": line}, nil
}

func (d Deps) publicDeployKey(domain string) string {
	if ok, _ := d.FS.Exists(deployKeyPath(domain)); !ok {
		return ""
	}
	b, _ := d.FS.ReadFile(deployKeyPath(domain) + ".pub")
	return strings.TrimSpace(string(b))
}

// DeployFetchParams clone the repository into releases/<Release>.
type DeployFetchParams struct {
	AppRef
	Repo    string `json:"repo"`
	Branch  string `json:"branch,omitempty"`
	Release string `json:"release"`
	Limited bool   `json:"limited,omitempty"`
}

func (p DeployFetchParams) Validate() error {
	if !releaseRe.MatchString(p.Release) {
		return errors.New("invalid release id")
	}
	return errors.Join(p.AppRef.Validate(), ValidateRepo(p.Repo), validBranch(p.Branch))
}

func (d Deps) deployFetch(ctx context.Context, _ agent.Actor, p DeployFetchParams) (any, error) {
	if err := d.requireSiteUser(p.Username); err != nil {
		return nil, err
	}
	if err := d.ensureGit(ctx); err != nil {
		return nil, err
	}
	site := p.site()
	if _, err := d.siteFile(ctx, site, fileops.Request{Op: "mkdir", Path: releasesDir}); err != nil {
		return nil, err
	}
	d.siteFile(ctx, site, fileops.Request{Op: "delete", Path: deployLog}) // a fresh log per deploy

	unit := "layte-git-" + p.Domain + ".service"
	b := sandboxRun{site: site, unit: unit, limited: p.Limited, timeout: fetchTimeout, memoryMB: d.buildMemoryMB(),
		env: []string{
			"HOME=" + site.Dir(), "TMPDIR=" + site.Dir() + "/tmp", "PATH=/usr/local/bin:/usr/bin:/bin",
			"GIT_TERMINAL_PROMPT=0", "GIT_ALLOW_PROTOCOL=https:ssh", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null",
		}}
	if strings.HasPrefix(p.Repo, "git@") {
		if d.publicDeployKey(p.Domain) == "" {
			return AppResult{Reason: "this address needs the site's deploy key; create it and add it to the repository first"}, nil
		}
		// systemd reads the key as root and shows it to this one unit only.
		// Every part of the ssh command is fixed or validated.
		b.props = []string{"LoadCredential=deploy-key:" + deployKeyPath(p.Domain)}
		b.env = append(b.env, "GIT_SSH_COMMAND=/usr/bin/ssh -F /dev/null -i /run/credentials/"+unit+"/deploy-key"+
			" -o IdentitiesOnly=yes -o BatchMode=yes -o ConnectTimeout=20 -o StrictHostKeyChecking=accept-new"+
			" -o UserKnownHostsFile="+site.Dir()+"/tmp/deploy_known_hosts")
	}
	args := []string{gitBin, "clone", "--depth=1", "--single-branch", "--no-tags"}
	if p.Branch != "" {
		args = append(args, "--branch="+p.Branch)
	}
	args = append(args, "--", p.Repo, site.Dir()+"/"+ReleaseDir(p.Release, ""))
	res, err := d.runInSandbox(ctx, b, args...)
	if err != nil {
		return res, fmt.Errorf("fetch the repository: %w", err)
	}
	if !res.OK {
		res.Reason = "the repository couldn't be fetched: " + res.Reason
		return res, nil
	}
	res.Commit = d.clonedCommit(ctx, site, ReleaseDir(p.Release, ".git"))
	return res, nil
}

// clonedCommit reads which commit a fresh clone is on ("" if unclear).
func (d Deps) clonedCommit(ctx context.Context, site templates.Site, gitDir string) string {
	read := func(name string) string {
		if _, err := fileops.CleanPath(name); err != nil {
			return ""
		}
		resp, err := d.siteFile(ctx, site, fileops.Request{Op: "read", Path: gitDir + "/" + name, Length: 1 << 10})
		if err != nil {
			return ""
		}
		return strings.TrimSpace(string(resp.Data))
	}
	head := read("HEAD")
	if ref, ok := strings.CutPrefix(head, "ref: "); ok {
		head = read(ref)
	}
	if !commitRe.MatchString(head) {
		return ""
	}
	return head
}

func (d Deps) ensureGit(ctx context.Context) error {
	if ok, _ := d.FS.Exists(gitBin); ok {
		return nil
	}
	env := []string{"DEBIAN_FRONTEND=noninteractive", "NEEDRESTART_MODE=a", "APT_LISTCHANGES_FRONTEND=none"}
	args := []string{"-y", "-q", "--no-install-recommends", "-o", "DPkg::Lock::Timeout=" + aptLockWaitSecs,
		"-o", "Dpkg::Options::=--force-confdef", "-o", "Dpkg::Options::=--force-confold", "install", "git", "openssh-client"}
	if res, err := d.Runner.RunCmd(ctx, outsideSandbox(system.Cmd{Bin: aptGetBin, Args: args, Env: env})); err != nil {
		return agent.Errorf("apt_failed", "apt-get install git: %s", failure(res, err, 4))
	}
	return nil
}

// DeployBuildParams build the project in Dir (see ReleaseDir).
type DeployBuildParams struct {
	AppRef
	Static  bool   `json:"static,omitempty"`
	Node    string `json:"node"`
	Dir     string `json:"dir"`
	Output  string `json:"output,omitempty"` // static: the build's folder, "" = find it
	Setup   string `json:"setup,omitempty"`  // Node.js: a script to run after the build
	Limited bool   `json:"limited,omitempty"`
}

func (p DeployBuildParams) Validate() error {
	if p.Setup != "" && !npmScriptRe.MatchString(p.Setup) {
		return errors.New("the setup script is a script name from package.json")
	}
	_, err := nodeRelease(p.Node)
	return errors.Join(p.AppRef.Validate(), err, validReleaseDir(p.Dir), validRelDir("build folder", p.Output))
}

func (d Deps) deployBuild(ctx context.Context, _ agent.Actor, p DeployBuildParams) (any, error) {
	if err := d.requireSiteUser(p.Username); err != nil {
		return nil, err
	}
	release, err := nodeRelease(p.Node)
	if err != nil {
		return nil, err
	}
	site := p.site()
	is := func(name, kind string) bool { return d.siteFileType(ctx, site, p.Dir+"/"+name) == kind }
	if d.siteFileType(ctx, site, p.Dir) != "dir" {
		return AppResult{Reason: "the repository has no such subfolder"}, nil
	}
	if !p.Static && !is("package.json", "file") {
		return AppResult{Reason: "there is no package.json in the repository (or its subfolder)"}, nil
	}

	built := false
	pkg := d.readPackage(ctx, site, p.Dir)
	if !p.Static || pkg.Scripts["build"] != "" {
		if !buildMu.TryLock() {
			return nil, errBuildBusy
		}
		defer buildMu.Unlock()
		nodeMu.Lock()
		err := d.Node.Ensure(ctx, release)
		nodeMu.Unlock()
		if err != nil {
			return nil, err
		}
		built = pkg.Scripts["build"] != ""
		b := build{site: site, dir: p.Dir, node: release.Version, limited: p.Limited}
		if !p.Static {
			b.setup = p.Setup
		}
		if res, err := d.buildProject(ctx, b, built); err != nil || !res.OK {
			return res, err
		}
	}
	// The history isn't needed any more, and must never be served.
	d.siteFile(ctx, site, fileops.Request{Op: "delete", Path: strings.Join(strings.Split(p.Dir, "/")[:2], "/") + "/.git"})
	if !p.Static {
		return AppResult{OK: true}, nil
	}
	folder, reason := d.findOutput(ctx, site, p.Dir, p.Output, built)
	if reason != "" {
		return AppResult{Reason: reason}, nil
	}
	return AppResult{OK: true, Folder: folder}, nil
}

// siteFileType is dir, file, symlink, other, or "" if there is nothing.
func (d Deps) siteFileType(ctx context.Context, site templates.Site, name string) string {
	resp, err := d.siteFile(ctx, site, fileops.Request{Op: "stat", Path: name})
	if err != nil || resp.Entry == nil {
		return ""
	}
	return resp.Entry.Type
}

// Where build tools put a static site: Vite and Vue, Create React App,
// Next.js (output: export), Nuxt, React Router. Angular uses
// dist/<project>/browser.
var outputDirs = []string{"dist", "build", "out", ".output/public", "build/client", "dist/client"}

// findOutput returns the folder with the finished site, or why there is none.
func (d Deps) findOutput(ctx context.Context, site templates.Site, dir, output string, built bool) (folder, reason string) {
	hasIndex := func(f string) bool { return d.siteFileType(ctx, site, f+"/index.html") == "file" }
	if output != "" {
		if f := path.Join(dir, output); hasIndex(f) {
			return f, ""
		}
		return "", "there is no index.html in " + output
	}
	if !built { // a plain HTML site
		if hasIndex(dir) {
			return dir, ""
		}
	}
	candidates := outputDirs
	if !built {
		candidates = append(slices.Clone(outputDirs), "public")
	}
	for _, c := range candidates {
		if f := path.Join(dir, c); hasIndex(f) {
			return f, ""
		}
	}
	if resp, err := d.siteFile(ctx, site, fileops.Request{Op: "list", Path: dir + "/dist"}); err == nil {
		for _, e := range resp.Entries {
			if e.Type != "dir" || !relPartRe.MatchString(e.Name) {
				continue
			}
			for _, f := range []string{path.Join(dir, "dist", e.Name, "browser"), path.Join(dir, "dist", e.Name)} {
				if hasIndex(f) {
					return f, ""
				}
			}
		}
	}
	return "", "no folder with an index.html was found; set the build folder"
}

// DeployStaticParams: Op publish puts Folder (from deploy.build) in place of
// public/; rollback swaps public/ with the one before it.
type DeployStaticParams struct {
	AppRef
	Op     string `json:"op"`
	Folder string `json:"folder,omitempty"`
}

func (p DeployStaticParams) Validate() error {
	if err := p.AppRef.Validate(); err != nil {
		return err
	}
	switch p.Op {
	case "publish":
		return validReleaseDir(p.Folder)
	case "rollback":
		return nil
	}
	return fmt.Errorf("unknown operation %q", p.Op)
}

func (d Deps) deployStatic(ctx context.Context, _ agent.Actor, p DeployStaticParams) (any, error) {
	if err := d.requireSiteUser(p.Username); err != nil {
		return nil, err
	}
	// Two renames, so the site is without files for less than a moment. They
	// run even if the caller goes away in between.
	ctx = context.WithoutCancel(ctx)
	const live, swap = "public", releasesDir + "/swap"
	do := func(op, from, to string) error {
		_, err := d.siteFile(ctx, p.site(), fileops.Request{Op: op, Path: from, To: to})
		return err
	}
	next, old := p.Folder, staticPrevious
	if p.Op == "rollback" {
		next, old = staticPrevious, swap
	}
	if d.siteFileType(ctx, p.site(), next) != "dir" {
		return nil, agent.Errorf(agent.CodeNotFound, "there is no version to put live")
	}
	if d.siteFileType(ctx, p.site(), live) != "" {
		if d.siteFileType(ctx, p.site(), old) != "" {
			if err := do("delete", old, ""); err != nil {
				return nil, err
			}
		}
		if err := do("rename", live, old); err != nil {
			return nil, err
		}
	}
	if err := do("rename", next, live); err != nil {
		if back := do("rename", old, live); back != nil {
			return nil, fmt.Errorf("%w (and the files that were live are now in %s: %v)", err, old, back)
		}
		return nil, err
	}
	if p.Op == "rollback" {
		if err := do("rename", swap, staticPrevious); err != nil {
			return nil, err
		}
	}
	return map[string]bool{"ok": true}, nil
}

// DeployCleanParams delete the versions of a site except Keep (their dirs).
type DeployCleanParams struct {
	AppRef
	Keep []string `json:"keep,omitempty"`
}

func (p DeployCleanParams) Validate() error {
	for _, k := range p.Keep {
		if err := validReleaseDir(k); err != nil {
			return err
		}
	}
	return p.AppRef.Validate()
}

func (d Deps) deployClean(ctx context.Context, _ agent.Actor, p DeployCleanParams) (any, error) {
	if err := d.requireSiteUser(p.Username); err != nil {
		return nil, err
	}
	resp, err := d.siteFile(ctx, p.site(), fileops.Request{Op: "list", Path: releasesDir})
	if err != nil {
		return map[string]int{"deleted": 0}, nil // never deployed
	}
	n := 0
	for _, e := range resp.Entries {
		dir := releasesDir + "/" + e.Name
		if !releaseRe.MatchString(e.Name) || slices.ContainsFunc(p.Keep, func(k string) bool { return k == dir || strings.HasPrefix(k, dir+"/") }) {
			continue
		}
		if _, err := d.siteFile(ctx, p.site(), fileops.Request{Op: "delete", Path: dir}); err != nil {
			return nil, err
		}
		n++
	}
	return map[string]int{"deleted": n}, nil
}
