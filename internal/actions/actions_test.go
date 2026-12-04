package actions

import (
	"context"
	"net"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/slightgrey/layte-panel/internal/agent"
	"github.com/slightgrey/layte-panel/internal/system"
)

var ctx = context.Background()

func TestSystemInfo(t *testing.T) {
	out, err := devDeps(t).systemInfo(ctx, agent.Actor{}, agent.NoParams{})
	if err != nil {
		t.Fatal(err)
	}
	info := out.(SystemInfo)
	if info.Hostname != "vps-demo-01" || info.OS != "Ubuntu 24.04.1 LTS" || info.OSVersionID != "24.04" {
		t.Errorf("identity: %+v", info)
	}
	if info.CPUs != 2 || info.UptimeSeconds != 1234567 || info.Load != [3]float64{0.12, 0.08, 0.05} {
		t.Errorf("cpu/uptime/load: %+v", info)
	}
	if info.Memory.Total != 2014256*1024 || info.Memory.Used != (2014256-1203456)*1024 || info.Memory.SwapUsed != (1048572-996000)*1024 {
		t.Errorf("memory: %+v", info.Memory)
	}
	// "/" and "/var" are the same filesystem in the fixture, so only 2 disks.
	if len(info.Disks) != 2 || info.Disks[0].Path != "/" || info.Disks[1].Path != "/home" {
		t.Errorf("disks: %+v", info.Disks)
	}
	if want := []string{"203.0.113.10", "2001:db8::1"}; !slices.Equal(info.IPs, want) {
		t.Errorf("ips = %v, want %v", info.IPs, want)
	}
}

func TestPickIPs(t *testing.T) {
	addrs := func(cidrs ...string) []net.Addr {
		var out []net.Addr
		for _, c := range cidrs {
			ip, n, err := net.ParseCIDR(c)
			if err != nil {
				t.Fatal(err)
			}
			n.IP = ip
			out = append(out, n)
		}
		return out
	}
	tests := []struct {
		name  string
		addrs []net.Addr
		want  []string
	}{
		{"droplet", addrs("127.0.0.1/8", "2001:db8::1/64", "203.0.113.10/20", "10.17.0.5/16", "10.116.0.2/20", "fe80::1/64", "::1/128"),
			[]string{"203.0.113.10", "2001:db8::1"}},
		{"behind NAT", addrs("127.0.0.1/8", "172.31.5.9/20", "192.168.1.4/24", "fd00::5/64"), []string{"172.31.5.9", "192.168.1.4"}},
		{"cgnat is not public", addrs("100.64.3.2/10", "198.51.100.7/24"), []string{"198.51.100.7"}},
		{"loopback only", addrs("127.0.0.1/8", "::1/128", "fe80::1/64"), []string{}},
		{"duplicates", addrs("203.0.113.10/20", "203.0.113.10/32"), []string{"203.0.113.10"}},
		{"none", nil, []string{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := pickIPs(tt.addrs)
			if got == nil || !slices.Equal(got, tt.want) {
				t.Errorf("pickIPs = %#v, want %#v", got, tt.want)
			}
		})
	}
}

func TestServicesStatus(t *testing.T) {
	d := devDeps(t)
	out, err := d.servicesStatus(ctx, agent.Actor{}, agent.NoParams{})
	if err != nil {
		t.Fatal(err)
	}
	svcs := out.([]Service)
	byName := map[string]Service{}
	for _, s := range svcs {
		byName[s.Name] = s
	}
	if s := byName["nginx"]; !s.Installed || s.Active != "active" || s.Sub != "running" {
		t.Errorf("nginx: %+v", s)
	}
	if s := byName["mariadb"]; s.Installed {
		t.Errorf("mariadb should be not installed: %+v", s)
	}
	if s := byName["php8.2-fpm"]; s.Active != "failed" {
		t.Errorf("php8.2-fpm: %+v", s)
	}
	// The PHP units discovered from /etc/php must be passed to systemctl.
	calls := d.Runner.(*system.FakeRunner).Calls
	if len(calls) != 1 || !strings.Contains(calls[0], "php8.2-fpm.service") || !strings.Contains(calls[0], "php8.3-fpm.service") {
		t.Errorf("systemctl call: %v", calls)
	}
}

func TestParseSystemctlDedup(t *testing.T) {
	out := "Id=mariadb.service\nLoadState=loaded\n\nId=mariadb.service\nLoadState=loaded\n"
	if got := parseSystemctlShow(out); len(got) != 1 {
		t.Errorf("got %d services, want 1", len(got))
	}
}

func TestVersions(t *testing.T) {
	out, err := devDeps(t).versions(ctx, agent.Actor{}, agent.NoParams{})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]Version{}
	for _, v := range out.([]Version) {
		got[v.Name] = v
	}
	want := map[string]string{"nginx": "1.24.0", "php8.2": "8.2.24", "php8.3": "8.3.6", "mysql": "8.0.39", "certbot": "2.9.0"}
	for name, ver := range want {
		if g := got[name]; !g.Installed || g.Version != ver {
			t.Errorf("%s = %+v, want %s", name, g, ver)
		}
	}
}

func TestVersionsNotInstalled(t *testing.T) {
	d := devDeps(t)
	d.Runner = &system.FakeRunner{} // nothing installed
	out, err := d.versions(ctx, agent.Actor{}, agent.NoParams{})
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range out.([]Version) {
		if v.Installed {
			t.Errorf("%s reported installed", v.Name)
		}
	}
}

func TestParseMySQLVersion(t *testing.T) {
	tests := []struct{ in, name, ver string }{
		{"mysql  Ver 8.0.39-0ubuntu0.24.04.2 for Linux on x86_64 ((Ubuntu))", "mysql", "8.0.39"},
		{"mysql  Ver 15.1 Distrib 10.11.8-MariaDB, for debian-linux-gnu (x86_64)", "mariadb", "10.11.8"},
		{"/usr/bin/mysql from 11.4.2-MariaDB, client 15.2 for debian-linux-gnu (x86_64)", "mariadb", "11.4.2"},
	}
	for _, tt := range tests {
		n, v := parseMySQLVersion(tt.in)
		if n != tt.name || v != tt.ver {
			t.Errorf("%q → %s %s, want %s %s", tt.in, n, v, tt.name, tt.ver)
		}
	}
}

func TestUpdatesPendingCached(t *testing.T) {
	d := devDeps(t)
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	d.Now = func() time.Time { return now }
	u := &updates{deps: d}

	out, err := u.pending(ctx, agent.Actor{}, agent.NoParams{})
	if err != nil {
		t.Fatal(err)
	}
	up := out.(Updates)
	if up.Total != 5 || up.Security != 2 || up.Packages[0].Name != "libssl3t64" || up.Packages[0].From != "3.0.13-0ubuntu3.1" {
		t.Errorf("updates: %+v", up)
	}

	u.pending(ctx, agent.Actor{}, agent.NoParams{}) // cached
	now = now.Add(updatesTTL + time.Second)
	u.pending(ctx, agent.Actor{}, agent.NoParams{}) // expired → runs again
	// Each run: apt list, plus apt's plan (which updates are phased).
	if n := len(d.Runner.(*system.FakeRunner).Calls); n != 4 {
		t.Errorf("apt ran %d times, want 4", n)
	}
}

func TestRegister(t *testing.T) {
	reg := agent.NewRegistry()
	Register(reg, devDeps(t))
	for _, name := range []string{"system.info", "services.status", "versions.get", "updates.pending"} {
		a, ok := reg.Lookup(name)
		if !ok || !a.ReadOnly {
			t.Errorf("%s: registered=%v readOnly=%v", name, ok, a.ReadOnly)
		}
	}
}
