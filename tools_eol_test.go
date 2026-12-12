package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

/* ================= edit 工具的换行符 / BOM 容错测试 ================= */

// TestApplyReplaceEOL 表驱动验证 applyReplace 的换行符与 BOM 容错:
// old/new 用 LF 或 CRLF 表述都应命中 CRLF 文件与 LF 文件;
// 写回时未改动的字节保持原样,插入的 new 采用文件自身的主换行风格。
func TestApplyReplaceEOL(t *testing.T) {
	cases := []struct {
		name       string
		content    string
		old        string
		new        string
		replaceAll bool
		wantOut    string
		wantMatch  int
		wantRepl   int
		wantErr    bool
	}{
		{
			name:      "CRLF 文件 + LF 原文(单行)",
			content:   "aaa\r\nbbb\r\n",
			old:       "bbb",
			new:       "ccc",
			wantOut:   "aaa\r\nccc\r\n",
			wantMatch: 1,
			wantRepl:  1,
		},
		{
			name:      "CRLF 文件 + LF 原文(多行)",
			content:   "line1\r\nline2\r\nline3\r\n",
			old:       "line1\nline2",
			new:       "A\nB",
			wantOut:   "A\r\nB\r\nline3\r\n",
			wantMatch: 1,
			wantRepl:  1,
		},
		{
			name:      "CRLF 文件 + CRLF 原文(多行)",
			content:   "line1\r\nline2\r\nline3\r\n",
			old:       "line1\r\nline2",
			new:       "A\r\nB",
			wantOut:   "A\r\nB\r\nline3\r\n",
			wantMatch: 1,
			wantRepl:  1,
		},
		{
			name:      "LF 文件 + CRLF 原文(多行)",
			content:   "x\ny\n",
			old:       "x\r\ny",
			new:       "P\r\nQ",
			wantOut:   "P\nQ\n",
			wantMatch: 1,
			wantRepl:  1,
		},
		{
			name:      "LF 文件保持 LF",
			content:   "a\nb\n",
			old:       "a\nb",
			new:       "X\nY",
			wantOut:   "X\nY\n",
			wantMatch: 1,
			wantRepl:  1,
		},
		{
			name:      "删除片段(多行,CRLF 文件)",
			content:   "keep\r\ndrop1\r\ndrop2\r\ntail\r\n",
			old:       "drop1\ndrop2\n",
			new:       "",
			wantOut:   "keep\r\ntail\r\n",
			wantMatch: 1,
			wantRepl:  1,
		},
		{
			name:      "多处匹配默认只换第一处",
			content:   "a\na\na\n",
			old:       "a",
			new:       "b",
			wantOut:   "b\na\na\n",
			wantMatch: 3,
			wantRepl:  1,
		},
		{
			name:       "replace_all 全部替换(CRLF 保持)",
			content:    "a\r\na\r\n",
			old:        "a",
			new:        "b",
			replaceAll: true,
			wantOut:    "b\r\nb\r\n",
			wantMatch:  2,
			wantRepl:   2,
		},
		{
			name:      "BOM 不参与匹配且写回保留",
			content:   "\ufeffpackage main\n\nfunc a() {}\n",
			old:       "package main\n",
			new:       "package main // hi\n",
			wantOut:   "\ufeffpackage main // hi\n\nfunc a() {}\n",
			wantMatch: 1,
			wantRepl:  1,
		},
		{
			name:    "未找到报错",
			content: "abc\n",
			old:     "xyz",
			new:     "1",
			wantErr: true,
		},
		{
			name:    "空 old 报错",
			content: "abc\n",
			old:     "",
			new:     "1",
			wantErr: true,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			out, matched, replaced, err := applyReplace(c.content, c.old, c.new, c.replaceAll)
			if c.wantErr {
				if err == nil {
					t.Fatalf("应报错,却返回 %q", out)
				}
				return
			}
			if err != nil {
				t.Fatalf("意外错误: %v", err)
			}
			if out != c.wantOut {
				t.Errorf("结果不符\n got: %q\nwant: %q", out, c.wantOut)
			}
			if matched != c.wantMatch || replaced != c.wantRepl {
				t.Errorf("matched/replaced = %d/%d, want %d/%d", matched, replaced, c.wantMatch, c.wantRepl)
			}
		})
	}
}

// TestApplyReplaceTrailingSpaceFallback 验证「行尾空白差异」兜底匹配:
// 只有整行对齐时才替换,不会误伤同行其它内容。
func TestApplyReplaceTrailingSpaceFallback(t *testing.T) {
	// 命中:原文行尾多/少空格,按整行对齐替换,写回 CRLF
	out, matched, replaced, err := applyReplace("a  \r\nb\t\r\nc\r\n", "a\nb", "AB", false)
	if err != nil {
		t.Fatalf("兜底匹配应命中,却报错: %v", err)
	}
	if out != "AB\r\nc\r\n" || matched != 1 || replaced != 1 {
		t.Errorf("兜底替换结果 = %q (%d/%d), want %q (1/1)", out, matched, replaced, "AB\r\nc\r\n")
	}

	// 不命中:原文与整行内容不一致(不能跨到同行其它内容),必须报错
	if _, _, _, err := applyReplace("xa  \ny\n", "a\ny", "Z", false); err == nil {
		t.Error("整行不对齐时兜底不应命中")
	}

	// replace_all:两处整行块都替换(行尾 LF 保持);内容里不含精确的 "a\nb",确保走兜底路径
	outAll, mAll, rAll, errAll := applyReplace("a \nb \nx\na\t\nb\t\n", "a\nb", "Z", true)
	if errAll != nil || outAll != "Z\nx\nZ\n" || mAll != 2 || rAll != 2 {
		t.Errorf("兜底 replace_all = %q (%d/%d, err=%v), want %q (2/2)", outAll, mAll, rAll, errAll, "Z\nx\nZ\n")
	}

	// 单行原文不走兜底(单行空白差异由普通匹配覆盖,避免整行覆盖丢内容)
	if _, _, _, err := applyReplace("keep x  \n", "x\n", "Z", false); err == nil {
		t.Error("原文不含换行时不应走整行兜底")
	}
}

// TestApplyReplaceMissHint 验证匹配失败时给出行号定位线索。
func TestApplyReplaceMissHint(t *testing.T) {
	_, _, _, err := applyReplace("func main() {\r\n\tx := 1\r\n}\r\n", "  x := 1\ny := 2", "w", false)
	if err == nil {
		t.Fatal("应报错")
	}
	if !strings.Contains(err.Error(), "CRLF") {
		t.Errorf("错误提示应说明文件行尾风格,实际: %v", err)
	}
	if !strings.Contains(err.Error(), "第 2 行") {
		t.Errorf("错误提示应给出行号线索,实际: %v", err)
	}
}

// TestEditToolEOLEndToEnd 通过 edit 工具端到端验证:
// CRLF 文件用 LF 原文多行替换后,文件仍是纯 CRLF(不产生混排),BOM 保留。
func TestEditToolEOLEndToEnd(t *testing.T) {
	ws := t.TempDir()
	full := filepath.Join(ws, "crlf.go")
	// 带 BOM 的 CRLF 文件
	orig := "\ufeffpackage main\r\n\r\nfunc a() {\r\n\treturn\r\n}\r\n"
	if err := os.WriteFile(full, []byte(orig), 0o644); err != nil {
		t.Fatal(err)
	}

	out, err := callTool(t, "edit", ws, map[string]any{
		"path": "crlf.go",
		"old":  "func a() {\n\treturn\n}",
		"new":  "func b() {\n\tprintln(1)\n\treturn\n}",
	})
	if err != nil {
		t.Fatalf("edit 应成功(LF 原文命中 CRLF 文件),实际: %v\n%s", err, out)
	}

	got, err := os.ReadFile(full)
	if err != nil {
		t.Fatal(err)
	}
	want := "\ufeffpackage main\r\n\r\nfunc b() {\r\n\tprintln(1)\r\n\treturn\r\n}\r\n"
	if string(got) != want {
		t.Errorf("写回内容不符\n got: %q\nwant: %q", string(got), want)
	}
	// 不得出现孤立 LF(即所有 \n 都必须紧跟 \r)
	if loneLF := strings.Count(string(got), "\n") - strings.Count(string(got), "\r\n"); loneLF != 0 {
		t.Errorf("写回后出现 %d 处孤立 LF(混排行尾)", loneLF)
	}

	// LF 文件用 CRLF 原文替换,写回仍是纯 LF
	lfPath := filepath.Join(ws, "lf.txt")
	if err := os.WriteFile(lfPath, []byte("a\nb\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := callTool(t, "edit", ws, map[string]any{
		"path": "lf.txt",
		"old":  "a\r\nb",
		"new":  "c\r\nd",
	}); err != nil {
		t.Fatalf("edit 应成功(CRLF 原文命中 LF 文件),实际: %v", err)
	}
	gotLF, err := os.ReadFile(lfPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(gotLF) != "c\nd\n" {
		t.Errorf("LF 文件写回不符: %q, want %q", string(gotLF), "c\nd\n")
	}
}
