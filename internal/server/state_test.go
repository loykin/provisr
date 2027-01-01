package server

import (
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/loykin/provisr/core"
	"github.com/loykin/provisr/pkg/api"
)

func groupState(t *testing.T, h http.Handler) string {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/groups", nil))
	var groups []api.GroupInfo
	if err := json.Unmarshal(rec.Body.Bytes(), &groups); err != nil || len(groups) != 1 {
		t.Fatalf("groups = %s, %v", rec.Body, err)
	}
	return groups[0].State
}

// A group whose process waits for its restart has to offer Stop.
func TestGroupWithRestartingProcessIsNotStopped(t *testing.T) {
	m := core.New()
	t.Cleanup(func() { _ = m.Shutdown() })
	spec := core.Spec{Name: "crash", Command: "exit 3", AutoRestart: true, RestartInterval: time.Minute}
	m.SetInstanceGroups([]core.ManagerInstanceGroup{{Name: "g", Members: []core.Spec{spec}}})
	h := NewRouter(m, "").Handler()
	if got := groupState(t, h); got != "stopped" {
		t.Errorf("state = %q before registration", got)
	}
	_ = m.Register(spec)
	var st core.Status
	for end := time.Now().Add(10 * time.Second); st.State != "restarting" && time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		st, _ = m.Status("crash")
	}
	if got := groupState(t, h); st.State != "restarting" || got != "degraded" {
		t.Errorf("process %q, group %q", st.State, got)
	}
	if err := m.Stop("crash", time.Second); err != nil {
		t.Fatal(err)
	}
	if got := groupState(t, h); got != "stopped" {
		t.Errorf("state = %q after Stop", got)
	}
}

func TestNoDeadlineOutlastsWriteTimeout(t *testing.T) {
	g := gin.New()
	slow := func(c *gin.Context) { time.Sleep(300 * time.Millisecond); c.String(http.StatusOK, "done") }
	g.GET("/slow", noDeadline, slow)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: g, WriteTimeout: 100 * time.Millisecond, ReadHeaderTimeout: time.Second}
	go func() { _ = server.Serve(l) }()
	t.Cleanup(func() { _ = server.Close() })
	resp, err := http.Get("http://" + l.Addr().String() + "/slow")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if body, err := io.ReadAll(resp.Body); err != nil || string(body) != "done" {
		t.Errorf("got %q, %v", body, err)
	}
}
