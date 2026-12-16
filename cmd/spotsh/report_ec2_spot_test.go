/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package main

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mikeb26/spotsh/internal/config"
	"github.com/mikeb26/spotsh/provider/aws/ec2/spot"
)

func newSpotReportCLI(t *testing.T, handle func(http.ResponseWriter, *http.Request, string)) (cli, *bytes.Buffer) {
	t.Helper()
	c, _, out, _ := newDispatchFixture(t)
	path, err := config.ProviderPath(spot.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`{"DefaultRegion":"us-west-2","InstanceTypes":["c6a.large","c6a.xlarge"]}`), 0600); err != nil {
		t.Fatal(err)
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		scope := strings.Split(r.Header.Get("Authorization"), "/")
		if err := r.ParseForm(); err != nil || len(scope) < 4 {
			t.Errorf("invalid signed EC2 request: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		handle(w, r, scope[2])
	}))
	t.Cleanup(server.Close)
	t.Setenv("AWS_ACCESS_KEY_ID", "fixture-key")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "fixture-secret")
	t.Setenv("AWS_SESSION_TOKEN", "")
	t.Setenv("AWS_PROFILE", "")
	t.Setenv("AWS_REGION", "us-east-1")
	t.Setenv("AWS_ENDPOINT_URL_EC2", server.URL)
	c.checkUpgrade = nil
	return c, out
}

const twoReportRegions = `<DescribeRegionsResponse><regionInfo>
<item><regionName>us-west-2</regionName></item><item><regionName>us-east-1</regionName></item>
</regionInfo></DescribeRegionsResponse>`

func unexpectedEC2Action(t *testing.T, w http.ResponseWriter, action string) {
	t.Errorf("unexpected EC2 action %q", action)
	w.WriteHeader(http.StatusBadRequest)
}

func denyEC2Action(w http.ResponseWriter) {
	w.WriteHeader(http.StatusForbidden)
	fmt.Fprint(w, "<Response><Errors><Error><Code>UnauthorizedOperation</Code></Error></Errors></Response>")
}
