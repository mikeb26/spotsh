/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package spot

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ec2/types"

	"github.com/mikeb26/spotsh"
)

// instanceDetailBatch caches the first details lookup, including any error
// or cancellation, for all instances returned by one ListInstances call.
type instanceDetailBatch struct {
	once         sync.Once
	descriptions []types.Instance
	details      []instanceDetails
	err          error
}

func (b *instanceDetailBatch) detail(ctx context.Context, cfg aws.Config, index int) (instanceDetails, error) {
	b.once.Do(func() {
		b.details, b.err = loadInstanceDetails(ctx, cfg, b.descriptions)
		b.descriptions = nil
	})
	if err := ctx.Err(); err != nil {
		return instanceDetails{}, err
	}
	if b.details == nil {
		return instanceDetails{}, b.err
	}
	return b.details[index], b.err
}

func loadInstanceDetails(ctx context.Context, cfg aws.Config, descriptions []types.Instance) ([]instanceDetails, error) {
	details := make([]instanceDetails, len(descriptions))
	for i, description := range descriptions {
		details[i] = instanceReportFields(description)
	}
	err := errors.Join(
		enrichInstanceKeys(ctx, cfg, details, descriptions),
		enrichInstanceZonesAndPrices(ctx, cfg, details, descriptions),
	)
	if ctxErr := ctx.Err(); ctxErr != nil {
		return nil, ctxErr
	}
	if err != nil {
		err = &InventoryEnrichmentError{err: err}
	}
	return details, err
}

// Details returns the EC2-specific fields available for this instance. A
// failed enrichment can return the available text along with the query error.
func (inst *instance) Details(ctx context.Context) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if inst.detailBatch != nil {
		detail, err := inst.detailBatch.detail(ctx, inst.cfg, inst.detailIndex)
		return formatInstanceDetails(detail), err
	}
	details, err := loadInstanceDetails(ctx, inst.cfg, []types.Instance{inst.description})
	if details == nil {
		return "", err
	}
	return formatInstanceDetails(details[0]), err
}

func formatInstanceDetails(detail instanceDetails) string {
	var price, os string
	if detail.CurrentPrice != 0 {
		price = fmt.Sprintf("$%g/hr", detail.CurrentPrice)
	}
	if detail.Os > spotsh.OsNone && detail.Os < spotsh.OsInvalid {
		os = detail.Os.String()
	}

	type field struct{ label, value string }
	var out strings.Builder
	for _, field := range []field{
		{"Public IP", detail.PublicIp},
		{"Login user", detail.User},
		{"Local key file", detail.LocalKeyFile},
		{"Instance type", string(detail.InstanceType)},
		{"Availability zone", detail.AzName},
		{"Current Spot price", price},
		{"Public DNS name", detail.DnsName},
		{"Operating system", os},
	} {
		if field.value != "" {
			fmt.Fprintf(&out, "  %s: %s\n", field.label, field.value)
		}
	}
	return out.String()
}
