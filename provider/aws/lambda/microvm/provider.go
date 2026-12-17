/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */

// Package microvm provides AWS Lambda MicroVM shell instances.
package microvm

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sync"

	"github.com/mikeb26/spotsh"
	"github.com/mikeb26/spotsh/provider"
)

// ID identifies the Lambda MicroVM provider.
const ID provider.ProviderID = "aws/lambda/microvm"

var (
	_ provider.Provider = (*Provider)(nil)
	_ spotsh.Instance   = (*Instance)(nil)
	_ spotsh.Image      = (*Image)(nil)
)

// Provider supplies the regional Lambda MicroVM operations.
type Provider struct {
	progress *progressWriter
}

type progressWriter struct {
	mu  sync.Mutex
	dst io.Writer
}

func (w *progressWriter) Write(data []byte) (int, error) {
	if w == nil {
		return len(data), nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.dst.Write(data)
}

// New creates a provider without loading AWS or spotsh configuration.
func New() *Provider {
	return &Provider{}
}

// WithProgress configures p to report image setup progress to w and returns p.
// Pass nil to disable reporting. Configure p before sharing it across goroutines.
func (p *Provider) WithProgress(w io.Writer) *Provider {
	if w == nil {
		p.progress = nil
	} else {
		p.progress = &progressWriter{dst: w}
	}
	return p
}

// ID returns the provider ID without accessing AWS or local configuration.
func (*Provider) ID() provider.ProviderID {
	return ID
}

// Prices reports that the MicroVM provider has no pricing report.
func (*Provider) Prices(_ context.Context, _ []provider.RegionID, _ provider.PriceOptions, args provider.PriceArgs) (string, error) {
	if args != nil {
		return "", fmt.Errorf("%w, got %T", errPriceArgsType, args)
	}
	return "", fmt.Errorf("pricing for %s: %w", ID, errors.ErrUnsupported)
}
