/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package ssh

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"syscall"
	"testing"
	"time"
)

func TestProbePort(t *testing.T) {
	listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	deadline := time.Now().Add(5 * time.Second)
	ctx, cancel := context.WithDeadline(t.Context(), deadline)
	defer cancel()
	addr := listener.Addr().(*net.TCPAddr)
	dest := Destination{Host: addr.IP.String(), Port: addr.Port}
	if timedOut, err := Probe(ctx, dest, nil); timedOut || err != nil {
		t.Fatalf("Probe on port %d = %t, %v", addr.Port, timedOut, err)
	}

	// A successful probe closes its connection without starting an SSH session.
	if err := listener.SetDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	conn, err := listener.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := conn.SetReadDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Read(make([]byte, 1)); err != io.EOF {
		t.Fatalf("read after probe = %v, want EOF", err)
	}
}

func TestProbeRetries(t *testing.T) {
	dest := Destination{Host: "192.0.2.22"}
	wantAddress := fmt.Sprintf("%s:%d", dest.Host, DefaultPort)
	timeout := fmt.Errorf("wrapped timeout: %w", os.ErrDeadlineExceeded)
	refused := fmt.Errorf("wrapped refusal: %w", syscall.ECONNREFUSED)
	for _, tc := range []struct {
		name        string
		dialErr     error
		failures    int
		wantDials   int
		wantTimeout bool
		wantErr     error
	}{
		{"ready", nil, 0, 1, false, nil},
		{"sshd still starting", refused, 2, 3, false, nil},
		{"temporary timeout", timeout, 1, 2, false, nil},
		{"persistent timeout", timeout, 9, 9, true, os.ErrDeadlineExceeded},
		{"persistent refusal", refused, 9, 9, false, syscall.ECONNREFUSED},
		{"other error", syscall.ENETUNREACH, 1, 1, false, syscall.ENETUNREACH},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dials := 0
			dial := func(_ context.Context, network, address string) (net.Conn, error) {
				if network != "tcp" || address != wantAddress {
					t.Errorf("dialed %s %s", network, address)
				}
				dials++
				if dials <= tc.failures {
					return nil, tc.dialErr
				}
				conn, peer := net.Pipe()
				peer.Close()
				return conn, nil
			}
			timedOut, err := probe(t.Context(), dest, io.Discard, dial, 0)
			if timedOut != tc.wantTimeout || !errors.Is(err, tc.wantErr) || dials != tc.wantDials {
				t.Errorf("probe = %t, %v after %d attempts, want %t, %v after %d",
					timedOut, err, dials, tc.wantTimeout, tc.wantErr, tc.wantDials)
			}
		})
	}
}

func TestProbeCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	attempts := 0
	dial := func(ctx context.Context, _, _ string) (net.Conn, error) {
		attempts++
		cancel()
		if ctx.Err() != context.Canceled {
			t.Fatal("dial did not get the caller's context")
		}
		return nil, os.ErrDeadlineExceeded
	}
	timedOut, err := probe(ctx, Destination{Host: "192.0.2.22"}, io.Discard, dial, 0)
	if timedOut || !errors.Is(err, context.Canceled) || attempts != 1 {
		t.Errorf("canceled probe = %t, %v after %d attempts, want false, context cancellation, one attempt", timedOut, err, attempts)
	}
}
