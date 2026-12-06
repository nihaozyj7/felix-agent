package compact

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// newTestSandbox 在临时目录里建一个完整沙箱。
func newTestSandbox(t *testing.T) (*Sandbox, string) {
	t.Helper()
	base := t.TempDir()
	sb, err := NewSandbox(filepath.Join(base, "archive"), filepath.Join(base, "notes"), filepath.Join(base, "run"))
	if err != nil {
		t.Fatalf("NewSandbox: %v", err)
	}
	return sb, base
}

// TestSandboxResolveAccepts 合法的四区相对路径都能解析到对应根目录内。
func TestSandboxResolveAccepts(t *testing.T) {
	sb, base := newTestSandbox(t)
	cases := []struct {
		path  string
		write bool
		want  string
	}{
		{"input/0001.md", false, filepath.Join(base, "archive", "0001.md")},
		{"input/sub/0002.md", false, filepath.Join(base, "archive", "sub", "0002.md")},
		{"notes/0001.md", true, filepath.Join(base, "notes", "0001.md")},
		{"scratch/draft.md", true, filepath.Join(base, "run", "scratch", "draft.md")},
		{"out/chapter.json", true, filepath.Join(base, "run", "out", "chapter.json")},
		{`notes\win.md`, true, filepath.Join(base, "notes", "win.md")},
		{"input/./0.md", false, filepath.Join(base, "archive", "0.md")},
	}
	for _, c := range cases {
		got, err := sb.Resolve(c.path, c.write)
		if err != nil {
			t.Errorf("Resolve(%q) 意外失败: %v", c.path, err)
			continue
		}
		if got != c.want {
			t.Errorf("Resolve(%q) = %q, want %q", c.path, got, c.want)
		}
	}
}

// TestSandboxResolveRejects 越界与非法路径一律拒绝(安全边界)。
func TestSandboxResolveRejects(t *testing.T) {
	sb, _ := newTestSandbox(t)
	cases := []struct {
		name  string
		path  string
		write bool
	}{
		{"空路径", "  ", false},
		{"父目录逃逸", "../evil.md", true},
		{"深层父目录逃逸", "input/../../evil.md", true},
		{"绝对路径", "/etc/passwd", false},
		{"盘符路径", "C:/Windows/win.ini", false},
		{"反斜杠盘符", `C:\Windows\win.ini`, false},
		{"UNC 路径", `\\server\share\x`, false},
		{"未知区", "secrets/x.md", false},
		{"裸文件名", "notes", true}, // 只有区名没有文件 → 解析到目录本身是允许的,这里测的是非法区名
		{"写只读区", "input/0001.md", true},
	}
	for _, c := range cases {
		_, err := sb.Resolve(c.path, c.write)
		if c.name == "裸文件名" {
			// notes 本身是合法区根,允许(返回目录路径)
			if err == nil {
				continue
			}
			t.Errorf("%s: Resolve(%q) 意外失败: %v", c.name, c.path, err)
			continue
		}
		if err == nil {
			t.Errorf("%s: Resolve(%q, write=%v) 应被拒绝", c.name, c.path, c.write)
		}
	}
}

// TestSandboxRel 真实路径能反查回逻辑区相对路径。
func TestSandboxRel(t *testing.T) {
	sb, base := newTestSandbox(t)
	full := filepath.Join(base, "archive", "a", "b.md")
	if got := sb.Rel(full); got != "input/a/b.md" {
		t.Errorf("Rel = %q, want input/a/b.md", got)
	}
	if got := sb.Rel(filepath.Join(base, "archive")); got != "input/" {
		t.Errorf("Rel(archive) = %q, want input/", got)
	}
	if got := sb.Rel(filepath.Join(base, "elsewhere")); got != "" {
		t.Errorf("Rel(工作区外) = %q, want 空", got)
	}
}

// TestSandboxRejectsSymlinkEscape 指向工作区外的符号链接必须被拒绝。
// Windows 上普通用户可能建不了符号链接,建不出来就跳过(不算失败)。
func TestSandboxRejectsSymlinkEscape(t *testing.T) {
	sb, base := newTestSandbox(t)
	outside := filepath.Join(base, "outside")
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	link := filepath.Join(base, "archive", "escape")
	if err := os.Symlink(outside, link); err != nil {
		t.Skipf("无法创建符号链接(权限不足): %v", err)
	}
	if _, err := sb.Resolve("input/escape/x.md", false); err == nil {
		t.Fatal("经符号链接逃逸工作区的路径应被拒绝")
	}
}

// TestAreaOf 逻辑区识别。
func TestAreaOf(t *testing.T) {
	cases := map[string]string{
		"input/a.md":   AreaInput,
		"notes/a.md":   AreaNotes,
		"out/x.json":   AreaOut,
		"scratch/t.md": AreaScratch,
		`notes\a.md`:   AreaNotes,
		"other/a.md":   "",
		"":             "",
	}
	for in, want := range cases {
		if got := AreaOf(in); got != want {
			t.Errorf("AreaOf(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestReadToolMarksCoverageOnlyAtEOF read 读完最后一行才记「已读」。
func TestReadToolMarksCoverageOnlyAtEOF(t *testing.T) {
	sb, base := newTestSandbox(t)
	path := filepath.Join(base, "archive", "0001.md")
	body := strings.Repeat("行内容\n", 200)
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatalf("写入测试段失败: %v", err)
	}
	cov := NewCoverage()
	tools := NewTools(sb, cov)
	read := Find(tools, "read")

	// 先读前 10 行:不应记为已读
	if _, err := read.Handler(t.Context(), []byte(`{"path":"input/0001.md","start_line":1,"end_line":10}`)); err != nil {
		t.Fatalf("read 失败: %v", err)
	}
	if cov.Snapshot()["input/0001.md"] {
		t.Error("只读了前 10 行不应记为已读")
	}
	// 再读剩余全部:应记为已读
	if _, err := read.Handler(t.Context(), []byte(`{"path":"input/0001.md","start_line":11}`)); err != nil {
		t.Fatalf("read 失败: %v", err)
	}
	if !cov.Snapshot()["input/0001.md"] {
		t.Error("读到文件末尾应记为已读")
	}
	if miss := cov.Missing([]string{"input/0001.md"}); len(miss) != 0 {
		t.Errorf("Missing = %v, want 空", miss)
	}
}

// TestWriteToolRejectsInput input/ 不可写。
func TestWriteToolRejectsInput(t *testing.T) {
	sb, _ := newTestSandbox(t)
	write := Find(NewTools(sb, NewCoverage()), "write")
	if _, err := write.Handler(t.Context(), []byte(`{"path":"input/0001.md","content":"x"}`)); err == nil {
		t.Fatal("写入 input/ 应被拒绝")
	}
}

// TestEditTool 精确替换与全量替换。
func TestEditTool(t *testing.T) {
	sb, base := newTestSandbox(t)
	full := filepath.Join(base, "notes", "n.md")
	if err := os.WriteFile(full, []byte("alpha beta alpha"), 0o644); err != nil {
		t.Fatalf("写入失败: %v", err)
	}
	edit := Find(NewTools(sb, NewCoverage()), "edit")
	if _, err := edit.Handler(t.Context(), []byte(`{"path":"notes/n.md","old":"alpha","new":"X"}`)); err != nil {
		t.Fatalf("edit 失败: %v", err)
	}
	if got, _ := os.ReadFile(full); string(got) != "X beta alpha" {
		t.Errorf("单次替换结果 = %q", string(got))
	}
	if _, err := edit.Handler(t.Context(), []byte(`{"path":"notes/n.md","old":"alpha","new":"X","replace_all":true}`)); err != nil {
		t.Fatalf("edit(all) 失败: %v", err)
	}
	if got, _ := os.ReadFile(full); string(got) != "X beta X" {
		t.Errorf("全量替换结果 = %q", string(got))
	}
	// old 不匹配要报错,不能静默成功
	if _, err := edit.Handler(t.Context(), []byte(`{"path":"notes/n.md","old":"不存在","new":"y"}`)); err == nil {
		t.Fatal("old 未匹配应报错")
	}
}

// TestGrepTool grep 能定位到段内行号。
func TestGrepTool(t *testing.T) {
	sb, base := newTestSandbox(t)
	if err := os.WriteFile(filepath.Join(base, "archive", "0001.md"), []byte("第一行\n用户要求不要动 X\n第三行"), 0o644); err != nil {
		t.Fatalf("写入失败: %v", err)
	}
	grep := Find(NewTools(sb, NewCoverage()), "grep")
	out, err := grep.Handler(t.Context(), []byte(`{"pattern":"不要动"}`))
	if err != nil {
		t.Fatalf("grep 失败: %v", err)
	}
	if !strings.Contains(out, "input/0001.md:2:") {
		t.Errorf("命中结果未带文件:行号, got %q", out)
	}
}

// TestLsTool ls 列出 input 段文件。
func TestLsTool(t *testing.T) {
	sb, base := newTestSandbox(t)
	if err := os.WriteFile(filepath.Join(base, "archive", "0001.md"), []byte("x"), 0o644); err != nil {
		t.Fatalf("写入失败: %v", err)
	}
	ls := Find(NewTools(sb, NewCoverage()), "ls")
	out, err := ls.Handler(t.Context(), []byte(`{}`))
	if err != nil {
		t.Fatalf("ls 失败: %v", err)
	}
	if !strings.Contains(out, "input/0001.md") {
		t.Errorf("ls 输出不含段文件: %q", out)
	}
}
