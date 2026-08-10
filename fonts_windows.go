//go:build windows

package main

import (
	"sort"
	"strings"

	"golang.org/x/sys/windows/registry"
)

// ListSystemFonts 返回 Windows 已安装字体名列表(读注册表
// HKLM\SOFTWARE\Microsoft\Windows NT\CurrentVersion\Fonts,去括号后缀、
// 去重、按名排序),供前端「内容字体」下拉选择。读取失败返回 nil。
func (a *App) ListSystemFonts() []string {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, `SOFTWARE\Microsoft\Windows NT\CurrentVersion\Fonts`, registry.READ)
	if err != nil {
		return nil
	}
	defer k.Close()

	names, err := k.ReadValueNames(-1)
	if err != nil {
		return nil
	}
	seen := map[string]bool{}
	out := make([]string, 0, len(names))
	for _, n := range names {
		// 值名形如 "Arial (TrueType)" / "微软雅黑 & 微软雅黑 UI (TrueType)",
		// 去掉括号及括号内后缀得到字体显示名(同名字体多种格式只保留一个)
		font := n
		if i := strings.Index(font, "("); i >= 0 {
			font = strings.TrimSpace(font[:i])
		}
		font = strings.TrimSpace(font)
		if font == "" || seen[font] {
			continue
		}
		seen[font] = true
		out = append(out, font)
	}
	sort.Strings(out)
	return out
}
