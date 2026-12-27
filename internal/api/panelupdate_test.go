package api

import (
	"context"
	"testing"

	"github.com/slightgrey/layte-panel/internal/jobs"
)

func TestPanelUpdate(t *testing.T) {
	env, c, _ := siteEnv(t)
	const p = "/api/v1/settings/panel-update"

	st, body := c.do("GET", p, nil)
	if st != 200 || body["current"] != "1.0.0" || body["latest"] != nil || body["available"] != false {
		t.Fatalf("status: %d %v", st, body)
	}
	if st, body = c.do("POST", p+"/check", nil); st != 200 || body["available"] != true || body["latest"].(map[string]any)["version"] != "1.1.0" {
		t.Fatalf("check: %d %v", st, body)
	}
	if st, _ = c.do("POST", p, map[string]string{"version": "../../x"}); st != 400 {
		t.Errorf("bad version: %d", st)
	}
	if st, body = c.do("POST", p, map[string]string{"version": "1.0.5"}); st != 409 {
		t.Errorf("a version that isn't the latest: %d %v", st, body)
	}

	// Not while a job runs: the restart would cut it off.
	release := make(chan struct{})
	id, err := env.jobs.Start("test", 0, 1, func(context.Context, *jobs.Job) error { <-release; return nil })
	if err != nil {
		t.Fatal(err)
	}
	if st, _ = c.do("POST", p, map[string]string{"version": "1.1.0"}); st != 409 {
		t.Errorf("with a running job: %d", st)
	}
	close(release)
	waitJob(t, c, id)
	env.jobs.Wait()

	if st, body = c.do("POST", p, map[string]string{"version": "1.1.0"}); st != 202 || body["last"].(map[string]any)["to"] != "1.1.0" {
		t.Fatalf("update: %d %v", st, body)
	}
	// The update is in the audit log; checking and polling aren't.
	var updates, others int
	if err := env.st.DB.QueryRow(`SELECT COALESCE(SUM(action = 'panel.update'), 0), COALESCE(SUM(action IN ('panel.update_status', 'panel.update_check')), 0) FROM audit_log`).Scan(&updates, &others); err != nil {
		t.Fatal(err)
	}
	if updates == 0 || others != 0 {
		t.Errorf("audit rows: %d updates, %d others", updates, others)
	}
}
