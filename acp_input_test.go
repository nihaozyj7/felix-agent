package main

/* ================= ACP 内联输入的落盘测试 =================
 *
 * 覆盖:图片/内嵌文本落盘到对话附件目录(与 GUI 粘贴图片同一位置)、命名与去重、
 * 上限拦截(张数/单张大小/资源个数/单资源与总量)、文件名推导、
 * 以及与 agent.MaxAttachedImages 的口径一致。
 * 端到端:session/prompt 带 image + resource → 模型请求里出现附件路径。
 */

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"felix/acp"
	"felix/agent"
)

// 1x1 PNG 的字节(只需能原样往返)。
var testACPPNG = []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a, 0x00, 0x00, 0x00, 0x0d}

// 协议层的图片张数/单张大小上限必须与 GUI 附件同口径(不各写一套数)。
func TestACPPromptLimitsMatchAgent(t *testing.T) {
	if acp.MaxPromptImages != agent.MaxAttachedImages {
		t.Errorf("acp.MaxPromptImages = %d, 期望与 agent.MaxAttachedImages(%d) 一致",
			acp.MaxPromptImages, agent.MaxAttachedImages)
	}
	if acp.MaxPromptImageBytes != maxImageBytes {
		t.Errorf("acp.MaxPromptImageBytes = %d, 期望与 maxImageBytes(%d) 一致",
			acp.MaxPromptImageBytes, maxImageBytes)
	}
}

// 图片字节原样写到该对话的附件目录,同名再写不覆盖(uniqueFilePath 追加序号)。
func TestSaveACPImages(t *testing.T) {
	isolateAppData(t)
	convId := "acp-img-conv"
	got, err := saveACPImages(convId, []acp.PromptImage{
		{MimeType: "image/png", Data: testACPPNG},
		{MimeType: "image/jpeg", Data: []byte{0xff, 0xd8, 0xff}},
	})
	if err != nil {
		t.Fatalf("saveACPImages 失败: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("返回 %d 个引用, want 2", len(got))
	}
	dir, err := attachmentDir(convId)
	if err != nil {
		t.Fatal(err)
	}
	wantNames := []string{"acp-image-1.png", "acp-image-2.jpg"}
	wantData := [][]byte{testACPPNG, {0xff, 0xd8, 0xff}}
	for i, img := range got {
		if filepath.Dir(img.Path) != dir {
			t.Errorf("图片 %d 路径 %q 不在对话附件目录 %q", i, img.Path, dir)
		}
		if img.Name != wantNames[i] {
			t.Errorf("图片 %d 名 = %q, want %q", i, img.Name, wantNames[i])
		}
		data, rerr := os.ReadFile(img.Path)
		if rerr != nil {
			t.Fatalf("读回图片失败: %v", rerr)
		}
		if !bytes.Equal(data, wantData[i]) {
			t.Errorf("图片 %d 内容不符: got %d 字节, want %d", i, len(data), len(wantData[i]))
		}
	}

	// 再存一次同名:不能覆盖上一轮的文件
	again, err := saveACPImages(convId, []acp.PromptImage{{MimeType: "image/png", Data: testACPPNG}})
	if err != nil {
		t.Fatalf("第二次 saveACPImages 失败: %v", err)
	}
	if again[0].Path == got[0].Path {
		t.Errorf("同名图片覆盖了旧文件: %q", again[0].Path)
	}
}

// 图片上限:张数超、空内容、单张过大都要报错。
func TestSaveACPImagesRejects(t *testing.T) {
	isolateAppData(t)
	tooMany := make([]acp.PromptImage, 0, agent.MaxAttachedImages+1)
	for i := 0; i <= agent.MaxAttachedImages; i++ {
		tooMany = append(tooMany, acp.PromptImage{MimeType: "image/png", Data: testACPPNG})
	}
	if _, err := saveACPImages("acp-lim", tooMany); err == nil || !strings.Contains(err.Error(), "最多") {
		t.Errorf("超过张数上限应报错, got %v", err)
	}
	if _, err := saveACPImages("acp-lim", []acp.PromptImage{{MimeType: "image/png"}}); err == nil || !strings.Contains(err.Error(), "为空") {
		t.Errorf("空图片应报错, got %v", err)
	}
	big := []acp.PromptImage{{MimeType: "image/png", Data: make([]byte, maxImageBytes+1)}}
	if _, err := saveACPImages("acp-lim", big); err == nil || !strings.Contains(err.Error(), "上限") {
		t.Errorf("超大图片应报错, got %v", err)
	}
}

// 内嵌文本落成附件文件:文件名从 uri 推、无扩展名按 mimeType 补、不可信 uri 清洗。
func TestSaveACPResources(t *testing.T) {
	isolateAppData(t)
	convId := "acp-res-conv"
	cases := []struct {
		res  acp.PromptResource
		name string
		text string
	}{
		{acp.PromptResource{URI: "file:///C:/work/main.go", MimeType: "text/x-go", Text: "package main\n"}, "main.go", "package main\n"},
		{acp.PromptResource{URI: "file:///home/u/README", MimeType: "text/markdown", Text: "# hi"}, "README.md", "# hi"},
		{acp.PromptResource{URI: "untitled:1", MimeType: "text/plain", Text: "片段"}, "untitled_1.txt", "片段"},
		{acp.PromptResource{URI: "", MimeType: "", Text: "无来源"}, "内嵌文本.txt", "无来源"},
	}
	got, err := saveACPResources(convId, func() []acp.PromptResource {
		out := make([]acp.PromptResource, 0, len(cases))
		for _, c := range cases {
			out = append(out, c.res)
		}
		return out
	}())
	if err != nil {
		t.Fatalf("saveACPResources 失败: %v", err)
	}
	if len(got) != len(cases) {
		t.Fatalf("返回 %d 个文件引用, want %d", len(got), len(cases))
	}
	for i, ref := range got {
		if ref.Name != cases[i].name {
			t.Errorf("第 %d 个附件名 = %q, want %q", i, ref.Name, cases[i].name)
		}
		data, rerr := os.ReadFile(ref.Path)
		if rerr != nil {
			t.Fatalf("读回附件失败: %v", rerr)
		}
		if string(data) != cases[i].text {
			t.Errorf("第 %d 个附件内容 = %q, want %q", i, data, cases[i].text)
		}
	}
}

// 内嵌文本资源上限:个数、单个体积、总量都要拦住。
func TestSaveACPResourcesRejects(t *testing.T) {
	isolateAppData(t)
	tooMany := make([]acp.PromptResource, 0, acp.MaxPromptResources+1)
	for i := 0; i <= acp.MaxPromptResources; i++ {
		tooMany = append(tooMany, acp.PromptResource{URI: "file:///a.txt", Text: "x"})
	}
	if _, err := saveACPResources("acp-res-lim", tooMany); err == nil || !strings.Contains(err.Error(), "最多") {
		t.Errorf("超过个数上限应报错, got %v", err)
	}
	one := strings.Repeat("x", acp.MaxPromptResourceBytes+1)
	if _, err := saveACPResources("acp-res-lim", []acp.PromptResource{{URI: "file:///a.txt", Text: one}}); err == nil || !strings.Contains(err.Error(), "上限") {
		t.Errorf("单个资源过大应报错, got %v", err)
	}
	full := strings.Repeat("x", acp.MaxPromptResourceBytes)
	over := []acp.PromptResource{
		{URI: "file:///a.txt", Text: full},
		{URI: "file:///b.txt", Text: full},
		{URI: "file:///c.txt", Text: full},
	}
	if _, err := saveACPResources("acp-res-lim", over); err == nil || !strings.Contains(err.Error(), "总量") {
		t.Errorf("资源总量超限应报错, got %v", err)
	}
}

// 端到端:session/prompt 带内联图片与内嵌文本 → 落盘到附件目录,模型请求里能看到附件路径。
func TestACPPromptInlineAttachmentsEndToEnd(t *testing.T) {
	var mu sync.Mutex
	var bodies []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		bodies = append(bodies, string(body))
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"收到\"}}]}\n\n")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	}))
	defer srv.Close()

	host, _ := newACPTestHost(t, srv.URL, nil)
	client := newACPTestClient(t, host)
	project := t.TempDir()
	resp, _ := client.call(1, "session/new", map[string]any{"cwd": project})
	if resp["error"] != nil {
		t.Fatalf("session/new 返回错误: %s", resp["error"])
	}
	var nr acp.NewSessionResult
	_ = json.Unmarshal(resp["result"], &nr)

	// 手工发 session/prompt:带 text + image + resource 三种块
	client.send(map[string]any{"jsonrpc": "2.0", "id": 500, "method": "session/prompt", "params": map[string]any{
		"sessionId": nr.SessionID,
		"prompt": []map[string]any{
			{"type": "text", "text": "看这张图并读内嵌代码"},
			{"type": "image", "mimeType": "image/png", "data": base64.StdEncoding.EncodeToString(testACPPNG)},
			{"type": "resource", "resource": map[string]any{
				"uri": "file:///C:/work/snippet.go", "mimeType": "text/x-go", "text": "package snippet",
			}},
		},
	}})
	var stop string
	for {
		f := client.readFrame()
		raw, ok := f["id"]
		if !ok || string(raw) != "500" {
			continue
		}
		if f["error"] != nil {
			t.Fatalf("session/prompt 返回错误: %s", f["error"])
		}
		var pr acp.PromptResult
		_ = json.Unmarshal(f["result"], &pr)
		stop = pr.StopReason
		break
	}
	if stop != acp.StopEndTurn {
		t.Errorf("stopReason = %q, want end_turn", stop)
	}

	// 附件落盘:图片字节原样、内嵌文本内容原样
	dir, err := attachmentDir(nr.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	if data, rerr := os.ReadFile(filepath.Join(dir, "acp-image-1.png")); rerr != nil || !bytes.Equal(data, testACPPNG) {
		t.Errorf("图片附件未按预期落盘: err=%v len=%d", rerr, len(data))
	}
	if data, rerr := os.ReadFile(filepath.Join(dir, "snippet.go")); rerr != nil || string(data) != "package snippet" {
		t.Errorf("内嵌文本附件未按预期落盘: err=%v data=%q", rerr, data)
	}

	// 模型请求里出现附件路径(与 GUI 附件同一套路径清单),且图片不是直发 base64
	mu.Lock()
	defer mu.Unlock()
	if len(bodies) == 0 {
		t.Fatal("模型未被调用")
	}
	last := bodies[len(bodies)-1]
	for _, want := range []string{"acp-image-1.png", "snippet.go", "看这张图并读内嵌代码"} {
		if !strings.Contains(last, want) {
			t.Errorf("模型请求缺少 %q", want)
		}
	}
	if strings.Contains(last, base64.StdEncoding.EncodeToString(testACPPNG)) {
		t.Error("图片不应以 base64 直发 vision(只发路径)")
	}
}
