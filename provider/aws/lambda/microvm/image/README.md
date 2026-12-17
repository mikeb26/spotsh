<!-- Copyright © 2026 Mike Brown. All Rights Reserved.

See LICENSE file at the root of this package for license terms.
-->

# Build the spotsh MicroVM image

## Package the built-in guest

Run `make microvm-archive` at the repository root to generate `spotsh-microvm.zip` in this directory. The target uses `zip` and Go 1.26.10 to package a static Linux ARM64 guest alongside the Amazon Linux 2023 Dockerfile and OpenSSH configuration. Build the host with `-tags spotsh_prebuilt_guest` to embed this archive.

Plain Go builds and `go install` embed the module files, guest source files, and a Dockerfile that compiles the guest using Go 1.26.10. The image build downloads the pinned modules. Both archive modes derive the image recipe name and version from the same source build context.

## Manual build

Use an S3 bucket in the target region and a MicroVM build role that Lambda can assume to read the archive and write build logs. The public container image and Amazon Linux 2023 packages need internet egress during the build. AWS documents the role trust policy and permissions in its [MicroVM setup guide](https://docs.aws.amazon.com/lambda/latest/dg/microvms-getting-started.html) and [security guide](https://docs.aws.amazon.com/lambda/latest/dg/microvms-security.html).

After generating the archive, change to `provider/aws/lambda/microvm/image/` from
the repository root. Export `AWS_REGION` and set `BUCKET` and `BUILD_ROLE_ARN`.
Use an AWS CLI that includes `lambda-microvms`.

```bash
# Match HOOK_PORT in Dockerfile.tmpl and Hooks in ../internal/ports/ports.go.
HOOK_PORT=9000
aws s3 cp spotsh-microvm.zip "s3://$BUCKET/spotsh/microvm/manual.zip"
IMAGE_ARN=$(aws lambda-microvms create-microvm-image \
  --name spotsh-manual \
  --base-image-arn "arn:aws:lambda:$AWS_REGION:aws:microvm-image:al2023-1" \
  --build-role-arn "$BUILD_ROLE_ARN" \
  --code-artifact "uri=s3://$BUCKET/spotsh/microvm/manual.zip" \
  --hooks '{"port":'"$HOOK_PORT"',"microvmImageHooks":{"ready":"ENABLED"},"microvmHooks":{"run":"ENABLED","runTimeoutInSeconds":60}}' \
  --query imageArn --output text)
aws lambda-microvms get-microvm-image --image-identifier "$IMAGE_ARN" --query state
```
