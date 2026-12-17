/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package microvm

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/lambdamicrovms"
	"github.com/aws/aws-sdk-go-v2/service/lambdamicrovms/types"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/smithy-go"

	"github.com/mikeb26/spotsh/provider/aws/lambda/microvm/internal/ports"
)

const recipeTag = "spotsh:recipe-version"

func waitInterval(ctx context.Context, delay time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(delay):
		return nil
	}
}

func (r imageRecipe) upload(ctx context.Context, svc *s3.Client, l buildLocation, resources buildResources) (string, error) {
	key := fmt.Sprintf("%s%x.zip", artifactPrefix, r.digest)
	upload := &s3.PutObjectInput{
		Bucket: &resources.Bucket, Key: &key, ContentType: aws.String("application/zip"),
		IfNoneMatch: aws.String("*"), ChecksumSHA256: aws.String(base64.StdEncoding.EncodeToString(r.digest)),
	}
	if resources.ManageBucket {
		upload.ExpectedBucketOwner = &l.account
	}
	for attempt := 0; ; attempt++ {
		upload.Body = io.NewSectionReader(r.archive, 0, r.archive.Size())
		_, err := svc.PutObject(ctx, upload)
		if err == nil || apiErrorIs(err, "PreconditionFailed") {
			return "s3://" + resources.Bucket + "/" + key, nil
		}
		// S3 can return 409 while a concurrent conditional write is committing.
		if attempt >= 4 || !apiErrorIs(err, "ConditionalRequestConflict") {
			return "", fmt.Errorf("uploading the MicroVM build archive: %w", err)
		}
		if err := waitInterval(ctx, time.Second); err != nil {
			return "", err
		}
	}
}

func (r imageRecipe) create(ctx context.Context, cfg aws.Config, svc *lambdamicrovms.Client, l buildLocation, resources buildResources, progress io.Writer) error {
	fmt.Fprintln(progress, "Uploading the MicroVM build archive to S3...")
	uri, err := r.upload(ctx, s3.NewFromConfig(cfg), l, resources)
	if err != nil {
		return err
	}
	token := sha256.Sum256([]byte(r.name + "|" + uri + "|" + resources.RoleARN))
	input := &lambdamicrovms.CreateMicrovmImageInput{
		Name:         &r.name,
		ClientToken:  aws.String(fmt.Sprintf("%x", token)),
		BuildRoleArn: &resources.RoleARN,
		BaseImageArn: aws.String(fmt.Sprintf("arn:%s:lambda:%s:aws:microvm-image:al2023-1", l.partition, l.region)),
		CodeArtifact: &types.CodeArtifactMemberUri{Value: uri},
		Tags:         map[string]string{ownerTag: "spotsh", recipeTag: r.version},
		Hooks: &types.Hooks{
			Port:              aws.Int32(ports.Hooks),
			MicrovmImageHooks: &types.MicrovmImageHooks{Ready: types.HookStateEnabled},
			MicrovmHooks: &types.MicrovmHooks{
				Run: types.HookStateEnabled,
				// The guest generates fresh SSH host keys and starts sshd after restore.
				RunTimeoutInSeconds: aws.Int32(60),
			},
		},
	}

	// A newly created role can be readable through IAM before Lambda can assume it.
	deadline := time.Now().Add(time.Minute)
	fmt.Fprintf(progress, "Creating MicroVM image %s...\n", r.name)
	for {
		_, err := svc.CreateMicrovmImage(ctx, input)
		if err == nil || apiErrorIs(err, "ConflictException") {
			// In either case the caller reads the image back and checks its tags.
			return nil
		}
		if !resources.ManageRole || !rolePropagating(err) || time.Now().After(deadline) {
			return fmt.Errorf("starting MicroVM image build %s: %w", r.name, err)
		}
		if err := waitInterval(ctx, 2*time.Second); err != nil {
			return err
		}
	}
}

func rolePropagating(err error) bool {
	var e smithy.APIError
	if !errors.As(err, &e) || (e.ErrorCode() != "ValidationException" && e.ErrorCode() != "AccessDeniedException") {
		return false
	}
	message := strings.ToLower(e.ErrorMessage())
	return strings.Contains(message, "role") && (strings.Contains(message, "cannot be assumed") || strings.Contains(message, "cannot assume") || strings.Contains(message, "unable to assume"))
}
