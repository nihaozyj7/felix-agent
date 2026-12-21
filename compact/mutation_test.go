package compact

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestExplicitEmptyMutation(t *testing.T) {
	sb, err := NewSandbox(t.TempDir(), t.TempDir(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(sb.Run, AreaScratch, "x")
	for _, tc := range []struct {
		tool  *Tool
		field string
		base  string // 该工具除被测字段外的必需参数
	}{
		{writeTool(sb), "content", `"path":"scratch/x"`},
		{editTool(sb), "new", `"path":"scratch/x","old":"x"`},
	} {
		if err := os.WriteFile(path, []byte("x"), 0600); err != nil {
			t.Fatal(err)
		}
		for _, suffix := range []string{`}`, `,"` + tc.field + `":null}`, `,"` + tc.field + `":""}`} {
			_, err := tc.tool.Handler(context.Background(), []byte(`{`+tc.base+suffix))
			want := "x"
			if suffix == `,"`+tc.field+`":""}` {
				want = ""
			}
			data, e := os.ReadFile(path)
			if e != nil || string(data) != want || (err == nil) != (want == "") {
				t.Fatalf("%s %s: %q %v %v", tc.tool.Name, suffix, data, e, err)
			}
		}
	}
}
