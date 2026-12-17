#!/bin/sh
# Copyright © 2026 Mike Brown. All Rights Reserved.
#
# See LICENSE file at the root of this package for license terms

# Invoked at the repository root by make microvm-archive.
set -eu
image_dir=provider/aws/lambda/microvm/image
stage=$(mktemp -d "$image_dir/.build.XXXXXXXX")
trap 'rm -rf "$stage"' EXIT
export TZ=UTC
sh "$image_dir/compile.sh" "$stage/microvm-guest"
sed 's/@GUEST@/microvm-guest/' "$image_dir/Dockerfile.tmpl" > "$stage/Dockerfile"
chmod 0644 "$stage/Dockerfile"
install -m 0644 "$image_dir/sshd_config" "$image_dir/sudo.sh" "$stage/"
chmod 0755 "$stage/microvm-guest"
(
    cd "$stage"
    set -- Dockerfile sshd_config sudo.sh microvm-guest
    touch -t 198001010000 "$@"
    zip -q -X spotsh-microvm.zip "$@"
)
mv "$stage/spotsh-microvm.zip" "$image_dir/"
