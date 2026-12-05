package ktrlr

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/hay-kot/svx/internal/app"
)

// newIntegrationClient talks to the real ktrlr core. It needs the caller's
// own ktrlr session: ktrlr makes a new space for a ktrlr.space id it does
// not know, so a made-up session would leave one behind. The test's
// terminals show briefly as tabs in that session, which is why it is opt-in.
func newIntegrationClient(t *testing.T) (*Client, string) {
	t.Helper()
	if os.Getenv("SVX_KTRLR_INTEGRATION") != "1" {
		t.Skip("set SVX_KTRLR_INTEGRATION=1 inside a ktrlr session to run")
	}
	c := FromEnv()
	session, inside, err := c.CurrentSession(t.Context())
	if err != nil || !inside {
		t.Skip("not inside a ktrlr session")
	}
	return c, session
}

func randomStack(t *testing.T) string {
	t.Helper()
	buf := make([]byte, 4)
	_, _ = rand.Read(buf)
	return "svxtest--" + hex.EncodeToString(buf)
}

func waitForWindow(t *testing.T, c *Client, session, stack string, cond func(app.Window) bool) app.Window {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		ws, err := c.Windows(t.Context(), session, stack)
		if err != nil {
			t.Fatalf("Windows: %v", err)
		}
		if len(ws) == 1 && cond(ws[0]) {
			return ws[0]
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal("timed out waiting for the window")
	return app.Window{}
}

func TestIntegrationLifecycle(t *testing.T) {
	c, session := newIntegrationClient(t)
	stack := randomStack(t)

	id, err := c.StartWindow(t.Context(), app.WindowSpec{
		Session: session,
		Stack:   stack,
		Service: "echo",
		Dir:     t.TempDir(),
		Command: []string{"sh", "-c", `echo "hello $SVX_TEST"; sleep 30`},
		Env:     map[string]string{"SVX_TEST": "there"},
	})
	if err != nil {
		t.Fatalf("StartWindow: %v", err)
	}
	t.Cleanup(func() { _ = c.KillWindow(context.Background(), id) })

	live := waitForWindow(t, c, session, stack, func(w app.Window) bool { return !w.Dead && w.PanePID > 0 })
	if live.ID != id || live.Name != "echo" {
		t.Fatalf("window = %+v, want id %s", live, id)
	}

	deadline := time.Now().Add(5 * time.Second)
	for {
		out, err := c.Capture(t.Context(), id, 0)
		if err != nil {
			t.Fatalf("Capture: %v", err)
		}
		if strings.Contains(out, "hello there") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("output = %q", out)
		}
		time.Sleep(100 * time.Millisecond)
	}

	if err := c.KillWindow(t.Context(), id); err != nil {
		t.Fatalf("KillWindow: %v", err)
	}
	ws, err := c.Windows(t.Context(), session, stack)
	if err != nil || len(ws) != 0 {
		t.Fatalf("after kill Windows = %+v, %v", ws, err)
	}
	if err := c.KillWindow(t.Context(), id); err != nil {
		t.Fatalf("second KillWindow: %v", err)
	}
}

func TestIntegrationExitCodeStays(t *testing.T) {
	c, session := newIntegrationClient(t)
	stack := randomStack(t)

	id, err := c.StartWindow(t.Context(), app.WindowSpec{
		Session: session,
		Stack:   stack,
		Service: "fail",
		Command: []string{"sh", "-c", "echo boom; exit 3"},
	})
	if err != nil {
		t.Fatalf("StartWindow: %v", err)
	}
	t.Cleanup(func() { _ = c.KillWindow(context.Background(), id) })

	dead := waitForWindow(t, c, session, stack, func(w app.Window) bool { return w.Dead })
	if dead.ExitCode != 3 {
		t.Fatalf("exit code = %d", dead.ExitCode)
	}
	out, err := c.Capture(t.Context(), id, 5)
	if err != nil || !strings.Contains(out, "boom") {
		t.Fatalf("Capture after exit = %q, %v", out, err)
	}
}
