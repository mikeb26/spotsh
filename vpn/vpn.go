/* Copyright © 2022-2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package vpn

import (
	_ "embed"
	"fmt"
	"io"
	"io/ioutil"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

const (
	VpnServerWorkingDir     = "vpn" // $HOME/VpnServerWorkingDir
	ClientPrivKeyFile       = "wg.private.key"
	ClientPubKeyFile        = "wg.public.key"
	ServerPubKeyFile        = "vpn.server.key.public"
	SetupVpnServerScript    = "setupVpnServer.sh"
	SetupVpnClientScript    = "setupVpnClient.sh"
	TeardownVpnClientScript = "teardownVpnClient.sh"
)

//go:embed setupVpnServer.sh
var setupVpnServerText string

//go:embed setupVpnClient.sh
var setupVpnClientText string

//go:embed teardownVpnClient.sh
var teardownVpnClientText string

// Start configures the remote WireGuard server and then installs local VPN routing.
func Start(configDir, host, user, identityFile string, verbose bool) error {
	sshArgs := []string{"-i", identityFile, "-o", "StrictHostKeyChecking=no", user + "@" + host}
	if err := startVpnServer(configDir, sshArgs, verbose); err != nil {
		return err
	}
	return startVpnClient(configDir, host, sshArgs, verbose)
}

// SetupClientKeys creates the local WireGuard keys in configDir if they are missing.
func SetupClientKeys(configDir string) error {

	var keyText string
	privKeyFile := filepath.Join(configDir, ClientPrivKeyFile)
	_, err := os.Stat(privKeyFile)
	if err != nil {
		cmdAndArgs := []string{"wg", "genkey"}
		keyText, err := runLocal(cmdAndArgs, nil)
		if err != nil {
			return fmt.Errorf("Failed to generate wg priv key: %w", err)
		}

		err = ioutil.WriteFile(privKeyFile, []byte(keyText), 0400)
		if err != nil {
			return fmt.Errorf("Failed to write wg priv key: %w", err)
		}
	}

	pubKeyFile := filepath.Join(configDir, ClientPubKeyFile)
	_, err = os.Stat(pubKeyFile)
	if err != nil {
		err = nil
		if len(keyText) == 0 {
			var keyTextRaw []byte
			keyTextRaw, err = ioutil.ReadFile(privKeyFile)
			keyText = string(keyTextRaw)
		}
		if err != nil {
			return fmt.Errorf("Failed to read wg priv key: %w", err)
		}
		cmdAndArgs := []string{"wg", "pubkey"}
		keyText, err := runLocal(cmdAndArgs, strings.NewReader(keyText))
		if err != nil {
			return fmt.Errorf("Failed to generate wg pub key: %w", err)
		}

		err = ioutil.WriteFile(pubKeyFile, []byte(keyText), 0444)
		if err != nil {
			return fmt.Errorf("Failed to write wg pub key: %w", err)
		}
	}

	return nil
}

func runRemote(sshArgs []string,
	cmdAndArgs []string, stdinReader io.Reader) (string, error) {

	cmd := exec.Command("ssh", append(sshArgs, cmdAndArgs...)...)
	if stdinReader != nil {
		cmd.Stdin = stdinReader
	}
	output, err := cmd.Output()
	if err != nil {
		if exitError, ok := err.(*exec.ExitError); ok {
			err = fmt.Errorf("%s", exitError.Stderr)
		}
		return "", err
	}

	return string(output), nil
}

func runLocal(cmdAndArgs []string, stdinReader io.Reader) (string, error) {
	cmd := exec.Command(cmdAndArgs[0], cmdAndArgs[1:]...)
	if stdinReader != nil {
		cmd.Stdin = stdinReader
	}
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
	pubKeyPath := filepath.Join(configDir, ClientPubKeyFile)
	fileContentRaw, err := ioutil.ReadFile(pubKeyPath)
	if err != nil {
		return "", err
	}
	fileContent := string(fileContentRaw)
	return strings.Split(fileContent, "\n")[0], nil
}

func readServerPubKey(sshArgs []string) (string, error) {
	serverPubKeyPath := VpnServerWorkingDir + "/" + ServerPubKeyFile
	cmdAndArgs := []string{"cat", serverPubKeyPath}
	serverPubKey, err := runRemote(sshArgs, cmdAndArgs, nil)
	if err != nil {
		return "", fmt.Errorf("Failed to read vpn server public key: %w", err)
	}

	return strings.Split(serverPubKey, "\n")[0], nil
}

func startVpnServer(configDir string, sshArgs []string, verbose bool) error {
	fmt.Fprintf(os.Stderr, "Copying vpn setup scripts to spot instance...\n")

	cmdAndArgs := []string{"mkdir", "-p", VpnServerWorkingDir}
	_, err := runRemote(sshArgs, cmdAndArgs, nil)
	if err != nil {
		return fmt.Errorf("Failed to create vpn working dir: %w", err)
	}
	vpnSetupScriptPath := VpnServerWorkingDir + "/" + SetupVpnServerScript
	cmdAndArgs = []string{"cat", ">" + vpnSetupScriptPath}
	_, err = runRemote(sshArgs, cmdAndArgs,
		strings.NewReader(setupVpnServerText))
	if err != nil {
		return fmt.Errorf("Failed to copy vpn server setup script: %w", err)
	}
	cmdAndArgs = []string{"chmod", "755", vpnSetupScriptPath}
	_, err = runRemote(sshArgs, cmdAndArgs, nil)
	if err != nil {
		return fmt.Errorf("Failed to set vpn server setup permissions: %w", err)
	}
	clientPubKey, err := readClientPubKey(configDir)
	if err != nil {
		return fmt.Errorf("Failed to read vpn client public key: %w", err)
	}

	fmt.Fprintf(os.Stderr, "Starting vpn server...\n")

	cmdAndArgs = []string{"cd " + VpnServerWorkingDir + ";", "./" + SetupVpnServerScript}
	cmdAndArgs = append(cmdAndArgs, vpnScriptArgs(verbose, clientPubKey, ServerPubKeyFile)...)
	err = runVpnCommand(exec.Command("ssh", append(sshArgs, cmdAndArgs...)...), verbose)
	if err != nil {
		return fmt.Errorf("Failed to start vpn server: %w", err)
	}

	return nil
}

func startVpnClient(configDir, host string, sshArgs []string, verbose bool) error {

	tempDir, err := ioutil.TempDir("", "spotsh.vpn.*")
	if err != nil {
		return fmt.Errorf("Failed to create tempdir while setting up vpn client:%w",
			err)
	}
	defer os.RemoveAll(tempDir)

	vpnSetupScriptPath := filepath.Join(tempDir, SetupVpnClientScript)
	err = ioutil.WriteFile(vpnSetupScriptPath, []byte(setupVpnClientText), 0755)
	if err != nil {
		return fmt.Errorf("Failed to copy vpn client setup script: %w", err)
	}

	serverPubKey, err := readServerPubKey(sshArgs)
	if err != nil {
		return err
	}
	clientPrivKeyFilePath := filepath.Join(configDir, ClientPrivKeyFile)

	fmt.Fprintf(os.Stderr, "Starting vpn client...\n")

	cmdAndArgs := vpnScriptArgs(verbose, serverPubKey, host, clientPrivKeyFilePath)
	err = runVpnCommand(exec.Command(vpnSetupScriptPath, cmdAndArgs...), verbose)
	if err != nil {
		return fmt.Errorf("Failed to start vpn client: %w", err)
	}

	return nil
}

// Stop restores local routing and removes the local WireGuard interface.
func Stop(verbose bool) error {

	tempDir, err := ioutil.TempDir("", "spotsh.vpn.*")
	if err != nil {
		return fmt.Errorf("Failed to create tempdir while setting up vpn client:%w",
			err)
	}
	defer os.RemoveAll(tempDir)

	vpnTeardownScriptPath := filepath.Join(tempDir, TeardownVpnClientScript)
	err = ioutil.WriteFile(vpnTeardownScriptPath, []byte(teardownVpnClientText),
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
