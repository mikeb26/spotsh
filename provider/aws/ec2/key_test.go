/* Copyright © 2022-2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package ec2

import (
	"context"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/service/ec2"

	"github.com/mikeb26/spotsh/provider/aws/internal/awstest"
)

func TestLookupKeys(t *testing.T) {
	ctx := context.Background()
	awsCfg := awstest.LoadConfigOrSkip(t)

	haveDefaultKey, err := HaveDefaultKeyPair(ctx, awsCfg)
	if err != nil {
		t.Fatalf("failed to test for default keypair: %v", err)
	}
	if !haveDefaultKey {
		ec2Client := ec2.NewFromConfig(awsCfg)
		err = CreateDefaultKeyPair(ctx, awsCfg, ec2Client)
		if err != nil {
			t.Fatalf("failed to create default keypair: %v", err)
		}
	}

	keyResults, err := LookupKeys(awsCfg)
	if err != nil {
		t.Fatalf("failed to lookup keys: %v", err)
	}

	defaultKeyPath, err := GetLocalDefaultKeyFile(awsCfg)
	if err != nil {
		t.Fatalf("failed to get default key file: %v", err)
	}
	foundSpotShKeyfile := false
	for keyId, key := range keyResults.Keys {
		if keyId != key.Id {
			t.Errorf("Unexpected KeyId %v vs %v", keyId, key.Id)
		}
		if !strings.Contains(keyId, "key-") {
			t.Fatalf("lookup returned unexpected key id: %v", keyId)
		}

		if key.LocalKeyFile == defaultKeyPath {
			foundSpotShKeyfile = true
		}
	}

	if !foundSpotShKeyfile {
		t.Errorf("Failed to find spotsh key")
	}
}
