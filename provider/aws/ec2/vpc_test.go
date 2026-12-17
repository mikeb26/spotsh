/* Copyright © 2022-2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package ec2

import (
	"net"
	"strings"
	"testing"

	awssdk "github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	ec2types "github.com/aws/aws-sdk-go-v2/service/ec2/types"

	"github.com/mikeb26/spotsh/provider/aws/internal/awstest"
	"github.com/mikeb26/spotsh/ssh"
)

func TestSshPermissionCoversIP(t *testing.T) {
	const httpPort = 80
	const rangeStart, rangeEnd = 20, 30
	tests := []struct {
		name string
		perm ec2types.IpPermission
		ip   string
		want bool
	}{
		{
			name: "ipv4 covered by broader ssh cidr",
			perm: ec2types.IpPermission{
				IpProtocol: awssdk.String("tcp"),
				FromPort:   awssdk.Int32(ssh.DefaultPort),
				ToPort:     awssdk.Int32(ssh.DefaultPort),
				IpRanges: []ec2types.IpRange{
					{CidrIp: awssdk.String("203.0.113.0/24")},
				},
			},
			ip:   "203.0.113.42",
			want: true,
		},
		{
			name: "ipv4 not covered by ssh cidr",
			perm: ec2types.IpPermission{
				IpProtocol: awssdk.String("tcp"),
				FromPort:   awssdk.Int32(ssh.DefaultPort),
				ToPort:     awssdk.Int32(ssh.DefaultPort),
				IpRanges: []ec2types.IpRange{
					{CidrIp: awssdk.String("203.0.113.0/24")},
				},
			},
			ip:   "198.51.100.42",
			want: false,
		},
		{
			name: "non-ssh cidr does not count",
			perm: ec2types.IpPermission{
				IpProtocol: awssdk.String("tcp"),
				FromPort:   awssdk.Int32(httpPort),
				ToPort:     awssdk.Int32(httpPort),
				IpRanges: []ec2types.IpRange{
					{CidrIp: awssdk.String("203.0.113.0/24")},
				},
			},
			ip:   "203.0.113.42",
			want: false,
		},
		{
			name: "port range containing ssh counts",
			perm: ec2types.IpPermission{
				IpProtocol: awssdk.String("tcp"),
				FromPort:   awssdk.Int32(rangeStart),
				ToPort:     awssdk.Int32(rangeEnd),
				IpRanges: []ec2types.IpRange{
					{CidrIp: awssdk.String("203.0.113.0/24")},
				},
			},
			ip:   "203.0.113.42",
			want: true,
		},
		{
			name: "all protocols containing cidr counts",
			perm: ec2types.IpPermission{
				IpProtocol: awssdk.String("-1"),
				IpRanges: []ec2types.IpRange{
					{CidrIp: awssdk.String("203.0.113.0/24")},
				},
			},
			ip:   "203.0.113.42",
			want: true,
		},
		{
			name: "ipv6 covered by ssh cidr",
			perm: ec2types.IpPermission{
				IpProtocol: awssdk.String("tcp"),
				FromPort:   awssdk.Int32(ssh.DefaultPort),
				ToPort:     awssdk.Int32(ssh.DefaultPort),
				Ipv6Ranges: []ec2types.Ipv6Range{
					{CidrIpv6: awssdk.String("2001:db8::/64")},
				},
			},
			ip:   "2001:db8::1",
			want: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ip := net.ParseIP(tt.ip)
			if ip == nil {
				t.Fatalf("failed to parse test IP %q", tt.ip)
			}
			if got := portPermissionCoversIP(tt.perm, ip, "tcp", ssh.DefaultPort); got != tt.want {
				t.Fatalf("portPermissionCoversIP() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestUDPPermissionCoversIP(t *testing.T) {
	const port = 55042
	ip := net.ParseIP("203.0.113.42")
	if ip == nil {
		t.Fatal("failed to parse test IP")
	}

	tests := []struct {
		name string
		perm ec2types.IpPermission
		want bool
	}{
		{
			name: "IPv4 covered by UDP CIDR",
			perm: ec2types.IpPermission{
				IpProtocol: awssdk.String("udp"),
				FromPort:   awssdk.Int32(port),
				ToPort:     awssdk.Int32(port),
				IpRanges: []ec2types.IpRange{
					{CidrIp: awssdk.String("203.0.113.0/24")},
				},
			},
			want: true,
		},
		{
			name: "tcp ssh rule does not allow the UDP port",
			perm: ec2types.IpPermission{
				IpProtocol: awssdk.String("tcp"),
				FromPort:   awssdk.Int32(ssh.DefaultPort),
				ToPort:     awssdk.Int32(ssh.DefaultPort),
				IpRanges: []ec2types.IpRange{
					{CidrIp: awssdk.String("203.0.113.42/32")},
				},
			},
			want: false,
		},
		{
			name: "all protocols and port range allow the UDP port",
			perm: ec2types.IpPermission{
				IpProtocol: awssdk.String("-1"),
				IpRanges: []ec2types.IpRange{
					{CidrIp: awssdk.String("203.0.113.42/32")},
				},
			},
			want: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := portPermissionCoversIP(tt.perm, ip, "udp", port); got != tt.want {
				t.Fatalf("portPermissionCoversIP() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestGetDefaultSecurityGroupId(t *testing.T) {
	awsCfg := awstest.LoadConfigOrSkip(t)

	ec2Client := ec2.NewFromConfig(awsCfg)
	sgId, err := GetDefaultSecurityGroupID(t.Context(), ec2Client)
	if err != nil {
		t.Fatalf("failed to get default security group id: %v", err)
	}
	if !strings.Contains(sgId, "sg-") {
		t.Fatalf("get default security group id returned unexpected id: %v",
			sgId)
	}
}

func TestLookupVpcSecurityGroups(t *testing.T) {
	awsCfg := awstest.LoadConfigOrSkip(t)

	result, err := LookupVpcSecurityGroupsWithContext(t.Context(), awsCfg)
	if err != nil {
		t.Fatalf("failed to lookup security groups: %v", err)
	}

	for vpcId, vpc := range result.Vpcs {
		if !strings.Contains(vpcId, "vpc-") {
			t.Fatalf("lookup returned unexpected vpc id: %v", vpcId)
		}
		for sgId := range vpc.Sgs {
			if !strings.Contains(sgId, "sg-") {
				t.Fatalf("lookup returned unexpected sg id: %v", sgId)
			}
		}
	}
}
