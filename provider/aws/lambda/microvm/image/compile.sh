#!/bin/sh
# Copyright © 2026 Mike Brown. All Rights Reserved.
#
# See LICENSE file at the root of this package for license terms

# Compile from the module root or the unpacked source build context.
set -eu
export GOTOOLCHAIN=go1.26.10 GOOS=linux GOARCH=arm64 CGO_ENABLED=0
exec go build -mod=vendor -trimpath -buildvcs=false -ldflags='-s -w -buildid=' -o "$1" ./provider/aws/lambda/microvm/cmd/microvm-guest
