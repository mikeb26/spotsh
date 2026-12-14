/* Copyright © 2022-2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package ec2

import (
	"context"
	"fmt"
	"io/ioutil"
	"net"
	"net/http"
	"os"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	"github.com/aws/aws-sdk-go-v2/service/ec2/types"

	"github.com/mikeb26/spotsh/vpn"
)

func GetDefaultSecurityGroupId(awsCfg aws.Config) (string, error) {
	ec2Client := ec2.NewFromConfig(awsCfg)

	return GetDefaultSecurityGroupIdWithClient(ec2Client)
}

// ExternalIP looks up the public address used for a caller's ingress rule.
func ExternalIP(ctx context.Context) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.ipify.org?format=text", nil)
	if err != nil {
		return "", err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("failed to get external IP: %s", resp.Status)
	}

	ip, err := ioutil.ReadAll(resp.Body)
	if err != nil {
		return "", err
	}

	return string(ip), nil
}

func parseExternalIP(externalIP string) (net.IP, error) {
	ip := net.ParseIP(strings.TrimSpace(externalIP))
	if ip == nil {
		return nil, fmt.Errorf("invalid external IP: %q", externalIP)
	}

	return ip, nil
}

func addSshIngressRule(ctx context.Context, host string, externalIP string,
	ec2Client *ec2.Client, sgId string) error {
	return addPortIngressRule(ctx, host, externalIP, "tcp", 22, "ssh", ec2Client,
		sgId)
}

func addPortIngressRule(ctx context.Context, host string, externalIP string,
	protocol string, port int32, service string, ec2Client *ec2.Client,
	sgId string) error {

	ip, err := parseExternalIP(externalIP)
	if err != nil {
		return err
	}
	description := aws.String(fmt.Sprintf("allow %s from %v (added by spotsh)",
		service, host))
	permission := types.IpPermission{
		IpProtocol: aws.String(protocol),
		FromPort:   aws.Int32(port),
		ToPort:     aws.Int32(port),
	}
	if ipv4 := ip.To4(); ipv4 != nil {
		permission.IpRanges = []types.IpRange{
			{
				CidrIp:      aws.String(fmt.Sprintf("%v/32", ipv4.String())),
				Description: description,
			},
		}
	} else {
		permission.Ipv6Ranges = []types.Ipv6Range{
			{
				CidrIpv6:    aws.String(fmt.Sprintf("%v/128", ip.String())),
				Description: description,
			},
		}
	}

	input := &ec2.AuthorizeSecurityGroupIngressInput{
		GroupId:       aws.String(sgId),
		IpPermissions: []types.IpPermission{permission},
	}

	_, err = ec2Client.AuthorizeSecurityGroupIngress(ctx, input)
	return err
}

func hasSshIngressRule(ctx context.Context, externalIP string,
	ec2Client *ec2.Client, sgId string) (bool, error) {
	return hasPortIngressRule(ctx, externalIP, "tcp", 22, ec2Client, sgId)
}

func hasPortIngressRule(ctx context.Context, externalIP string, protocol string,
	port int32, ec2Client *ec2.Client, sgId string) (bool, error) {

	ip, err := parseExternalIP(externalIP)
	if err != nil {
		return false, err
	}

	input := &ec2.DescribeSecurityGroupsInput{
		GroupIds: []string{sgId},
	}

	resp, err := ec2Client.DescribeSecurityGroups(ctx, input)
	if err != nil {
		return false, fmt.Errorf("failed to get security groups: %w", err)
	}

	for _, sg := range resp.SecurityGroups {
		for _, perm := range sg.IpPermissions {
			if portPermissionCoversIP(perm, ip, protocol, port) {
				return true, nil
			}
		}
	}

	return false, nil
}

func sshPermissionCoversIP(perm types.IpPermission, ip net.IP) bool {
	return portPermissionCoversIP(perm, ip, "tcp", 22)
}

func portPermissionCoversIP(perm types.IpPermission, ip net.IP, protocol string,
	port int32) bool {
	if !ipPermissionAllowsPort(perm, protocol, port) {
		return false
	}

	for _, ipRange := range perm.IpRanges {
		if cidrContainsIP(aws.ToString(ipRange.CidrIp), ip) {
			return true
		}
	}

	for _, ipv6Range := range perm.Ipv6Ranges {
		if cidrContainsIP(aws.ToString(ipv6Range.CidrIpv6), ip) {
			return true
		}
	}

	return false
}

func ipPermissionAllowsPort(perm types.IpPermission, wantedProtocol string,
	port int32) bool {
	actualProtocol := strings.ToLower(aws.ToString(perm.IpProtocol))
	if actualProtocol == "-1" {
		return true
	}
	if actualProtocol != wantedProtocol &&
		!(wantedProtocol == "tcp" && actualProtocol == "6") &&
		!(wantedProtocol == "udp" && actualProtocol == "17") {
		return false
	}
	if perm.FromPort == nil || perm.ToPort == nil {
		return false
	}

	return aws.ToInt32(perm.FromPort) <= port && aws.ToInt32(perm.ToPort) >= port
}

func cidrContainsIP(cidr string, ip net.IP) bool {
	_, ipNet, err := net.ParseCIDR(strings.TrimSpace(cidr))
	if err != nil {
		return false
	}

	return ipNet.Contains(ip)
}

func CheckOrAddSshIngressRule(awsCfg aws.Config, sgId string) error {
	ctx := context.Background()
	externalIP, err := ExternalIP(ctx)
	if err != nil {
		return err
	}
	return EnsureSSHIngress(ctx, awsCfg, sgId, externalIP)
}

// EnsureSSHIngress allows TCP port 22 from the given public IP if needed.
func EnsureSSHIngress(ctx context.Context, awsCfg aws.Config, sgId, externalIP string) error {
	ec2Client := ec2.NewFromConfig(awsCfg)
	host, err := os.Hostname()
	if err != nil {
		host = "localhost"
	}

	hasRule, err := hasSshIngressRule(ctx, externalIP, ec2Client, sgId)
	if err != nil {
		return err
	}
	if hasRule {
		return nil
	}

	return addSshIngressRule(ctx, host, externalIP, ec2Client, sgId)
}

// CheckOrAddVpnIngressRule allows WireGuard traffic from this host only.
//
// Deprecated: Use EnsureUDPIngress to prepare a caller-selected UDP port.
func CheckOrAddVpnIngressRule(awsCfg aws.Config, sgId string) error {
	ctx := context.Background()
	externalIP, err := ExternalIP(ctx)
	if err != nil {
		return err
	}
	return EnsureUDPIngress(ctx, awsCfg, sgId, externalIP, vpn.WireGuardPort)
}

// EnsureUDPIngress allows the requested UDP port from the given public IP if needed.
func EnsureUDPIngress(ctx context.Context, awsCfg aws.Config, sgId, externalIP string, port uint16) error {
	ec2Client := ec2.NewFromConfig(awsCfg)
	host, err := os.Hostname()
	if err != nil {
		host = "localhost"
	}

	hasRule, err := hasPortIngressRule(ctx, externalIP, "udp", int32(port), ec2Client, sgId)
	if err != nil {
		return err
	}
	if hasRule {
		return nil
	}

	return addPortIngressRule(ctx, host, externalIP, "udp", int32(port), fmt.Sprintf("UDP port %d", port), ec2Client, sgId)
}

func GetDefaultSecurityGroupIdWithClient(ec2Client *ec2.Client) (string, error) {
	return GetDefaultSecurityGroupID(context.Background(), ec2Client)
}

// GetDefaultSecurityGroupID finds the effective default security group.
func GetDefaultSecurityGroupID(ctx context.Context, ec2Client *ec2.Client) (string, error) {
	dryRun := false
	maxResults := int32(1000)
	descVpcsInput := &ec2.DescribeVpcsInput{
		DryRun:     &dryRun,
		MaxResults: &maxResults,
	}
	descVpcsOutput, err := ec2Client.DescribeVpcs(ctx, descVpcsInput)
	if err != nil {
		return "", err
	}
	var vpcId string
	for _, vpc := range descVpcsOutput.Vpcs {
		if !aws.ToBool(vpc.IsDefault) {
			continue
		}

		vpcId = aws.ToString(vpc.VpcId)
		break
	}
	if vpcId == "" {
		if len(descVpcsOutput.Vpcs) != 1 {
			return "", errNoDefaultVPC
		}
		// if there's only 1 VPC then it's the only reasonable choice even
		// if it is not EC2's notion of 'default VPC'
		vpcId = aws.ToString(descVpcsOutput.Vpcs[0].VpcId)
	}

	descSgInput := &ec2.DescribeSecurityGroupsInput{
		DryRun:     &dryRun,
		MaxResults: &maxResults,
	}
	descSgOutput, err := ec2Client.DescribeSecurityGroups(ctx, descSgInput)
	if err != nil {
		return "", err
	}

	numSgInVpc := 0
	foundDefaultSg := false
	var sgId string
	for _, sg := range descSgOutput.SecurityGroups {
		if aws.ToString(sg.VpcId) != vpcId {
			continue
		}
		numSgInVpc++
		sgId = aws.ToString(sg.GroupId)
		if aws.ToString(sg.GroupName) == "default" {
			foundDefaultSg = true
			break
		}
	}
	if !foundDefaultSg && numSgInVpc != 1 {
		return "", fmt.Errorf("Could not find default Security Group in vpc %v",
			vpcId)
	}

	return sgId, nil
}

type LookupVpcSgsSg struct {
	Id   string
	Name string
}

type LookupVpcSgsVpc struct {
	Id      string
	Default bool
	Sgs     map[string]*LookupVpcSgsSg
}

type LookupVpcSgsResult struct {
	Vpcs map[string]*LookupVpcSgsVpc
}

func LookupVpcSecurityGroups(awsCfg aws.Config) (LookupVpcSgsResult, error) {
	return LookupVpcSecurityGroupsWithContext(context.Background(), awsCfg)
}

// LookupVpcSecurityGroupsWithContext lists regional VPCs and their security groups.
func LookupVpcSecurityGroupsWithContext(ctx context.Context, awsCfg aws.Config) (LookupVpcSgsResult, error) {
	lookupVpcSgsResult := LookupVpcSgsResult{
		Vpcs: make(map[string]*LookupVpcSgsVpc),
	}

	ec2Client := ec2.NewFromConfig(awsCfg)

	dryRun := false
	maxResults := int32(1000)
	vpcPages := ec2.NewDescribeVpcsPaginator(ec2Client, &ec2.DescribeVpcsInput{
		DryRun:     &dryRun,
		MaxResults: &maxResults,
	})
	vpcTokens := make(map[string]bool)
	for vpcPages.HasMorePages() {
		page, err := vpcPages.NextPage(ctx)
		if err != nil {
			return lookupVpcSgsResult, err
		}
		for _, vpc := range page.Vpcs {
			vpcResult := &LookupVpcSgsVpc{
				Id:      aws.ToString(vpc.VpcId),
				Default: aws.ToBool(vpc.IsDefault),
				Sgs:     make(map[string]*LookupVpcSgsSg),
			}
			lookupVpcSgsResult.Vpcs[vpcResult.Id] = vpcResult
		}
		if token := aws.ToString(page.NextToken); token != "" {
			if vpcTokens[token] {
				return lookupVpcSgsResult, fmt.Errorf("describe VPCs: %w", errRepeatedPaginationToken)
			}
			vpcTokens[token] = true
		}
	}

	groupPages := ec2.NewDescribeSecurityGroupsPaginator(ec2Client, &ec2.DescribeSecurityGroupsInput{
		DryRun:     &dryRun,
		MaxResults: &maxResults,
	})
	groupTokens := make(map[string]bool)
	for groupPages.HasMorePages() {
		page, err := groupPages.NextPage(ctx)
		if err != nil {
			return lookupVpcSgsResult, err
		}
		for _, sg := range page.SecurityGroups {
			vpc := lookupVpcSgsResult.Vpcs[aws.ToString(sg.VpcId)]
			if vpc == nil {
				// This VPC may have been created since DescribeVpcs.
				continue
			}
			sgResult := &LookupVpcSgsSg{
				Id:   aws.ToString(sg.GroupId),
				Name: aws.ToString(sg.GroupName),
			}
			vpc.Sgs[sgResult.Id] = sgResult
		}
		if token := aws.ToString(page.NextToken); token != "" {
			if groupTokens[token] {
				return lookupVpcSgsResult, fmt.Errorf("describe security groups: %w", errRepeatedPaginationToken)
			}
			groupTokens[token] = true
		}
	}

	return lookupVpcSgsResult, ctx.Err()
}

type subnetCandidate struct {
	subnetId                string
	defaultForAz            bool
	mapPublicIpOnLaunch     bool
	availableIpAddressCount int32
}

func getVpcIdFromSecurityGroup(ctx context.Context, ec2Client *ec2.Client,
	sgId string) (string, error) {

	descIn := &ec2.DescribeSecurityGroupsInput{
		GroupIds: []string{sgId},
	}
	descOut, err := ec2Client.DescribeSecurityGroups(ctx, descIn)
	if err != nil {
		return "", err
	}
	if len(descOut.SecurityGroups) != 1 {
		return "", fmt.Errorf("expected 1 security group for %v, got %v",
			sgId, len(descOut.SecurityGroups))
	}

	return aws.ToString(descOut.SecurityGroups[0].VpcId), nil
}

func getSubnetIdsByAzForSecurityGroup(ctx context.Context,
	ec2Client *ec2.Client, sgId string) (map[string]string, error) {

	vpcId, err := getVpcIdFromSecurityGroup(ctx, ec2Client, sgId)
	if err != nil {
		return nil, err
	}
	if vpcId == "" {
		return nil, fmt.Errorf("security group %v is not associated with a VPC",
			sgId)
	}

	dryRun := false
	descIn := &ec2.DescribeSubnetsInput{
		DryRun: &dryRun,
		Filters: []types.Filter{
			{
				Name:   aws.String("vpc-id"),
				Values: []string{vpcId},
			},
			{
				Name:   aws.String("state"),
				Values: []string{"available"},
			},
		},
	}
	descOut, err := ec2Client.DescribeSubnets(ctx, descIn)
	if err != nil {
		return nil, err
	}

	subnetsByAz := make(map[string]subnetCandidate)
	for _, subnet := range descOut.Subnets {
		azName := aws.ToString(subnet.AvailabilityZone)
		subnetId := aws.ToString(subnet.SubnetId)
		if azName == "" || subnetId == "" {
			continue
		}

		candidate := subnetCandidate{
			subnetId:                subnetId,
			defaultForAz:            aws.ToBool(subnet.DefaultForAz),
			mapPublicIpOnLaunch:     aws.ToBool(subnet.MapPublicIpOnLaunch),
			availableIpAddressCount: aws.ToInt32(subnet.AvailableIpAddressCount),
		}
		existing, ok := subnetsByAz[azName]
		if !ok || isBetterSubnetCandidate(candidate, existing) {
			subnetsByAz[azName] = candidate
		}
	}

	if len(subnetsByAz) == 0 {
		return nil, fmt.Errorf("could not find available subnets in VPC %v for security group %v",
			vpcId, sgId)
	}

	subnetIdsByAz := make(map[string]string, len(subnetsByAz))
	for azName, subnet := range subnetsByAz {
		subnetIdsByAz[azName] = subnet.subnetId
	}

	return subnetIdsByAz, nil
}

func isBetterSubnetCandidate(candidate subnetCandidate,
	existing subnetCandidate) bool {

	if candidate.defaultForAz != existing.defaultForAz {
		return candidate.defaultForAz
	}
	if candidate.mapPublicIpOnLaunch != existing.mapPublicIpOnLaunch {
		return candidate.mapPublicIpOnLaunch
	}

	return candidate.availableIpAddressCount > existing.availableIpAddressCount
}

func GetAzNameFromSubnetId(ec2Client *ec2.Client, azMap map[string]string,
	subnetId string) (string, error) {

	azName, ok := azMap[subnetId]
	if ok {
		return azName, nil
	}

	dryRun := false
	descIn := &ec2.DescribeSubnetsInput{
		DryRun: &dryRun,
	}
	ctx := context.Background()
	descOut, err := ec2Client.DescribeSubnets(ctx, descIn)
	if err != nil {
		return "", err
	}

	for _, subnet := range descOut.Subnets {
		azMap[*subnet.SubnetId] = *subnet.AvailabilityZone
	}

	return azMap[subnetId], nil
}

// LookupSubnetAZs looks up the availability zones of the requested subnets in
// one regional query. Subnets and zones absent from the response are omitted.
func LookupSubnetAZs(ctx context.Context, cfg aws.Config, subnetIDs []string) (map[string]string, error) {
	zones := make(map[string]string)
	if len(subnetIDs) == 0 {
		return zones, ctx.Err()
	}
	pages := ec2.NewDescribeSubnetsPaginator(ec2.NewFromConfig(cfg), &ec2.DescribeSubnetsInput{
		Filters: []types.Filter{{Name: aws.String("subnet-id"), Values: subnetIDs}},
	})
	seenTokens := make(map[string]bool)
	for pages.HasMorePages() {
		page, err := pages.NextPage(ctx)
		if err != nil {
			return nil, err
		}
		for _, subnet := range page.Subnets {
			if id, zone := aws.ToString(subnet.SubnetId), aws.ToString(subnet.AvailabilityZone); id != "" && zone != "" {
				zones[id] = zone
			}
		}
		if token := aws.ToString(page.NextToken); token != "" {
			if seenTokens[token] {
				return nil, fmt.Errorf("describe subnets: %w", errRepeatedPaginationToken)
			}
			seenTokens[token] = true
		}
	}
	return zones, ctx.Err()
}

func getSubnetIdFromAzName(ec2Client *ec2.Client, azName string) (string, error) {
	dryRun := false
	descIn := &ec2.DescribeSubnetsInput{
		DryRun: &dryRun,
	}
	ctx := context.Background()
	descOut, err := ec2Client.DescribeSubnets(ctx, descIn)
	if err != nil {
		return "", err
	}

	for _, subnet := range descOut.Subnets {
		if azName == *subnet.AvailabilityZone {
			return *subnet.SubnetId, nil
		}
	}

	return "", fmt.Errorf("Could not find subnet for az:%v", azName)
}
