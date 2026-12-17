/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package microvm

import (
	"fmt"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/aws/arn"
	"github.com/aws/aws-sdk-go-v2/service/lambdamicrovms"
	"github.com/aws/aws-sdk-go-v2/service/lambdamicrovms/types"

	"github.com/mikeb26/spotsh"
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

// Image holds a MicroVM image and its last observed metadata.
type Image struct {
	client        *lambdamicrovms.Client
	id            spotsh.ImageID
	owner         spotsh.ImageOwner
	name          string
	state         types.MicrovmImageState
	activeVersion string
}

func newImage(client *lambdamicrovms.Client, id spotsh.ImageID, owner spotsh.ImageOwner, name *string, state types.MicrovmImageState, activeVersion *string) *Image {
	return &Image{
		client:        client,
		id:            id,
		owner:         owner,
		name:          aws.ToString(name),
		state:         state,
		activeVersion: aws.ToString(activeVersion),
	}
}

func (image *Image) ID() spotsh.ImageID       { return image.id }
func (image *Image) Owner() spotsh.ImageOwner { return image.owner }
func (image *Image) Name() (string, error)    { return image.name, nil }

func (image *Image) State() (spotsh.ImageState, error) {
	switch image.state {
	case types.MicrovmImageStateCreating, types.MicrovmImageStateUpdating:
		return spotsh.ImageStateCreating, nil
	case types.MicrovmImageStateCreated, types.MicrovmImageStateUpdated:
		return spotsh.ImageStateReady, nil
	case types.MicrovmImageStateCreateFailed, "CREATION_FAILED", types.MicrovmImageStateUpdateFailed, types.MicrovmImageStateDeleteFailed, "DELETION_FAILED":
		return spotsh.ImageStateFailed, nil
	case types.MicrovmImageStateDeleting:
		return spotsh.ImageStateDeleting, nil
	case types.MicrovmImageStateDeleted:
		return spotsh.ImageStateDeleted, nil
	default:
		return spotsh.ImageStateUnknown, nil
	}
}
