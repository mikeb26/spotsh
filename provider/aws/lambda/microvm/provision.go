/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package microvm

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"reflect"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/iam"
	iamtypes "github.com/aws/aws-sdk-go-v2/service/iam/types"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/smithy-go"
)

const artifactPrefix = "spotsh/microvm/"
const ownerTag = "spotsh:managed-by"

func apiErrorIs(err error, code string) bool {
	var e smithy.APIError
	return errors.As(err, &e) && e.ErrorCode() == code
}

func (l buildLocation) provision(ctx context.Context, cfg aws.Config, resources buildResources, progress io.Writer) error {
	if err := l.ensureBucket(ctx, s3.NewFromConfig(cfg), resources, progress); err != nil {
		return fmt.Errorf("preparing the regional MicroVM artifact bucket: %w", err)
	}
	if resources.ManageRole {
		if err := l.ensureRole(ctx, iam.NewFromConfig(cfg), resources, progress); err != nil {
			return fmt.Errorf("preparing the MicroVM build role: %w", err)
		}
	}
	return nil
}

func (l buildLocation) ensureBucket(ctx context.Context, svc *s3.Client, r buildResources, progress io.Writer) error {
	head := &s3.HeadBucketInput{Bucket: &r.Bucket}
	if r.ManageBucket {
		head.ExpectedBucketOwner = &l.account
	}
	bucket, err := svc.HeadBucket(ctx, head)
	if apiErrorIs(err, "NotFound") && r.ManageBucket {
		create := &s3.CreateBucketInput{Bucket: &r.Bucket, ObjectOwnership: s3types.ObjectOwnershipBucketOwnerEnforced}
		if l.region != "us-east-1" {
			create.CreateBucketConfiguration = &s3types.CreateBucketConfiguration{LocationConstraint: s3types.BucketLocationConstraint(l.region)}
		}
		fmt.Fprintf(progress, "Creating S3 bucket %s for the build archive...\n", r.Bucket)
		_, err = svc.CreateBucket(ctx, create)
		if err != nil && !apiErrorIs(err, "BucketAlreadyOwnedByYou") && !apiErrorIs(err, "OperationAborted") {
			return err
		}
		// A concurrent creator may have won. Verify ownership and region before
		// changing any bucket configuration or uploading an artifact.
		bucket, err = s3.NewBucketExistsWaiter(svc).WaitForOutput(ctx, head, time.Minute)
	}
	if err != nil {
		return err
	}
	region := aws.ToString(bucket.BucketRegion)
	if region == "" {
		return errMissingBucketRegion
	}
	if region != string(l.region) {
		return fmt.Errorf("artifact bucket is in %s, expected %s", region, l.region)
	}
	if !r.ManageBucket {
		return nil
	}
	block, err := svc.GetPublicAccessBlock(ctx, &s3.GetPublicAccessBlockInput{Bucket: &r.Bucket, ExpectedBucketOwner: &l.account})
	if err != nil && !apiErrorIs(err, "NoSuchPublicAccessBlockConfiguration") {
		return err
	}
	if err == nil && block.PublicAccessBlockConfiguration != nil {
		p := block.PublicAccessBlockConfiguration
		if aws.ToBool(p.BlockPublicAcls) && aws.ToBool(p.BlockPublicPolicy) && aws.ToBool(p.IgnorePublicAcls) && aws.ToBool(p.RestrictPublicBuckets) {
			return nil
		}
	}
	fmt.Fprintln(progress, "Enabling S3 Block Public Access on the artifact bucket...")
	_, err = svc.PutPublicAccessBlock(ctx, &s3.PutPublicAccessBlockInput{
		Bucket: &r.Bucket, ExpectedBucketOwner: &l.account,
		PublicAccessBlockConfiguration: &s3types.PublicAccessBlockConfiguration{
			BlockPublicAcls: aws.Bool(true), BlockPublicPolicy: aws.Bool(true), IgnorePublicAcls: aws.Bool(true), RestrictPublicBuckets: aws.Bool(true),
		},
	})
	return err
}

const lambdaTrust = `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":{"Service":"lambda.amazonaws.com"},"Action":"sts:AssumeRole"}]}`

func (l buildLocation) permissions(bucket string) string {
	return fmt.Sprintf(`{"Version":"2012-10-17","Statement":[
		{"Effect":"Allow","Action":"s3:GetObject","Resource":"arn:%s:s3:::%s/%s*"},
		{"Effect":"Allow","Action":["logs:CreateLogGroup","logs:CreateLogStream","logs:PutLogEvents"],"Resource":"arn:%s:logs:%s:%s:log-group:/aws/lambda-microvms/spotsh-*"}
	]}`, l.partition, bucket, artifactPrefix, l.partition, l.region, l.account)
}

// IAM returns URL-encoded policy documents from its query API.
func samePolicy(encoded *string, want string) bool {
	raw, err := url.PathUnescape(aws.ToString(encoded))
	var a, b any
	return err == nil && json.Unmarshal([]byte(raw), &a) == nil && json.Unmarshal([]byte(want), &b) == nil && reflect.DeepEqual(a, b)
}

func (l buildLocation) ensureRole(ctx context.Context, svc *iam.Client, r buildResources, progress io.Writer) error {
	name := l.roleName()
	get := &iam.GetRoleInput{RoleName: &name}
	found, err := svc.GetRole(ctx, get)
	if apiErrorIs(err, "NoSuchEntity") {
		fmt.Fprintf(progress, "Creating IAM role %s for the image build...\n", name)
		_, err = svc.CreateRole(ctx, &iam.CreateRoleInput{
			RoleName: &name, Path: aws.String("/spotsh/"), AssumeRolePolicyDocument: aws.String(lambdaTrust),
			Tags: []iamtypes.Tag{{Key: aws.String(ownerTag), Value: aws.String("spotsh")}},
		})
		if err != nil && !apiErrorIs(err, "EntityAlreadyExists") {
			return err
		}
		found, err = iam.NewRoleExistsWaiter(svc).WaitForOutput(ctx, get, time.Minute)
	}
	if err != nil {
		return err
	}
	if found.Role == nil || aws.ToString(found.Role.Arn) != r.RoleARN || !ownedRole(found.Role.Tags) {
		return errUnmanagedBuildRole
	}
	if !samePolicy(found.Role.AssumeRolePolicyDocument, lambdaTrust) {
		fmt.Fprintln(progress, "Updating the IAM build role to trust Lambda...")
		_, err := svc.UpdateAssumeRolePolicy(ctx, &iam.UpdateAssumeRolePolicyInput{RoleName: &name, PolicyDocument: aws.String(lambdaTrust)})
		if err != nil {
			return err
		}
	}
	// One policy per selected bucket lets builds using different saved choices
	// share a regional role without replacing one another's read permission.
	sum := sha256.Sum256([]byte(r.Bucket))
	policyName := fmt.Sprintf("spotsh-artifacts-%x", sum[:8])
	want := l.permissions(r.Bucket)
	policy, err := svc.GetRolePolicy(ctx, &iam.GetRolePolicyInput{RoleName: &name, PolicyName: &policyName})
	if err == nil && samePolicy(policy.PolicyDocument, want) {
		return nil
	}
	if err != nil && !apiErrorIs(err, "NoSuchEntity") {
		return err
	}
	fmt.Fprintln(progress, "Granting the build role access to the S3 archive and CloudWatch Logs...")
	_, err = svc.PutRolePolicy(ctx, &iam.PutRolePolicyInput{RoleName: &name, PolicyName: &policyName, PolicyDocument: &want})
	return err
}

func ownedRole(tags []iamtypes.Tag) bool {
	for _, tag := range tags {
		if aws.ToString(tag.Key) == ownerTag && aws.ToString(tag.Value) == "spotsh" {
			return true
		}
	}
	return false
}
