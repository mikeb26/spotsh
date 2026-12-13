/* Copyright © 2022-2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package ec2

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	"github.com/aws/aws-sdk-go-v2/service/ec2/types"
	"github.com/aws/aws-sdk-go-v2/service/ssm"

	"github.com/mikeb26/spotsh"
)

const DefaultOperatingSystem = spotsh.DefaultOperatingSystem

var _ spotsh.Image = (*Image)(nil)

// Image is an observed AMI and the regional EC2 client used to manage it.
type Image struct {
	client      *ec2.Client
	description types.Image
	owner       spotsh.ImageOwner
	usedBytes   uint64
	usedErr     error
}

// ID returns the native AMI ID.
func (image *Image) ID() spotsh.ImageID {
	return spotsh.ImageID(aws.ToString(image.description.ImageId))
}

// Owner returns the observed ownership of the AMI.
func (image *Image) Owner() spotsh.ImageOwner {
	return image.owner
}

// Name returns the AMI name.
func (image *Image) Name() (string, error) {
	return aws.ToString(image.description.Name), nil
}

// State returns the lifecycle state observed during discovery.
func (image *Image) State() (spotsh.ImageState, error) {
	switch image.description.State {
	case types.ImageStatePending:
		return spotsh.ImageStateCreating, nil
	case types.ImageStateAvailable:
		return spotsh.ImageStateReady, nil
	case types.ImageStateInvalid, types.ImageStateFailed, types.ImageStateError:
		return spotsh.ImageStateFailed, nil
	case types.ImageStateDeregistered:
		return spotsh.ImageStateDeleted, nil
	default:
		return spotsh.ImageStateUnknown, nil
	}
}

// Destroy deregisters an account-owned AMI and preserves its backing snapshots.
func (image *Image) Destroy(ctx context.Context) error {
	id := image.ID()
	if image.owner != spotsh.ImageOwnerSelf {
		return fmt.Errorf("deregister AMI %q: ownership by this account is required: %w", id, errors.ErrUnsupported)
	}
	result, err := image.client.DeregisterImage(ctx, &ec2.DeregisterImageInput{
		ImageId:                   aws.String(string(id)),
		DeleteAssociatedSnapshots: aws.Bool(false),
	})
	if err != nil {
		return fmt.Errorf("deregister AMI %q: %w", id, err)
	}
	if result.Return != nil && !*result.Return {
		return fmt.Errorf("deregister AMI %q: EC2 reported failure", id)
	}
	return nil
}

// ListImages returns all account-owned AMIs in the configured region.
func ListImages(ctx context.Context, awsCfg aws.Config) ([]*Image, error) {
	client := ec2.NewFromConfig(awsCfg)
	images, err := listImages(ctx, client)
	if err != nil {
		return nil, err
	}
	loadImageUsedCapacities(ctx, client, images)
	return images, nil
}

func listImages(ctx context.Context, client *ec2.Client) ([]*Image, error) {
	paginator := ec2.NewDescribeImagesPaginator(client, &ec2.DescribeImagesInput{
		Owners:     []string{"self"},
		MaxResults: aws.Int32(100),
	})
	var images []*Image
	for paginator.HasMorePages() {
		page, err := paginator.NextPage(ctx)
		if err != nil {
			return nil, fmt.Errorf("list account-owned AMIs: %w", err)
		}
		for _, description := range page.Images {
			if aws.ToString(description.ImageId) == "" {
				return nil, fmt.Errorf("list account-owned AMIs: EC2 returned an image without an ID")
			}
			images = append(images, &Image{client: client, description: description, owner: spotsh.ImageOwnerSelf})
		}
	}
	return images, nil
}

// LookupImage returns an exact AMI visible to the account in the configured region.
func LookupImage(ctx context.Context, awsCfg aws.Config, id spotsh.ImageID) (*Image, error) {
	client := ec2.NewFromConfig(awsCfg)
	description, err := DescribeImage(ctx, client, string(id))
	if err != nil {
		return nil, fmt.Errorf("look up AMI %q: %w", id, err)
	}
	owner, err := lookupImageOwner(ctx, client, description)
	if err != nil {
		return nil, fmt.Errorf("look up ownership for AMI %q: %w", id, err)
	}
	image := &Image{client: client, description: *description, owner: owner}
	loadImageUsedCapacities(ctx, client, []*Image{image})
	return image, nil
}

func lookupImageOwner(ctx context.Context, client *ec2.Client, description *types.Image) (spotsh.ImageOwner, error) {
	switch aws.ToString(description.ImageOwnerAlias) {
	case "amazon":
		return spotsh.ImageOwnerProvider, nil
	case "aws-marketplace":
		return spotsh.ImageOwnerThirdParty, nil
	}
	if aws.ToString(description.OwnerId) == "" {
		return spotsh.ImageOwnerUnknown, nil
	}
	// A filter gives an empty match for a visible image owned by another account.
	result, err := client.DescribeImages(ctx, &ec2.DescribeImagesInput{
		Owners: []string{"self"},
		Filters: []types.Filter{{
			Name:   aws.String("image-id"),
			Values: []string{*description.ImageId},
		}},
	})
	if err != nil {
		return spotsh.ImageOwnerUnknown, err
	}
	for _, owned := range result.Images {
		if aws.ToString(owned.ImageId) == *description.ImageId {
			return spotsh.ImageOwnerSelf, nil
		}
	}
	return spotsh.ImageOwnerThirdParty, nil
}

type imageIdEntry struct {
	os       spotsh.OperatingSystem
	ssmParam string
	ec2Owner string
	filters  []types.Filter
	user     string
}

var imageIdTab = []imageIdEntry{
	spotsh.OsNone: {},
	spotsh.Ubuntu22_04: {
		os:       spotsh.Ubuntu22_04,
		ssmParam: "/aws/service/canonical/ubuntu/server/22.04/stable/current/amd64/hvm/ebs-gp2/ami-id",
		user:     "ubuntu",
	},
	spotsh.AmazonLinux2: {
		os:       spotsh.AmazonLinux2,
		ssmParam: "/aws/service/ami-amazon-linux-latest/amzn2-ami-hvm-x86_64-gp2",
		user:     "ec2-user",
	},
	spotsh.AmazonLinux2023: {
		os:       spotsh.AmazonLinux2023,
		ssmParam: "/aws/service/ami-amazon-linux-latest/al2023-ami-kernel-default-x86_64",
		user:     "ec2-user",
	},
	spotsh.AmazonLinux2023Min: {
		os:       spotsh.AmazonLinux2023Min,
		ssmParam: "/aws/service/ami-amazon-linux-latest/al2023-ami-minimal-kernel-default-x86_64",
		user:     "ec2-user",
	},
	spotsh.Debian12: {
		os:       spotsh.Debian12,
		ssmParam: "/aws/service/debian/release/12/latest/amd64",
		user:     "admin",
	},
	spotsh.Ubuntu24_04: {
		os:       spotsh.Ubuntu24_04,
		ssmParam: "/aws/service/canonical/ubuntu/server/24.04/stable/current/amd64/hvm/ebs-gp3/ami-id",
		user:     "ubuntu",
	},
	spotsh.Debian13: {
		os:       spotsh.Debian13,
		ssmParam: "/aws/service/debian/release/13/latest/amd64",
		user:     "admin",
	},
	spotsh.Ubuntu26_04: {
		os:       spotsh.Ubuntu26_04,
		ssmParam: "/aws/service/canonical/ubuntu/server/26.04/stable/current/amd64/hvm/ebs-gp3/ami-id",
		user:     "ubuntu",
	},
	spotsh.CentOS9: {
		os:       spotsh.CentOS9,
		ec2Owner: "125523088429",
		filters: []types.Filter{
			{
				Name:   aws.String("name"),
				Values: []string{"*CentOS Stream 9*"},
			},
			{
				Name:   aws.String("architecture"),
				Values: []string{"x86_64"},
			},
			{
				Name:   aws.String("state"),
				Values: []string{"available"},
			},
		},
		user: "ec2-user",
	},
	spotsh.CentOS10: {
		os:       spotsh.CentOS10,
		ec2Owner: "125523088429",
		filters: []types.Filter{
			{
				Name:   aws.String("name"),
				Values: []string{"*CentOS Stream 10*"},
			},
			{
				Name:   aws.String("architecture"),
				Values: []string{"x86_64"},
			},
			{
				Name:   aws.String("state"),
				Values: []string{"available"},
			},
		},
		user: "ec2-user",
	},
}

func GetImageDesc(os spotsh.OperatingSystem) string {
	return os.Description()
}

// GetLatestAmi returns the latest AMI ID and default login user for the OS.
func GetLatestAmi(ctx context.Context, awsCfg aws.Config,
	os spotsh.OperatingSystem) (string, string, error) {

	if os == spotsh.OsNone {
		return "", "", fmt.Errorf("Must specify os type to determine latest ami")
	}
	idx := uint64(os)
	if idx >= uint64(spotsh.OsInvalid) {
		return "", "", fmt.Errorf("No such os index %v", idx)
	}
	idEntry := &imageIdTab[idx]
	var amiId string
	var err error
	switch {
	case idEntry.ssmParam != "":
		amiId, err = getLatestAmiIdFromSsm(ctx, awsCfg, idEntry)
	case idEntry.ec2Owner != "":
		amiId, err = getLatestAmiIdFromDescribeImages(ctx, awsCfg, idEntry)
	default:
		err = fmt.Errorf("No latest ami lookup configured for %v", os)
	}

	return amiId, idEntry.user, err
}

func getLatestAmiIdFromSsm(ctx context.Context, awsCfg aws.Config,
	idEntry *imageIdEntry) (string, error) {

	ssmClient := ssm.NewFromConfig(awsCfg)
	getParamInput := &ssm.GetParameterInput{
		Name: &idEntry.ssmParam,
	}
	getParamOutput, err := ssmClient.GetParameter(ctx, getParamInput)
	if err != nil {
		return "", err
	}

	return *getParamOutput.Parameter.Value, nil
}

func getLatestAmiIdFromDescribeImages(ctx context.Context, awsCfg aws.Config,
	idEntry *imageIdEntry) (string, error) {

	ec2Client := ec2.NewFromConfig(awsCfg)
	dryRun := false
	descInput := &ec2.DescribeImagesInput{
		DryRun:  &dryRun,
		Filters: idEntry.filters,
		Owners:  []string{idEntry.ec2Owner},
	}
	descOutput, err := ec2Client.DescribeImages(ctx, descInput)
	if err != nil {
		return "", err
	}

	amiId := getLatestAmiIdFromImages(descOutput.Images)
	if amiId == "" {
		return "", fmt.Errorf("Could not find latest ami for %v", idEntry.os.Description())
	}

	return amiId, nil
}

func getLatestAmiIdFromImages(images []types.Image) string {
	var latestAmiId string
	var latestCreationDate string

	for _, image := range images {
		amiId := aws.ToString(image.ImageId)
		creationDate := aws.ToString(image.CreationDate)
		if amiId == "" || creationDate == "" {
			continue
		}
		if latestAmiId == "" || creationDate > latestCreationDate {
			latestAmiId = amiId
			latestCreationDate = creationDate
		}
	}

	return latestAmiId
}

func GetRootVolName(ctx context.Context, ec2Client *ec2.Client,
	amiId string) (string, error) {

	dryRun := false
	descInput := &ec2.DescribeImagesInput{
		DryRun:   &dryRun,
		ImageIds: []string{amiId},
	}

	descOutput, err := ec2Client.DescribeImages(ctx, descInput)
	if err != nil {
		return "", err
	}

	if len(descOutput.Images) != 1 {
		return "", fmt.Errorf("Unexpected image count returned(%v) for %v description",
			len(descOutput.Images), amiId)
	}

	return *descOutput.Images[0].RootDeviceName, nil
}

func GetAmiIdFromName(awsCfg aws.Config, ec2Client *ec2.Client,
	amiName string) (string, error) {

	return AmiIDFromName(context.Background(), ec2Client, amiName)
}

// AmiIDFromName finds an account-owned AMI by its exact name.
func AmiIDFromName(ctx context.Context, ec2Client *ec2.Client, amiName string) (string, error) {
	lookupImagesResult, err := lookupImagesCommon(ctx, ec2Client)
	if err != nil {
		return "", err
	}

	for _, imgDesc := range lookupImagesResult.Images {
		if imgDesc.Name == amiName {
			return imgDesc.Id, nil
		}
	}

	return "", fmt.Errorf("Could not find ami id for %v", amiName)
}

func GetAmiUser(awsCfg aws.Config, amiId string, amiName string) (string, error) {
	ec2Client := ec2.NewFromConfig(awsCfg)
	if amiName != "" {
		if amiId != "" {
			return "", fmt.Errorf("Ami id and ami name are mutually exclusive; please specify one or the other")
		}

		var err error
		amiId, err = GetAmiIdFromName(awsCfg, ec2Client, amiName)
		if err != nil {
			return "", err
		}
	}
	if amiId == "" {
		return "", nil
	}

	image, err := DescribeImage(context.Background(), ec2Client, amiId)
	if err != nil {
		return "", err
	}

	return AmiLoginUser(image.Tags), nil
}

// DescribeImage looks up an exact regional AMI without ownership or storage enrichment.
func DescribeImage(ctx context.Context, ec2Client *ec2.Client,
	amiId string) (*types.Image, error) {

	if amiId == "" {
		return nil, fmt.Errorf("AMI ID is required")
	}
	dryRun := false
	descInput := &ec2.DescribeImagesInput{
		DryRun:   &dryRun,
		ImageIds: []string{amiId},
	}
	descOutput, err := ec2Client.DescribeImages(ctx, descInput)
	if err != nil {
		return nil, err
	}
	if len(descOutput.Images) != 1 {
		return nil, fmt.Errorf("Unexpected image count returned(%v) for %v description",
			len(descOutput.Images), amiId)
	}
	if returned := aws.ToString(descOutput.Images[0].ImageId); returned != amiId {
		return nil, fmt.Errorf("EC2 returned AMI %q for ID %q", returned, amiId)
	}

	return &descOutput.Images[0], nil
}

// AmiLoginUser returns the saved login user, preferring the standard Spot Shell tag.
func AmiLoginUser(tags []types.Tag) string {
	if user, ok := getExactTagValueFromTags(tags, DefaultTagPrefix+"."+UserTagSuffix); ok {
		return user
	}
	for _, tag := range tags {
		if tag.Value != nil && strings.HasSuffix(aws.ToString(tag.Key), "."+UserTagSuffix) {
			return *tag.Value
		}
	}
	return ""
}

type LookupImageItem struct {
	Id        string
	Name      string
	Ownership string
}

type LookupImagesResult struct {
	Images map[string]*LookupImageItem
}

func LookupImages(awsCfg aws.Config) (LookupImagesResult, error) {
	ec2Client := ec2.NewFromConfig(awsCfg)

	return lookupImagesCommon(context.Background(), ec2Client)
}

func lookupImagesCommon(ctx context.Context,
	ec2Client *ec2.Client) (LookupImagesResult, error) {

	lookupImagesResult := LookupImagesResult{
		Images: make(map[string]*LookupImageItem),
	}

	images, err := listImages(ctx, ec2Client)
	if err != nil {
		return lookupImagesResult, err
	}

	for _, image := range images {
		lookupImageItem := &LookupImageItem{
			Name:      aws.ToString(image.description.Name),
			Id:        string(image.ID()),
			Ownership: string(image.Owner()),
		}

		lookupImagesResult.Images[lookupImageItem.Id] = lookupImageItem
	}

	return lookupImagesResult, nil
}

func CreateImage(awsCfg aws.Config, instanceId string, name string,
	desc string) (string, error) {
	return createImage(context.Background(), ec2.NewFromConfig(awsCfg), instanceId, name, desc)
}

// CaptureImage starts AMI creation and returns the new image without waiting
// for EC2 to publish its block device and snapshot metadata.
func CaptureImage(ctx context.Context, awsCfg aws.Config, instanceID spotsh.InstanceID, name, description string) (*Image, error) {
	client := ec2.NewFromConfig(awsCfg)
	id, err := createImage(ctx, client, string(instanceID), name, description)
	if err != nil {
		return nil, fmt.Errorf("capture AMI from EC2 instance %q in %s: %w", instanceID, awsCfg.Region, err)
	}
	return &Image{
		client: client,
		owner:  spotsh.ImageOwnerSelf,
		description: types.Image{
			ImageId: aws.String(id),
			Name:    aws.String(name),
			State:   types.ImageStatePending,
		},
	}, nil
}

func createImage(ctx context.Context, ec2Client *ec2.Client, instanceId, name, desc string) (string, error) {
	imageTags, err := getImageTagsFromInstance(ctx, ec2Client, instanceId)
	if err != nil {
		return "", err
	}

	input := &ec2.CreateImageInput{
		InstanceId: aws.String(instanceId),
	}
	if len(imageTags) > 0 {
		input.TagSpecifications = []types.TagSpecification{
			{
				ResourceType: types.ResourceTypeImage,
				Tags:         imageTags,
			},
		}
	}
	if name != "" {
		input.Name = aws.String(name)
	}
	if desc != "" {
		input.Description = aws.String(desc)
	}

	result, err := ec2Client.CreateImage(ctx, input)
	if err != nil {
		return "", err
	}

	id := aws.ToString(result.ImageId)
	if id == "" {
		return "", errors.New("EC2 returned no ID for the new AMI")
	}
	return id, nil
}

func getImageTagsFromInstance(ctx context.Context, ec2Client *ec2.Client,
	instanceId string) ([]types.Tag, error) {

	dryRun := false
	descInput := &ec2.DescribeInstancesInput{
		DryRun:      &dryRun,
		InstanceIds: []string{instanceId},
	}
	descOutput, err := ec2Client.DescribeInstances(ctx, descInput)
	if err != nil {
		return nil, err
	}
	if len(descOutput.Reservations) != 1 ||
		len(descOutput.Reservations[0].Instances) != 1 {
		return nil, fmt.Errorf("Unexpected instance count returned for %v description",
			instanceId)
	}

	return getSpotshImageTags(descOutput.Reservations[0].Instances[0].Tags), nil
}

func getSpotshImageTags(tags []types.Tag) []types.Tag {
	userTagKey := DefaultTagPrefix + "." + UserTagSuffix
	osTagKey := DefaultTagPrefix + "." + OsTagSuffix
	ret := make([]types.Tag, 0, 2)

	for _, tagKey := range []string{userTagKey, osTagKey} {
		if tagValue, ok := getExactTagValueFromTags(tags, tagKey); ok {
			ret = append(ret, types.Tag{
				Key:   aws.String(tagKey),
				Value: aws.String(tagValue),
			})
		}
	}
	if len(ret) > 0 {
		return ret
	}

	for _, tag := range tags {
		if tag.Key == nil || tag.Value == nil {
			continue
		}
		if strings.HasSuffix(*tag.Key, "."+UserTagSuffix) ||
			strings.HasSuffix(*tag.Key, "."+OsTagSuffix) {
			ret = append(ret, types.Tag{
				Key:   aws.String(*tag.Key),
				Value: aws.String(*tag.Value),
			})
		}
	}

	return ret
}

func getExactTagValueFromTags(tags []types.Tag, tagKey string) (string, bool) {
	for _, tag := range tags {
		if tag.Key == nil || tag.Value == nil {
			continue
		}
		if *tag.Key == tagKey {
			return *tag.Value, true
		}
	}

	return "", false
}
