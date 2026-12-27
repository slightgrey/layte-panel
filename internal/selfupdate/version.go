// Package selfupdate replaces Layte Panel with a newer release: it finds the
// latest one on GitHub, downloads and verifies it, installs it, and puts the
// previous version back if the new one doesn't come up healthy.
//
// It runs in two stages, both in one transient systemd service started by the
// agent, so restarting layte and layte-agent doesn't stop it:
//
//  1. Fetch: the installed binary downloads the release and checks it.
//  2. Apply: the new binary installs itself and its own systemd units (only
//     it knows what they should look like), and rolls back on failure.
//
// Progress and the outcome are kept in a small state file, which survives the
// restarts; the panel reads it through the agent.
package selfupdate

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// Only full releases ("0.1.49", without the tag's "v"): no pre-releases, and
// no development builds ("dev", "v0.1.49-2-gabc").
var releaseVersion = regexp.MustCompile(`^(0|[1-9][0-9]{0,5})\.(0|[1-9][0-9]{0,5})\.(0|[1-9][0-9]{0,5})$`)

// IsRelease reports whether v is a full release version like "0.1.49".
func IsRelease(v string) bool { return releaseVersion.MatchString(v) }

// CheckVersion is IsRelease as an error, for validating input.
func CheckVersion(v string) error {
	if !IsRelease(v) {
		return fmt.Errorf("invalid version %q (want X.Y.Z)", v)
	}
	return nil
}

// Newer reports whether release a is newer than release b. It is false when
// either isn't a full release.
func Newer(a, b string) bool {
	if !IsRelease(a) || !IsRelease(b) {
		return false
	}
	pa, pb := strings.Split(a, "."), strings.Split(b, ".")
	for i := range pa {
		x, _ := strconv.Atoi(pa[i]) // the pattern allows digits only
		y, _ := strconv.Atoi(pb[i])
		if x != y {
			return x > y
		}
	}
	return false
}
