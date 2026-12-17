/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package microvm

import (
	"fmt"
	"strings"
	"testing"
)

func TestMicroVMImageBuildProgressOffline(t *testing.T) {
	var output strings.Builder
	p := New()
	if p.WithProgress(&output) != p {
		t.Fatal("WithProgress must return the configured provider")
	}
	fmt.Fprint(p.progress, "building")
	p.WithProgress(nil)
	fmt.Fprint(p.progress, "silent")
	if got := output.String(); got != "building" {
		t.Fatalf("progress = %q, want only the message before disabling output", got)
	}
}
