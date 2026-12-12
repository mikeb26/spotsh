/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package ssh

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
)

// CommandContext prepares an SSH child using the local client on PATH. The
// caller can set Stdin, Stdout, and Stderr before starting the command.
func CommandContext(ctx context.Context, dest Destination, remoteArgs ...string) *exec.Cmd {
	return exec.CommandContext(ctx, "ssh", sshArgs(dest, remoteArgs)...)
}

// Exec replaces the current process with the SSH client, inheriting its
// terminal and environment. If log is set, it receives the client invocation.
func Exec(dest Destination, remoteArgs []string, log io.Writer) error {
	return execClient("ssh", sshArgs(dest, remoteArgs), log)
}

// ExecSCP replaces the current process with the SCP client and expands every
// occurrence of {s} in fileArgs to the destination's address.
func ExecSCP(dest Destination, fileArgs []string, log io.Writer) error {
	return execClient("scp", scpArgs(dest, fileArgs), log)
}

func execClient(program string, args []string, log io.Writer) error {
	path, err := exec.LookPath(program)
	if err != nil {
		return err
	}
	argv := append([]string{program}, args...)
	if log != nil {
		fmt.Fprintf(log, "exec %v\n", argv)
	}
	return syscall.Exec(path, argv, os.Environ())
}

func sshArgs(dest Destination, remoteArgs []string) []string {
	args := append(clientOptions(dest, "-p"), "--", address(dest))
	return append(args, remoteArgs...)
}

func scpArgs(dest Destination, fileArgs []string) []string {
	args := clientOptions(dest, "-P")
	host := address(dest)
	for _, arg := range fileArgs {
		args = append(args, strings.ReplaceAll(arg, "{s}", host))
	}
	return args
}

func address(dest Destination) string {
	if dest.User == "" {
		return dest.Host
	}
	return dest.User + "@" + dest.Host
}

func clientOptions(dest Destination, portFlag string) []string {
	args := []string{"-o", "ConnectTimeout=5"}
	if dest.IdentityFile != "" {
		args = append(args, "-i", dest.IdentityFile)
	}
	if dest.Port != 0 {
		args = append(args, portFlag, strconv.Itoa(dest.Port))
	}
	for _, opt := range dest.Options {
		args = append(args, "-o", opt)
	}
	if len(dest.ProxyCommand) > 0 {
		words := make([]string, len(dest.ProxyCommand))
		for i, arg := range dest.ProxyCommand {
			// OpenSSH expands percent tokens before passing the command to a shell.
			arg = strings.ReplaceAll(arg, "%", "%%")
			words[i] = "'" + strings.ReplaceAll(arg, "'", "'\\''") + "'"
		}
		args = append(args, "-o", "ProxyCommand="+strings.Join(words, " "))
	}
	return args
}
