/* Copyright © 2022-2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package ec2

import (
	"context"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ec2/types"

	"github.com/mikeb26/spotsh"
	"github.com/mikeb26/spotsh/provider/aws/internal/awstest"
)

func TestLookupImages(t *testing.T) {
	awsCfg := awstest.LoadConfigOrSkip(t)

	imageResults, err := LookupImages(awsCfg)
	if err != nil {
		t.Fatalf("Failed to lookup images: %v", err)
	}

	awsOwnedCount := 0
	for imageId, image := range imageResults.Images {
		if imageId != image.Id {
			t.Errorf("image id inconsistency key %v value %v", imageId,
				image.Id)
		}
		if image.Ownership == "aws" {
			awsOwnedCount++
		}
	}

	if awsOwnedCount != 0 {
		t.Errorf("LookupImages returned %v aws images but expecting %v",
			awsOwnedCount, 0)
	}
}

func TestInstanceIdTab(t *testing.T) {
	if len(imageIdTab) < int(spotsh.OsInvalid) {
		t.Fatalf("imageIdTab is missing OS entry")
	}

	for idx := 0; idx < int(spotsh.OsInvalid); idx++ {
		os := spotsh.OperatingSystem(idx)

		if imageIdTab[idx].os != os {
			t.Fatalf("imageIdTab entry mismatch expecting %v have %v", os,
				imageIdTab[idx].os)
		}
	}
}

func TestSsmParam(t *testing.T) {
	ctx := context.Background()
	awsCfg := awstest.LoadConfigOrSkip(t)

	for idx := int(spotsh.OsNone) + 1; idx < int(spotsh.OsInvalid); idx++ {
		os := spotsh.OperatingSystem(idx)

		amiId, _, err := GetLatestAmi(ctx, awsCfg, os)
		if err != nil {
			t.Fatalf("get latest ami for %v failed: %v", os, err)
		}
		if !strings.Contains(amiId, "ami-") {
			t.Fatalf("get latest ami for %v returned unexpected id: %v",
				os, amiId)
		}
	}
}

func TestGetLatestAmiIdFromImages(t *testing.T) {
	images := []types.Image{
		{
			ImageId:      aws.String("ami-older"),
			CreationDate: aws.String("2026-01-01T00:00:00.000Z"),
		},
		{
			ImageId:      aws.String("ami-newer"),
			CreationDate: aws.String("2026-02-01T00:00:00.000Z"),
		},
		{
			ImageId:      aws.String("ami-missing-date"),
			CreationDate: nil,
		},
	}

	amiId := getLatestAmiIdFromImages(images)
	if amiId != "ami-newer" {
		t.Fatalf("expected latest ami ami-newer, got %v", amiId)
	}
}
