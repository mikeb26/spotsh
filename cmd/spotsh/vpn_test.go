/* Copyright © 2022-2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package main

import (
	"context"
	"errors"
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/mikeb26/spotsh/provider/aws/ec2/spot"
)

func TestParseVpnArgs(t *testing.T) {
	for _, tt := range []struct {
		args             []string
		instance, action string
		verbose, fail    bool
	}{
		{[]string{"start"}, "", "start", false, false},
		{[]string{"-v", "--instance-id", "i-test", "start"}, "i-test", "start", true, false},
		{[]string{"start", "-v", "--instance-id", "i-test"}, "i-test", "start", true, false},
		{[]string{"--instance-id", "i-test", "STOP", "-v"}, "i-test", "stop", true, false},
		{[]string{"-v", "stop", "-v=false"}, "", "stop", false, false},
		{nil, "", "", false, true},
		{[]string{"-v", "invalid"}, "", "", true, true},
		{[]string{"stop", "extra"}, "", "stop", false, true},
		{[]string{"stop", "--bad"}, "", "stop", false, true},
	} {
		instance, action, verbose, err := parseVpnArgs(tt.args, io.Discard)
		if (err != nil) != tt.fail || instance != tt.instance || action != tt.action || verbose != tt.verbose {
			t.Errorf("%v: got %q %q %v %v", tt.args, instance, action, verbose, err)
		}
	}
}

type cancellingHTTPClient struct{}

func (cancellingHTTPClient) Do(req *http.Request) (*http.Response, error) {
	<-req.Context().Done()
	return nil, req.Context().Err()
}

func TestVpnTagUpdateHonorsContext(t *testing.T) {
	cfg := aws.Config{Region: "us-east-1", Credentials: aws.CredentialsProviderFunc(func(context.Context) (aws.Credentials, error) {
		return aws.Credentials{AccessKeyID: "test", SecretAccessKey: "test"}, nil
	}), HTTPClient: cancellingHTTPClient{}}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	err := spot.UpdateTagContext(ctx, cfg, "i-test", "test", "true")
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected deadline exceeded, got %v", err)
	}
}
