/* Copyright © 2022-2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */

// Package vpn configures WireGuard for a shell instance and manages local routing.
package vpn

import (
	"bytes"
	"context"
	_ "embed"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/mikeb26/spotsh/ssh"
)

// WireGuardPort is the UDP port both peers listen on.
// Keep it in sync with VPN_PORT in setupVpnClient.sh and setupVpnServer.sh.
const WireGuardPort = 26026

const (
	vpnServerWorkingDir     = "vpn" // Relative to the remote login directory.
	clientPrivKeyFile       = "wg.private.key"
	clientPubKeyFile        = "wg.public.key"
	serverPubKeyFile        = "vpn.server.key.public"
	setupVpnServerScript    = "setupVpnServer.sh"
	setupVpnClientScript    = "setupVpnClient.sh"
	teardownVpnClientScript = "teardownVpnClient.sh"
)

//go:embed setupVpnServer.sh
var setupVpnServerText string

//go:embed setupVpnClient.sh
var setupVpnClientText string

//go:embed teardownVpnClient.sh
var teardownVpnClientText string

// Start configures WireGuard over dest and then installs local routing to a
// WireGuard UDP endpoint in host:port form. The context controls the SSH calls.
func Start(ctx context.Context, configDir string, dest ssh.Destination, endpoint string, verbose bool) error {
	if err := checkGuestOS(ctx, dest); err != nil {
		return err
	}
	if err := startVpnServer(ctx, configDir, dest, verbose); err != nil {
		return err
	}
	return startVpnClient(ctx, configDir, dest, endpoint, verbose)
}

// checkGuestOS reads the running guest's OS before uploading the setup script.
func checkGuestOS(ctx context.Context, dest ssh.Destination) error {
	release, err := runRemote(ctx, dest, nil, "cat", "/etc/os-release")
	if err != nil {
		return fmt.Errorf("read VPN server OS: %w", err)
	}

	var id, version string
	for _, line := range strings.Split(release, "\n") {
		key, value, _ := strings.Cut(line, "=")
		switch key {
		case "ID":
			id = strings.Trim(value, `"'`)
		case "VERSION_ID":
			version = strings.Trim(value, `"'`)
		}
	}
	if id != "amzn" || version != "2023" {
		return errUnsupportedGuestOS
	}
	return nil
}

// SetupClientKeys creates the local WireGuard keys in configDir if they are missing.
func SetupClientKeys(configDir string) error {
	privKeyFile := filepath.Join(configDir, clientPrivKeyFile)
	_, err := os.Stat(privKeyFile)
	if err != nil {
		cmdAndArgs := []string{"wg", "genkey"}
		keyText, err := runLocal(cmdAndArgs, nil)
		if err != nil {
			return fmt.Errorf("Failed to generate wg priv key: %w", err)
		}

		err = os.WriteFile(privKeyFile, []byte(keyText), 0400)
		if err != nil {
			return fmt.Errorf("Failed to write wg priv key: %w", err)
		}
	}

	pubKeyFile := filepath.Join(configDir, clientPubKeyFile)
	_, err = os.Stat(pubKeyFile)
	if err != nil {
		privateKey, err := os.ReadFile(privKeyFile)
		if err != nil {
			return fmt.Errorf("Failed to read wg priv key: %w", err)
		}
		cmdAndArgs := []string{"wg", "pubkey"}
		keyText, err := runLocal(cmdAndArgs, bytes.NewReader(privateKey))
		if err != nil {
			return fmt.Errorf("Failed to generate wg pub key: %w", err)
		}

		err = os.WriteFile(pubKeyFile, []byte(keyText), 0444)
		if err != nil {
			return fmt.Errorf("Failed to write wg pub key: %w", err)
		}
	}

	return nil
}

func runRemote(ctx context.Context, dest ssh.Destination, stdin io.Reader, args ...string) (string, error) {
	cmd := ssh.CommandContext(ctx, dest, args...)
	cmd.Stdin = stdin
	output, err := cmd.Output()
	if err != nil {
		if exitError, ok := err.(*exec.ExitError); ok && len(exitError.Stderr) != 0 {
			err = fmt.Errorf("%w: %s", err, strings.TrimSpace(string(exitError.Stderr)))
		}
		return "", err
	}
	return string(output), nil
}

func runLocal(cmdAndArgs []string, stdinReader io.Reader) (string, error) {
	cmd := exec.Command(cmdAndArgs[0], cmdAndArgs[1:]...)
	cmd.Stdin = stdinReader
	output, err := cmd.Output()
	if err != nil {
		if exitError, ok := err.(*exec.ExitError); ok {
			err = fmt.Errorf("%s", exitError.Stderr)
		}
		return "", err
	}

	return string(output), nil
}

// Keep stderr and stdin live for errors and sudo prompts, even without verbose output.
func runVpnCommand(cmd *exec.Cmd, verbose bool) error {
	cmd.Stdin = os.Stdin
	cmd.Stdout = io.Discard
	if verbose {
		cmd.Stdout = os.Stderr
	}
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

func vpnScriptArgs(verbose bool, args ...string) []string {
	if verbose {
		return append([]string{"-v"}, args...)
	}
	return args
}

func readClientPubKey(configDir string) (string, error) {
	pubKeyPath := filepath.Join(configDir, clientPubKeyFile)
	fileContentRaw, err := os.ReadFile(pubKeyPath)
	if err != nil {
		return "", err
	}
	fileContent := string(fileContentRaw)
	return strings.Split(fileContent, "\n")[0], nil
}

func readServerPubKey(ctx context.Context, dest ssh.Destination) (string, error) {
	serverPubKeyPath := vpnServerWorkingDir + "/" + serverPubKeyFile
	cmdAndArgs := []string{"cat", serverPubKeyPath}
	serverPubKey, err := runRemote(ctx, dest, nil, cmdAndArgs...)
	if err != nil {
		return "", fmt.Errorf("Failed to read vpn server public key: %w", err)
	}

	return strings.Split(serverPubKey, "\n")[0], nil
}

func startVpnServer(ctx context.Context, configDir string, dest ssh.Destination, verbose bool) error {
	fmt.Fprintln(os.Stderr, "Copying vpn setup script to server...")

	cmdAndArgs := []string{"mkdir", "-p", vpnServerWorkingDir}
	_, err := runRemote(ctx, dest, nil, cmdAndArgs...)
	if err != nil {
		return fmt.Errorf("Failed to create vpn working dir: %w", err)
	}
	vpnSetupScriptPath := vpnServerWorkingDir + "/" + setupVpnServerScript
	cmdAndArgs = []string{"cat", ">" + vpnSetupScriptPath}
	_, err = runRemote(ctx, dest, strings.NewReader(setupVpnServerText), cmdAndArgs...)
	if err != nil {
		return fmt.Errorf("Failed to copy vpn server setup script: %w", err)
	}
	cmdAndArgs = []string{"chmod", "755", vpnSetupScriptPath}
	_, err = runRemote(ctx, dest, nil, cmdAndArgs...)
	if err != nil {
		return fmt.Errorf("Failed to set vpn server setup permissions: %w", err)
	}
	clientPubKey, err := readClientPubKey(configDir)
	if err != nil {
		return fmt.Errorf("Failed to read vpn client public key: %w", err)
	}

	fmt.Fprintf(os.Stderr, "Starting vpn server...\n")

	cmdAndArgs = []string{"cd " + vpnServerWorkingDir + ";", "./" + setupVpnServerScript}
	cmdAndArgs = append(cmdAndArgs, vpnScriptArgs(verbose, clientPubKey, serverPubKeyFile)...)
	err = runVpnCommand(ssh.CommandContext(ctx, dest, cmdAndArgs...), verbose)
	if err != nil {
		return fmt.Errorf("Failed to start vpn server: %w", err)
	}

	return nil
}

func startVpnClient(ctx context.Context, configDir string, dest ssh.Destination, endpoint string, verbose bool) error {

	tempDir, err := os.MkdirTemp("", "spotsh.vpn.*")
	if err != nil {
		return fmt.Errorf("Failed to create tempdir while setting up vpn client:%w",
			err)
	}
	defer os.RemoveAll(tempDir)

	vpnSetupScriptPath := filepath.Join(tempDir, setupVpnClientScript)
	err = os.WriteFile(vpnSetupScriptPath, []byte(setupVpnClientText), 0755)
	if err != nil {
		return fmt.Errorf("Failed to copy vpn client setup script: %w", err)
	}

	serverPubKey, err := readServerPubKey(ctx, dest)
	if err != nil {
		return err
	}
	clientPrivKeyFilePath := filepath.Join(configDir, clientPrivKeyFile)

	fmt.Fprintf(os.Stderr, "Starting vpn client...\n")

	cmdAndArgs := vpnScriptArgs(verbose, serverPubKey, endpoint, clientPrivKeyFilePath)
	err = runVpnCommand(exec.Command(vpnSetupScriptPath, cmdAndArgs...), verbose)
	if err != nil {
		return fmt.Errorf("Failed to start vpn client: %w", err)
	}

	return nil
}

// Stop restores local routing and removes the local WireGuard interface.
func Stop(verbose bool) error {

	tempDir, err := os.MkdirTemp("", "spotsh.vpn.*")
	if err != nil {
		return fmt.Errorf("Failed to create tempdir while setting up vpn client:%w",
			err)
	}
	defer os.RemoveAll(tempDir)

	vpnTeardownScriptPath := filepath.Join(tempDir, teardownVpnClientScript)
	err = os.WriteFile(vpnTeardownScriptPath, []byte(teardownVpnClientText),
		0755)
	if err != nil {
		return fmt.Errorf("Failed to copy vpn teardown script: %w", err)
	}

	fmt.Fprintf(os.Stderr, "Stopping vpn client...\n")

	err = runVpnCommand(exec.Command(vpnTeardownScriptPath, vpnScriptArgs(verbose)...), verbose)
	if err != nil {
		return fmt.Errorf("Failed to stop vpn client: %w", err)
	}

	return nil
}
