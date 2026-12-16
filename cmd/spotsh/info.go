/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"

	"github.com/mikeb26/spotsh"
	"github.com/mikeb26/spotsh/provider"
)

type inventoryOptions struct {
	instances, images, all bool
}

func (c *cli) infoFlagSet(opts *inventoryOptions) (*flag.FlagSet, func(bool) provider.ListArgs) {
	f := c.flagSet("spotsh info")
	f.BoolVar(&opts.instances, "instances", true, "Display shell instances")
	f.BoolVar(&opts.images, "images", false, "Display images")
	f.BoolVar(&opts.all, "all", false, "Display all inventory sections")
	var listArgs func(bool) provider.ListArgs
	if c.backend.BindListFlags != nil {
		listArgs = c.backend.BindListFlags(f)
	}
	return f, listArgs
}

func (c *cli) infoMain(args []string) error {
	var opts inventoryOptions
	f, listArgs := c.infoFlagSet(&opts)
	if err := f.Parse(args); err != nil {
		return err
	}
	var extras provider.ListArgs
	if listArgs != nil {
		extras = listArgs(opts.all)
	}
	regions, err := c.reportRegions()
	if err != nil {
		return err
	}
	if c.checkUpgrade != nil {
		c.checkUpgrade()
	}

	query := func(ctx context.Context, region provider.RegionID) (inventoryResult, error) {
		return c.regionalInventory(ctx, region, opts, extras)
	}
	for result, err := range provider.QueryRegions(c.ctx, regions, query) {
		if err != nil {
			return err
		}
		_, writeErr := io.WriteString(c.out, result.Value.text)
		if result.Value.err != nil {
			return errors.Join(fmt.Errorf("%s: %w", result.Region, result.Value.err), writeErr)
		}
		if writeErr != nil {
			return writeErr
		}
	}
	return nil
}

// inventoryResult can carry partial text when an accessor or enrichment fails.
// Discovery errors use the runner's error return to cancel other regional work.
type inventoryResult struct {
	text string
	err  error
}

func (c *cli) regionalInventory(ctx context.Context, region provider.RegionID, opts inventoryOptions, extras provider.ListArgs) (inventoryResult, error) {
	p := c.backend.Provider
	var instances []spotsh.Instance
	var images []spotsh.Image
	var err error
	if opts.instances || opts.all {
		instances, err = p.ListInstances(ctx, region)
		if err != nil {
			return inventoryResult{}, fmt.Errorf("list instances: %w", err)
		}
	}
	if opts.images || opts.all {
		images, err = p.ListImages(ctx, region)
		if err != nil {
			return inventoryResult{}, fmt.Errorf("list images: %w", err)
		}
	}

	var out strings.Builder
	var reportErr error
	fmt.Fprintf(&out, "Region: %s\n", region)
	if opts.instances || opts.all {
		if len(instances) == 0 {
			fmt.Fprintln(&out, "No shell instances")
		} else {
			fmt.Fprintln(&out, "Instances:")
		}
		for _, instance := range instances {
			reportErr = errors.Join(reportErr, writeInstanceInventory(ctx, &out, instance))
		}
	}
	if opts.images || opts.all {
		if len(images) == 0 {
			fmt.Fprintln(&out, "No images")
		} else {
			fmt.Fprintln(&out, "Images:")
		}
		for _, image := range images {
			reportErr = errors.Join(reportErr, writeImageInventory(&out, image))
		}
	}
	text, err := p.ListExtras(ctx, region, extras)
	out.WriteString(text)
	if err != nil {
		reportErr = errors.Join(reportErr, fmt.Errorf("list extra inventory: %w", err))
	}
	return inventoryResult{text: out.String(), err: reportErr}, nil
}

type inventoryField struct {
	label, value string
	err          error
}

func writeInventoryFields(out *strings.Builder, resource string, fields ...inventoryField) error {
	var fieldErr error
	for _, field := range fields {
		if field.err != nil {
			fieldErr = errors.Join(fieldErr, fmt.Errorf("read %s of %s: %w", strings.ToLower(field.label), resource, field.err))
			continue
		}
		fmt.Fprintf(out, "  %s: %s\n", field.label, field.value)
	}
	return fieldErr
}

func writeInstanceInventory(ctx context.Context, out *strings.Builder, instance spotsh.Instance) error {
	id := instance.ID()
	fmt.Fprintf(out, "  ID: %s\n", id)
	name, nameErr := instance.Name()
	state, stateErr := instance.State()
	err := writeInventoryFields(out, "instance "+string(id),
		inventoryField{"Name", name, nameErr},
		inventoryField{"State", string(state), stateErr},
		inventoryField{"Source image ID", string(instance.SourceImageID()), nil})
	details, detailErr := instance.Details(ctx)
	out.WriteString(details)
	if detailErr != nil {
		err = errors.Join(err, fmt.Errorf("read details of instance %s: %w", id, detailErr))
	}
	return err
}

func writeImageInventory(out *strings.Builder, image spotsh.Image) error {
	id := image.ID()
	fmt.Fprintf(out, "  ID: %s\n", id)
	name, nameErr := image.Name()
	state, stateErr := image.State()
	maxCapacity, maxErr := image.MaxCapacity()
	usedCapacity, usedErr := image.UsedCapacity()
	return writeInventoryFields(out, "image "+string(id),
		inventoryField{"Name", name, nameErr},
		inventoryField{"State", string(state), stateErr},
		inventoryField{"Ownership", string(image.Owner()), nil},
		inventoryField{"Disk capacity", formatCapacity(maxCapacity), maxErr},
		inventoryField{"Estimated image storage", formatCapacity(usedCapacity), usedErr})
}

func formatCapacity(bytes uint64) string {
	if bytes == 0 {
		return "unknown"
	}
	return fmt.Sprintf("%d bytes", bytes)
}
