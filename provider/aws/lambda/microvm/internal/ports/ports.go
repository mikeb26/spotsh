/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */

// Package ports defines the listener ports for the MicroVM guest.
package ports

// Keep the two exposed ports in sync with BRIDGE_PORT and HOOK_PORT in
// provider/aws/lambda/microvm/image/Dockerfile.tmpl. The manual build in
// that directory's README.md also passes HOOK_PORT to Lambda.
const (
	// Bridge scopes the proxy's auth token and WebSocket route in microvm/ssh.go.
	Bridge = 8080
	// Hooks tells Lambda where to send ready and run events in microvm/image_create.go.
	Hooks = 9000
	// SSH is private to the guest. hooks.go passes it to sshd with -p and
	// image/sshd_config restricts the listener to loopback.
	SSH = 2222
)
