/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */

// Package ssh checks direct TCP connectivity and runs local OpenSSH clients.
package ssh

// DefaultPort is the standard OpenSSH port. The TCP probe in probe.go and
// the EC2 ingress rules in provider/aws/ec2/vpc.go must target the same port.
const DefaultPort = 22

// Destination describes how OpenSSH reaches a host or alias.
type Destination struct {
	Host         string
	User         string
	Port         int
	IdentityFile string
	// Options are individual OpenSSH -o settings, such as a host key policy.
	Options []string
	// ProxyCommand contains the local executable followed by its literal
	// arguments. The proxy carries the SSH stream on stdin and stdout.
	ProxyCommand []string
}
