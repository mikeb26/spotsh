/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package microvm

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net"
	"regexp"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/aws/arn"
	"github.com/aws/aws-sdk-go-v2/service/sts"

	"github.com/mikeb26/spotsh/provider"
)

// buildResources records both the selected resources and which ones spotsh may
// provision. A user can select an existing resource without granting write
// access to its configuration.
type buildResources struct {
	Bucket       string
	RoleARN      string
	ManageBucket bool `json:",omitempty"`
	ManageRole   bool `json:",omitempty"`
}

type buildLocation struct {
	partition, account string
	region             provider.RegionID
}

var accountID = regexp.MustCompile(`^[0-9]{12}$`)

func callerLocation(ctx context.Context, cfg aws.Config) (buildLocation, error) {
	id, err := sts.NewFromConfig(cfg).GetCallerIdentity(ctx, &sts.GetCallerIdentityInput{})
	if err != nil {
		return buildLocation{}, fmt.Errorf("identifying the MicroVM image account: %w", err)
	}
	a, err := arn.Parse(aws.ToString(id.Arn))
	if err != nil || a.Partition == "" || !accountID.MatchString(a.AccountID) || a.AccountID != aws.ToString(id.Account) {
		return buildLocation{}, errInvalidCallerIdentity
	}
	return buildLocation{partition: a.Partition, account: a.AccountID, region: provider.RegionID(cfg.Region)}, nil
}

func (l buildLocation) accountKey() string { return l.partition + "/" + l.account }

func (l buildLocation) roleName() string { return "spotsh-microvm-build-" + string(l.region) }

func (l buildLocation) imageARN(name string) string {
	return fmt.Sprintf("arn:%s:lambda:%s:%s:microvm-image:%s", l.partition, l.region, l.account, name)
}

var bucketName = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{1,61}[a-z0-9]$`)

func (l buildLocation) resources(saved buildResources) (buildResources, error) {
	if saved.Bucket == "" || saved.ManageBucket {
		sum := sha256.Sum256([]byte(l.accountKey()))
		saved.Bucket = fmt.Sprintf("spotsh-microvm-%s-%x", l.region, sum[:8])
		saved.ManageBucket = true
	}
	if !bucketName.MatchString(saved.Bucket) || strings.Contains(saved.Bucket, "..") || net.ParseIP(saved.Bucket) != nil {
		return buildResources{}, errInvalidBucket
	}
	if saved.RoleARN == "" || saved.ManageRole {
		saved.RoleARN = fmt.Sprintf("arn:%s:iam::%s:role/spotsh/%s", l.partition, l.account, l.roleName())
		saved.ManageRole = true
	}
	role, err := arn.Parse(saved.RoleARN)
	if err != nil || role.Partition != l.partition || role.Service != "iam" || role.Region != "" ||
		role.AccountID != l.account || !strings.HasPrefix(role.Resource, "role/") || strings.HasSuffix(role.Resource, "/") {
		return buildResources{}, errInvalidBuildRole
	}
	return saved, nil
}
