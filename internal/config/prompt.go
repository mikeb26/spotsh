/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package config

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"strings"
)

// Prompt reads one trimmed answer from the reader shared by the config editors.
func Prompt(ctx context.Context, in *bufio.Reader, out io.Writer, format string, args ...any) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if _, err := fmt.Fprintf(out, format, args...); err != nil {
		return "", err
	}
	line, err := in.ReadString('\n')
	if contextErr := ctx.Err(); contextErr != nil {
		return "", contextErr
	}
	if err == io.EOF && len(line) > 0 {
		err = nil
	}
	return strings.TrimSpace(line), err
}
