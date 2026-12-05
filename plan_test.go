package main

import (
	"os"
	"path/filepath"
	"testing"
)

/* ================= 任务面板:plan.md 解析与存在性 ================= */

// 标准格式(coding 技能产出):头部三行 + 逐条 "- [ ] R1: 行为 | 验证: … | 依赖: -"
const planSample = `目标: 给对话界面加任务面板
假设: 面板挂在状态栏
未验证项: 真实 exe 里的展开位置需人工确认

- [x] R1: 后端解析 plan.md | 验证: go test | 依赖: -
- [ ] R2: 前端轮询接口 | 验证: npm run build | 依赖: R1
- [ ] R3: 状态栏指示器 | 验证: 截图 | 依赖: R2
`

func TestParsePlanStandard(t *testing.T) {
	var got PlanSnapshot
	parsePlan(planSample, &got)
	if got.Goal != "给对话界面加任务面板" {
		t.Fatalf("目标解析错: %q", got.Goal)
	}
	if got.Assume != "面板挂在状态栏" {
		t.Fatalf("假设解析错: %q", got.Assume)
	}
	if got.Unverified == "" {
		t.Fatal("未验证项应解析出内容")
	}
	if len(got.Tasks) != 3 || got.Done != 1 {
		t.Fatalf("任务数/完成数错: %d 条 %d 完成", len(got.Tasks), got.Done)
	}
	t1 := got.Tasks[0]
	if t1.Id != "R1" || !t1.Done {
		t.Fatalf("第 1 条错: %+v", t1)
	}
	if t1.Text != "后端解析 plan.md" || t1.Verify != "go test" || t1.Dep != "-" {
		t.Fatalf("第 1 条字段错: %+v", t1)
	}
	if got.Tasks[1].Done {
		t.Fatal("第 2 条应为未完成")
	}
}

// 手写/模型发挥时的宽容度:粗体、全角冒号、无编号、星号列表、CRLF、字段乱序
func TestParsePlanTolerant(t *testing.T) {
	cases := []struct {
		name  string
		input string
		want  func(t *testing.T, got PlanSnapshot)
	}{
		{
			name:  "粗体与全角冒号",
			input: "**目标**：加面板\r\n* [X] R7：只读展示 | 验证：截图\r\n",
			want: func(t *testing.T, got PlanSnapshot) {
				if got.Goal != "加面板" {
					t.Fatalf("目标: %q", got.Goal)
				}
				if len(got.Tasks) != 1 || !got.Tasks[0].Done || got.Tasks[0].Id != "R7" {
					t.Fatalf("任务: %+v", got.Tasks)
				}
				if got.Tasks[0].Text != "只读展示" || got.Tasks[0].Verify != "截图" {
					t.Fatalf("字段: %+v", got.Tasks[0])
				}
			},
		},
		{
			name:  "无编号任务行退化为序号",
			input: "- [ ] 先读代码\n- [ ] 再改代码\n",
			want: func(t *testing.T, got PlanSnapshot) {
				if len(got.Tasks) != 2 {
					t.Fatalf("任务数 %d", len(got.Tasks))
				}
				if got.Tasks[0].Id != "1" || got.Tasks[1].Id != "2" {
					t.Fatalf("编号: %+v", got.Tasks)
				}
				if got.Tasks[0].Text != "先读代码" {
					t.Fatalf("正文: %q", got.Tasks[0].Text)
				}
			},
		},
		{
			name:  "空文件与无关正文",
			input: "随便写点说明\n\n- 不是任务行\n",
			want: func(t *testing.T, got PlanSnapshot) {
				if len(got.Tasks) != 0 || got.Done != 0 || got.Goal != "" {
					t.Fatalf("不该解析出内容: %+v", got)
				}
			},
		},
		{
			name:  "认不出的分段并入行为描述",
			input: "- [ ] R1: 改接口 | 备注: 向后兼容 | 验证: 跑测试\n",
			want: func(t *testing.T, got PlanSnapshot) {
				tk := got.Tasks[0]
				if tk.Verify != "跑测试" {
					t.Fatalf("验证: %q", tk.Verify)
				}
				if tk.Text != "改接口 · 备注: 向后兼容" {
					t.Fatalf("行为: %q", tk.Text)
				}
			},
		},
		{
			name:  "正文里出现字段词不当头部",
			input: "目标是先读代码再动手。\n目标: 真目标\n",
			want: func(t *testing.T, got PlanSnapshot) {
				if got.Goal != "真目标" {
					t.Fatalf("目标: %q", got.Goal)
				}
			},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var got PlanSnapshot
			parsePlan(c.input, &got)
			c.want(t, got)
		})
	}
}

// 工作区里 plan.md 的存在性:写入 → 有快照;删除 → Exists=false(面板据此消失)
func TestReadPlanTasksLifecycle(t *testing.T) {
	isolateAppData(t)
	a := newTestApp(t)
	conv := "conv-plan-life"
	ws := a.CreateWorkspace(conv)
	if ws == "" {
		t.Fatal("创建工作区失败")
	}

	if snap := a.ReadPlanTasks(conv); snap.Exists || len(snap.Tasks) != 0 || snap.Error != "" {
		t.Fatalf("没有 plan.md 时应 Exists=false 且无错误: %+v", snap)
	}

	p := filepath.Join(ws, planFile)
	if err := os.WriteFile(p, []byte(planSample), 0o644); err != nil {
		t.Fatal(err)
	}
	snap := a.ReadPlanTasks(conv)
	if !snap.Exists || len(snap.Tasks) != 3 || snap.Done != 1 {
		t.Fatalf("写入后解析错: %+v", snap)
	}
	if snap.Path != p {
		t.Fatalf("Path 应为 %s,实得 %s", p, snap.Path)
	}

	if err := os.Remove(p); err != nil {
		t.Fatal(err)
	}
	if snap := a.ReadPlanTasks(conv); snap.Exists || len(snap.Tasks) != 0 {
		t.Fatalf("删除后应回到 Exists=false: %+v", snap)
	}
}

// 新对话(尚无工作区)不报错,安静返回空快照——面板只是辅助视图,不打扰用户
func TestReadPlanTasksNoWorkspace(t *testing.T) {
	isolateAppData(t)
	a := newTestApp(t)
	snap := a.ReadPlanTasks("")
	if snap.Exists || snap.Error != "" || len(snap.Tasks) != 0 {
		t.Fatalf("空对话 id 应安静返回空快照: %+v", snap)
	}
}
