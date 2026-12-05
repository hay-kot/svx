package ktrlr

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeHC writes an hc stand-in that records its arguments, stdin and
// HC_SESSION in dir, then prints out.
func fakeHC(t *testing.T, out string) (bin, dir string) {
	t.Helper()
	dir = t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "out"), []byte(out), 0o600); err != nil {
		t.Fatal(err)
	}
	script := `#!/bin/sh
d=$(dirname "$0")
echo "$*" > "$d/args"
echo "$HC_SESSION" > "$d/session"
cat > "$d/stdin"
cat "$d/out"
`
	bin = filepath.Join(dir, "hc")
	if err := os.WriteFile(bin, []byte(script), 0o700); err != nil { //nolint:gosec // the test's own script
		t.Fatal(err)
	}
	return bin, dir
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path) //nolint:gosec // a file the test wrote
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(data))
}

func TestExecCallSendsHelloThenTheRequest(t *testing.T) {
	t.Setenv("HC_SESSION", "")
	t.Setenv("KTRLR_HC_SESSION", "")
	bin, dir := fakeHC(t, `{"id":1,"jsonrpc":"2.0","result":{}}
{"id":2,"jsonrpc":"2.0","result":{"address":"t5","pid":7}}
`)

	var term terminal
	if err := (Exec{Bin: bin}).Call(t.Context(), "terminal.get", terminalParams{Terminal: "t5"}, &term); err != nil {
		t.Fatalf("Call: %v", err)
	}
	if term.Address != "t5" || term.PID != 7 {
		t.Fatalf("result = %+v", term)
	}
	if got := readFile(t, filepath.Join(dir, "args")); got != "connect" {
		t.Errorf("args = %q", got)
	}
	if got := readFile(t, filepath.Join(dir, "session")); got != "ktrlr" {
		t.Errorf("HC_SESSION = %q, want ktrlr", got)
	}
	want := `{"jsonrpc":"2.0","id":1,"method":"hello","params":{"generation":1}}
{"jsonrpc":"2.0","id":2,"method":"terminal.get","params":{"terminal":"t5"}}`
	if got := readFile(t, filepath.Join(dir, "stdin")); got != want {
		t.Errorf("stdin =\n%s\nwant\n%s", got, want)
	}
}

func TestExecCallReportsAMissingBinary(t *testing.T) {
	err := (Exec{Bin: filepath.Join(t.TempDir(), "no-hc")}).Call(t.Context(), "terminal.list", nil, nil)
	if err == nil || !strings.Contains(err.Error(), "hc is not installed") {
		t.Fatalf("err = %v", err)
	}
}

func TestExecCallReportsStderrOnFailure(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "hc")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\necho 'no core running' >&2\nexit 2\n"), 0o700); err != nil { //nolint:gosec // the test's own script
		t.Fatal(err)
	}
	err := (Exec{Bin: bin}).Call(t.Context(), "terminal.list", nil, nil)
	if err == nil || !strings.Contains(err.Error(), "hc connect: no core running") {
		t.Fatalf("err = %v", err)
	}
}
