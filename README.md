# Spot Shell (`spotsh`)

[![Release](https://img.shields.io/github/v/release/mikeb26/spotsh)](https://github.com/mikeb26/spotsh/releases)
[![CircleCI](https://img.shields.io/circleci/build/github/mikeb26/spotsh/main?label=CircleCI)](https://app.circleci.com/pipelines/github/mikeb26/spotsh)
[![Go Reference](https://pkg.go.dev/badge/github.com/mikeb26/spotsh.svg)](https://pkg.go.dev/github.com/mikeb26/spotsh)
[![License: AGPL-3.0](https://img.shields.io/badge/License-AGPL--3.0-blue.svg)](LICENSE)

**Launch a disposable AWS shell and SSH into it with one command.**

`spotsh` is a small Go CLI for people who want temporary Linux compute without
clicking through the AWS console. It launches and connects to EC2 Spot instances
or Lambda MicroVMs. EC2 Spot is the default backend.

Use it when you want to:

- get a clean remote Linux environment quickly;
- run builds, tests, or experiments away from your laptop;
- give a coding or AI agent a disposable cloud machine;
- work from AWS-region-local network egress;
- copy artifacts to/from a throwaway instance;
- create an AMI from a configured shell box;
- temporarily route traffic through an EC2-backed WireGuard VPN.

## Quick start

```bash
spotsh
```

With no command, `spotsh` reuses the only pending or running EC2 Spot shell
in the selected region. If none qualifies, it launches one first. If several
qualify, use `spotsh ssh --instance-id ID` to choose one. Spot creates a key
pair and opens SSH access from your public IP when needed.

When you are done:

```bash
spotsh terminate
```

The commands above assume the default backend is EC2 Spot. To select a backend
for one invocation, put `--backend` before the command. To save a default
offline, run `spotsh config --default-backend aws/ec2/spot` or use
`aws/lambda/microvm` as the backend ID.

Check current Spot prices and placement scores:

```bash
spotsh --region all price --sort-vcpu
```

Launch Ubuntu instead of the default Amazon Linux 2023 image:

```bash
spotsh launch --os ubuntu24.04
spotsh ssh
```

Copy files with the special `{s}` placeholder for `user@public-ip`:

```bash
spotsh scp -- ./artifact.tar.gz {s}:/tmp/artifact.tar.gz
spotsh scp -- -rp {s}:/tmp/results ./results
```

## EC2 Spot features

`spotsh` automates the boring parts of disposable EC2 shells:

- launches **one-time EC2 Spot** capacity via EC2 Fleet;
- tries multiple instance types and availability zones to find launchable cheap
  capacity;
- looks up current Spot pricing and placement scores;
- discovers the latest supported OS images;
- creates or reuses an EC2 key pair;
- tracks instances with `spotsh.*` tags;
- uses terminate-on-shutdown behavior for disposable instances;
- supports `ssh`, `scp`, `terminate`, `price`, `info`, `image`, and `vpn`
  workflows from one CLI.

## Cost and safety

`spotsh` creates real AWS resources. By default it uses EC2 Spot instances,
one-time Spot requests, and a maximum Spot price of `$0.08/hour`, but your AWS
account is still responsible for EC2, EBS, data transfer, AMI, and related
charges.

Recommended cleanup commands:

```bash
spotsh info
spotsh terminate
```

If you create an AMI with `spotsh image`, remember that AMIs and snapshots can
continue to incur storage cost until deleted.

Lambda MicroVMs and their build resources also incur AWS charges. Terminating
a MicroVM leaves the reusable image and its snapshots, the S3 artifact bucket
and uploaded ZIPs, the IAM build role, and build logs in your account. Review
these resources separately when cleaning up.

## Installation

### Download the latest Linux AMD64 release

```bash
mkdir -p "$HOME/bin"
curl -fL https://github.com/mikeb26/spotsh/releases/latest/download/spotsh -o "$HOME/bin/spotsh"
curl -fL https://github.com/mikeb26/spotsh/releases/latest/download/microvm-ssh-proxy -o "$HOME/bin/microvm-ssh-proxy"
chmod 755 "$HOME/bin/spotsh" "$HOME/bin/microvm-ssh-proxy"
# Add $HOME/bin to your PATH if it is not already there.
```

### Install with Go

```bash
go install github.com/mikeb26/spotsh/cmd/spotsh@latest
go install github.com/mikeb26/spotsh/provider/aws/lambda/microvm/cmd/microvm-ssh-proxy@latest
```

Both executables go into `GOBIN`, or `GOPATH/bin` when `GOBIN` is unset.
For MicroVM SSH and SCP, keep the helper beside `spotsh` or on `PATH`.
Use the same release tag for both executables. For GitHub downloads,
`spotsh upgrade` updates only `spotsh`. Download the helper from the
matching release and replace the installed copy. For a Go installation, rerun
both install commands with the same version.

### Install with Brew

```bash
brew install mikeb26/tap/spotsh
```

### Build from source

```bash
git clone https://github.com/mikeb26/spotsh.git
cd spotsh
make
```

The build produces `spotsh` and `microvm-ssh-proxy` in the repository root.
It uses `zip` and Go 1.26.10 for the embedded guest archive. Plain Go builds
and `go install` use the embedded source recipe. See the
[guest image guide](provider/aws/lambda/microvm/image/README.md).

## Requirements

- AWS credentials available through the standard AWS SDK mechanisms
  (`~/.aws/config`, environment variables, SSO, IAM role, etc.).
- An AWS region configured, or pass `--region <aws_region>`.
- Local `ssh` and `scp` binaries.
- For Lambda MicroVM SSH and SCP, install `microvm-ssh-proxy`.
- For `spotsh vpn`: local WireGuard tools and an Amazon Linux 2023 spot shell.

Run the interactive configuration helper to set defaults:

```bash
spotsh config
```

Preferences and WireGuard client keys live in the user's `spotsh` config
directory. On Linux this is `$XDG_CONFIG_HOME/spotsh/` or, by default,
`~/.config/spotsh/`. On macOS it is `~/Library/Application Support/spotsh/`.

| Path in the config directory | Contents |
| --- | --- |
| `config.json` | Default backend and OS |
| `providers/aws/ec2/spot.json` | Spot settings, including the default region and regional key pair and security group choices |
| `providers/aws/lambda/microvm.json` | MicroVM default region, regional image ARNs, and build resource choices scoped by AWS partition, account, and region |
| `microvms/REGION/ID/identity` | Private Ed25519 SSH key for a locally recorded MicroVM |

If a new settings file is missing, the global and Spot settings independently
fall back to `prefs.json`. The first successful save for each scope writes
its new file. The global save carries the legacy `Os` value into `DefaultOS`
unless you edit it, and the Spot save carries forward regional settings.

## Lambda MicroVM shells

Use a region where your account can access Lambda MicroVMs. This Bash example
uses the same backend and region for each command.

```bash
vm=(spotsh --backend aws/lambda/microvm --region us-east-1)
"${vm[@]}"
"${vm[@]}" ssh -- uname -a
"${vm[@]}" scp -- ./artifact.tar.gz '{s}:/tmp/'
"${vm[@]}" info
"${vm[@]}" terminate
```

Bare invocation connects to the sole pending, running, suspending, or
suspended shell. It launches if none qualifies. Use `launch` to create an
additional shell and `--instance-id ID` after `ssh`, `scp`, or `terminate`
to select a specific shell.

When a launch needs the built-in Amazon Linux 2023 image, `spotsh` looks up the
recipe in the current AWS account and region. On first use it provisions the
managed S3 bucket and IAM role if needed, uploads the archive, and waits for
Lambda to build the image. The build can take several minutes and progress goes
to stderr. Later launches reuse the matching ready image. [AWS permissions](provider/aws/lambda/microvm/image/README.md#aws-permissions)

Use `launch --image "$IMAGE_ARN"` with a compatible image in the target region
or save an image ARN in the MicroVM editor. To build a custom guest and launch
it, use `launch --image-archive ./my-guest.zip`. An explicit image or archive
takes precedence over the saved image. The selected image determines the OS.
See [how image reuse works](provider/aws/lambda/microvm/image/README.md#image-reuse-and-updates).

Run `spotsh --region us-east-1 config` and open the MicroVM editor to change
the regional image, artifact bucket, or build role. The region hint selects
the settings to edit independently of the default region. Press Enter to keep
a choice or enter `-` to restore its managed default. You can supply an
existing bucket in the target region and an existing Lambda build role in
your AWS account. The editor saves these choices locally. Provisioning
happens when a recipe needs a build.

OpenSSH connects through the helper over Lambda's authenticated TLS WebSocket
endpoint. The built-in image defaults to `ec2-user`. Lambda MicroVMs block
privilege escalation through `sudo`. For a root shell, run
`"${vm[@]}" ssh --user root` from your local machine. Both accounts use the
same locally saved per-VM key.

The launch configures Lambda to suspend the VM after 15 idle minutes and
allows resume for the next 30 minutes. Reconnecting to a suspended VM reuses
its key and resumes the shell.

Instance inventory checks locally recorded VM IDs in the current AWS account.
The CLI removes the local record and key when Lambda accepts termination or
confirms it is underway. Use
`spotsh --backend aws/lambda/microvm --region all info --instances=false --images`
to list account-owned images in supported regions, with launch disk capacity
and estimated storage for retained snapshots where available.

Lambda MicroVMs support launch, SSH, SCP, inventory, and termination.
`price`, `vpn start`, and live `image` capture report an unsupported operation.
The MicroVM backend uses HTTP ingress for SSH and SCP and has no UDP
preparation for WireGuard.

## Common workflows

The examples below assume EC2 Spot is selected. Both backends accept
`launch --image`. EC2 Spot accepts an AMI ID and adds `--ami` as an alias,
plus `--ami-name`, `--user`, `--types`, `--azs`, `--spotprice`, `--key`,
`--sgid`, `--role`, and `--initcmd`. Use `--os` to choose the default
EC2 image. EC2 Spot also adds the `info --keys` and `--vpcs` sections and
the `price --types`, `--all-azs`, and `--sort-vcpu` options.

### Launch or connect

```bash
spotsh
```

To launch a new shell explicitly in an empty region, use these two commands.

```bash
spotsh launch
spotsh ssh
```

### Choose OS, instance types, availability zones, and max price

```bash
spotsh launch \
  --os ubuntu24.04 \
  --types c7i.large,c7a.large,c8i.large,c8a.large \
  --azs us-east-2a,us-east-2b \
  --spotprice 0.05
```

Supported OS values:

| Value | OS |
| --- | --- |
| `amzn2023` | Amazon Linux 2023 |
| `amzn2023min` | Amazon Linux 2023 minimal |
| `amzn2` | Amazon Linux 2 |
| `ubuntu22.04` | Ubuntu 22.04 LTS |
| `ubuntu24.04` | Ubuntu 24.04 LTS |
| `ubuntu26.04` | Ubuntu 26.04 LTS |
| `debian12` | Debian GNU/Linux 12 |
| `debian13` | Debian GNU/Linux 13 |
| `centos9` | CentOS Stream 9 |
| `centos10` | CentOS Stream 10 |

### Run setup on first boot

`--initcmd` is passed as EC2 user data for the new instance:

```bash
spotsh launch --os ubuntu24.04 --initcmd 'sudo apt-get update && sudo apt-get install -y git make gcc'
spotsh ssh
```

### Attach an IAM role

```bash
spotsh launch --role my-instance-profile-role-name
```

### Use a custom AMI

Use `--user` if the AMI has no login user tag. Spot reads `spotsh.user`
first, then falls back to a tag ending in `.user`. You can select the AMI
by ID or name.

```bash
spotsh launch --ami ami-0123456789abcdef0 --user ubuntu
# or
spotsh launch --ami-name my-devbox-ami --user ec2-user
```

### Inspect shells and related resources

```bash
spotsh info
spotsh info --all
spotsh info --instances --keys --vpcs --images
```

### Find cheap regions and capacity pools

```bash
spotsh --region all price --sort-vcpu
spotsh --region all price --types c7i.large,c7a.large,c8i.large,c8a.large --all-azs
```

### Copy files

`spotsh scp` passes arguments to `scp` and replaces `{s}` with the prepared
SSH address for the selected shell.

```bash
spotsh scp -- ./local-file {s}:/tmp/local-file
spotsh scp -- -rp {s}:/var/log ./spotlogs
```

### Save a configured shell as an AMI

```bash
spotsh image --name my-spotsh-devbox --desc 'Configured spotsh development box'
```

### Start and stop VPN mode

VPN mode uses WireGuard and is currently supported for Amazon Linux 2023 spot
shell instances. It is a full IPv4 tunnel: `vpn start` adds a UDP/26026
security-group rule limited to the current public IP before changing local
routing. The AWS identity therefore needs permission to describe and authorize
security-group ingress rules, in addition to the normal VPN prerequisites.
The client also needs `ping` for the pre-routing tunnel check.

```bash
spotsh launch --os amzn2023
spotsh vpn start
spotsh vpn stop
```

Use `spotsh vpn -v start` (or `spotsh vpn start -v`) for live server and client
diagnostics. The `-v` flag also works with `vpn stop`. Errors and sudo prompts
remain visible without it. Startup checks that the tunnel server responds
before switching IPv4 routing. If the handshake fails, check UDP/26026 ingress,
NAT, keys and the server's WireGuard interface. If the handshake succeeds
but the server does not respond, check its interface and firewall.

`spotsh` saves the active session in `vpn-session.json` in the config directory.
If the save fails, it attempts to restore local routing. `spotsh vpn stop`
works offline, even when the session record is missing. Terminating the
matching instance from this client also stops the local session first.
If cleanup fails, termination stops and reports the error.

Never share private keys or credentials when reporting diagnostic output.

## AI agent workflows

`spotsh` works well as a disposable cloud execution environment for coding
agents and automation. Typical pattern:

```bash
spotsh launch --os ubuntu24.04 --initcmd 'sudo apt-get update && sudo apt-get install -y git build-essential'
spotsh scp -- ./repo.tar.gz {s}:/tmp/repo.tar.gz
spotsh ssh -- 'mkdir -p /tmp/repo && tar xzf /tmp/repo.tar.gz -C /tmp/repo && cd /tmp/repo && make test'
spotsh terminate
```

See [SKILLS.md](SKILLS.md) for command workflows and [AGENTS.md](AGENTS.md)
for repository guidance.

## Command reference

Use `spotsh [--backend ID] [--region REGION] [command]` with global flags
before the command. Run `spotsh help` to list commands and
`spotsh COMMAND --help` to see flags for a command.

```bash
spotsh help
spotsh launch --help
spotsh --region all info --all
```

## Development

This repository expects vendored dependencies for Makefile-based builds.

```bash
make vendor
make build
```

Run the offline suite with OpenSSH installed. It covers the CLI, shared
packages, MicroVM guest and proxy, and both recipe modes.

```bash
make test-offline
```

`make test` and `go test -p 1 ./...` include AWS integration tests under
`./provider/aws/ec2`.
They may query or modify real AWS resources, including EC2 key pairs, VPC/security group
rules, SSM parameters, Spot instances, and AMIs. Do not run the full suite unless
you have AWS credentials configured and understand the possible cost and side
effects.

## How is EC2 Spot different from AWS CloudShell?

AWS CloudShell is browser-based and AWS-managed. The EC2 Spot backend gives
you an EC2 instance with SSH, SCP, selectable instance types, selectable Linux images,
optional IAM role attachment, AMI creation, and optional VPN behavior.

## How is this different from launching EC2 manually?

Manual EC2 launches are flexible but repetitive. `spotsh` packages the common
throwaway-shell workflow into a terminal command: key pair handling, latest AMI
lookup, Spot pricing, placement, launch, SSH, SCP, firewall changes,
tagging, and cleanup.

## Contributing

Pull requests are welcome at <https://github.com/mikeb26/spotsh>.

For major changes, please open an issue first to discuss what you would like to
change.

When changing command behavior, keep CLI UX stable and update both `README.md`
and `cmd/spotsh/help.txt` as needed.

## License

[AGPL-3.0](https://www.gnu.org/licenses/agpl-3.0.en.html)
