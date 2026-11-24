//go:build !windows

package main

/* desktop OCR 的非 Windows 桩:SnapCpp 是 Windows 程序,这里不做任何特殊处理。 */

import (
	"context"
	"os/exec"
)

func desktopHiddenCmd(ctx context.Context, exe string, args ...string) *exec.Cmd {
	return exec.CommandContext(ctx, exe, args...)
}
