/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package main

import (
	"errors"
	"os"
	"syscall"
	"testing"
	"time"
)

func TestProxyInputInterruptsBlockingPipe(t *testing.T) {
	// Like stdin inherited from OpenSSH, this pipe starts in blocking mode.
	var fds [2]int
	if err := syscall.Pipe(fds[:]); err != nil {
		t.Fatal(err)
	}
	defer syscall.Close(fds[1])
	stdin := os.NewFile(uintptr(fds[0]), "stdin")
	defer stdin.Close()
	in, err := proxyInput(stdin)
	if err != nil {
		t.Fatal(err)
	}
	if err := in.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		in.Close()
		t.Fatalf("inherited pipe is not pollable: %v", err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := in.Read(make([]byte, 1))
		done <- err
	}()
	in.Close()
	if err := <-done; !errors.Is(err, os.ErrClosed) {
		t.Fatalf("read after guest disconnect: %v", err)
	}
}
