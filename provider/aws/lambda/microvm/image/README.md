<!-- Copyright © 2026 Mike Brown. All Rights Reserved.

See LICENSE file at the root of this package for license terms.
-->

# Build the spotsh MicroVM image

The first `spotsh --backend aws/lambda/microvm` launch with default settings
asks Lambda to build the bundled Amazon Linux 2023 image. Later launches
reuse it in the same account and region. Building can take several minutes.

## Package the built-in guest

Run `make microvm-archive` at the repository root to generate `spotsh-microvm.zip` in this directory. The target uses `zip` and Go 1.26.10 to package a static Linux ARM64 guest alongside the Amazon Linux 2023 Dockerfile and OpenSSH configuration. Build the host with `-tags spotsh_prebuilt_guest` to embed this archive.

Plain Go builds and `go install` embed the module files, guest source files, and a Dockerfile that compiles the guest using Go 1.26.10. The image build downloads the pinned modules. Both archive modes derive the image recipe name and version from the same source build context.

## Build your own guest

A custom ZIP must contain a regular file named `Dockerfile` at its root. Use a Linux ARM64 guest with compatible lifecycle hooks, an `ec2-user` SSH login, and a binary WebSocket bridge. The full ZIP contents determine its recipe identity.

```bash
spotsh --backend aws/lambda/microvm --region us-east-1 launch --image-archive ./my-guest.zip
```

The archive takes precedence over the saved regional image ARN. Run
`spotsh --region us-east-1 config` and open the MicroVM editor to choose an
existing artifact bucket in that region and a build role in your account.
Press Enter to keep a choice or enter `-` to restore its managed default.
The first launch that needs a build checks the bucket, provisions any managed
resources, uploads the archive, and waits for the image. The CLI writes build
progress to stderr and includes Lambda's failure reason when available.

## Image reuse and updates

For a custom ZIP, `spotsh` computes SHA-256 over the full file, including ZIP
metadata. The name is `spotsh-custom-<revision>-<digest-prefix>`, where
`<digest-prefix>` is the first eight bytes of the digest in hex. For the
built-in image, the name starts with `spotsh-al2023-` and the digest comes
from the deterministic source ZIP. That ZIP includes the guest Go sources
excluding tests, [shared ports](../internal/ports/ports.go),
`go.mod`, `go.sum`, the rendered Dockerfile, `compile.sh`, `sshd_config`,
and [`sudo.sh`](sudo.sh). A name such as `spotsh-al2023-v2-e18ae8aff1288a59`
identifies revision `v2` and the first 16 hex digits of the digest.
The S3 object key and upload checksum use the SHA-256 of the archive actually
uploaded, so source and prebuilt uploads can have different object keys while
sharing a recipe identity.

The CLI looks up the expected image ARN in the current AWS partition, account,
and region. It checks the returned name and ARN and requires the
`spotsh:managed-by=spotsh` tag and a `spotsh:recipe-version` tag containing
the revision and full recipe digest. It reuses a matching ready image, waits
for a matching in-progress build, or creates the image if the ARN is absent.
A same-name image with mismatched metadata produces an error.

Changing the recipe digest or [`recipeRevision`](../recipe.go) selects a new
image for the next launch. Existing VMs keep their original image, even
when you reconnect or resume them. Older images remain in your account.

The hash cannot detect a change to packages fetched during the build or a
new container published under the same tag. To pick up those changes, update
the pinned inputs in your Dockerfile or bump `recipeRevision` for the built-in
recipe. Also bump the revision when changing build inputs outside the
archive, such as the Lambda base image ARN or lifecycle hook settings.

An explicit `launch --image "$IMAGE_ARN"` or a saved regional ARN pins
selection to that image and uses its current active version. The CLI checks
image and version readiness and skips recipe lookup and provisioning for
that launch. To switch images, supply or save the replacement ARN, or enter
`-` at the image prompt to return to the built-in recipe. Launch a new VM
to use the newly selected image.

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

After the build completes and an active version is ready, launch it with
`spotsh --backend aws/lambda/microvm --region "$AWS_REGION" launch --image "$IMAGE_ARN"`.
Termination removes the VM's local SSH record. Its image and retained
snapshots, S3 bucket and archives, IAM build role, and build logs can be
reused or managed separately.

The recipe pairs the Amazon Linux 2023 minimal container with the Lambda `al2023-1` base image. The image build snapshots the WebSocket listener on port 8080 and the lifecycle hook listener on port 9000. On each launch the run hook installs the same Ed25519 public key in `/home/ec2-user/.ssh/authorized_keys` and `/root/.ssh/authorized_keys`, generates host keys, and starts OpenSSH on loopback. Each user owns their own key file. [MicroVM networking](https://docs.aws.amazon.com/lambda/latest/dg/microvms-networking.html)

The lifecycle `/ready` hook checks the bridge. The `/run` hook has up to
60 seconds to set up SSH, and OpenSSH listens on loopback port 2222. The local
helper requests a five-minute Lambda auth token for port 8080 and carries the
SSH byte stream over the `/ssh` WebSocket route. SSH defaults to `ec2-user`.

Lambda MicroVMs set the Linux [`no_new_privs` flag](https://docs.kernel.org/userspace-api/no_new_privs.html),
which prevents `sudo` from gaining root privileges. The built-in image supplies
a warning script at `/usr/bin/sudo`. It exits with status 1 without running
the command. To install packages or do other work as root, set `AWS_REGION`
and `VM_ID` to the region and ID of the running VM on your local machine,
then reconnect as root.

```bash
spotsh --backend aws/lambda/microvm --region "$AWS_REGION" ssh --instance-id "$VM_ID" --user root
```

## AWS permissions

The caller uses the actions below for the listed workflows. A single command
can combine several rows. For example, launching from an existing ARN needs
the region probe, the image and version checks, and the launch actions.

| Operation | Caller actions |
| --- | --- |
| Probe MicroVM support in a region | `lambda:ListManagedMicrovmImages` |
| Discover account-enabled regions for `--region all` or the MicroVM editor | `ec2:DescribeRegions` and the regional MicroVM probe |
| Check an explicit or saved launch image ARN | `lambda:GetMicrovmImage`, `lambda:GetMicrovmImageVersion` |
| Launch a shell | `lambda:RunMicrovm`, `lambda:PassNetworkConnector` for the AWS-managed HTTP ingress connector, and `lambda:GetMicrovm` for startup |
| Find locally recorded shells, connect, or terminate | `lambda:GetMicrovm` for lookup, `lambda:ResumeMicrovm` and `lambda:CreateMicrovmAuthToken` for SSH and SCP, and `lambda:TerminateMicrovm` for termination |
| List account-owned images | `lambda:ListMicrovmImages` |
| Look up one image and resolve ownership | `lambda:GetMicrovmImage` and STS `GetCallerIdentity` for account-owned or third-party ARNs |
| Read launch disk capacity | `lambda:GetMicrovmImageVersion` |
| Estimate storage for retained builds of images owned by the caller | `lambda:ListMicrovmImageVersions`, `lambda:ListMicrovmImageBuilds`, `lambda:GetMicrovmImageBuild` |
| Find and verify a built-in or custom recipe image | STS `GetCallerIdentity` and `lambda:GetMicrovmImage`. Build failure details can also use `lambda:GetMicrovmImageVersion`, `lambda:ListMicrovmImageVersions`, and `lambda:ListMicrovmImageBuilds`. |
| Create a recipe image with managed or existing resources | `lambda:CreateMicrovmImage`, `lambda:TagResource`, `iam:PassRole` on the build role with `iam:PassedToService` set to `lambda.amazonaws.com`, `s3:ListBucket` for the bucket check, and `s3:PutObject` under `spotsh/microvm/` |
| Provision the managed artifact bucket | `s3:CreateBucket`, `s3:PutBucketOwnershipControls`, `s3:GetBucketPublicAccessBlock`, `s3:PutBucketPublicAccessBlock` |
| Provision the managed build role | `iam:GetRole`, `iam:CreateRole`, `iam:TagRole`, `iam:GetRolePolicy`, `iam:PutRolePolicy`, `iam:UpdateAssumeRolePolicy` on the regional role under `/spotsh/` |

The MicroVM editor also calls STS `GetCallerIdentity` to scope build choices.
That STS call uses the caller's AWS credentials and requires no IAM allow
statement. Image lookup can identify an AWS-managed ARN directly.

The `Disk capacity` field describes the active launch version's logical
disk limit. `Estimated image storage` sums disk and memory snapshot bytes
for the caller's retained builds. The report shows `unknown` when a capacity
value is unavailable.

The managed bucket uses S3 Block Public Access. The build role must trust
`lambda.amazonaws.com` for `sts:AssumeRole`. The role needs `s3:GetObject`
under the artifact prefix and `logs:CreateLogGroup`, `logs:CreateLogStream`,
and `logs:PutLogEvents` for the build logs. The managed role scopes those
logs to `/aws/lambda-microvms/spotsh-*` in the selected region. When you
supply existing resources, configure their trust and access before launching.
[Lambda service authorization reference](https://docs.aws.amazon.com/service-authorization/latest/reference/list_awslambda.html) · [MicroVM security and permissions](https://docs.aws.amazon.com/lambda/latest/dg/microvms-security.html)
