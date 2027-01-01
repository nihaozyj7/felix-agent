package ctxlog

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// readAll 读取目录下所有 jsonl 记录(测试用)。
func readAll(t *testing.T, dir string) []map[string]any {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("读取目录失败: %v", err)
	}
	var out []map[string]any
	for _, e := range entries {
		f, err := os.Open(filepath.Join(dir, e.Name()))
		if err != nil {
			t.Fatalf("打开 %s 失败: %v", e.Name(), err)
		}
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 0, 64*1024), 1<<20)
		for sc.Scan() {
			var rec map[string]any
			if err := json.Unmarshal(sc.Bytes(), &rec); err != nil {
				t.Fatalf("第 %d 行不是合法 JSON: %v", len(out)+1, err)
			}
			out = append(out, rec)
		}
		if err := sc.Err(); err != nil {
			_ = f.Close()
			t.Fatalf("扫描 %s 失败: %v", e.Name(), err)
		}
		_ = f.Close()
	}
	return out
}

func TestEmitWritesJSONL(t *testing.T) {
	dir := t.TempDir()
	SetDir(dir)
	defer SetDir("")
	if !Enabled() {
		t.Fatal("SetDir 后应处于开启状态")
	}
	Emit("conv-1", "round", map[string]any{"round": 2, "estMsgs": 1200})
	Emit("conv-1", "compact", map[string]any{"removed": 6})
	Flush(2 * time.Second)

	recs := readAll(t, dir)
	if len(recs) != 2 {
		t.Fatalf("记录数 = %d, want 2", len(recs))
	}
	if recs[0]["kind"] != "round" || recs[0]["conv"] != "conv-1" {
		t.Fatalf("首条记录字段不符: %v", recs[0])
	}
	if _, ok := recs[0]["t"]; !ok {
		t.Fatal("缺少时间戳字段 t")
	}
	if recs[1]["kind"] != "compact" {
		t.Fatalf("第二条 kind = %v, want compact", recs[1]["kind"])
	}
}

func TestEmitDisabledIsNoop(t *testing.T) {
	SetDir("")
	Emit("conv", "round", map[string]any{"a": 1}) // 不应 panic
	if Enabled() {
		t.Fatal("SetDir(\"\") 后应关闭")
	}
}

func TestEmitDoesNotMutateFields(t *testing.T) {
	dir := t.TempDir()
	SetDir(dir)
	defer SetDir("")
	fields := map[string]any{"round": 1}
	Emit("conv", "round", fields)
	Flush(2 * time.Second)
	if _, ok := fields["kind"]; ok {
		t.Fatal("Emit 不应修改调用方传入的 map")
	}
}

func TestUnwritableDirDegradesSilently(t *testing.T) {
	// 用一个「已存在同名文件」的路径当目录:创建必然失败,应静默关闭而不 panic
	base := t.TempDir()
	fake := filepath.Join(base, "notadir")
	if err := os.WriteFile(fake, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	SetDir(fake)
	defer SetDir("")
	if Enabled() {
		t.Fatal("目录不可创建时应自动关闭埋点")
	}
	Emit("conv", "round", nil) // 不应 panic
}

func TestLineContainsNoNewlineInjection(t *testing.T) {
	dir := t.TempDir()
	SetDir(dir)
	defer SetDir("")
	Emit("conv\nX", "round", map[string]any{"note": "多行\n内容"})
	Flush(2 * time.Second)
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 {
		t.Fatalf("文件数 = %d, want 1", len(entries))
	}
	data, err := os.ReadFile(filepath.Join(dir, entries[0].Name()))
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(data), "\n"); n != 1 {
		t.Fatalf("换行数 = %d, want 1(JSON 转义后应单行)", n)
	}
}
