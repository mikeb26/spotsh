/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */

package main

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/crypto/ssh"
)

const hookPath = "/aws/lambda-microvms/runtime/v1/"

type guest struct {
	bridgeAddr string
	sshPort    string
	root       string // guest filesystem root
	mu         sync.Mutex
	started    bool
	key        string
}

func (g *guest) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST "+hookPath+"ready", g.ready)
	mux.HandleFunc("POST "+hookPath+"run", g.run)
	return mux
}

func (g *guest) ready(w http.ResponseWriter, r *http.Request) {
	conn, err := net.DialTimeout("tcp", g.bridgeAddr, time.Second)
	if err != nil {
		http.Error(w, "bridge is starting", http.StatusServiceUnavailable)
		return
	}
	conn.Close()
}

func (g *guest) run(w http.ResponseWriter, r *http.Request) {
	type runPayload struct{ RunHookPayload string }
	var payload runPayload
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 16384))
	if err != nil || json.Unmarshal(data, &payload) != nil {
		http.Error(w, "invalid run payload", http.StatusBadRequest)
		return
	}
	key := payload.RunHookPayload
	pub, _, _, _, err := ssh.ParseAuthorizedKey([]byte(key))
	if err != nil || pub.Type() != ssh.KeyAlgoED25519 || key != strings.TrimSpace(string(ssh.MarshalAuthorizedKey(pub))) {
		http.Error(w, "expected one Ed25519 public key", http.StatusBadRequest)
		return
	}

	g.mu.Lock()
	defer g.mu.Unlock()
	if g.key != "" && g.key != key {
		http.Error(w, "shell already initialized", http.StatusConflict)
		return
	}
	if g.started {
		return
	}
	g.key = key
	if err := g.startSSH(); err != nil {
		log.Printf("initializing OpenSSH: %v", err)
		http.Error(w, "could not initialize OpenSSH", http.StatusInternalServerError)
		return
	}
	g.started = true
}

func installKey(homePath, key string) error {
	home, err := os.OpenRoot(homePath)
	if err != nil {
		return err
	}
	defer home.Close()
	const authorized = ".ssh/authorized_keys"
	content := key + "\n"
	existing, err := home.ReadFile(authorized)
	if err == nil {
		if string(existing) != content {
			return errDifferentLoginKey
		}
		return nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	// Publish a complete file owned by the login user. Resolve paths beneath
	// their home even when a hook is retried after the user has logged in.
	info, err := home.Stat(".")
	if err != nil {
		return err
	}
	owner := info.Sys().(*syscall.Stat_t)
	tmp := ".ssh/.spotsh-" + rand.Text()
	f, err := home.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer home.Remove(tmp)
	if _, err := f.WriteString(content); err != nil {
		f.Close()
		return err
	}
	if err := f.Chown(int(owner.Uid), int(owner.Gid)); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return home.Rename(tmp, authorized)
}

func (g *guest) startSSH() error {
	for _, home := range []string{"home/ec2-user", "root"} {
		if err := installKey(filepath.Join(g.root, home), g.key); err != nil {
			return err
		}
	}
	if err := os.MkdirAll(filepath.Join(g.root, "run/sshd"), 0755); err != nil {
		return err
	}
	if out, err := exec.Command("ssh-keygen", "-A", "-f", g.root).CombinedOutput(); err != nil {
		return fmt.Errorf("generating host keys: %w: %s", err, out)
	}
	// image/sshd_config limits ListenAddress to loopback. Use the bridge's
	// destination port here so the two ends always agree.
	daemon := exec.Command("/usr/sbin/sshd", "-p", g.sshPort, "-f", filepath.Join(g.root, "etc/ssh/sshd_config"))
	daemon.Stderr = os.Stderr
	return daemon.Run()
}
