package commands

import (
	"context"
	"errors"
	"testing"

	"github.com/hay-kot/svx/internal/adapters/muxroute"
)

type fakeBackends struct {
	active   muxroute.Backend
	session  string
	versions map[muxroute.Backend]string
}

func (f fakeBackends) Active(context.Context) (muxroute.Backend, error) { return f.active, nil }

func (f fakeBackends) CurrentSession(context.Context) (string, bool, error) {
	return f.session, f.session != "", nil
}

func (f fakeBackends) VersionOf(_ context.Context, b muxroute.Backend) (string, error) {
	if v, ok := f.versions[b]; ok {
		return v, nil
	}
	return "", errors.New("not found")
}

func (f fakeBackends) Preference() muxroute.Backend { return muxroute.Auto }

func TestBackendChecks(t *testing.T) {
	both := map[muxroute.Backend]string{muxroute.Tmux: "tmux 3.4", muxroute.Ktrlr: "hc 0.1.23"}
	tests := []struct {
		name      string
		backends  fakeBackends
		tmux, hc  checkStatus
		backend   string
		backendIs checkStatus
	}{
		{
			name:     "tmux with both installed",
			backends: fakeBackends{active: muxroute.Tmux, session: "work", versions: both},
			tmux:     checkPass, hc: checkPass, backend: "tmux, session work", backendIs: checkInfo,
		},
		{
			name:     "ktrlr without tmux",
			backends: fakeBackends{active: muxroute.Ktrlr, session: "ktrlr:s-1", versions: map[muxroute.Backend]string{muxroute.Ktrlr: "hc 0.1.23"}},
			tmux:     checkWarn, hc: checkPass, backend: "ktrlr, session ktrlr:s-1", backendIs: checkInfo,
		},
		{
			name:     "ktrlr without hc",
			backends: fakeBackends{active: muxroute.Ktrlr, session: "ktrlr:s-1", versions: map[muxroute.Backend]string{muxroute.Tmux: "tmux 3.4"}},
			tmux:     checkPass, hc: checkFail, backend: "ktrlr, session ktrlr:s-1", backendIs: checkInfo,
		},
		{
			name:     "tmux without hc",
			backends: fakeBackends{active: muxroute.Tmux, session: "work", versions: map[muxroute.Backend]string{muxroute.Tmux: "tmux 3.4"}},
			tmux:     checkPass, hc: checkInfo, backend: "tmux, session work", backendIs: checkInfo,
		},
		{
			name:     "outside without tmux",
			backends: fakeBackends{versions: map[muxroute.Backend]string{}},
			tmux:     checkFail, hc: checkInfo, backendIs: checkInfo,
		},
		{
			name:     "old tmux in ktrlr",
			backends: fakeBackends{active: muxroute.Ktrlr, session: "ktrlr:s-1", versions: map[muxroute.Backend]string{muxroute.Tmux: "tmux 3.1", muxroute.Ktrlr: "hc 0.1.23"}},
			tmux:     checkWarn, hc: checkPass, backend: "ktrlr, session ktrlr:s-1", backendIs: checkInfo,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := map[string]check{}
			backendChecks(t.Context(), tt.backends, func(s checkStatus, name, detail string) {
				got[name] = check{Status: s, Name: name, Detail: detail}
			})
			if got["tmux"].Status != tt.tmux {
				t.Errorf("tmux = %+v, want status %d", got["tmux"], tt.tmux)
			}
			if got["hc"].Status != tt.hc {
				t.Errorf("hc = %+v, want status %d", got["hc"], tt.hc)
			}
			if b := got["backend"]; b.Status != tt.backendIs || (tt.backend != "" && b.Detail != tt.backend) {
				t.Errorf("backend = %+v, want %q", b, tt.backend)
			}
		})
	}
}
