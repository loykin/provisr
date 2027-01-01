package server

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/loykin/provisr/core"
)

// A program file is found by name, so a process and a cronjob of the same name
// must not replace or delete each other's file.
func TestProcessAndCronJobDoNotShareAName(t *testing.T) {
	cron := core.CronJob{Name: "tick", Schedule: "@every 1h", JobTemplate: core.JobSpec{Name: "tick", Command: "echo x"}}
	process := core.Spec{Name: "tick", Command: "echo x"}
	kindOf := func(dir string) string {
		data, _ := os.ReadFile(filepath.Join(dir, "tick.json"))
		for _, kind := range []string{"cronjob", "process"} {
			if strings.Contains(string(data), `"type": "`+kind+`"`) {
				return kind
			}
		}
		return "no file"
	}
	post := func(t *testing.T, h http.Handler, path string, body any, want int) {
		t.Helper()
		if rec := doReq(t, h, http.MethodPost, path, body); rec.Code != want {
			t.Errorf("POST %s = %d %s, want %d", path, rec.Code, rec.Body, want)
		}
	}

	t.Run("cronjob first", func(t *testing.T) {
		dir := t.TempDir()
		r, m := setupCronRouter(t, dir)
		t.Cleanup(func() { _ = r.cronScheduler.Stop(); _ = m.Shutdown() })
		h := r.Handler()
		post(t, h, "/cronjobs", cron, http.StatusOK)
		post(t, h, "/register", process, http.StatusConflict)
		instances := process
		instances.Name, instances.Instances = "tick", 2
		post(t, h, "/register", instances, http.StatusConflict)
		_ = doReq(t, h, http.MethodPost, "/unregister?base=tick", nil)
		if got := kindOf(dir); got != "cronjob" {
			t.Errorf("the file of the cronjob is now: %s", got)
		}
	})
	t.Run("process first", func(t *testing.T) {
		dir := t.TempDir()
		r, m := setupCronRouter(t, dir)
		t.Cleanup(func() { _ = r.cronScheduler.Stop(); _ = m.Shutdown() })
		h := r.Handler()
		post(t, h, "/register", process, http.StatusOK)
		post(t, h, "/cronjobs", cron, http.StatusConflict)
		_ = doReq(t, h, http.MethodDelete, "/cronjobs/tick", nil)
		if got := kindOf(dir); got != "process" {
			t.Errorf("the file of the process is now: %s", got)
		}
	})
	// Both may come from files with other names. Then the file decides.
	t.Run("both loaded", func(t *testing.T) {
		dir := t.TempDir()
		r, m := setupCronRouter(t, dir)
		t.Cleanup(func() { _ = r.cronScheduler.Stop(); _ = m.Shutdown() })
		h := r.Handler()
		if err := m.Recover(process); err != nil {
			t.Fatal(err)
		}
		if err := r.cronScheduler.Add(cron); err != nil {
			t.Fatal(err)
		}
		if err := r.persistCronJobFile(cron); err != nil {
			t.Fatal(err)
		}
		post(t, h, "/update", process, http.StatusConflict)
		post(t, h, "/unregister?name=tick", nil, http.StatusOK)
		if got := kindOf(dir); got != "cronjob" {
			t.Errorf("the file of the cronjob is now: %s", got)
		}
	})
}
