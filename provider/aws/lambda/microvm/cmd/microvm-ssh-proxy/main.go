/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
// Command microvm-ssh-proxy carries OpenSSH's standard streams to a Lambda MicroVM.
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/mikeb26/spotsh"
	"github.com/mikeb26/spotsh/provider"
	"github.com/mikeb26/spotsh/provider/aws/lambda/microvm"
)

func main() {
	os.Exit(run())
}

func run() int {
	if len(os.Args) != 3 {
		fmt.Fprintln(os.Stderr, "usage: microvm-ssh-proxy REGION MICROVM_ID")
		return 2
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	in, err := proxyInput(os.Stdin)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer in.Close()
	region, id := provider.RegionID(os.Args[1]), spotsh.InstanceID(os.Args[2])
	if err := microvm.Proxy(ctx, region, id, in, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return 0
}

// OpenSSH passes a blocking pipe as stdin. Register a nonblocking descriptor
// with Go's poller so Close can interrupt a pending read on guest disconnect.
func proxyInput(stdin *os.File) (*os.File, error) {
	info, err := stdin.Stat()
	if err != nil {
		return nil, err
	}
	if info.Mode()&(os.ModeNamedPipe|os.ModeSocket) == 0 {
		return stdin, nil
	}
	fd, err := syscall.Dup(int(stdin.Fd()))
	if err != nil {
		return nil, err
	}
	if err := syscall.SetNonblock(fd, true); err != nil {
		syscall.Close(fd)
		return nil, err
	}
	return os.NewFile(uintptr(fd), stdin.Name()), nil
}
