/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/mikeb26/spotsh/cmd/spotsh/backend/aws/lambda/microvm"
	"github.com/mikeb26/spotsh/internal/config"
)

func TestBareMicroVMBuildsLaunchesAndConnectsOffline(t *testing.T) {
	cli, api := newMicroVMEndToEnd(t)
	prompts := cli.saveDefaults()

	first := cli.connectBare()
	for _, progress := range []string{"one-time setup", "Creating S3 bucket", "Creating IAM role", "Uploading the MicroVM build archive", "MicroVM image is ready"} {
		if !strings.Contains(first, progress) {
			t.Errorf("bare launch stderr missing %q: %s", progress, first)
		}
	}
	built := api.snapshot()
	if built.counts != (cliMicroVMCounts{recipeReads: 3, buckets: 1, roles: 1, uploads: 1, builds: 1, launches: 1}) {
		t.Fatalf("first-use requests = %+v", built.counts)
	}
	if !strings.Contains(prompts, "MicroVM image ARN ["+built.recipe+"] (spotsh-managed)") {
		t.Errorf("first launch used a different image from the configured default: %s", prompts)
	}
	key := cli.checkIdentity(cliVMFirst, built.firstKey)

	// Each call creates a new process with the same settings and instance records.
	reconnect := cli.connectBare()
	api.suspendFirst()
	suspended := cli.run(0, "", "ls")
	checkCLIText(t, suspended.stdout, "State: suspended", "Source image ID: "+built.recipe)
	suspendedReconnect := cli.connectBare()
	for _, output := range []string{reconnect, suspendedReconnect} {
		if !strings.HasPrefix(output, "exec [ssh ") || strings.Count(output, "\n") != 1 {
			t.Errorf("expected only the SSH handoff diagnostic on reconnect, got %q", output)
		}
	}
	if after := api.snapshot().counts; after != built.counts {
		t.Errorf("requests changed on reconnect: before=%+v after=%+v", built.counts, after)
	}
	if got := cli.checkIdentity(cliVMFirst, built.firstKey); !bytes.Equal(got, key) {
		t.Error("reconnect changed the private key")
	}
}

func TestMicroVMExplicitFirstLaunchOffline(t *testing.T) {
	cli, api := newMicroVMEndToEnd(t)
	run := cli.run(0, "", "--backend", string(microvm.ID), "launch")
	if run.stdout != "Launched "+cliVMFirst+"\n" {
		t.Fatalf("first launch stdout = %q", run.stdout)
	}
	checkCLIText(t, run.stderr, "one-time setup", "MicroVM image is ready")
	built := api.snapshot()
	if built.counts.launches != 1 || built.counts.builds != 1 {
		t.Fatalf("first launch requests = %+v", built.counts)
	}
	cli.checkIdentity(cliVMFirst, built.firstKey)
}

func TestMicroVMOpenSSHCommandsOffline(t *testing.T) {
	cli, api := newMicroVMEndToEnd(t)
	cli.saveDefaults()
	cli.connectBare()

	before := api.snapshot()
	launch := cli.run(0, "", "launch", "--image", cliExplicitImage)
	if launch.stdout != "Launched "+cliVMSecond+"\n" || launch.stderr != "" {
		t.Fatalf("explicit launch stdout = %q, stderr = %q", launch.stdout, launch.stderr)
	}
	after := api.snapshot()
	want := before.counts
	want.launches++
	if after.counts != want {
		t.Errorf("explicit launch requests = %+v, want %+v", after.counts, want)
	}
	secondKey := cli.checkIdentity(cliVMSecond, after.secondKey)
	if after.secondKey == after.firstKey {
		t.Error("explicit launch reused the first VM's key")
	}

	info := cli.run(0, "", "ls")
	checkCLIText(t, info.stdout, "ID: "+cliVMSecond+"\n  Name: \n  State: running\n  Source image ID: "+cliExplicitImage)
	if info.stderr != "" {
		t.Errorf("ls stderr = %q", info.stderr)
	}
	cli.connect(cliVMSecond, []string{"ssh", "--instance-id", cliVMSecond, "--user", "root", "--", "uname", "-a"},
		"--", "root@"+cliVMSecond, "uname", "-a")
	cli.connect(cliVMSecond, []string{"scp", "--instance-id", cliVMSecond, "--", "-rp", "{s}:/{s}", "./copy"},
		"-rp", "ec2-user@"+cliVMSecond+":/ec2-user@"+cliVMSecond, "./copy")

	priorTerminate := api.snapshot()
	cli.run(0, "", "terminate", "--instance-id", cliVMFirst)
	terminated := api.snapshot()
	if before, after := priorTerminate.secondReads, terminated.secondReads; after != before {
		t.Errorf("exact termination looked up the other VM %d times", after-before)
	}
	if terminated.counts.terminations != 1 {
		t.Errorf("terminate requests = %d, want 1", terminated.counts.terminations)
	}
	if _, err := os.Stat(filepath.Dir(cli.identity(cliVMFirst))); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("terminated VM record still present: %v", err)
	}
	if got := cli.checkIdentity(cliVMSecond, after.secondKey); !bytes.Equal(got, secondKey) {
		t.Error("termination changed the other VM's key")
	}
	info = cli.run(0, "", "ls")
	checkCLIText(t, info.stdout, "ID: "+cliVMSecond)
	if strings.Contains(info.stdout, cliVMFirst) {
		t.Errorf("terminated VM appeared in ls: %s", info.stdout)
	}
}

func TestMicroVMAllRegionImageInventoryOffline(t *testing.T) {
	cli, _ := newMicroVMEndToEnd(t)
	cli.run(0, "", "config", "--default-backend", string(microvm.ID))
	root, err := config.Dir()
	if err != nil {
		t.Fatal(err)
	}
	records := filepath.Join(root, "microvms")
	if _, err := os.Stat(records); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("VM records before inventory: %v", err)
	}
	info := cli.run(0, "", "--region", "all", "info", "--images")
	checkCLIText(t, info.stdout, "Region: us-west-2\nNo shell instances\nImages:", "ID: "+cliInventoryImage,
		"Disk capacity: 10737418240 bytes", "Estimated image storage: 30 bytes")
	if info.stderr != "" {
		t.Errorf("info stderr = %q", info.stderr)
	}
	if _, err := os.Stat(records); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("VM records after inventory: %v", err)
	}
}

type microVMEndToEndCLI struct {
	t                 *testing.T
	binary, bin, argv string
}

func newMicroVMEndToEnd(t *testing.T) (*microVMEndToEndCLI, *cliMicroVMAPI) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))
	t.Setenv("AWS_CONFIG_FILE", filepath.Join(home, "aws-config"))
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", filepath.Join(home, "aws-credentials"))
	t.Setenv("AWS_EC2_METADATA_DISABLED", "true")
	api := &cliMicroVMAPI{t: t, firstState: "RUNNING"}
	localMicroVMCLIEndpoint(t, api.serve)

	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	bin, argv := recordOpenSSHClients(t, "ssh", "scp")
	t.Setenv("SPOTSH_MICROVM_CLI_CHILD", "1")
	if err := os.WriteFile(filepath.Join(bin, "microvm-ssh-proxy"), []byte("#!/bin/sh\nexit 99\n"), 0700); err != nil {
		t.Fatal(err)
	}
	return &microVMEndToEndCLI{t: t, binary: binary, bin: bin, argv: argv}, api
}

func TestMicroVMCLIChild(t *testing.T) {
	if os.Getenv("SPOTSH_MICROVM_CLI_CHILD") == "" {
		return
	}
	c := cli{
		ctx: t.Context(), backends: registeredBackends(os.Stderr),
		in: os.Stdin, out: os.Stdout, errOut: os.Stderr,
		// Skip the release check so every network call stays on loopback.
	}
	if err := c.run(flag.Args()); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(0)
}

type cliOutput struct {
	stdout, stderr string
}

func (c *microVMEndToEndCLI) run(status int, input string, args ...string) cliOutput {
	c.t.Helper()
	ctx, cancel := context.WithTimeout(c.t.Context(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, c.binary, append([]string{"-test.run=^TestMicroVMCLIChild$", "--"}, args...)...)
	cmd.Stdin = strings.NewReader(input)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	var exited *exec.ExitError
	if (status == 0 && err != nil) || (status != 0 && (!errors.As(err, &exited) || exited.ExitCode() != status)) {
		c.t.Fatalf("%v: exit = %v, want %d (stdout=%q stderr=%q)", args, err, status, stdout.String(), stderr.String())
	}
	return cliOutput{stdout.String(), stderr.String()}
}

func (c *microVMEndToEndCLI) saveDefaults() string {
	c.t.Helper()
	input := "\n" + string(microvm.ID) + "\ny\nus-east-1\n\n\n\nn\n"
	out := c.run(0, input, "config")
	if out.stderr != "" {
		c.t.Fatalf("config stderr = %q", out.stderr)
	}
	checkCLIText(c.t, out.stdout, "Global preferences saved.", "Preferences for "+string(microvm.ID)+" saved.")
	// Subsequent commands must get us-east-1 from the provider settings.
	c.t.Setenv("AWS_REGION", "us-west-2")
	return out.stdout
}

func (c *microVMEndToEndCLI) connectBare() string {
	c.t.Helper()
	return c.connect(cliVMFirst, nil, "--", "ec2-user@"+cliVMFirst)
}

func (c *microVMEndToEndCLI) connect(id string, args []string, wantClientArgs ...string) string {
	c.t.Helper()
	if err := os.Remove(c.argv); err != nil && !errors.Is(err, os.ErrNotExist) {
		c.t.Fatal(err)
	}
	out := c.run(42, "", args...)
	if out.stdout != "" {
		c.t.Errorf("%v wrote unexpected stdout: %q", args, out.stdout)
	}
	client := "ssh"
	if len(args) != 0 {
		client = args[0]
	}
	if !strings.Contains(out.stderr, "exec ["+client+" ") {
		c.t.Errorf("%v did not report client handoff on stderr: %q", args, out.stderr)
	}
	want := append([]string{"-o", "ConnectTimeout=5", "-i", c.identity(id), "-o", "IdentitiesOnly=yes", "-o", "StrictHostKeyChecking=accept-new",
		"-o", "ProxyCommand='" + filepath.Join(c.bin, "microvm-ssh-proxy") + "' 'us-east-1' '" + id + "'"}, wantClientArgs...)
	checkOpenSSHArgs(c.t, c.argv, want)
	return out.stderr
}

func (c *microVMEndToEndCLI) identity(id string) string {
	c.t.Helper()
	root, err := config.Dir()
	if err != nil {
		c.t.Fatal(err)
	}
	return filepath.Join(root, "microvms", "us-east-1", id, "identity")
}

func (c *microVMEndToEndCLI) checkIdentity(id, publicKey string) []byte {
	c.t.Helper()
	path := c.identity(id)
	info, err := os.Stat(path)
	if err != nil {
		c.t.Fatal(err)
	}
	if info.Mode().Perm() != 0600 {
		c.t.Errorf("private key for %s has mode %04o", id, info.Mode().Perm())
	}
	data, err := os.ReadFile(path)
	if err != nil {
		c.t.Fatal(err)
	}
	signer, err := ssh.ParsePrivateKey(data)
	if err != nil {
		c.t.Fatalf("parse private key for %s: %v", id, err)
	}
	if signer.PublicKey().Type() != ssh.KeyAlgoED25519 || strings.TrimSpace(string(ssh.MarshalAuthorizedKey(signer.PublicKey()))) != publicKey {
		c.t.Errorf("private key for %s does not match its run hook public key", id)
	}
	return data
}

func checkCLIText(t *testing.T, output string, want ...string) {
	t.Helper()
	for _, text := range want {
		if !strings.Contains(output, text) {
			t.Errorf("missing %q in output:\n%s", text, output)
		}
	}
}
