export GO111MODULE=on
export GOFLAGS=-mod=vendor

MICROVM_DIR := provider/aws/lambda/microvm
GUEST_DIR := $(MICROVM_DIR)/image
GUEST_CMD := $(MICROVM_DIR)/cmd/microvm-guest
PROXY_CMD := $(MICROVM_DIR)/cmd/microvm-ssh-proxy
GUEST_ARCHIVE := $(GUEST_DIR)/spotsh-microvm.zip
GUEST_SOURCES := $(filter-out %_test.go,$(wildcard $(GUEST_CMD)/*.go))
GUEST_SOURCES += $(MICROVM_DIR)/internal/ports/ports.go

.PHONY: build
build: spotsh microvm-ssh-proxy

spotsh: $(GUEST_ARCHIVE) FORCE
	CGO_ENABLED=0 go build -tags spotsh_prebuilt_guest -o $@ ./cmd/spotsh

microvm-ssh-proxy: FORCE | vendor
	CGO_ENABLED=0 go build -o $@ ./$(PROXY_CMD)

.PHONY: microvm-archive
microvm-archive: $(GUEST_ARCHIVE)

$(GUEST_ARCHIVE): $(GUEST_SOURCES) $(GUEST_CMD) go.mod go.sum $(addprefix $(GUEST_DIR)/,Dockerfile.tmpl sshd_config sudo.sh build.sh compile.sh) | vendor
	sh $(GUEST_DIR)/build.sh

TESTPKGS=. ./provider/aws/...
OFFLINE_TESTPKGS := . ./ssh ./vpn ./provider ./internal/config ./cmd/spotsh/... ./$(PROXY_CMD) ./provider/aws/lambda/microvm
GUEST_RECIPE_TESTS := ^(TestGuestSourceContext|TestBundledGuestRecipe|TestRejectInvalidArchive|TestCustomRecipe)$$

.PHONY: test-offline
test-offline: $(GUEST_ARCHIVE)
	go test $(OFFLINE_TESTPKGS)
	go test -count=1 -v ./$(GUEST_CMD)
	go test -tags spotsh_prebuilt_guest ./provider/aws/lambda/microvm -run '$(GUEST_RECIPE_TESTS)'

# The EC2 and spot integration tests share the default key pair.
.PHONY: test
test:
	go test -p 1 $(TESTPKGS)

unit-tests.xml: FORCE
	aws ec2 delete-key-pair --key-name spotsh.$(AWS_REGION_NAME)
	gotestsum --junitfile unit-tests.xml -- -p 1 $(TESTPKGS)

vendor: go.mod go.sum
	go mod download
	go mod vendor

cmd/spotsh/version.txt:
	git describe --tags > cmd/spotsh/version.txt
	truncate -s -1 cmd/spotsh/version.txt

.PHONY: clean
clean:
	rm -f spotsh microvm-ssh-proxy unit-tests.xml $(GUEST_ARCHIVE)

.PHONY: deps
deps:
	rm -rf go.mod go.sum vendor
	go mod init github.com/mikeb26/spotsh
	GOPROXY=direct go mod tidy
	go mod vendor

FORCE:
