/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package microvm

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/lambdamicrovms"
	"github.com/aws/aws-sdk-go-v2/service/lambdamicrovms/types"
	"github.com/coder/websocket"

	"github.com/mikeb26/spotsh"
	"github.com/mikeb26/spotsh/provider"
	"github.com/mikeb26/spotsh/provider/aws/lambda/microvm/internal/ports"
	"github.com/mikeb26/spotsh/ssh"
)

// ProxyCommand is the standalone helper used by OpenSSH.
const ProxyCommand = "microvm-ssh-proxy"

func proxyPath() (string, error) {
	if exe, err := os.Executable(); err == nil {
		if path, err := exec.LookPath(filepath.Join(filepath.Dir(exe), ProxyCommand)); err == nil {
			return path, nil
		}
	}
	path, err := exec.LookPath(ProxyCommand)
	if err != nil {
		return "", fmt.Errorf("install %s alongside the executable or on PATH: %w", ProxyCommand, err)
	}
	return path, nil
}

// PrepareSSH supplies the logical host and local helper for a managed MicroVM.
func (inst *Instance) PrepareSSH(ctx context.Context) (ssh.Destination, error) {
	if err := ctx.Err(); err != nil {
		return ssh.Destination{}, err
	}
	dir, err := managedInstanceDir(inst.region, inst.id)
	if err != nil {
		return ssh.Destination{}, err
	}
	identity := filepath.Join(dir, "identity")
	info, err := os.Stat(identity)
	if err != nil {
		return ssh.Destination{}, fmt.Errorf("open SSH identity for %q: %w", inst.id, err)
	}
	if !info.Mode().IsRegular() {
		return ssh.Destination{}, fmt.Errorf("open SSH identity for %q: %w", inst.id, errInvalidSSHIdentity)
	}
	helper, err := proxyPath()
	if err != nil {
		return ssh.Destination{}, err
	}
	return ssh.Destination{
		Host:         string(inst.id),
		User:         "ec2-user",
		IdentityFile: identity,
		Options:      []string{"IdentitiesOnly=yes", "StrictHostKeyChecking=accept-new"},
		ProxyCommand: []string{helper, string(inst.region), string(inst.id)},
	}, nil
}

func (inst *Instance) waitForEndpoint(ctx context.Context) (string, error) {
	resumed := false
	for {
		vm, err := waitForStartup(ctx, inst.client, inst.id)
		if err != nil {
			return "", err
		}
		switch vm.State {
		case types.MicrovmStateRunning:
			return aws.ToString(vm.Endpoint), nil
		case types.MicrovmStateSuspended:
			if !resumed {
				if err := inst.Resume(ctx); err != nil {
					return "", err
				}
				resumed = true
			}
		case types.MicrovmStateSuspending:
			// Wait for suspension to finish before requesting resumption.
		default:
			return "", fmt.Errorf("MicroVM %q in %s cannot provide SSH in state %q", inst.id, inst.region, vm.State)
		}
		if err := waitInterval(ctx, time.Second); err != nil {
			return "", err
		}
	}
}

func bridgeURL(endpoint string) (string, error) {
	if !strings.Contains(endpoint, "://") {
		endpoint = "https://" + endpoint
	}
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil ||
		u.ForceQuery || u.RawQuery != "" || strings.Contains(endpoint, "#") {
		return "", errInvalidBridgeEndpoint
	}
	if port := u.Port(); port != "" {
		number, err := strconv.ParseUint(port, 10, 16)
		if err != nil || number == 0 {
			return "", errInvalidBridgeEndpoint
		}
	} else if strings.HasSuffix(u.Host, ":") {
		return "", errInvalidBridgeEndpoint
	}
	u.Scheme = "wss"
	return u.JoinPath("ssh").String(), nil
}

func refuseBridgeRedirect(*http.Request, []*http.Request) error {
	return http.ErrUseLastResponse
}

func (inst *Instance) connectBridge(ctx context.Context) (*websocket.Conn, error) {
	endpoint, err := inst.waitForEndpoint(ctx)
	if err != nil {
		return nil, fmt.Errorf("wait for SSH endpoint for MicroVM %q: %w", inst.id, err)
	}
	address, err := bridgeURL(endpoint)
	if err != nil {
		return nil, err
	}
	auth, err := inst.client.CreateMicrovmAuthToken(ctx, &lambdamicrovms.CreateMicrovmAuthTokenInput{
		MicrovmIdentifier:   aws.String(string(inst.id)),
		ExpirationInMinutes: aws.Int32(5),
		AllowedPorts:        []types.PortSpecification{&types.PortSpecificationMemberPort{Value: ports.Bridge}},
	})
	if err != nil {
		// A malformed service response may contain an authentication token.
		if ctx.Err() != nil {
			return nil, fmt.Errorf("obtain SSH token for MicroVM %q: %w", inst.id, ctx.Err())
		}
		return nil, fmt.Errorf("obtain SSH token for MicroVM %q: %w", inst.id, errSSHAuthToken)
	}
	token := auth.AuthToken["X-aws-proxy-auth"]
	if token == "" {
		return nil, errEmptySSHAuthToken
	}
	opts := websocket.DialOptions{
		HTTPClient: &http.Client{CheckRedirect: refuseBridgeRedirect},
		Subprotocols: []string{
			"lambda-microvms",
			"lambda-microvms.authentication." + token,
			"lambda-microvms.port." + strconv.Itoa(ports.Bridge),
		},
	}
	for {
		conn, resp, err := websocket.Dial(ctx, address, &opts)
		if err == nil {
			return conn, nil
		}
		if ctx.Err() != nil {
			return nil, fmt.Errorf("connect to SSH bridge on MicroVM %q: %w", inst.id, ctx.Err())
		}
		if resp == nil {
			return nil, fmt.Errorf("connect to MicroVM %q: %w", inst.id, errSSHBridgeConnection)
		}
		// Handshake headers, body and underlying errors can contain the token.
		switch resp.StatusCode {
		case http.StatusTooManyRequests, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
			if err := waitInterval(ctx, time.Second); err != nil {
				return nil, fmt.Errorf("wait for SSH bridge on MicroVM %q (HTTP %d): %w", inst.id, resp.StatusCode, err)
			}
		default:
			return nil, fmt.Errorf("SSH bridge on MicroVM %q rejected the WebSocket handshake (HTTP %d)", inst.id, resp.StatusCode)
		}
	}
}

// Proxy connects OpenSSH's stdin and stdout to the managed guest's SSH bridge.
// It closes in when the guest disconnects.
func Proxy(ctx context.Context, region provider.RegionID, id spotsh.InstanceID, in io.ReadCloser, out io.Writer) error {
	if _, err := managedInstanceDir(region, id); err != nil {
		return err
	}
	startup, cancel := context.WithTimeout(ctx, startupTimeout)
	defer cancel()
	cfg, err := regionalConfig(startup, region)
	if err != nil {
		return err
	}
	inst := newInstance(lambdamicrovms.NewFromConfig(cfg), region, id, "", "")
	ws, err := inst.connectBridge(startup)
	cancel()
	if err != nil {
		return err
	}
	return proxyStreams(ctx, ws, in, out)
}

func proxyStreams(ctx context.Context, ws *websocket.Conn, in io.ReadCloser, out io.Writer) error {
	stream := websocket.NetConn(ctx, ws, websocket.MessageBinary)
	defer stream.Close()
	sent := make(chan error, 1)
	go sendSSHStream(stream, ws, in, sent)

	_, recvErr := io.Copy(out, stream)
	in.Close()
	ws.CloseNow()
	sendErr := <-sent
	if ctx.Err() != nil {
		return ctx.Err()
	}
	// After local EOF the sender closes the WebSocket. The reader can
	// observe that close before it sees the peer's normal close frame.
	if sendErr == nil && errors.Is(recvErr, net.ErrClosed) {
		return nil
	}
	if recvErr != nil {
		return proxyStreamError(recvErr)
	}
	if errors.Is(sendErr, os.ErrClosed) || errors.Is(sendErr, net.ErrClosed) || errors.Is(sendErr, io.ErrClosedPipe) {
		return nil
	}
	return proxyStreamError(sendErr)
}

// The peer controls the close reason and could echo authentication headers.
func proxyStreamError(err error) error {
	if status := websocket.CloseStatus(err); status != -1 {
		return fmt.Errorf("SSH bridge closed with WebSocket status %d", status)
	}
	return err
}

func sendSSHStream(stream io.Writer, ws *websocket.Conn, in io.Reader, sent chan<- error) {
	_, err := io.Copy(stream, in)
	// SSH signals session EOF within the protocol. EOF on the proxy pipe
	// means the local client has finished with the entire transport.
	ws.Close(websocket.StatusNormalClosure, "")
	sent <- err
}
