export GO111MODULE=on
export GOFLAGS=-mod=vendor

MICROVM_DIR := provider/aws/lambda/microvm
GUEST_DIR := $(MICROVM_DIR)/image
GUEST_CMD := $(MICROVM_DIR)/cmd/microvm-guest
GUEST_ARCHIVE := $(GUEST_DIR)/spotsh-microvm.zip
GUEST_SOURCES := $(filter-out %_test.go,$(wildcard $(GUEST_CMD)/*.go))
GUEST_SOURCES += $(MICROVM_DIR)/internal/ports/ports.go

.PHONY: build
build: cmd/spotsh

cmd/spotsh: FORCE
	CGO_ENABLED=0 go build -o spotsh cmd/spotsh/*.go

.PHONY: microvm-archive
microvm-archive: $(GUEST_ARCHIVE)

$(GUEST_ARCHIVE): $(GUEST_SOURCES) $(GUEST_CMD) go.mod go.sum $(addprefix $(GUEST_DIR)/,Dockerfile.tmpl sshd_config sudo.sh build.sh compile.sh) | vendor
	sh $(GUEST_DIR)/build.sh

TESTPKGS=. ./provider/aws/...

# The EC2 and spot integration tests share the default key pair.
.PHONY: test
test:
	go test -p 1 $(TESTPKGS)

unit-tests.xml: FORCE
	aws ec2 delete-key-pair --key-name spotsh.$(AWS_REGION_NAME)
	gotestsum --junitfile unit-tests.xml -- -p 1 $(TESTPKGS)

vendor: go.mod
	go mod download
	go mod vendor

cmd/spotsh/version.txt:
	git describe --tags > cmd/spotsh/version.txt
	truncate -s -1 cmd/spotsh/version.txt

.PHONY: clean
clean:
	rm -f spotsh unit-tests.xml $(GUEST_ARCHIVE)

.PHONY: deps
deps:
	rm -rf go.mod go.sum vendor
	go mod init github.com/mikeb26/spotsh
	GOPROXY=direct go mod tidy
	go mod vendor

FORCE:
