// Package muxroute picks the backend that runs a stack's windows: tmux or a
// ktrlr session. A stack records the session it started in, and ktrlr
// sessions and window ids carry the ktrlr prefix, so each call goes to the
// backend that owns its session or id. The preference only decides where a
// new stack starts.
package muxroute

import (
	"context"
	"fmt"

	"github.com/hay-kot/svx/internal/adapters/ktrlr"
	"github.com/hay-kot/svx/internal/app"
)

// Backend names a multiplexer svx can run windows in.
type Backend string

const (
	// Auto prefers tmux when svx runs in a tmux pane, else a ktrlr session.
	Auto  Backend = "auto"
	Tmux  Backend = "tmux"
	Ktrlr Backend = "ktrlr"
)

// ParseBackend reads a backend name. Empty means Auto.
func ParseBackend(s string) (Backend, error) {
	switch b := Backend(s); b {
	case "":
		return Auto, nil
	case Auto, Tmux, Ktrlr:
		return b, nil
	}
	return "", fmt.Errorf("unknown backend %q, want auto, tmux or ktrlr", s)
}

// Router sends each call to tmux or ktrlr.
type Router struct {
	Tmux   app.Multiplexer
	Ktrlr  app.Multiplexer
	Prefer Backend
}

var _ app.Multiplexer = (*Router)(nil)

func (r *Router) by(sessionOrID string) app.Multiplexer {
	if ktrlr.Owns(sessionOrID) {
		return r.Ktrlr
	}
	return r.Tmux
}

func (r *Router) of(b Backend) app.Multiplexer {
	if b == Ktrlr {
		return r.Ktrlr
	}
	return r.Tmux
}

// candidates lists the backends CurrentSession tries, in order.
func (r *Router) candidates() []Backend {
	switch r.Prefer {
	case Tmux:
		return []Backend{Tmux}
	case Ktrlr:
		return []Backend{Ktrlr}
	case Auto:
	}
	// tmux first: a tmux client running in a ktrlr tab is the closer of
	// the two, and the user chose it by starting tmux there.
	return []Backend{Tmux, Ktrlr}
}

// Preference is the backend new stacks prefer.
func (r *Router) Preference() Backend { return r.Prefer }

// Active names the backend CurrentSession picks, and "" outside all of
// them.
func (r *Router) Active(ctx context.Context) (Backend, error) {
	b, _, err := r.current(ctx)
	return b, err
}

func (r *Router) current(ctx context.Context) (Backend, string, error) {
	for _, b := range r.candidates() {
		session, inside, err := r.of(b).CurrentSession(ctx)
		if err != nil {
			return "", "", err
		}
		if inside {
			return b, session, nil
		}
	}
	return "", "", nil
}

// Version reports the active backend's version, or tmux's outside all of
// them.
func (r *Router) Version(ctx context.Context) (string, error) {
	b, err := r.Active(ctx)
	if err != nil {
		return "", err
	}
	return r.of(b).Version(ctx)
}

// VersionOf reports one backend's version.
func (r *Router) VersionOf(ctx context.Context, b Backend) (string, error) {
	return r.of(b).Version(ctx)
}

// CurrentSession returns the session of the first backend, in preference
// order, that svx runs inside.
func (r *Router) CurrentSession(ctx context.Context) (string, bool, error) {
	b, session, err := r.current(ctx)
	return session, b != "", err
}

func (r *Router) HasSession(ctx context.Context, session string) (bool, error) {
	return r.by(session).HasSession(ctx, session)
}

func (r *Router) StartWindow(ctx context.Context, spec app.WindowSpec) (string, error) {
	return r.by(spec.Session).StartWindow(ctx, spec)
}

func (r *Router) RespawnWindow(ctx context.Context, spec app.WindowSpec) error {
	return r.by(spec.Session).RespawnWindow(ctx, spec)
}

func (r *Router) Windows(ctx context.Context, session, stack string) ([]app.Window, error) {
	return r.by(session).Windows(ctx, session, stack)
}

func (r *Router) KillWindow(ctx context.Context, window string) error {
	return r.by(window).KillWindow(ctx, window)
}

func (r *Router) Capture(ctx context.Context, window string, lines int) (string, error) {
	return r.by(window).Capture(ctx, window, lines)
}

// PaneReady is only asked by the _run shim, with a tmux pane id.
func (r *Router) PaneReady(ctx context.Context, pane string) (bool, error) {
	return r.by(pane).PaneReady(ctx, pane)
}

func (r *Router) Logs(session string) bool {
	return r.by(session).Logs(session)
}
