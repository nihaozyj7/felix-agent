//go:build !windows

package main

// ListSystemFonts 非 Windows 平台暂不枚举系统字体,返回 nil(前端回退「跟随系统」)。
func (a *App) ListSystemFonts() []string {
	return nil
}
