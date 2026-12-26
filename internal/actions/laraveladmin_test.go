package actions

import (
	"strings"
	"testing"

	"github.com/slightgrey/layte-panel/internal/agent"
	"github.com/slightgrey/layte-panel/internal/system"
)

func TestLaravelAdminUser(t *testing.T) {
	s := newLaravelTest(t)
	fr := s.d.Runner.(*system.FakeRunner)
	pw := strings.Repeat("Aa1", 10)
	p := LaravelAdminUserParams{LaravelRef: LaravelRef{AppRef: s.p.AppRef, PHPVersion: "8.3"}, Name: "Ann O'Neil", Email: "ann@example.com", Password: pw}
	create := func() (AdminUser, error) {
		out, err := s.d.laravelAdminUser(ctx, agent.Actor{}, p)
		u, _ := out.(AdminUser)
		return u, err
	}
	has := func() bool {
		out, err := s.d.laravelAdmin(ctx, agent.Actor{}, p.LaravelRef)
		if err != nil {
			t.Fatal(err)
		}
		return out.(LaravelAdmin).Filament
	}

	// Without Filament, the project isn't started at all.
	before := len(fr.CallList())
	if u, err := create(); err != nil || u.Problem != "no_filament" || has() {
		t.Errorf("no Filament: %+v, %v", u, err)
	}
	if n := len(fr.CallList()); n != before {
		t.Errorf("%d commands ran", n-before)
	}
	deployFiles(t, s.d, ".", map[string]string{filamentDir + "/composer.json": "{}"})
	if !has() {
		t.Error("Filament not found")
	}

	var last system.Cmd
	var answer string
	var fail error
	orig := fr.Handle
	fr.Handle = func(c system.Cmd) (system.Result, error) {
		if c.Bin != "/usr/bin/php8.3" {
			return orig(c)
		}
		last = c
		return system.Result{Stdout: []byte(answer)}, fail
	}
	for name, c := range map[string]struct {
		answer string
		want   AdminUser
	}{
		"created": {"debug output\n\n" + adminMark + `{"allowed":true,"url":"https:\/\/app.test\/admin\/login","model_file":"app\/Models\/User.php"}` + "\nafter\n",
			AdminUser{Allowed: true, URL: "https://app.test/admin/login", ModelFile: "app/Models/User.php"}},
		"a script as the address": {"\n" + adminMark + `{"allowed":true,"url":"javascript:alert(1)"}` + "\n", AdminUser{Allowed: true}},
		"no address":              {"\n" + adminMark + `{"allowed":false,"url":null}` + "\n", AdminUser{}},
		"secrets in an error": {"\n" + adminMark + `{"problem":"failed","message":"no access with hunter2hunter2 for ` + pw + `"}` + "\n",
			AdminUser{Problem: "failed", Message: "no access with *** for ***"}},
	} {
		answer = c.answer
		if u, err := create(); err != nil || u != c.want {
			t.Errorf("%s: %+v, %v", name, u, err)
		}
	}

	// The password and what the user typed never go into the command line, and
	// it runs as the site's user.
	for _, typed := range []string{pw, p.Email, "Neil"} {
		if strings.Contains(strings.Join(last.Args, " "), typed) {
			t.Errorf("%q is in the command", typed)
		}
		if !strings.Contains(string(last.Stdin), typed) {
			t.Errorf("%q isn't on stdin: %s", typed, last.Stdin)
		}
	}
	if last.As == nil || last.As.UID == 0 || last.Dir != "/home/apptest/app.test" {
		t.Errorf("ran as %+v in %s", last.As, last.Dir)
	}

	answer = "Whoops: " + pw
	if _, err := create(); err == nil || strings.Contains(err.Error(), pw) {
		t.Errorf("no answer: %v", err)
	}
	fail = &system.ExitError{Bin: "/usr/bin/php8.3", ExitCode: 255}
	if u, err := create(); err != nil || u.Problem != "failed" || u.Message != "Whoops: ***" {
		t.Errorf("crash: %+v, %v", u, err)
	}
}

func TestLaravelAdminUserValidate(t *testing.T) {
	ok := LaravelAdminUserParams{LaravelRef: LaravelRef{AppRef: AppRef{Domain: "app.test", Username: "apptest"}, PHPVersion: "8.3"},
		Name: "Ann", Email: "ann@example.com", Password: strings.Repeat("a", 32)}
	if err := ok.Validate(); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*LaravelAdminUserParams){
		"domain":   func(p *LaravelAdminUserParams) { p.Domain = "../etc" },
		"user":     func(p *LaravelAdminUserParams) { p.Username = "root;" },
		"PHP":      func(p *LaravelAdminUserParams) { p.PHPVersion = "8" },
		"name":     func(p *LaravelAdminUserParams) { p.Name = "" },
		"newline":  func(p *LaravelAdminUserParams) { p.Name = "a\nb" },
		"email":    func(p *LaravelAdminUserParams) { p.Email = "ann" },
		"password": func(p *LaravelAdminUserParams) { p.Password = "short" },
	} {
		p := ok
		change(&p)
		if p.Validate() == nil {
			t.Errorf("bad %s accepted", name)
		}
	}
}
