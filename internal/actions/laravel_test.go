package actions

import (
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/slightgrey/layte-panel/internal/agent"
	"github.com/slightgrey/layte-panel/internal/system"
)

func TestSetEnv(t *testing.T) {
	env := "APP_NAME=Laravel\nAPP_URL=http://localhost\n\nDB_CONNECTION=sqlite\n# DB_HOST=127.0.0.1\n#DB_PORT=3306\nVITE_APP_NAME=\"${APP_NAME}\"\n"
	got := setEnv(env, [][2]string{{"APP_NAME", `"a.test"`}, {"DB_HOST", "localhost"}, {"DB_PORT", "3307"}, {"NEW", "$1"}})
	want := "APP_NAME=\"a.test\"\nAPP_URL=http://localhost\n\nDB_CONNECTION=sqlite\nDB_HOST=localhost\nDB_PORT=3307\nVITE_APP_NAME=\"${APP_NAME}\"\nNEW=$1\n"
	if got != want {
		t.Errorf("setEnv:\n%s\nwant:\n%s", got, want)
	}
	// A real line wins over a commented one above it; Windows line ends stay.
	if got := setEnv("# A=1\r\nA=2\r\nB=3\r\n", [][2]string{{"A", "9"}}); got != "# A=1\r\nA=9\r\nB=3\r\n" {
		t.Errorf("%q", got)
	}
}

// roundTrip answers every request with one body, instead of the network.
type roundTrip string

func (b roundTrip) RoundTrip(*http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(string(b)))}, nil
}

func TestPinnedDownload(t *testing.T) {
	d := devDeps(t)
	tool := pinned{name: "Tool", url: "https://example.org/t", path: "/usr/local/lib/layte/t.phar",
		sum: "2cf24dba5fb0a30e26e83b2ac5b9e29e1b161e5c1fa7425e73043362938b9824"} // "hello"
	get := func(body string) error {
		_, err := download{tool, d.FS, &http.Client{Transport: roundTrip(body)}}.Ensure(ctx)
		return err
	}
	if err := get("evil"); err == nil || !strings.Contains(err.Error(), "checksum mismatch") {
		t.Errorf("wrong file accepted: %v", err)
	}
	if ok, _ := d.FS.Exists(tool.path); ok {
		t.Error("a file with the wrong checksum was kept")
	}
	if err := get("hello"); err != nil {
		t.Fatal(err)
	}
	if err := get("evil"); err != nil { // already there: nothing is downloaded
		t.Error(err)
	}
	d.FS.WriteFileAtomic(tool.path, []byte("changed"), 0o644) // tampered with
	if err := get("evil"); err == nil {
		t.Error("a changed file was used")
	}
}

func TestLaravelCheck(t *testing.T) {
	d := devDeps(t)
	res, err := d.laravelCheck(ctx, agent.Actor{}, LaravelCheckParams{PHPVersion: "8.3"})
	if err != nil || len(res.(LaravelCheck).Missing) != 0 {
		t.Fatalf("complete PHP: %+v %v", res, err)
	}
	d.Runner = &system.FakeRunner{Handle: func(system.Cmd) (system.Result, error) {
		return system.Result{Stdout: []byte("ctype\ncurl\nfileinfo\nmbstring\nopenssl\nPDO\nsession\ntokenizer\n")}, nil
	}}
	res, err = d.laravelCheck(ctx, agent.Actor{}, LaravelCheckParams{PHPVersion: "8.3"})
	if err != nil {
		t.Fatal(err)
	}
	c := res.(LaravelCheck)
	if got := strings.Join(c.Missing, " "); got != "dom pdo_mysql xml zip" {
		t.Errorf("missing = %s", got)
	}
	if got := strings.Join(c.Packages, " "); got != "php8.3-xml php8.3-mysql php8.3-zip" {
		t.Errorf("packages = %s", got)
	}
}
