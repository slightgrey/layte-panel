package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
)

// runAppRun starts a site's Node.js app (or its build): it opens the log
// file and then becomes the program (exec), so systemd watches the app
// itself. systemd runs it as the site's user, in the app's sandbox:
//
//	layte app-run <log file> <program> [args…]
//
// It grants nothing: it runs what the user could run anyway.
func runAppRun(args []string) error {
	if len(args) < 2 || !filepath.IsAbs(args[0]) || !filepath.IsAbs(args[1]) {
		return errors.New("usage: layte app-run <log file> <program> [args…]")
	}
	if runtime.GOOS == "linux" && os.Geteuid() == 0 {
		return errors.New("app-run must not run as root")
	}
	if err := os.MkdirAll(filepath.Dir(args[0]), 0o750); err != nil {
		return err
	}
	log, err := os.OpenFile(args[0], os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o640)
	if err != nil {
		return err
	}
	if err := execLogged(log, args[1], args[1:]); err != nil {
		return fmt.Errorf("start %s: %w", args[1], err)
	}
	return nil
}
