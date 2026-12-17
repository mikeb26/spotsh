/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package microvm

import (
	"bufio"
	"cmp"
	"context"
	"fmt"
	"io"
	"slices"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"

	spotconfig "github.com/mikeb26/spotsh/internal/config"
	"github.com/mikeb26/spotsh/provider"
	spotaws "github.com/mikeb26/spotsh/provider/aws"
)

// Configure edits the local settings after all prompts and validation complete.
// A region hint selects the region to edit independently of the saved default.
func (p *Provider) Configure(ctx context.Context, regionHint provider.RegionID, in io.Reader, out io.Writer) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if regionHint != "" {
		if err := validateRegion(regionHint); err != nil {
			return err
		}
	}
	file, err := p.settingsFile()
	if err != nil {
		return err
	}
	saved, err := file.Load()
	if err != nil {
		return err
	}
	cfg, err := config.LoadDefaultConfig(ctx)
	if err != nil {
		return err
	}

	editor := settingsEditor{ctx: ctx, in: bufio.NewReader(in), out: out}
	current := cmp.Or(saved.DefaultRegion, provider.RegionID(cfg.Region), "none configured")
	answer, err := editor.prompt("Default MicroVM region [%s] (Enter to keep, - to use the AWS default): ", current)
	if err != nil {
		return err
	}
	defaultRegion := saved.DefaultRegion
	var newDefault provider.RegionID
	switch answer {
	case "":
	case "-":
		defaultRegion = ""
	default:
		newDefault = provider.RegionID(answer)
		defaultRegion = newDefault
	}
	region := cmp.Or(regionHint, defaultRegion, provider.RegionID(cfg.Region), saved.DefaultRegion)
	cfg.Region = string(region)
	if err := validateEditorRegions(ctx, cfg, newDefault); err != nil {
		return err
	}
	location, err := callerLocation(ctx, cfg)
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintf(out, "Editing MicroVM settings in %s.\n", region); err != nil {
		return err
	}
	edits, err := editor.editRegionalSettings(location, saved)
	if err != nil {
		return err
	}

	return file.Update(func(latest *settings) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if answer != "" {
			latest.DefaultRegion = defaultRegion
		}
		edits.apply(latest, location)
		return nil
	})
}

func validateEditorRegions(ctx context.Context, cfg aws.Config, newDefault provider.RegionID) error {
	region := provider.RegionID(cfg.Region)
	candidates := []provider.RegionID{region}
	if newDefault != "" && newDefault != region {
		candidates = append(candidates, newDefault)
	}
	for _, candidate := range candidates {
		if err := validateRegion(candidate); err != nil {
			return err
		}
	}
	enabled, err := spotaws.EnabledRegions(ctx, cfg)
	if err != nil {
		return err
	}
	for _, candidate := range candidates {
		if !slices.Contains(enabled, candidate) {
			return fmt.Errorf("MicroVM region %q is not enabled for this AWS account", candidate)
		}
		cfg.Region = string(candidate)
		if err := requireRegion(ctx, cfg); err != nil {
			return err
		}
	}
	return nil
}

type settingsEditor struct {
	ctx context.Context
	in  *bufio.Reader
	out io.Writer
}

func (e settingsEditor) prompt(format string, args ...any) (string, error) {
	return spotconfig.Prompt(e.ctx, e.in, e.out, format, args...)
}

func (e settingsEditor) choice(label, saved, managedDefault string, managed bool) (string, error) {
	if saved == "" || managed {
		return e.prompt("%s [%s] (spotsh-managed): ", label, managedDefault)
	}
	return e.prompt("%s [%s] (existing, - for the managed default %s): ", label, saved, managedDefault)
}

func (e settingsEditor) editRegionalSettings(location buildLocation, saved settings) (regionalEdits, error) {
	recipe, err := defaultRecipe()
	if err != nil {
		return regionalEdits{}, err
	}
	defaults, err := location.resources(buildResources{})
	if err != nil {
		return regionalEdits{}, err
	}
	if _, err := fmt.Fprintln(e.out, "Press Enter to keep a value or use - for the spotsh-managed default."); err != nil {
		return regionalEdits{}, err
	}
	image, err := e.choice("MicroVM image ARN", saved.Images[location.region], location.imageARN(recipe.name), false)
	if err != nil {
		return regionalEdits{}, err
	}
	if image != "" && image != "-" {
		if _, err := imageARN(image, location.region); err != nil {
			return regionalEdits{}, err
		}
	}

	choices := saved.Builds[location.accountKey()][location.region]
	bucket, err := e.choice("S3 artifact bucket", choices.Bucket, defaults.Bucket, choices.ManageBucket)
	if err != nil {
		return regionalEdits{}, err
	}
	role, err := e.choice("IAM build role ARN", choices.RoleARN, defaults.RoleARN, choices.ManageRole)
	if err != nil {
		return regionalEdits{}, err
	}
	if bucket != "" {
		choices.Bucket, choices.ManageBucket = bucket, bucket == "-"
	}
	if role != "" {
		choices.RoleARN, choices.ManageRole = role, role == "-"
	}
	resources, err := location.resources(choices)
	if err != nil {
		return regionalEdits{}, err
	}
	return regionalEdits{image: image, bucket: bucket, role: role, resources: resources}, nil
}

type regionalEdits struct {
	image, bucket, role string
	resources           buildResources
}

func (e regionalEdits) apply(latest *settings, location buildLocation) {
	switch e.image {
	case "":
	case "-":
		delete(latest.Images, location.region)
	default:
		if latest.Images == nil {
			latest.Images = make(map[provider.RegionID]string)
		}
		latest.Images[location.region] = e.image
	}

	key := location.accountKey()
	regions := latest.Builds[key]
	build := regions[location.region]
	// Initialize missing defaults and merge only explicit answers into any
	// settings saved by another editor while this one was prompting.
	if e.bucket != "" || build.Bucket == "" {
		build.Bucket, build.ManageBucket = e.resources.Bucket, e.resources.ManageBucket
	}
	if e.role != "" || build.RoleARN == "" {
		build.RoleARN, build.ManageRole = e.resources.RoleARN, e.resources.ManageRole
	}
	if latest.Builds == nil {
		latest.Builds = make(map[string]map[provider.RegionID]buildResources)
	}
	if regions == nil {
		regions = make(map[provider.RegionID]buildResources)
		latest.Builds[key] = regions
	}
	regions[location.region] = build
}
