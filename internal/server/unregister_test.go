package server

import (
	"net/http"
	"os"
	"slices"
	"testing"

	"github.com/loykin/provisr/core"
)

// unregisterRouter has the processes web (two instances) and api with program
// files, as if registered through the API, and cfg from the main config file.
func unregisterRouter(t *testing.T) (r *Router, state func() []string) {
	t.Helper()
	dir := t.TempDir()
	r, mgr := setupCronRouter(t, dir)
	t.Cleanup(func() { _ = mgr.Shutdown() })
	for _, spec := range []core.Spec{
		{Name: "web", Command: "sleep 30", Instances: 2},
		{Name: "api", Command: "sleep 30"},
	} {
		if rec := doReq(t, r.Handler(), http.MethodPost, "/register", spec); rec.Code != http.StatusOK {
			t.Fatalf("register %s: %d %s", spec.Name, rec.Code, rec.Body.String())
		}
	}
	if err := mgr.Recover(core.Spec{Name: "cfg", Command: "sleep 30", InlineConfig: true}); err != nil {
		t.Fatal(err)
	}
	return r, func() []string {
		var all []string
		statuses, _ := mgr.StatusAll("*")
		for _, s := range statuses {
			all = append(all, s.Name)
		}
		files, _ := os.ReadDir(dir)
		for _, f := range files {
			all = append(all, f.Name())
		}
		return all
	}
}

// One configured process among the matches refuses the whole request.
func TestUnregisterWildcardIsAllOrNothing(t *testing.T) {
	r, state := unregisterRouter(t)
	before := state()
	if rec := doReq(t, r.Handler(), http.MethodPost, "/unregister?wildcard=*", nil); rec.Code != http.StatusConflict {
		t.Fatalf("expected 409, got %d: %s", rec.Code, rec.Body.String())
	}
	if after := state(); !slices.Equal(before, after) {
		t.Errorf("before %v, after %v", before, after)
	}
}

// Whatever the request uses to name it, a process goes with all its instances
// and its program file; otherwise it would be back after a restart.
func TestUnregisterRemovesProgramFiles(t *testing.T) {
	for query, want := range map[string][]string{
		"name=web-1":     {"api", "cfg", "api.json"},
		"base=web":       {"api", "cfg", "api.json"},
		"wildcard=web*":  {"api", "cfg", "api.json"},
		"wildcard=*eb-2": {"api", "cfg", "api.json"},
		"wildcard=none*": {"api", "cfg", "web-1", "web-2", "api.json", "web.json"},
	} {
		t.Run(query, func(t *testing.T) {
			r, state := unregisterRouter(t)
			if rec := doReq(t, r.Handler(), http.MethodPost, "/unregister?"+query, nil); rec.Code != http.StatusOK {
				t.Fatalf("%d %s", rec.Code, rec.Body.String())
			}
			if got := state(); !slices.Equal(got, want) {
				t.Errorf("left: %v, want %v", got, want)
			}
		})
	}
}
