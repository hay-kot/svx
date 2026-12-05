package muxroute

import (
	"context"
	"slices"
	"testing"

	"github.com/hay-kot/svx/internal/app"
)

const (
	tmuxVersion  = "tmux 3.4"
	ktrlrSession = "ktrlr:s-1"
)

// fakeMux records the calls it gets under its name.
type fakeMux struct {
	name    string
	log     *[]string
	session string
	version string
}

func (m *fakeMux) add(call string) { *m.log = append(*m.log, m.name+":"+call) }

func (m *fakeMux) Version(context.Context) (string, error) { return m.version, nil }
func (m *fakeMux) CurrentSession(context.Context) (string, bool, error) {
	return m.session, m.session != "", nil
}

func (m *fakeMux) HasSession(_ context.Context, s string) (bool, error) {
	m.add("has " + s)
	return true, nil
}

func (m *fakeMux) StartWindow(_ context.Context, spec app.WindowSpec) (string, error) {
	m.add("start " + spec.Session)
	return "", nil
}

func (m *fakeMux) RespawnWindow(_ context.Context, spec app.WindowSpec) error {
	m.add("respawn " + spec.Session)
	return nil
}

func (m *fakeMux) Windows(_ context.Context, s, _ string) ([]app.Window, error) {
	m.add("windows " + s)
	return nil, nil
}

func (m *fakeMux) KillWindow(_ context.Context, w string) error {
	m.add("kill " + w)
	return nil
}

func (m *fakeMux) Capture(_ context.Context, w string, _ int) (string, error) {
	m.add("capture " + w)
	return "", nil
}

func (m *fakeMux) PaneReady(_ context.Context, p string) (bool, error) {
	m.add("ready " + p)
	return true, nil
}

func (m *fakeMux) Logs(s string) bool {
	m.add("logs " + s)
	return m.name == "tmux"
}

func newRouter(prefer Backend, tmuxSession, ktrlrSession string) (*Router, *[]string) {
	var log []string
	return &Router{
		Tmux:   &fakeMux{name: "tmux", log: &log, session: tmuxSession, version: tmuxVersion},
		Ktrlr:  &fakeMux{name: "ktrlr", log: &log, session: ktrlrSession, version: "hc 0.1.23"},
		Prefer: prefer,
	}, &log
}

func TestRouterDispatchesBySessionAndID(t *testing.T) {
	r, log := newRouter(Auto, "", "")
	ctx := t.Context()
	_, _ = r.HasSession(ctx, "work")
	_, _ = r.HasSession(ctx, ktrlrSession)
	_, _ = r.StartWindow(ctx, app.WindowSpec{Session: ktrlrSession})
	_ = r.RespawnWindow(ctx, app.WindowSpec{Session: "work"})
	_, _ = r.Windows(ctx, ktrlrSession, "p--s")
	_ = r.KillWindow(ctx, "@3")
	_ = r.KillWindow(ctx, "ktrlr:t5")
	_, _ = r.Capture(ctx, "ktrlr:t5", 0)
	_, _ = r.PaneReady(ctx, "%1")
	if r.Logs(ktrlrSession) || !r.Logs("work") {
		t.Error("Logs went to the wrong backend")
	}

	want := []string{
		"tmux:has work",
		"ktrlr:has ktrlr:s-1",
		"ktrlr:start ktrlr:s-1",
		"tmux:respawn work",
		"ktrlr:windows ktrlr:s-1",
		"tmux:kill @3",
		"ktrlr:kill ktrlr:t5",
		"ktrlr:capture ktrlr:t5",
		"tmux:ready %1",
		"ktrlr:logs ktrlr:s-1",
		"tmux:logs work",
	}
	if !slices.Equal(*log, want) {
		t.Fatalf("calls = %q", *log)
	}
}

func TestRouterCurrentSession(t *testing.T) {
	tests := []struct {
		name         string
		prefer       Backend
		tmux, ktrlr  string
		want         string
		wantInside   bool
		wantActive   Backend
		wantVersions string
	}{
		{name: "auto in tmux", prefer: Auto, tmux: "work", want: "work", wantInside: true, wantActive: Tmux, wantVersions: tmuxVersion},
		{name: "auto in ktrlr", prefer: Auto, ktrlr: ktrlrSession, want: ktrlrSession, wantInside: true, wantActive: Ktrlr, wantVersions: "hc 0.1.23"},
		{name: "auto in tmux inside ktrlr", prefer: Auto, tmux: "work", ktrlr: ktrlrSession, want: "work", wantInside: true, wantActive: Tmux, wantVersions: tmuxVersion},
		{name: "auto outside", prefer: Auto, wantActive: "", wantVersions: tmuxVersion},
		{name: "ktrlr preferred", prefer: Ktrlr, tmux: "work", ktrlr: ktrlrSession, want: ktrlrSession, wantInside: true, wantActive: Ktrlr, wantVersions: "hc 0.1.23"},
		{name: "ktrlr preferred outside it", prefer: Ktrlr, tmux: "work", wantActive: "", wantVersions: tmuxVersion},
		{name: "tmux preferred outside it", prefer: Tmux, ktrlr: ktrlrSession, wantActive: "", wantVersions: tmuxVersion},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r, _ := newRouter(tt.prefer, tt.tmux, tt.ktrlr)
			session, inside, err := r.CurrentSession(t.Context())
			if err != nil || session != tt.want || inside != tt.wantInside {
				t.Fatalf("CurrentSession = %q, %v, %v", session, inside, err)
			}
			if b, _ := r.Active(t.Context()); b != tt.wantActive {
				t.Fatalf("Active = %q", b)
			}
			if v, _ := r.Version(t.Context()); v != tt.wantVersions {
				t.Fatalf("Version = %q", v)
			}
		})
	}
}

func TestParseBackend(t *testing.T) {
	for in, want := range map[string]Backend{"": Auto, "auto": Auto, "tmux": Tmux, "ktrlr": Ktrlr} {
		if got, err := ParseBackend(in); err != nil || got != want {
			t.Errorf("ParseBackend(%q) = %q, %v", in, got, err)
		}
	}
	if _, err := ParseBackend("screen"); err == nil {
		t.Error("ParseBackend accepted screen")
	}
}
