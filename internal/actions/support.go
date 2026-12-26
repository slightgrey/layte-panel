package actions

import (
	"encoding/csv"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Support says who still ships security updates for a package, and until when.
// Distributions backport fixes without changing the upstream version number,
// so "8.0.46" alone can look abandoned when it isn't.
type Support struct {
	By    string `json:"by"`    // "Ubuntu"
	Until string `json:"until"` // last day of standard support, "2029-05-31"
}

// ubuntuReleases comes with Ubuntu's distro-info-data package, which gets
// updates itself, so no dates are hard-coded here.
const ubuntuReleases = "/usr/share/distro-info/ubuntu.csv"

// reUbuntuMySQL matches Ubuntu's own MySQL package. Oracle's packages have no
// "-0ubuntu…" suffix and don't get Ubuntu's updates.
var reUbuntuMySQL = regexp.MustCompile(`Ver [0-9.]+-[0-9]+ubuntu`)

// ubuntuSupport returns this Ubuntu release's standard support, or nil if the
// host isn't Ubuntu or the date is unknown (then the panel shows no note).
// It only holds for packages in Ubuntu's "main" section, like MySQL.
func (d Deps) ubuntuSupport() *Support {
	b, err := d.FS.ReadFile("/etc/os-release")
	if err != nil {
		return nil
	}
	osr := parseKeyValues(string(b))
	if osr["ID"] != "ubuntu" {
		return nil
	}
	if b, err = d.FS.ReadFile(ubuntuReleases); err != nil {
		return nil
	}
	until := ubuntuEOL(string(b), osr["VERSION_ID"])
	if until == "" {
		return nil
	}
	return &Support{By: "Ubuntu", Until: until}
}

// ubuntuEOL finds the end of standard support of a release ("24.04") in
// ubuntu.csv, or "" if it isn't there.
func ubuntuEOL(data, versionID string) string {
	r := csv.NewReader(strings.NewReader(data))
	r.FieldsPerRecord = -1 // non-LTS rows leave out the last columns
	rows, err := r.ReadAll()
	if err != nil || len(rows) == 0 || versionID == "" {
		return ""
	}
	version, eol := slices.Index(rows[0], "version"), slices.Index(rows[0], "eol")
	if version < 0 || eol < 0 {
		return ""
	}
	for _, row := range rows[1:] {
		if len(row) <= max(version, eol) || strings.TrimSuffix(row[version], " LTS") != versionID {
			continue
		}
		if _, err := time.Parse(time.DateOnly, row[eol]); err != nil {
			return ""
		}
		return row[eol]
	}
	return ""
}
