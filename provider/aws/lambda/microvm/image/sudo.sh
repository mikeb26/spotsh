#!/bin/sh
# Copyright © 2026 Mike Brown. All Rights Reserved.
#
# See LICENSE file at the root of this package for license terms

printf '%s\n' \
    'AWS Lambda MicroVMs set no_new_privs, so sudo cannot grant root access.' \
    'For a root shell, reconnect from your local machine with' \
    '  spotsh --backend aws/lambda/microvm ssh --user root' >&2
exit 1
