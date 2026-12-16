/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package main

import (
	"flag"
	"fmt"
	"io"

	"github.com/mikeb26/spotsh/provider"
)

func (c *cli) priceFlagSet() (*flag.FlagSet, *string, provider.PriceArgs) {
	f := c.flagSet("spotsh price")
	output := f.String("output", "table", "Use `csv` for CSV output")
	var priceArgs provider.PriceArgs
	if c.backend.BindPriceFlags != nil {
		priceArgs = c.backend.BindPriceFlags(f)
	}
	return f, output, priceArgs
}

func (c *cli) priceMain(args []string) error {
	f, output, priceArgs := c.priceFlagSet()
	if err := f.Parse(args); err != nil {
		return err
	}
	if *output != "table" && *output != "csv" {
		return fmt.Errorf("%w %q (use table or csv)", errPriceOutput, *output)
	}
	opts := provider.PriceOptions{CSV: *output == "csv"}

	regions, err := c.reportRegions()
	if err != nil {
		return err
	}
	if c.checkUpgrade != nil {
		c.checkUpgrade()
	}
	text, err := c.backend.Provider.Prices(c.ctx, regions, opts, priceArgs)
	if err != nil {
		return fmt.Errorf("price: %w", err)
	}
	_, err = io.WriteString(c.out, text)
	return err
}
