package selfupdate

import (
	"os"
	"strings"
	"testing"
)

// The installer and the updater must write the same units, or an update from
// the panel would leave a server different from a fresh install.
func TestUnitsMatchInstaller(t *testing.T) {
	b, err := os.ReadFile("../../deploy/install.sh")
	if err != nil {
		t.Fatal(err)
	}
	sh := strings.ReplaceAll(string(b), "\r\n", "\n")
	for _, name := range unitNames {
		_, rest, ok := strings.Cut(sh, "\nwrite_unit "+strings.TrimSuffix(name, ".service")+" <<EOF\n")
		if !ok {
			t.Fatalf("install.sh doesn't write %s", name)
		}
		unit, _, _ := strings.Cut(rest, "\nEOF\n")
		want := strings.NewReplacer("$MARKER", marker, "$BIN", "/usr/local/bin/layte", "$ETC", "/etc/layte").Replace(unit) + "\n"
		got, err := renderUnit(name, "/usr/local/bin/layte", "/etc/layte")
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != want {
			t.Errorf("%s differs from deploy/install.sh; change both.\n--- updater\n%s\n--- installer\n%s", name, got, want)
		}
	}
}
