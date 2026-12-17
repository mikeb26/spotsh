/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/mikeb26/spotsh"
	"github.com/mikeb26/spotsh/provider"
	"github.com/mikeb26/spotsh/provider/aws/lambda/microvm"
)

// Forward a local OpenSSH connection through the production proxy to the guest.
// Only the Lambda control plane and its TLS certificate are supplied by the test.
func proxyListener(t *testing.T, bridge *httptest.Server) net.Listener {
	t.Helper()
	const region = "us-east-1"
	const id = "mvm-local"
	control := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /2025-09-09/microvms/" + id:
			json.NewEncoder(w).Encode(map[string]string{"microvmId": id, "state": "RUNNING", "endpoint": bridge.URL})
		case "POST /2025-09-09/microvms/" + id + "/auth-token":
			io.WriteString(w, `{"authToken":{"X-aws-proxy-auth":"local-test"}}`)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	t.Cleanup(control.Close)
	transport := http.DefaultTransport
	http.DefaultTransport = bridge.Client().Transport
	t.Cleanup(func() { http.DefaultTransport = transport })
	home := t.TempDir()
	for key, value := range map[string]string{
		"HOME":                                home,
		"XDG_CONFIG_HOME":                     filepath.Join(home, "config"),
		"AWS_CONFIG_FILE":                     filepath.Join(home, "aws-config"),
		"AWS_SHARED_CREDENTIALS_FILE":         filepath.Join(home, "aws-credentials"),
		"AWS_PROFILE":                         "",
		"AWS_DEFAULT_PROFILE":                 "",
		"AWS_ACCESS_KEY_ID":                   "test",
		"AWS_SECRET_ACCESS_KEY":               "test",
		"AWS_SESSION_TOKEN":                   "",
		"AWS_ENDPOINT_URL_LAMBDA_MICROVMS":    control.URL,
		"AWS_EC2_METADATA_DISABLED":           "true",
		"AWS_IGNORE_CONFIGURED_ENDPOINT_URLS": "false",
		"AWS_MAX_ATTEMPTS":                    "1",
	} {
		t.Setenv(key, value)
	}
	if err := os.MkdirAll(filepath.Join(home, "config/spotsh/microvms", region, id), 0700); err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go serveProxy(t, listener, region, id, done)
	t.Cleanup(func() { listener.Close(); <-done })
	return listener
}

func serveProxy(t *testing.T, listener net.Listener, region provider.RegionID, id spotsh.InstanceID, done chan<- struct{}) {
	defer close(done)
	for {
		local, err := listener.Accept()
		if err != nil {
			return
		}
		// OpenSSH runs one transfer at a time in this test.
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		if err := microvm.Proxy(ctx, region, id, local, local); err != nil {
			t.Errorf("SSH proxy: %v", err)
		}
		cancel()
		local.Close()
	}
}

func TestGuestHooksAndBinarySCP(t *testing.T) {
	for _, program := range []string{"/usr/sbin/sshd", "ssh-keygen", "ssh", "scp"} {
		if _, err := exec.LookPath(program); err != nil {
			t.Skipf("%s unavailable: %v", program, err)
		}
	}
	current, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	if current.Uid == "0" {
		t.Skip("the local OpenSSH transport test requires an unprivileged login account")
	}
	// Run an unprivileged sshd with the recipe's authentication and SFTP settings.
	// Give the test its own host keys, authorization file, port and pid file.
	g := guest{root: t.TempDir()}
	sshDir := filepath.Join(g.root, "etc/ssh")
	authorized := filepath.Join(g.root, "home/ec2-user/.ssh/authorized_keys")
	rootAuthorized := filepath.Join(g.root, "root/.ssh/authorized_keys")
	for _, dir := range []string{sshDir, filepath.Dir(authorized), filepath.Dir(rootAuthorized)} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	port, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	sshAddr := port.Addr().String()
	port.Close()
	_, g.sshPort, err = net.SplitHostPort(sshAddr)
	if err != nil {
		t.Fatal(err)
	}
	recipe, err := os.ReadFile("../../image/sshd_config")
	if err != nil {
		t.Fatal(err)
	}
	hostKey := filepath.Join(sshDir, "ssh_host_ed25519_key")
	pidFile := filepath.Join(g.root, "sshd.pid")
	conf := string(recipe) +
		fmt.Sprintf("HostKey %s\nPidFile %s\nAuthorizedKeysFile %s\nStrictModes no\n", hostKey, pidFile, authorized)
	if err := os.WriteFile(filepath.Join(sshDir, "sshd_config"), []byte(conf), 0600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { stopSSHD(pidFile) })

	bridge := httptest.NewTLSServer(bridgeHandler(sshAddr))
	defer bridge.Close()
	g.bridgeAddr = bridge.Listener.Addr().String()
	hooks := g.handler()
	callHook(t, hooks, "ready", "", http.StatusOK)
	callHook(t, hooks, "run", "ssh-ed25519 corrupted", http.StatusBadRequest)
	for _, f := range []string{hostKey, authorized, rootAuthorized} {
		if _, err := os.Stat(f); !os.IsNotExist(err) {
			t.Fatalf("unexpected snapshot file %s: %v", f, err)
		}
	}
	identity := filepath.Join(g.root, "client")
	if out, err := exec.Command("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-f", identity, "-C", "").CombinedOutput(); err != nil {
		t.Fatalf("ssh-keygen: %v: %s", err, out)
	}
	pub, err := os.ReadFile(identity + ".pub")
	if err != nil {
		t.Fatal(err)
	}
	key := strings.TrimSpace(string(pub))
	callHook(t, hooks, "run", key, http.StatusOK)
	pubHost, err := os.ReadFile(hostKey + ".pub")
	if err != nil {
		t.Fatal(err)
	}
	callHook(t, hooks, "run", key, http.StatusOK)
	if got, err := os.ReadFile(hostKey + ".pub"); err != nil || !bytes.Equal(got, pubHost) {
		t.Fatalf("retry changed the host key: %v", err)
	}
	callHook(t, hooks, "run", strings.Join(strings.Fields(string(pubHost))[:2], " "), http.StatusConflict)
	for _, file := range []string{authorized, rootAuthorized} {
		if got, err := os.ReadFile(file); err != nil || string(got) != key+"\n" {
			t.Fatalf("installed key in %s differs from run payload: %v", file, err)
		}
	}

	for path, mode := range map[string]os.FileMode{
		filepath.Dir(authorized): 0700, authorized: 0600,
		filepath.Dir(rootAuthorized): 0700, rootAuthorized: 0600,
	} {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		owner := info.Sys().(*syscall.Stat_t)
		if info.Mode().Perm() != mode || int(owner.Uid) != os.Getuid() || int(owner.Gid) != os.Getgid() {
			t.Fatalf("incorrect permissions on %s: %v %d:%d", path, info.Mode(), owner.Uid, owner.Gid)
		}
	}
	// The test daemon runs as the current unprivileged user. Ask OpenSSH for
	// the effective root login policy without relying on the host's root account.
	out, err := exec.Command("/usr/sbin/sshd", "-T", "-p", g.sshPort, "-f", filepath.Join(sshDir, "sshd_config"), "-C", "user=root,host=localhost,addr=127.0.0.1").CombinedOutput()
	if err != nil {
		t.Fatalf("reading root login policy: %v: %s", err, out)
	}
	policy := strings.Split(string(out), "\n")
	// OpenSSH 9.6p1 leaves a trailing space on the internal-sftp line in sshd -T.
	for i, line := range policy {
		policy[i] = strings.TrimSpace(line)
	}
	if !slices.Contains(policy, "listenaddress "+sshAddr) {
		t.Fatalf("expected sshd to listen on %s", sshAddr)
	}
	rootKeyLogin := slices.Contains(policy, "permitrootlogin without-password") || slices.Contains(policy, "permitrootlogin prohibit-password")
	if !rootKeyLogin || !slices.Contains(policy, "authenticationmethods publickey") {
		t.Fatal("expected a public-key-only root login")
	}
	if !slices.Contains(policy, "subsystem sftp internal-sftp") {
		t.Fatal("expected the internal SFTP subsystem")
	}
	proxy := proxyListener(t, bridge)
	_, proxyPort, err := net.SplitHostPort(proxy.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	flags := []string{"-F", "/dev/null", "-o", "BatchMode=yes", "-o", "IdentitiesOnly=yes",
		"-o", "StrictHostKeyChecking=accept-new", "-o", "Port=" + proxyPort,
		"-o", "UserKnownHostsFile=" + filepath.Join(g.root, "known_hosts"), "-i", identity}
	host := current.Username + "@127.0.0.1"
	if out, err := runSSHClient(t, "ssh", flags, host, "true"); err != nil {
		t.Fatalf("ssh: %v: %s", err, out)
	}
	src := filepath.Join(g.root, "src")
	dst := filepath.Join(g.root, "dst")
	remote := host + ":" + filepath.Join(g.root, "remote")
	payload := bytes.Repeat([]byte{0, 255, '\n', '\r', 128}, 100000)
	if err := os.WriteFile(src, payload, 0600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{src, remote}, {remote, dst}} {
		if out, err := runSSHClient(t, "scp", flags, args...); err != nil {
			t.Fatalf("scp: %v: %s", err, out)
		}
	}
	if got, err := os.ReadFile(dst); err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("corrupt SCP round trip: %v", err)
	}
	if err := os.WriteFile(authorized, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(rootAuthorized); err != nil || string(got) != key+"\n" {
		t.Fatalf("editing the login user's keys affected root's key: %v", err)
	}
	bridge.Close()
	callHook(t, hooks, "ready", "", http.StatusServiceUnavailable)
}

func runSSHClient(t *testing.T, name string, flags []string, args ...string) ([]byte, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	return exec.CommandContext(ctx, name, append(slices.Clone(flags), args...)...).CombinedOutput()
}

func callHook(t *testing.T, hooks http.Handler, hook, payload string, want int) {
	t.Helper()
	body, err := json.Marshal(map[string]string{"microvmId": "mvm-local", "runHookPayload": payload})
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	hooks.ServeHTTP(rec, httptest.NewRequest("POST", hookPath+hook, bytes.NewReader(body)))
	if rec.Code != want {
		t.Fatalf("%s returned %d, want %d", hook, rec.Code, want)
	}
}

func stopSSHD(pidFile string) {
	data, _ := os.ReadFile(pidFile)
	if pid, err := strconv.Atoi(strings.TrimSpace(string(data))); err == nil && pid > 1 {
		syscall.Kill(pid, syscall.SIGTERM)
	}
}

func TestGuestBinaryBridgeOffline(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	go echoBridgeTraffic(listener)

	bridge := httptest.NewTLSServer(bridgeHandler(listener.Addr().String()))
	defer bridge.Close()

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	ws, _, err := websocket.Dial(ctx, bridge.URL+"/ssh", &websocket.DialOptions{
		HTTPClient:   bridge.Client(),
		Subprotocols: []string{"lambda-microvms"},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer ws.CloseNow()
	if got := ws.Subprotocol(); got != "lambda-microvms" {
		t.Fatalf("unexpected bridge subprotocol %q", got)
	}
	stream := websocket.NetConn(ctx, ws, websocket.MessageBinary)
	payload := bytes.Repeat([]byte{0, 255, '\n', '\r', 128}, 10000)
	if _, err := stream.Write(payload); err != nil {
		t.Fatal(err)
	}
	got := make([]byte, len(payload))
	if _, err := io.ReadFull(stream, got); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatal("binary WebSocket stream changed the payload")
	}
}

func echoBridgeTraffic(listener net.Listener) {
	conn, err := listener.Accept()
	if err != nil {
		return
	}
	defer conn.Close()
	io.Copy(conn, conn)
}
