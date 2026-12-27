package selfupdate

import (
	"bytes"
	"embed"
	"fmt"
	"text/template"
)

// The systemd units of this version. deploy/install.sh writes the same ones
// on a fresh install; a test keeps the two identical.
//
//go:embed units/*.tmpl
var unitsFS embed.FS

var unitTemplates = template.Must(template.ParseFS(unitsFS, "units/*.tmpl"))

// marker is the first words of every unit Layte wrote. A unit without it was
// made by someone else and is never replaced.
const marker = "# Managed by Layte Panel"

// unitNames are the two services, in the order they are restarted.
var unitNames = []string{"layte-agent.service", "layte.service"}

// renderUnit returns the unit's content for a binary and config directory.
func renderUnit(name, bin, etc string) ([]byte, error) {
	var b bytes.Buffer
	if err := unitTemplates.ExecuteTemplate(&b, name+".tmpl", map[string]string{"Bin": bin, "Etc": etc}); err != nil {
		return nil, fmt.Errorf("render %s: %w", name, err)
	}
	return b.Bytes(), nil
}
