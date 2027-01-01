package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func outsideArgs(t *testing.T, v any) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("参数序列化失败: %v", err)
	}
	return b
}

// TestOutsideReadTargets 校验内置读文件工具(ls/read/grep/show_files/view_image/ocr)
// 的目标越界判定:工作区内 → 空串,工作区外 → 该绝对路径;路径解析口径与各工具实际
// 使用的 resolveInWorkspace 一致(去空白、相对路径锚定工作区、绝对路径原样)。
func TestOutsideReadTargets(t *testing.T) {
	ws := t.TempDir()
	outside := t.TempDir()
	inFile := filepath.Join(ws, "a.txt")
	outFile := filepath.Join(outside, "secret.txt")
	for _, p := range []string{inFile, outFile, filepath.Join(ws, "sub", "b.txt")} {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatalf("准备目录失败: %v", err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatalf("准备文件失败: %v", err)
		}
	}
	parent := filepath.Dir(ws)
	cases := []struct {
		name string
		tool string
		args any
		want string
	}{
		{"read 工作区内", "read", map[string]any{"path": "a.txt"}, ""},
		{"read 相对路径规范化后仍在区内", "read", map[string]any{"path": " sub/../a.txt "}, ""},
		{"read 绝对路径在区外", "read", map[string]any{"path": outFile}, outFile},
		{"read 带空白仍判越界", "read", map[string]any{"path": "  ../escape.txt  "}, filepath.Join(parent, "escape.txt")},
		{"read 区外不存在的文件", "read", map[string]any{"path": filepath.Join(outside, "nope.txt")}, filepath.Join(outside, "nope.txt")},
		{"ocr 区外", "ocr", map[string]any{"path": outFile}, outFile},
		{"ocr 区内", "ocr", map[string]any{"path": "a.txt"}, ""},
		{"view_image path 区外", "view_image", map[string]any{"path": outFile}, outFile},
		{"view_image path 区内", "view_image", map[string]any{"path": "a.txt"}, ""},
		{"view_image paths 命中第二项", "view_image", map[string]any{"paths": []string{inFile, outFile}}, outFile},
		{"ls 区外目录", "ls", map[string]any{"path": outside}, outside},
		{"ls 相对 .. 越界", "ls", map[string]any{"path": ".."}, parent},
		{"ls 留空走工作区根", "ls", map[string]any{"path": ""}, ""},
		{"ls 缺省参数", "ls", map[string]any{}, ""},
		{"grep dir 区外", "grep", map[string]any{"pattern": "x", "dir": outside}, outside},
		{"grep dir 区内", "grep", map[string]any{"pattern": "x", "dir": "sub"}, ""},
		{"grep 缺省 dir 走工作区根", "grep", map[string]any{"pattern": "x"}, ""},
		{"show_files 多路径命中区外", "show_files", map[string]any{"files": []string{inFile, outFile}, "intro": "x"}, outFile},
		{"show_files 全在区内", "show_files", map[string]any{"files": []string{inFile, filepath.Join(ws, "sub", "b.txt")}, "intro": "x"}, ""},
		{"show_files 空列表", "show_files", map[string]any{"files": []string{}, "intro": "x"}, ""},
		{"写工具口径不变(区内)", "write", map[string]any{"path": "a.txt"}, ""},
		{"写工具口径不变(区外)", "write", map[string]any{"path": outFile}, outFile},
		{"无路径参数的工具不参与", "memory", map[string]any{"path": outFile}, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := outsideWriteTarget(c.tool, outsideArgs(t, c.args), ws); got != c.want {
				t.Fatalf("outsideWriteTarget(%s) = %q, want %q", c.tool, got, c.want)
			}
		})
	}

	if got := outsideWriteTarget("read", json.RawMessage(`{"path":`), ws); got != "" {
		t.Errorf("非法 JSON 应返回空串,got %q", got)
	}
	if got := outsideWriteTarget("read", outsideArgs(t, map[string]any{"path": outFile}), ""); got != "" {
		t.Errorf("无工作区时应返回空串,got %q", got)
	}
}

// TestOutsideReadTargetFileSymlink 校验区内指向区外的文件符号链接:读工具必须展开
// 目标自身按真实路径判断(只看父级祖先会漏掉);写工具的旧口径不变(目标本身是符号
// 链接由 secureWriteTarget 直接拒绝,不经确认条)。
func TestOutsideReadTargetFileSymlink(t *testing.T) {
	ws := t.TempDir()
	outside := t.TempDir()
	outFile := filepath.Join(outside, "secret.txt")
	if err := os.WriteFile(outFile, []byte("x"), 0o644); err != nil {
		t.Fatalf("准备文件失败: %v", err)
	}
	link := filepath.Join(ws, "alias.txt")
	if err := os.Symlink(outFile, link); err != nil {
		t.Skipf("当前环境无法创建符号链接: %v", err)
	}
	if got := outsideWriteTarget("read", outsideArgs(t, map[string]any{"path": link}), ws); got != link {
		t.Fatalf("read 经符号链接读向区外应判越界,got %q, want %q", got, link)
	}
	if got := outsideWriteTarget("read", outsideArgs(t, map[string]any{"path": "alias.txt"}), ws); got != link {
		t.Fatalf("相对路径写法也应判越界,got %q, want %q", got, link)
	}
	if got := outsideWriteTarget("write", outsideArgs(t, map[string]any{"path": link}), ws); got != "" {
		t.Fatalf("写工具对符号链接目标的旧判定不应变化,got %q", got)
	}
}

// TestOutsideReadTargetDirLinkEscape 校验区内的目录链接(symlink / junction)指向区外:
// 直接读链接目录、读链接下的文件、必须授权；从工作区根递归遍历则跳过链接。
func TestOutsideReadTargetDirLinkEscape(t *testing.T) {
	ws := t.TempDir()
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("x"), 0o644); err != nil {
		t.Fatalf("准备文件失败: %v", err)
	}
	link := filepath.Join(ws, "linkdir")
	if !makeDirLink(t, link, outside) {
		t.Skipf("当前环境无法创建目录链接")
	}
	if got := outsideWriteTarget("ls", outsideArgs(t, map[string]any{"path": "linkdir"}), ws); got != link {
		t.Errorf("ls 链接目录应判越界,got %q, want %q", got, link)
	}
	if got := outsideWriteTarget("grep", outsideArgs(t, map[string]any{"pattern": "x", "dir": "linkdir"}), ws); got != link {
		t.Errorf("grep 链接目录应判越界,got %q, want %q", got, link)
	}
	deep := filepath.Join(link, "secret.txt")
	if got := outsideWriteTarget("read", outsideArgs(t, map[string]any{"path": "linkdir/secret.txt"}), ws); got != deep {
		t.Errorf("经链接目录读区外文件应判越界,got %q, want %q", got, deep)
	}
	_, err := walkFiles(context.Background(), ws, func(full, rel string, d os.DirEntry) error {
		if d.Name() == "secret.txt" || full == link {
			t.Errorf("递归读穿链接: %s", rel)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// TestOutsideReadTargetDirLinkInside 校验区内指向区内的目录链接不算越界(不能误报)。
func TestOutsideReadTargetDirLinkInside(t *testing.T) {
	ws := t.TempDir()
	sub := filepath.Join(ws, "sub")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatalf("准备目录失败: %v", err)
	}
	if err := os.WriteFile(filepath.Join(sub, "b.txt"), []byte("x"), 0o644); err != nil {
		t.Fatalf("准备文件失败: %v", err)
	}
	link := filepath.Join(ws, "alias")
	if !makeDirLink(t, link, sub) {
		t.Skipf("当前环境无法创建目录链接")
	}
	for _, args := range []map[string]any{
		{"path": "."},
		{"path": "alias"},
	} {
		if got := outsideWriteTarget("ls", outsideArgs(t, args), ws); got != "" {
			t.Errorf("ls %v 区内链接目录不应判越界,got %q", args, got)
		}
	}
	if got := outsideWriteTarget("grep", outsideArgs(t, map[string]any{"pattern": "x"}), ws); got != "" {
		t.Errorf("grep 工作区根内含区内链接目录不应判越界,got %q", got)
	}
	if got := outsideWriteTarget("read", outsideArgs(t, map[string]any{"path": "alias/b.txt"}), ws); got != "" {
		t.Errorf("经区内链接目录读区内文件不应判越界,got %q", got)
	}
}
