package ktrlr

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"strings"
)

// Caller makes one hc JSON-RPC call and decodes its result into result,
// which may be nil.
type Caller interface {
	Call(ctx context.Context, method string, params, result any) error
}

// RPCError is an error hc returned for a call. Kind is its data.kind, such
// as not_found or live.
type RPCError struct {
	Method  string
	Code    int
	Kind    string
	Message string
	Hint    string
}

func (e *RPCError) Error() string {
	msg := fmt.Sprintf("hc %s: %s", e.Method, e.Message)
	if e.Hint != "" {
		msg += " (" + e.Hint + ")"
	}
	return msg
}

func notFound(err error) bool {
	re, ok := errors.AsType[*RPCError](err)
	return ok && re.Kind == "not_found"
}

// Exec calls hc by running `hc connect` once per call: a hello, then the
// request. svx keeps no connection open between calls, as it keeps no tmux
// process of its own.
type Exec struct {
	// Bin is the hc binary. Empty uses "hc" on PATH.
	Bin string
}

func (e Exec) bin() string {
	if e.Bin == "" {
		return "hc"
	}
	return e.Bin
}

// helloGeneration is the protocol generation svx speaks.
const helloGeneration = 1

type rpcRequest struct {
	JSONRPC string `json:"jsonrpc"`
	ID      int    `json:"id"`
	Method  string `json:"method"`
	Params  any    `json:"params"`
}

type rpcResponse struct {
	ID     *int            `json:"id"`
	Result json.RawMessage `json:"result"`
	Error  *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
		Data    struct {
			Kind string `json:"kind"`
			Hint string `json:"hint"`
		} `json:"data"`
	} `json:"error"`
}

const (
	helloID   = 1
	requestID = 2
)

// Call runs one request.
func (e Exec) Call(ctx context.Context, method string, params, result any) error {
	var in bytes.Buffer
	enc := json.NewEncoder(&in)
	if err := enc.Encode(rpcRequest{JSONRPC: "2.0", ID: helloID, Method: "hello", Params: map[string]int{"generation": helloGeneration}}); err != nil {
		return err
	}
	if err := enc.Encode(rpcRequest{JSONRPC: "2.0", ID: requestID, Method: method, Params: params}); err != nil {
		return err
	}

	cmd := exec.CommandContext(ctx, e.bin(), "connect") //nolint:gosec // the configured hc binary
	cmd.Env = coreEnv(os.Environ())
	cmd.Stdin = &in
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		if errors.Is(err, exec.ErrNotFound) || errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("hc is not installed or not on PATH: %w", err)
		}
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return fmt.Errorf("hc connect: %s", msg)
		}
		return fmt.Errorf("hc connect: %w", err)
	}
	return decodeResponse(bytes.NewReader(out), method, result)
}

// decodeResponse finds the response to the request among hc's output
// lines, which also hold the hello reply and possibly notifications.
func decodeResponse(r io.Reader, method string, result any) error {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 64*1024*1024)
	for sc.Scan() {
		var resp rpcResponse
		if err := json.Unmarshal(sc.Bytes(), &resp); err != nil {
			return fmt.Errorf("hc %s: reading response: %w", method, err)
		}
		if resp.ID == nil {
			continue
		}
		if resp.Error != nil {
			m := method
			if *resp.ID == helloID {
				m = "hello"
			}
			return &RPCError{Method: m, Code: resp.Error.Code, Kind: resp.Error.Data.Kind, Message: resp.Error.Message, Hint: resp.Error.Data.Hint}
		}
		if *resp.ID != requestID {
			continue
		}
		if result == nil {
			return nil
		}
		if err := json.Unmarshal(resp.Result, result); err != nil {
			return fmt.Errorf("hc %s: decoding result: %w", method, err)
		}
		return nil
	}
	if err := sc.Err(); err != nil {
		return fmt.Errorf("hc %s: %w", method, err)
	}
	return fmt.Errorf("hc %s: no response", method)
}

// coreEnv points hc at the ktrlr core. ktrlr runs its core under the
// session name "ktrlr" (KTRLR_HC_SESSION overrides it), and only its own
// terminals carry HC_SESSION, so a command such as `svx down` run from a
// plain terminal would otherwise reach hc's default core.
func coreEnv(environ []string) []string {
	session := "ktrlr"
	for _, kv := range environ {
		if v, ok := strings.CutPrefix(kv, "HC_SESSION="); ok && v != "" {
			return environ
		}
		if v, ok := strings.CutPrefix(kv, "KTRLR_HC_SESSION="); ok && v != "" {
			session = v
		}
	}
	return append(environ, "HC_SESSION="+session)
}
