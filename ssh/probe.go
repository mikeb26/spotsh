/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package ssh

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"syscall"
	"time"
)

// Probe checks TCP reachability at dest.Host and dest.Port, defaulting to
// DefaultPort. It dials the host directly, so providers using a ProxyCommand
// should skip this check.
//
// Probe retries timeouts and connection refusals while sshd starts. Only a
// final dial timeout sets timedOut. A nil progress writer suppresses output.
func Probe(ctx context.Context, dest Destination, progress io.Writer) (timedOut bool, err error) {
	if progress == nil {
		progress = io.Discard
	}
	dialer := net.Dialer{Timeout: 5 * time.Second}
	fmt.Fprintf(progress, "Testing SSH connectivity to %s... ", dest.Host)
	timedOut, err = probe(ctx, dest, progress, dialer.DialContext, time.Second)
	if err != nil {
		fmt.Fprintln(progress, "failed")
	} else {
		fmt.Fprintln(progress, "ok")
	}
	return timedOut, err
}

func probe(ctx context.Context, dest Destination, progress io.Writer,
	dial func(context.Context, string, string) (net.Conn, error), retryInterval time.Duration) (timedOut bool, err error) {
	address := net.JoinHostPort(dest.Host, strconv.Itoa(cmp.Or(dest.Port, DefaultPort)))
	for attempt := 1; ; attempt++ {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		fmt.Fprint(progress, ".")
		conn, err := dial(ctx, "tcp", address)
		if err == nil {
			conn.Close()
			return false, ctx.Err()
		}
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		var netErr net.Error
		timeout := errors.As(err, &netErr) && netErr.Timeout()
		if attempt == 9 || (!timeout && !errors.Is(err, syscall.ECONNREFUSED)) {
			return timeout, err
		}
		select {
		case <-ctx.Done():
			return false, ctx.Err()
		case <-time.After(retryInterval):
		}
	}
}
