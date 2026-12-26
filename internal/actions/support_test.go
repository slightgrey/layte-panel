package actions

import (
	"testing"

	"github.com/slightgrey/layte-panel/internal/agent"
	"github.com/slightgrey/layte-panel/internal/system"
)

func TestMySQLSupport(t *testing.T) {
	const (
		ubuntuMySQL = "mysql  Ver 8.0.46-0ubuntu0.24.04.6 for Linux on x86_64 ((Ubuntu))"
		noble       = "ID=ubuntu\nVERSION_ID=\"24.04\"\n"
	)
	tests := []struct {
		name, mysql, osRelease string
		noCSV                  bool
		want                   string
	}{
		{name: "Ubuntu package", mysql: ubuntuMySQL, osRelease: noble, want: "2029-05-31"},
		{name: "Ubuntu package, first build of a release", mysql: "mysql  Ver 8.0.36-2ubuntu3 for Linux on x86_64 ((Ubuntu))", osRelease: noble, want: "2029-05-31"},
		{name: "Oracle's package", mysql: "mysql  Ver 8.4.9 for Linux on x86_64 (MySQL Community Server - GPL)", osRelease: noble},
		{name: "MariaDB", mysql: "mysql  Ver 15.1 Distrib 10.11.14-MariaDB, for debian-linux-gnu (x86_64)", osRelease: noble},
		{name: "not Ubuntu", mysql: ubuntuMySQL, osRelease: "ID=debian\nVERSION_ID=\"13\"\n"},
		{name: "unknown release", mysql: ubuntuMySQL, osRelease: "ID=ubuntu\nVERSION_ID=\"99.04\"\n"},
		{name: "no release data", mysql: ubuntuMySQL, osRelease: noble, noCSV: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := devDeps(t)
			d.Runner = &system.FakeRunner{Handle: func(c system.Cmd) (system.Result, error) {
				if c.Bin == mysqlBin {
					return system.Result{Stdout: []byte(tt.mysql)}, nil
				}
				return system.Result{}, system.ErrNotFound
			}}
			if err := d.FS.WriteFileAtomic("/etc/os-release", []byte(tt.osRelease), 0o644); err != nil {
				t.Fatal(err)
			}
			if tt.noCSV {
				if err := d.FS.Remove(ubuntuReleases); err != nil {
					t.Fatal(err)
				}
			}
			out, err := d.versions(ctx, agent.Actor{}, agent.NoParams{})
			if err != nil {
				t.Fatal(err)
			}
			got := ""
			for _, v := range out.([]Version) {
				if v.Support != nil {
					got = v.Support.Until
				}
			}
			if got != tt.want {
				t.Errorf("support until %q, want %q", got, tt.want)
			}
		})
	}
}

func TestUbuntuEOL(t *testing.T) {
	const header = "version,codename,series,created,release,eol,eol-server\n"
	tests := []struct{ name, data, version, want string }{
		{"LTS", header + "24.04 LTS,N,noble,2023-10-12,2024-04-25,2029-05-31,2029-05-31\n", "24.04", "2029-05-31"},
		{"short row", header + "25.10,Q,questing,2025-04-17,2025-10-09,2026-07-09\n", "25.10", "2026-07-09"},
		{"no date yet", header + "27.04,X,x,2026-10-15\n", "27.04", ""},
		{"bad date", header + "24.04 LTS,N,noble,2023-10-12,2024-04-25,soon\n", "24.04", ""},
		{"no eol column", "version,codename\n24.04 LTS,N\n", "24.04", ""},
		{"empty", "", "24.04", ""},
	}
	for _, tt := range tests {
		if got := ubuntuEOL(tt.data, tt.version); got != tt.want {
			t.Errorf("%s: %q, want %q", tt.name, got, tt.want)
		}
	}
}
