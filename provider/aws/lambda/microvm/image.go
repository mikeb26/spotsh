/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package microvm

import (
	"fmt"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws/arn"

	"github.com/mikeb26/spotsh/provider"
)

func imageARN(image string, region provider.RegionID) (arn.ARN, error) {
	a, err := arn.Parse(image)
	if err != nil || a.Service != "lambda" || a.Region != string(region) || a.AccountID == "" ||
		!strings.HasPrefix(a.Resource, "microvm-image:") || a.Resource == "microvm-image:" {
		return arn.ARN{}, fmt.Errorf("specify an SSH-ready MicroVM image ARN in %s with launch --image or save one for %s with spotsh config", region, ID)
	}
	return a, nil
}
