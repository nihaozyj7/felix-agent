package agent

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestLoopRoundsForLevel(t *testing.T) {
	for level, want := range map[string]int{"fast": 1, "standard": 2, "strict": 5, "unknown": 1} {
		if got := loopRoundsForLevel(level); got != want {
			t.Errorf("档位 %q 轮次 = %d, want %d", level, got, want)
		}
	}
}

func TestLoopFileScope(t *testing.T) {
	v := verification{workspace: t.TempDir()}
	for _, path := range []string{"a", "b"} {
		if e := os.WriteFile(filepath.Join(v.workspace, path), []byte(path), 0600); e != nil {
			t.Fatal(e)
		}
		v.record("read", `{"path":"`+path+`"}`, path, nil)
	}
	v.record("grep", "{}", "all", nil)
	a := filepath.Join(v.workspace, "a")
	if e := os.Remove(a); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(a, []byte("new"), 0600); e != nil {
		t.Fatal(e)
	}
	v.invalidateWrite("edit", []byte(`{"path":"a"}`))
	if len(v.refs) != 1 || v.refs[0].id != 2 || v.expired != 2 {
		t.Fatalf("refs=%+v expired=%d", v.refs, v.expired)
	}
	v.invalidateWrite("shell", nil)
	if len(v.evidence) != 0 {
		t.Fatal("unknown write scope")
	}
}
func TestLoopDeliveryOperation(t *testing.T) {
	for cmd, want := range map[string]bool{"git commit -m ok": true, "git -C dir push origin main": true, "npm publish": true, "git status": false, "go test ./...": false} {
		b, _ := json.Marshal(map[string]string{"command": cmd})
		if deliveryOperation("local", "local", b) != want {
			t.Error(cmd)
		}
	}
	if !deliveryOperation("mcp__repo__push_files", "local", nil) {
		t.Error("push_files")
	}
}
