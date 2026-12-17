/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package ec2

import (
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"testing"
)

func TestLookupVpcSecurityGroupsOffline(t *testing.T) {
	for _, mode := range []string{"success", "denied", "repeated token"} {
		t.Run(mode, func(t *testing.T) {
			cfg := regionalImageTestConfig(t, func(w http.ResponseWriter, r *http.Request) {
				action := r.Form.Get("Action")
				token := r.Form.Get("NextToken")
				switch {
				case action == "DescribeVpcs" && token == "":
					fmt.Fprint(w, `<DescribeVpcsResponse><vpcSet><item><vpcId>vpc-first</vpcId><isDefault>true</isDefault></item></vpcSet><nextToken>p2</nextToken></DescribeVpcsResponse>`)
				case action == "DescribeVpcs" && token == "p2":
					fmt.Fprint(w, `<DescribeVpcsResponse><vpcSet><item><vpcId>vpc-second</vpcId></item></vpcSet></DescribeVpcsResponse>`)
				case action == "DescribeSecurityGroups" && token == "":
					fmt.Fprint(w, `<DescribeSecurityGroupsResponse><securityGroupInfo><item><vpcId>vpc-first</vpcId><groupId>sg-first</groupId><groupName>default</groupName></item></securityGroupInfo><nextToken>p2</nextToken></DescribeSecurityGroupsResponse>`)
				case action == "DescribeSecurityGroups" && token == "p2":
					switch mode {
					case "denied":
						writeRegionalImageError(w)
					case "repeated token":
						fmt.Fprint(w, `<DescribeSecurityGroupsResponse><nextToken>p2</nextToken></DescribeSecurityGroupsResponse>`)
					default:
						fmt.Fprint(w, `<DescribeSecurityGroupsResponse><securityGroupInfo><item><vpcId>vpc-second</vpcId><groupId>sg-second</groupId><groupName>work</groupName></item><item><vpcId>vpc-new</vpcId><groupId>sg-new</groupId></item></securityGroupInfo></DescribeSecurityGroupsResponse>`)
					}
				default:
					t.Errorf("unexpected EC2 request %s with token %q", action, token)
					w.WriteHeader(http.StatusBadRequest)
				}
			})
			result, err := LookupVpcSecurityGroupsWithContext(t.Context(), cfg)
			switch mode {
			case "denied":
				if !isRegionalImageDenied(err) {
					t.Fatalf("later page error = %v, want UnauthorizedOperation", err)
				}
			case "repeated token":
				if !errors.Is(err, errRepeatedPaginationToken) {
					t.Fatalf("later page error = %v, want repeated pagination token", err)
				}
			default:
				want := LookupVpcSgsResult{Vpcs: map[string]*LookupVpcSgsVpc{
					"vpc-first":  {Default: true, Sgs: map[string]string{"sg-first": "default"}},
					"vpc-second": {Sgs: map[string]string{"sg-second": "work"}},
				}}
				if err != nil || !reflect.DeepEqual(result, want) {
					t.Fatalf("VPC inventory = %+v, %v, want %+v", result, err, want)
				}
			}
		})
	}
}
