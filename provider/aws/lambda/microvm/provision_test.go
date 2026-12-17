/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package microvm

import (
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/mikeb26/spotsh/provider"
)

type resourceAPI struct {
	t        *testing.T
	location buildLocation
	defaults buildResources

	mu                 sync.Mutex
	requests           []string
	bucket, private    bool
	bucketRegion       string
	bucketHeadStatus   int
	bucketCreateError  string
	trust, policy      string
	roleTag            string
	roleCreateConflict bool
}

func newResourceAPI(t *testing.T, region string) *resourceAPI {
	t.Helper()
	l := buildLocation{partition: "aws", account: "000000000000", region: provider.RegionID(region)}
	r, err := l.resources(buildResources{})
	if err != nil {
		t.Fatal(err)
	}
	return &resourceAPI{t: t, location: l, defaults: r, bucketRegion: region, roleTag: "spotsh"}
}

func (a *resourceAPI) serve(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if r.Method == http.MethodPost && r.URL.Path == "/" {
		a.query(w, r)
		return
	}
	if strings.Trim(r.URL.Path, "/") != a.defaults.Bucket {
		a.t.Errorf("unexpected %s %s", r.Method, r.URL)
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	switch {
	case r.Method == http.MethodHead:
		a.requests = append(a.requests, "HeadBucket")
		var owner string
		if a.defaults.ManageBucket {
			owner = a.location.account
		}
		if r.Header.Get("X-Amz-Expected-Bucket-Owner") != owner {
			a.t.Error("incorrect expected owner on HeadBucket")
		}
		if a.bucketHeadStatus != 0 {
			w.WriteHeader(a.bucketHeadStatus)
			return
		}
		if !a.bucket {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("x-amz-bucket-region", a.bucketRegion)
	case r.URL.Query().Has("publicAccessBlock") && r.Method == http.MethodGet:
		a.requests = append(a.requests, "GetPublicAccessBlock")
		a.checkManagedBucket(r)
		if !a.private {
			w.WriteHeader(http.StatusNotFound)
			io.WriteString(w, `<Error><Code>NoSuchPublicAccessBlockConfiguration</Code></Error>`)
			return
		}
		io.WriteString(w, `<PublicAccessBlockConfiguration><BlockPublicAcls>true</BlockPublicAcls><BlockPublicPolicy>true</BlockPublicPolicy><IgnorePublicAcls>true</IgnorePublicAcls><RestrictPublicBuckets>true</RestrictPublicBuckets></PublicAccessBlockConfiguration>`)
	case r.URL.Query().Has("publicAccessBlock") && r.Method == http.MethodPut:
		a.requests = append(a.requests, "PutPublicAccessBlock")
		a.checkManagedBucket(r)
		type publicAccessBlock struct{ BlockPublicAcls, BlockPublicPolicy, IgnorePublicAcls, RestrictPublicBuckets bool }
		var protection publicAccessBlock
		if err := xml.NewDecoder(r.Body).Decode(&protection); err != nil || !protection.BlockPublicAcls || !protection.BlockPublicPolicy || !protection.IgnorePublicAcls || !protection.RestrictPublicBuckets {
			a.t.Error("incomplete public access block", err)
		}
		a.private = true
	case r.Method == http.MethodPut:
		a.requests = append(a.requests, "CreateBucket")
		if !a.defaults.ManageBucket || r.Header.Get("X-Amz-Object-Ownership") != "BucketOwnerEnforced" {
			a.t.Error("expected a managed bucket with bucket owner enforcement")
		}
		body, _ := io.ReadAll(r.Body)
		if a.location.region == "us-east-1" && len(body) != 0 || a.location.region != "us-east-1" && !strings.Contains(string(body), "<LocationConstraint>"+string(a.location.region)+"</LocationConstraint>") {
			a.t.Errorf("wrong bucket location request: %s", body)
		}
		if a.bucketCreateError == "" || a.bucketCreateError == "OperationAborted" || a.bucketCreateError == "BucketAlreadyOwnedByYou" {
			a.bucket = true
		}
		if a.bucketCreateError != "" {
			w.WriteHeader(http.StatusConflict)
			fmt.Fprintf(w, "<Error><Code>%s</Code></Error>", a.bucketCreateError)
		}
	default:
		a.t.Errorf("unexpected bucket request %s %s", r.Method, r.URL)
		w.WriteHeader(http.StatusBadRequest)
	}
}

func (a *resourceAPI) checkManagedBucket(r *http.Request) {
	a.t.Helper()
	if !a.defaults.ManageBucket || r.Header.Get("X-Amz-Expected-Bucket-Owner") != a.location.account {
		a.t.Error("expected public access block request for managed bucket with an owner check")
	}
}

func (a *resourceAPI) query(w http.ResponseWriter, r *http.Request) {
	action := r.FormValue("Action")
	a.requests = append(a.requests, action)
	missing := func() {
		w.WriteHeader(http.StatusNotFound)
		io.WriteString(w, `<ErrorResponse><Error><Code>NoSuchEntity</Code></Error></ErrorResponse>`)
	}
	var result string
	switch action {
	case "GetCallerIdentity":
		result = fmt.Sprintf("<Account>%s</Account><Arn>arn:aws:sts::%s:assumed-role/test/session</Arn>", a.location.account, a.location.account)
	case "GetRole":
		if a.trust == "" {
			missing()
			return
		}
		result = fmt.Sprintf("<Role><Arn>%s</Arn><AssumeRolePolicyDocument>%s</AssumeRolePolicyDocument><Tags><member><Key>%s</Key><Value>%s</Value></member></Tags></Role>", a.defaults.RoleARN, url.PathEscape(a.trust), ownerTag, a.roleTag)
	case "CreateRole":
		if r.FormValue("RoleName") != a.location.roleName() || r.FormValue("Path") != "/spotsh/" || r.FormValue("Tags.member.1.Key") != ownerTag ||
			r.FormValue("Tags.member.1.Value") != "spotsh" || r.FormValue("AssumeRolePolicyDocument") != lambdaTrust {
			a.t.Error("incorrect role creation parameters")
		}
		a.trust = r.FormValue("AssumeRolePolicyDocument")
		if a.roleCreateConflict {
			w.WriteHeader(http.StatusConflict)
			io.WriteString(w, `<ErrorResponse><Error><Code>EntityAlreadyExists</Code></Error></ErrorResponse>`)
			return
		}
	case "UpdateAssumeRolePolicy":
		a.trust = r.FormValue("PolicyDocument")
	case "GetRolePolicy":
		if a.policy == "" {
			missing()
			return
		}
		result = fmt.Sprintf("<PolicyDocument>%s</PolicyDocument>", url.PathEscape(a.policy))
	case "PutRolePolicy":
		a.policy = r.FormValue("PolicyDocument")
		for _, permission := range []string{"s3:GetObject", a.defaults.Bucket + "/spotsh/microvm/*", "logs:CreateLogGroup", "logs:CreateLogStream", "logs:PutLogEvents", "/aws/lambda-microvms/spotsh-"} {
			if !strings.Contains(a.policy, permission) {
				a.t.Errorf("build policy missing %s", permission)
			}
		}
	default:
		a.t.Errorf("unexpected action %q", action)
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	fmt.Fprintf(w, "<%sResponse><%sResult>%s</%sResult></%sResponse>", action, action, result, action, action)
}

func (a *resourceAPI) assertRequests(want ...string) {
	a.t.Helper()
	a.mu.Lock()
	defer a.mu.Unlock()
	if !slices.Equal(a.requests, want) {
		a.t.Errorf("requests = %v, want %v", a.requests, want)
	}
}

func (a *resourceAPI) provision() error {
	a.t.Helper()
	localLambda(a.t, a.serve)
	ctx := a.t.Context()
	cfg, err := regionalConfig(ctx, a.location.region)
	if err != nil {
		return err
	}
	location, err := callerLocation(ctx, cfg)
	if err != nil {
		return err
	}
	return location.provision(ctx, cfg, a.defaults, io.Discard)
}

func TestBuildResourceProvisionAndReuse(t *testing.T) {
	for _, region := range []string{testRegion, "eu-west-1"} {
		t.Run(region, func(t *testing.T) {
			api := newResourceAPI(t, region)
			localLambda(t, api.serve)
			cfg, err := regionalConfig(t.Context(), api.location.region)
			if err != nil {
				t.Fatal(err)
			}
			for attempt := range 2 {
				location, err := callerLocation(t.Context(), cfg)
				if err != nil || location != api.location {
					t.Fatalf("caller location: %v, %v", location, err)
				}
				resources, err := location.resources(buildResources{})
				if err != nil {
					t.Fatal(err)
				}
				var progress strings.Builder
				if err := location.provision(t.Context(), cfg, resources, &progress); err != nil {
					t.Fatal(err)
				}
				if attempt > 0 && progress.Len() != 0 {
					t.Fatalf("reported changes to existing build resources: %s", progress.String())
				}
			}
			api.assertRequests(
				"GetCallerIdentity", "HeadBucket", "CreateBucket", "HeadBucket", "GetPublicAccessBlock", "PutPublicAccessBlock",
				"GetRole", "CreateRole", "GetRole", "GetRolePolicy", "PutRolePolicy",
				"GetCallerIdentity", "HeadBucket", "GetPublicAccessBlock", "GetRole", "GetRolePolicy",
			)
		})
	}
}

func TestBuildResourceConcurrentCreators(t *testing.T) {
	for _, code := range []string{"BucketAlreadyOwnedByYou", "OperationAborted"} {
		t.Run(code, func(t *testing.T) {
			api := newResourceAPI(t, testWest)
			api.bucketCreateError = code
			api.roleCreateConflict = true
			if err := api.provision(); err != nil {
				t.Fatal(err)
			}
			api.assertRequests(
				"GetCallerIdentity", "HeadBucket", "CreateBucket", "HeadBucket", "GetPublicAccessBlock", "PutPublicAccessBlock",
				"GetRole", "CreateRole", "GetRole", "GetRolePolicy", "PutRolePolicy",
			)
		})
	}
}

func TestBuildResourceBucketCollision(t *testing.T) {
	api := newResourceAPI(t, testRegion)
	api.bucketCreateError = "BucketAlreadyExists"
	if err := api.provision(); !apiErrorIs(err, "BucketAlreadyExists") {
		t.Fatalf("error = %v, want BucketAlreadyExists", err)
	}
	api.assertRequests("GetCallerIdentity", "HeadBucket", "CreateBucket")
}

func TestBuildResourceBucketOwnerMismatch(t *testing.T) {
	api := newResourceAPI(t, testRegion)
	api.bucketHeadStatus = http.StatusForbidden
	if err := api.provision(); !apiErrorIs(err, "Forbidden") {
		t.Fatalf("error = %v, want Forbidden", err)
	}
	api.assertRequests("GetCallerIdentity", "HeadBucket")
}

func TestBuildResourceBucketWrongRegion(t *testing.T) {
	api := newResourceAPI(t, testRegion)
	api.bucket = true
	api.bucketRegion = testWest
	if err := api.provision(); err == nil || !strings.Contains(err.Error(), "artifact bucket is in us-west-2, expected us-east-1") {
		t.Fatalf("error = %v, want region mismatch", err)
	}
	api.assertRequests("GetCallerIdentity", "HeadBucket")
}

func TestBuildResourceBucketMissingRegion(t *testing.T) {
	api := newResourceAPI(t, testRegion)
	api.bucket = true
	api.bucketRegion = ""
	if err := api.provision(); !errors.Is(err, errMissingBucketRegion) {
		t.Fatalf("error = %v, want missing bucket region", err)
	}
	api.assertRequests("GetCallerIdentity", "HeadBucket")
}

func TestBuildResourceRoleCollision(t *testing.T) {
	api := newResourceAPI(t, testRegion)
	api.bucket, api.private = true, true
	api.roleTag = "customer"
	api.trust = "{}"
	if err := api.provision(); !errors.Is(err, errUnmanagedBuildRole) {
		t.Fatalf("error = %v, want unmanaged role", err)
	}
	api.assertRequests("GetCallerIdentity", "HeadBucket", "GetPublicAccessBlock", "GetRole")
}

func TestBuildResourceSuppliedResources(t *testing.T) {
	api := newResourceAPI(t, testRegion)
	api.bucket = true
	api.defaults.Bucket = "customer-artifact-bucket"
	api.defaults.RoleARN = "arn:aws:iam::000000000000:role/customer-build-role"
	api.defaults.ManageBucket, api.defaults.ManageRole = false, false
	if err := api.provision(); err != nil {
		t.Fatal(err)
	}
	api.assertRequests("GetCallerIdentity", "HeadBucket")
}

func TestBuildResourceManagedRoleWithSuppliedBucket(t *testing.T) {
	api := newResourceAPI(t, testRegion)
	api.bucket = true
	api.defaults.Bucket = "customer-artifact-bucket"
	api.defaults.ManageBucket = false
	api.trust, api.policy = "{}", "{}"
	if err := api.provision(); err != nil {
		t.Fatal(err)
	}
	api.assertRequests("GetCallerIdentity", "HeadBucket", "GetRole", "UpdateAssumeRolePolicy", "GetRolePolicy", "PutRolePolicy")
}
