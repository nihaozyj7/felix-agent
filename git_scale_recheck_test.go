package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

/* ================= 规模熔断的持续评估(R6) =================
 *
 * 旧实现只在建仓前探一次规模,于是「先建仓、后膨胀」的工作区永远逃过熔断
 * (本机就有个 54526 文件的工作区一直在提交)。现在按间隔复核,但复核要遍历
 * 工作区,所以必须确认「间隔内不重复扫」也成立。
 */

func TestShadowRepoScaleRecheckExistingRepo(t *testing.T) {
	isolateAppData(t)
	a := &App{}
	conv := "conv-scale-recheck"
	ws := a.CreateWorkspace(conv)
	if ws == "" {
		t.Fatal("无工作区")
	}

	// 第一轮:上限放宽,正常建仓并提交
	oldFiles := shadowRepoMaxFiles
	shadowRepoMaxFiles = 20000
	defer func() { shadowRepoMaxFiles = oldFiles }()

	for i := 0; i < 2; i++ {
		if err := os.WriteFile(filepath.Join(ws, fmt.Sprintf("a%d.txt", i)), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if r := a.CommitWorkspace(conv, "建仓", "", json.RawMessage(`[]`)); !r.Committed {
		t.Fatalf("首次应正常提交: %+v", r)
	}
	if shadowRepoDisabledReason(conv) != "" {
		t.Fatal("未超限时不应写熔断标记")
	}

	// 第二轮:工作区膨胀到超限,但复核间隔未到 → 仍照常提交(不能每轮都遍历)
	shadowRepoMaxFiles = 3
	for i := 0; i < 4; i++ {
		if err := os.WriteFile(filepath.Join(ws, fmt.Sprintf("b%d.txt", i)), []byte("y"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if r := a.CommitWorkspace(conv, "膨胀", "", json.RawMessage(`[]`)); !r.Committed {
		t.Fatalf("复核间隔内应照常提交(否则每轮都要遍历工作区): %+v", r)
	}
	if shadowRepoDisabledReason(conv) != "" {
		t.Fatal("复核间隔内不应落熔断标记")
	}

	// 第三轮:把复核时间戳推到一天前 → 必须重新判定并熔断
	stamp, err := shadowRepoScaleStampPath(conv)
	if err != nil {
		t.Fatal(err)
	}
	long := time.Now().Add(-24 * time.Hour)
	if err := os.Chtimes(stamp, long, long); err != nil {
		t.Fatalf("调整复核时间戳失败: %v", err)
	}
	for i := 4; i < 6; i++ {
		if err := os.WriteFile(filepath.Join(ws, fmt.Sprintf("b%d.txt", i)), []byte("y"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	r := a.CommitWorkspace(conv, "复核", "", json.RawMessage(`[]`))
	if r.Committed {
		t.Fatalf("复核发现超限后不应再提交: %+v", r)
	}
	if !r.Ok {
		t.Fatalf("熔断应视为成功(不报错): %+v", r)
	}
	if !strings.Contains(r.Message, "超出内置版本管理上限") {
		t.Fatalf("应给出熔断提示: %q", r.Message)
	}
	if shadowRepoDisabledReason(conv) == "" {
		t.Fatal("已有仓库也应能落熔断标记")
	}

	// 熔断标记持续生效:之后的提交直接被拦
	if r := a.CommitWorkspace(conv, "之后", "", json.RawMessage(`[]`)); r.Committed {
		t.Fatalf("熔断标记应持续生效: %+v", r)
	}
}

// TestScaleCheckDue 复核间隔判定本身:无时间戳 → 需要复核;新鲜 → 不需要
func TestScaleCheckDue(t *testing.T) {
	isolateAppData(t)
	a := &App{}
	conv := "conv-scale-due"
	a.CreateWorkspace(conv)

	if !scaleCheckDue(conv) {
		t.Fatal("没有复核时间戳时应需要复核")
	}
	markScaleChecked(conv)
	if scaleCheckDue(conv) {
		t.Fatal("刚复核过不该再次复核")
	}
	stamp, err := shadowRepoScaleStampPath(conv)
	if err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-shadowRepoScaleRecheck - time.Minute)
	if err := os.Chtimes(stamp, old, old); err != nil {
		t.Fatal(err)
	}
	if !scaleCheckDue(conv) {
		t.Fatal("超过复核间隔后应需要复核")
	}
}
