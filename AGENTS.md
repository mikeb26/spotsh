# AGENTS.md

## Project overview
Spot Shell (spotsh) is a Go CLI for disposable AWS shells on EC2 Spot instances and Lambda MicroVMs. It uses the AWS SDK for Go v2 and shares commands across both backends.

## Repository layout
- `.github/ISSUE_TEMPLATE/`: GitHub issue forms for bugs, feature requests, and documentation.
- `cmd/spotsh/`: CLI entrypoint and subcommands. `dispatch.go` uses one table for help and dispatch, including the `ls` alias. `backend.go` registers and selects backends. Pass `--backend` and `--region` before the command. Run `spotsh --help` or `spotsh COMMAND --help` without AWS credentials.
- `cmd/spotsh/backend/`: `backend.Backend` pairs a provider with its launch, inventory, and price flag binders. Mirror the provider's path under this directory. For example, `cmd/spotsh/backend/aws/ec2/spot/` owns the Spot constructor, flag binders, help defaults, and flag validation errors for `provider/aws/ec2/spot/`.
- Register EC2 Spot first and Lambda MicroVMs second. The `cmd/spotsh/backend/aws/lambda/microvm/` adapter sends setup progress to stderr and adds only `launch --image-archive`. Its image determines the OS. Use the common commands for both providers, including `price`, `vpn start` and live `image` capture, which report unsupported operations on MicroVMs.
- `spotsh launch` parses shared and selected backend flags together, then calls the selected provider's typed launch method and prints the instance ID. EC2 Spot accepts `--ami` as an alias for `--image`. Run `spotsh launch -h` to see the selected backend's launch flags and effective local defaults offline.
- `internal/config/` defines global settings, per-provider file paths, and atomic JSON reads and edits. Use `config.Dir()` for the `spotsh` directory under `os.UserConfigDir()`.
- `spotsh config` saves global defaults, then offers each registered backend editor in turn. `spotsh config --default-backend ID` sets the default offline. While their respective files are absent, global settings (`config.json`) and Spot settings (`providers/aws/ec2/spot.json`) independently fall back to `prefs.json`. The first successful save for each scope writes its new file. The global fallback reads legacy `Os` as `DefaultOS`. The Spot editor attempts local WireGuard key setup after saving.
- Bare `spotsh` reads all regional instance states before reusing the sole eligible shell or launching with the global OS and nil provider args. `ssh` and `scp` select existing shells. They use exact lookup for `--instance-id`, then pass the prepared connection to OpenSSH. `ssh --user` overrides the prepared login user. Use `scp --` before client options.
- `ssh/`: Prepared SSH destinations, direct TCP probes, and local OpenSSH client invocation. Providers with direct connections can call `ssh.Probe` during preparation. Providers using a proxy should skip the probe.
- `vpn/`: WireGuard key handling, remote setup, local routing and teardown, and embedded scripts. Use `StartSession` and `StopSession` for local session tracking and `StopSessionFor` before terminating a matching instance. The local record is `vpn-session.json` under `config.Dir()`.
- EC2 Spot's `PrepareUDP` opens caller-only ingress and returns a public UDP endpoint. `vpn start` prepares UDP and SSH separately, then checks the running guest for Amazon Linux 2023 over SSH. `vpn stop` restores routing offline, including when backend configuration or the session record is unavailable. `terminate` cleans up the matching local session before calling `Instance.Terminate` and returns cleanup errors. `image --name [--desc]` uses `Instance.CreateImage` and reports the returned image ID.
- `provider/aws/region.go` provides the default AWS region list. Use `ListRegions` for aggregate queries and `EnabledRegions` for validation or service-specific availability checks. Pass concrete region IDs to `provider.QueryRegions` for concurrent reports.
- `provider/aws/lambda/microvm/` owns Lambda MicroVM regional discovery and settings in `providers/aws/lambda/microvm.json` under `config.Dir()`. Discovery probes managed images in account-enabled regions and works without local instance records.
- Each directory `microvms/<region>/<id>/` under `config.Dir()` records a managed MicroVM even if its private Ed25519 `identity` key is missing. Check the VM with `GetMicrovm` before listing it. A missing VM may belong to another account, so preserve the directory on a scoped not-found response. Confirmed termination removes the local record. Build images, snapshots, archives, buckets, roles, and logs persist.
- MicroVM suspend and resume preserve the local key. Remove the record after Lambda accepts termination or confirms the VM is terminating or terminated. A live MicroVM cannot be captured with `Instance.CreateImage`.
- MicroVM launches stage a private Ed25519 identity under the regional directory and send only its public key to the run hook. Publish the directory by renaming it to the returned VM ID. If publication fails, attempt termination with a separate, bounded cleanup context. Preserve the record if a later startup check is inconclusive.
- MicroVM `ListImages` and `LookupImage` read capacity metadata with the caller's context. Image accessors return the cached launch-version disk limit and the estimated disk plus memory snapshot bytes for retained builds owned by the account. Launch validation uses image and version metadata without reading storage.
- The MicroVM settings editor saves a default region and a regional image ARN. The `--region` hint selects the region to edit independently of the saved default. S3 artifact bucket and IAM build role choices are scoped by AWS partition, account, and region. Press Enter to keep a choice or enter `-` to restore its managed default. The editor checks the region and caller identity and writes local settings only.
- `provider/aws/lambda/microvm/cmd/microvm-guest/` runs the Lambda MicroVM guest. The Amazon Linux 2023 runtime files live in `provider/aws/lambda/microvm/image/`. The lifecycle listener checks the WebSocket bridge for readiness. The run hook installs the per-VM login key, generates host keys after restore, and starts loopback OpenSSH. The `/ssh` route forwards binary WebSocket traffic to OpenSSH.
- The guest lives under the MicroVM provider so both can import [`internal/ports`](provider/aws/lambda/microvm/internal/ports/ports.go). The guest source ZIP includes this package. Keep the Dockerfile arguments and manual build example in `provider/aws/lambda/microvm/image/` in sync. The guest passes the loopback port to sshd with `-p`.
- Lambda MicroVMs set `no_new_privs`. The built-in guest's `/usr/bin/sudo` only prints a warning and exits with status 1. Use `spotsh --backend aws/lambda/microvm ssh --user root` from the host for a root shell.
- `provider/aws/lambda/microvm/cmd/microvm-ssh-proxy/` is the OpenSSH proxy helper. Install `microvm-ssh-proxy` beside the calling executable or on `PATH`. The helper checks the local record, waits for startup, resumes a suspended VM and opens the TLS WebSocket. It requests a five-minute token for `ports.Bridge`. Keep that token out of command arguments and diagnostics.
- MicroVM guest recipes use a source-build archive by default. Run `make microvm-archive` with `zip` and the Go 1.26.10 guest toolchain to generate `provider/aws/lambda/microvm/image/spotsh-microvm.zip` with a static Linux ARM64 guest. Build with `-tags spotsh_prebuilt_guest` to embed the generated archive. Both build modes use the same source-derived recipe identity.
- MicroVM image selection uses an explicit image or archive, then the saved regional image, then the built-in recipe. An image ARN uses the image's current active version and bypasses provisioning. For a recipe, check the expected ARN, image name, ownership tag, and full recipe tag before reuse. The built-in recipe hashes the deterministic source ZIP in both build modes. A custom recipe hashes the full supplied ZIP. Bump `recipeRevision` for build changes outside the archive, such as lifecycle hook settings. See the [guest image guide](provider/aws/lambda/microvm/image/README.md) for recipe identity, caller permissions, and build role access.
- `provider/aws/ec2/` handles AMIs, key pairs, and VPC security groups. Regional networking inventory pages through VPCs and security groups and can look up the AZs for a batch of subnet IDs.
- `provider/aws/ec2/spot/` handles typed Spot launches through EC2 Fleet, spot instances, direct SSH and UDP preparation, regional pricing, account-enabled region selection, and a typed settings editor with a fallback to the legacy preferences file. Use `Provider.RegionalPrices` to query one concrete region and inherit saved instance types when none are provided.
- Spot's `Provider.ListExtras` formats regional key pairs and VPCs selected by `*spot.ListArgs`. Spot instances returned by one `ListInstances` call share a lazy batch for `Instance.Details`. The batch caches the first lookup's results and errors, including cancellation. Call `ListInstances` again to start a fresh batch. `InventoryEnrichmentError` can accompany usable details after a query fails. Incomplete managed-instance discovery returns an error without results.
- `info` and its `ls` alias use the shared regional runner and render common instance and image fields. They append `Instance.Details` and `Provider.ListExtras` text and emit available regional inventory before returning an enrichment error. For Spot, `--keys` and `--vpcs` can select either extra section, and `--all` includes both.
- `price` passes the complete region list to `Provider.Prices` in one call. Use `--output table` (the default) or `--output csv`. Spot queries supplied regions with up to eight workers, sorts the combined rows and formats one report. Both report commands resolve one concrete region by default and enumerate once for `--region all`.
- `os.go`: Shared operating system names, descriptions, and default.
- `.circleci/`: CI build/test/release pipeline.

## Setup / build commands
Prereqs:
- Go: see `go.mod` (currently `go 1.25.0`).
- This repo expects vendored dependencies (Makefile sets `GOFLAGS=-mod=vendor`).
- The Makefile uses `zip` and Go 1.26.10 for the guest. The Go toolchain selector can download that version on first use. An ordinary `go build` or `go install` uses the source recipe and needs no generated archive.

Common commands:
- Vendor deps: `make vendor`
- Run `make build` (or just `make`) to build `spotsh` with the prebuilt guest and `microvm-ssh-proxy` alongside it.
- For a local Go installation, run `go install -mod=vendor ./cmd/spotsh ./provider/aws/lambda/microvm/cmd/microvm-ssh-proxy`. This installs both host commands and embeds the source recipe in `spotsh`.
- Run `make test-offline` for shared, CLI, guest, proxy and MicroVM tests, including both recipe modes. The separate `make test` target accesses live AWS.
- Clean: `make clean`

## Testing instructions (important: AWS integration tests)
The **integration tests** under `./provider/aws/ec2` call real AWS APIs and may create/modify resources.

- Minimal local unit tests only (no AWS calls):
  - `go test -mod=vendor ./cmd/spotsh -run 'Test(BareMicroVM|MicroVM)'` exercises both registered adapters, MicroVM first use, reconnects, termination and inventory with local AWS fixtures. The subprocess tests disable release checks and record SSH and SCP arguments and exit status through `PATH`. Client handoff diagnostics go to stderr.
  - `go test ./ssh ./vpn . ./provider ./internal/config ./cmd/spotsh/...` (SSH probe tests use fake dials and a loopback listener, the proxy argument test uses local OpenSSH, VPN tests mock network, sudo, and AWS operations, and CLI report tests use fake providers and a loopback EC2 endpoint).
  - `go test -mod=vendor ./provider/aws/lambda/microvm` (region, settings, build resources, and image inventory tests use temporary config homes, fake credentials, and loopback endpoints for EC2, Lambda MicroVMs, STS, S3, and IAM).
  - Repeat the MicroVM recipe tests with `go test -mod=vendor -tags spotsh_prebuilt_guest ./provider/aws/lambda/microvm -run '^(TestGuestSourceContext|TestBundledGuestRecipe|TestRejectInvalidArchive|TestCustomRecipe)$'` after `make microvm-archive`.
  - `go test -mod=vendor ./provider/aws/lambda/microvm/cmd/microvm-guest ./provider/aws/lambda/microvm/cmd/microvm-ssh-proxy` (loopback only). Run `go test -mod=vendor -count=1 -v ./provider/aws/lambda/microvm/cmd/microvm-guest -run '^TestGuestHooksAndBinarySCP$'` as an unprivileged Linux user with `/usr/sbin/sshd`, `ssh-keygen`, `ssh`, `scp` and the local OpenSSH runtime directory available. Check that the test passed without a skip.
  - `go test -mod=vendor ./provider/aws/ec2 -run '^TestRegionalImage(Inventory|Lookup|Destroy|Capacity|CapacityCancellation)Offline$'` (regional AMI tests use fake credentials and a loopback EC2 endpoint).
  - `go test -mod=vendor ./provider/aws/ec2/spot -run '^TestSpot(Region(Precedence|Cancellation)|Configure(Key|EnteredRegion|Abort|ConcurrentRegions)|ProviderIDOffline|ImagesOffline|Instance(Discovery|Incomplete|State)Offline)$'` (Spot provider tests use temporary config homes and a loopback EC2 endpoint).
  - `go test -mod=vendor ./provider/aws/ec2/spot -run '^TestSpotPrepareSSH(Offline|CancellationOffline)$'` (SSH preparation tests also fake public IP discovery and SSH probe results).
  - `go test -mod=vendor ./provider/aws/ec2/spot -run '^TestSpotPrepareUDP(Cancellation)?Offline$'` (UDP preparation tests use a loopback EC2 endpoint and fake caller IP discovery).
  - `go test -mod=vendor ./provider/aws/ec2/spot -run '^TestSpotInstance(Terminate|Capture)(Cancellation)?Offline$'` (lifecycle tests use a loopback EC2 endpoint).
  - `go test -mod=vendor ./provider/aws/ec2/spot -run '^Test(SpotLaunch(Overrides|ImageSelection|Errors|PreparationCancellation|AggregateRegion)Offline|FleetPriceCancellationOffline|BuildFleetLaunchTemplateOverrides.*)$'` (launch tests use temporary config homes, fake credentials, and loopback EC2 and SSM endpoints).
  - `go test -mod=vendor ./provider/aws/ec2/spot -run '^TestSpotRegionalPrice(s|Defaults|Cancellation|Incomplete|HistoryPageFailure)Offline$'` (pricing tests use temporary config homes, fake credentials, and a loopback EC2 endpoint).
  - `go test -mod=vendor -race ./provider` (includes the bounded regional query tests).
  - `go test -mod=vendor ./provider/aws/ec2/spot -run '^TestSpotPriceReport.*Offline$'` (combined pricing reports use temporary config homes, fake credentials, and a loopback EC2 endpoint).
  - `go test -mod=vendor ./provider/aws/ec2/spot -run '^TestSpotInventory(Batch|Failures|SubnetFallback)Offline$'` and `go test -mod=vendor ./provider/aws/ec2 -run '^TestLookupVpcSecurityGroupsOffline$'` (inventory tests use temporary homes, fake credentials, and a loopback EC2 endpoint).
  - `go test -mod=vendor ./provider/aws/ec2/spot -run '^TestSpot(ListExtras|InstanceDetails(Failure|Cancellation))Offline$'` (regional text reports use a loopback EC2 endpoint).

- Full test suite (requires AWS credentials + may create resources):
  - `go test -p 1 ./...` (or `make test`). The EC2 key and spot launch tests share the default key pair.

Running the full suite may:
- Create/delete EC2 key pairs.
- Query/modify VPC/security group rules.
- Query SSM parameters for AMI IDs.
- Launch/terminate spot instances.

Requirements for full tests:
- AWS credentials available via standard mechanisms (e.g., `~/.aws/config`, env vars, SSO, etc.).
- An AWS region configured (same default as `aws configure`).
- Expect failures in sandboxed/CI environments without AWS credentials/permissions.

CI-specific:
- Keep CircleCI's `cimg/go` tag aligned with the guest toolchain in `provider/aws/lambda/microvm/image/compile.sh`. CI installs OpenSSH and `zip`, then runs `make vendor`, `make build` and `make test-offline` before AWS setup. It runs the live tests with `-p 1` after AWS setup.
- `make unit-tests.xml` requires `aws` CLI and `gotestsum` and interacts with AWS.

Agent guidance:
- Do **not** run AWS integration tests unless the user explicitly wants it and understands the cost/side effects.
- Tests that use spotsh settings or VPN keys should set a temporary `HOME` and clear `XDG_CONFIG_HOME` or point it at a temporary directory.
- If you need quick validation in restricted environments, use the local unit test command above plus `gofmt` and compile checks.

## Keeping AGENTS.md up to date
- Update this `AGENTS.md` whenever you change workflows, repo layout, build/test commands, CI behavior, or any guidance an agent would rely on.

## Code style / conventions
- Keep commands common to all providers. Stop and consult the user if the CLI appears to need a provider or resource type assertion or if a shared interface needs to change.
- Use AWS as the source of truth for lifecycle state and prefer instance tags for discovery. Never persist running state locally. Keep VPN session tracking local so the client can restore its network configuration.
- Reserve `suspending` and `suspended` for resumable instances and use the same selection rule across providers for bare `spotsh`.
- Include Mike Brown's copyright notice and LICENSE reference in every new file, including tests and scripts. Follow the header in `provider/provider.go`, using the creation year and the file's comment syntax. Keep any shebang first.
- Run `gofmt` on any modified `.go` files.
- Follow DRY (Don't Repeat Yourself). Look for existing code to reuse before writing new code. If an existing function does most of what you need, first extract the shared logic into reusable functions in a separate, behavior-preserving commit. Then use those functions to implement the new behavior. Avoid copying a function and making small edits to the copy.
- Avoid inline anonymous type declarations. When a type is used only within one function, give it a name and define it inside that function. For example, declare `type field struct{ label, value string }` before the loop and range over `[]field{...}`.
- Prefer named functions and methods. An anonymous function is generally appropriate if its body is three lines or fewer, or if it is a closure in a trivial wrapper that binds an argument for another function.
- Prefer constructors (`New`, `NewFoo`, or `newFoo`) for nontrivial structs, including argument types like `spot.LaunchArgs`. Set defaults and establish invariants in the constructor so callers receive a ready-to-use value. For example, initialize slices there when the type requires them to be non-nil. Struct literals are fine for simple types like `provider.PriceOptions`.
- Avoid `NewWithX` constructors for optional settings. Prefer a `WithX` method that configures and returns its receiver so callers can chain options, as in `microvm.New().WithProgress(w)`.
- Define sentinel errors, errors with fixed messages, and custom error types and their methods in the Go package's `errors.go`. Keep context-specific formatting and wrapping at the call site. Test fixtures can define errors in the tests that use them.
- Prefer small, targeted changes; avoid introducing new dependencies unless necessary.
- Keep CLI UX stable:
  - Flag names and help text are user-facing.
  - `cmd/spotsh/help.txt` is embedded and should be updated if command semantics change.

Treat these coding style preferences as guidelines. Use judgment when an exception improves readability.

## Security / operational safety
- Never log or exfiltrate AWS credentials, account IDs, or other secrets.
- Be cautious with changes that affect resource creation/deletion (EC2, IAM, SG rules, AMIs) and anything that could increase cost.
- The VPN feature shells out to local and remote commands (WireGuard/SSH). Treat embedded scripts as security-sensitive.
- `spotsh vpn -v start` and `spotsh vpn -v stop` enable live diagnostics; the flag is also accepted after the action. Safety checks, errors, and sudo prompts remain active without it.

## Release notes
- Releases are handled in CircleCI and use `git describe --tags` to populate `cmd/spotsh/version.txt` for tagged builds. Publish `spotsh` and `microvm-ssh-proxy` together under the same tag. The GitHub path of `spotsh upgrade` replaces the CLI alone. Refresh the installed helper separately from the matching release.
