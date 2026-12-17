/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package microvm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/mikeb26/spotsh/provider/aws/lambda/microvm/internal/ports"
)

func TestProxyResumesAndTransportsBinarySSH(t *testing.T) {
	const token = "test-token"
	portProtocol := fmt.Sprintf("lambda-microvms.port.%d", ports.Bridge)
	payload := bytes.Repeat([]byte{0, 255, '\n', '\r', 128}, 18000)
	guest := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		protocols := strings.Split(r.Header.Get("Sec-WebSocket-Protocol"), ",")
		if r.URL.Path != "/ssh" || !slices.Equal(protocols, []string{"lambda-microvms", "lambda-microvms.authentication." + token, portProtocol}) {
			t.Error("incorrect authenticated WebSocket handshake")
			w.WriteHeader(http.StatusForbidden)
			return
		}
		conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{"lambda-microvms"}})
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.CloseNow()
		stream := websocket.NetConn(r.Context(), conn, websocket.MessageBinary)
		got := make([]byte, len(payload))
		if _, err := io.ReadFull(stream, got); err != nil || !bytes.Equal(got, payload) {
			t.Errorf("corrupt stdin: %v", err)
			return
		}
		if _, err := stream.Write(got); err != nil {
			t.Error(err)
		}
		conn.Close(websocket.StatusNormalClosure, "")
	}))
	defer guest.Close()
	trustProxyFixtureTLS(t, guest)
	var resumed atomic.Bool
	var reads atomic.Int32
	localLambda(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + strings.TrimPrefix(r.URL.Path, apiPath+"/microvms/mvm-test") {
		case "GET ":
			state := "RUNNING"
			switch reads.Add(1) {
			case 1:
				state = "SUSPENDING"
			case 2, 3:
				state = "SUSPENDED"
			case 4:
				state = "PENDING"
			}
			writeProxyEndpoint(w, state, guest.URL)
		case "POST /resume":
			if resumed.Swap(true) {
				t.Error("resumed twice")
			}
		case "POST /auth-token":
			type portScope struct{ Port int }
			type tokenScope struct {
				AllowedPorts        []portScope
				ExpirationInMinutes int
			}
			var input tokenScope
			if err := json.NewDecoder(r.Body).Decode(&input); err != nil || len(input.AllowedPorts) != 1 || input.AllowedPorts[0].Port != ports.Bridge || input.ExpirationInMinutes != 5 {
				t.Errorf("wrong token scope: %+v, %v", input, err)
			}
			io.WriteString(w, `{"authToken":{"X-aws-proxy-auth":"test-token"}}`)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusBadRequest)
		}
	})
	newInstanceRecord(t, "mvm-test")
	in, writer := io.Pipe()
	defer writer.Close()
	go func() { writer.Write(payload) }()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	var output bytes.Buffer
	if err := Proxy(ctx, testRegion, "mvm-test", in, &output); err != nil {
		t.Fatal(err)
	}
	if !resumed.Load() || !bytes.Equal(output.Bytes(), payload) {
		t.Fatal("binary SSH stream did not survive the round trip")
	}
}

func TestBridgeRejectsInsecureEndpoints(t *testing.T) {
	for _, endpoint := range []string{"", "http://example.com", "https://user@example.com", "https://example.com/?token=bad", "https://example.com/?", "https://example.com/#", "https://example.com:65536", "https://example.com:"} {
		if _, err := bridgeURL(endpoint); err == nil {
			t.Errorf("accepted %q", endpoint)
		}
	}
	if u, err := bridgeURL("example.com"); err != nil || u != "wss://example.com/ssh" {
		t.Errorf("bare endpoint = %s, %v", u, err)
	}
}

func writeProxyEndpoint(w http.ResponseWriter, state, endpoint string) {
	json.NewEncoder(w).Encode(map[string]string{"microvmId": "mvm-test", "state": state, "endpoint": endpoint})
}

func prepareProxyFixture(t *testing.T, endpoint string) {
	t.Helper()
	localLambda(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET " + testMicrovmsPath + "mvm-test":
			writeProxyEndpoint(w, "RUNNING", endpoint)
		case "POST " + testMicrovmsPath + "mvm-test/auth-token":
			io.WriteString(w, `{"authToken":{"X-aws-proxy-auth":"secret-test-token"}}`)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	})
	newInstanceRecord(t, "mvm-test")
}

func TestProxyRefusesRedirectWithoutExposingToken(t *testing.T) {
	var redirected atomic.Bool
	target := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		redirected.Store(true)
		w.WriteHeader(http.StatusBadRequest)
	}))
	defer target.Close()
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusTemporaryRedirect)
		io.WriteString(w, r.Header.Get("Sec-WebSocket-Protocol"))
	}))
	defer server.Close()
	trustProxyFixtureTLS(t, server)
	prepareProxyFixture(t, server.URL)
	err := Proxy(t.Context(), testRegion, "mvm-test", io.NopCloser(strings.NewReader("")), io.Discard)
	if err == nil || !strings.Contains(err.Error(), "HTTP 307") || strings.Contains(err.Error(), "secret-test-token") || redirected.Load() {
		t.Fatalf("redirect was not refused safely: %v; followed: %v", err, redirected.Load())
	}
}

func TestProxyRedactsCloseReason(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		ws.Close(websocket.StatusPolicyViolation, "secret-test-token")
	}))
	defer server.Close()
	trustProxyFixtureTLS(t, server)
	prepareProxyFixture(t, server.URL)
	in, writer := io.Pipe()
	defer writer.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	err := Proxy(ctx, testRegion, "mvm-test", in, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "1008") || strings.Contains(err.Error(), "secret-test-token") {
		t.Fatal("expected only the WebSocket close status in diagnostics")
	}
}

func TestProxyCancellationClosesInput(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer ws.CloseNow()
		ws.Read(r.Context())
	}))
	defer server.Close()
	trustProxyFixtureTLS(t, server)
	prepareProxyFixture(t, server.URL)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	in, writer := io.Pipe()
	defer writer.Close()
	input := &observedProxyInput{ReadCloser: in, reading: make(chan struct{})}
	result := make(chan error, 1)
	go func() { result <- Proxy(ctx, testRegion, "mvm-test", input, io.Discard) }()
	select {
	case <-input.reading:
		cancel()
	case <-ctx.Done():
		t.Fatal("proxy never established the WebSocket")
	}
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected cancellation, got %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("proxy stayed open after cancellation")
	}
	wrote := make(chan error, 1)
	go func() {
		_, err := writer.Write([]byte("check"))
		wrote <- err
	}()
	select {
	case err := <-wrote:
		if !errors.Is(err, io.ErrClosedPipe) {
			t.Fatalf("proxy input stayed open: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("proxy input stayed open")
	}
}

type observedProxyInput struct {
	io.ReadCloser
	reading chan struct{}
	once    sync.Once
}

func (in *observedProxyInput) Read(buf []byte) (int, error) {
	in.once.Do(func() { close(in.reading) })
	return in.ReadCloser.Read(buf)
}

func trustProxyFixtureTLS(t *testing.T, server *httptest.Server) {
	t.Helper()
	transport := http.DefaultTransport
	http.DefaultTransport = server.Client().Transport
	t.Cleanup(func() { http.DefaultTransport = transport })
}

func TestPrepareMicroVMSSH(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("PATH", "")
	inst := newInstance(nil, testRegion, "mvm-test", "", "")
	if _, err := inst.PrepareSSH(t.Context()); !errors.Is(err, errUnmanagedInstance) {
		t.Fatalf("unmanaged instance: %v", err)
	}
	record := newInstanceRecord(t, inst.ID())
	if _, err := inst.PrepareSSH(t.Context()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing identity: %v", err)
	}
	identity := filepath.Join(record, "identity")
	if err := os.WriteFile(identity, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := inst.PrepareSSH(t.Context()); !errors.Is(err, exec.ErrNotFound) {
		t.Fatalf("missing proxy: %v", err)
	}
	dir := t.TempDir()
	helper := writeProxyFixture(t, dir)
	t.Setenv("PATH", dir)
	dst, err := inst.PrepareSSH(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if dst.Host != string(inst.ID()) || dst.User != "ec2-user" || dst.IdentityFile != identity ||
		!slices.Equal(dst.Options, []string{"IdentitiesOnly=yes", "StrictHostKeyChecking=accept-new"}) ||
		!slices.Equal(dst.ProxyCommand, []string{helper, testRegion, string(inst.ID())}) {
		t.Fatalf("unexpected destination: %+v", dst)
	}
}

func writeProxyFixture(t *testing.T, dir string) string {
	t.Helper()
	helper := filepath.Join(dir, ProxyCommand)
	if err := os.WriteFile(helper, []byte("#!/bin/sh\n"), 0700); err != nil {
		t.Fatal(err)
	}
	return helper
}

func TestProxyDiscoveryBesideExecutable(t *testing.T) {
	const expectedPathEnv = "SPOTSH_TEST_EXPECTED_PROXY_PATH"
	if want := os.Getenv(expectedPathEnv); want != "" {
		if got, err := proxyPath(); got != want || err != nil {
			t.Fatalf("proxyPath = %q, %v; want %q", got, err, want)
		}
		return
	}
	dir := t.TempDir()
	client := filepath.Join(dir, "alternative-client")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	in, err := os.Open(exe)
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	out, err := os.OpenFile(client, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0700)
	if err != nil {
		t.Fatal(err)
	}
	_, err = io.Copy(out, in)
	closeErr := out.Close()
	if err := errors.Join(err, closeErr); err != nil {
		t.Fatal(err)
	}
	helper := writeProxyFixture(t, dir)
	cmd := exec.CommandContext(t.Context(), client, "-test.run=^TestProxyDiscoveryBesideExecutable$")
	cmd.Env = append(os.Environ(), fmt.Sprintf("%s=%s", expectedPathEnv, helper), "PATH="+t.TempDir())
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("non-spotsh executable: %v\n%s", err, output)
	}
}

func TestProxyRejectsUntrustedTLS(t *testing.T) {
	var reached atomic.Bool
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		reached.Store(true)
		w.WriteHeader(http.StatusForbidden)
	}))
	defer server.Close()
	prepareProxyFixture(t, server.URL)
	err := Proxy(t.Context(), testRegion, "mvm-test", io.NopCloser(strings.NewReader("")), io.Discard)
	if !errors.Is(err, errSSHBridgeConnection) || reached.Load() {
		t.Fatalf("untrusted TLS fixture: error = %v; reached = %v", err, reached.Load())
	}
}

func TestProxyRejectsStaleInstanceAndInvalidEndpointBeforeToken(t *testing.T) {
	type testCase struct {
		name     string
		state    string
		endpoint string
		want     string
	}
	tests := []testCase{
		{"terminating", "TERMINATING", "localhost", "TERMINATING"},
		{"invalid endpoint", "RUNNING", "http://localhost", errInvalidBridgeEndpoint.Error()},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			localLambda(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.URL.Path != testMicrovmsPath+"mvm-test" {
					t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				writeProxyEndpoint(w, tc.state, tc.endpoint)
			})
			in := io.NopCloser(strings.NewReader(""))
			if err := Proxy(t.Context(), testRegion, "mvm-test", in, io.Discard); !errors.Is(err, errUnmanagedInstance) {
				t.Fatalf("proxy accepted unmanaged instance: %v", err)
			}
			newInstanceRecord(t, "mvm-test")
			if err := Proxy(t.Context(), testRegion, "mvm-test", in, io.Discard); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("expected %q diagnostic, got %v", tc.want, err)
			}
		})
	}
}
