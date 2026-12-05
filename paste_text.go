package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"felix/ctxlog"
)

/* ---------------- 粘贴的大段文本落盘 ----------------
 *
 * 用户把几千字的日志/代码/网页正文粘进输入框时,如果原样当消息发出去,这段内容会永久占着
 * 上下文(每一轮都要重新读一遍),而且没法改。所以超过阈值就落盘成一个工作区文件,
 * 消息里只带路径,由模型自己决定 read / grep / edit。
 *
 * 为什么放在**对话工作区内**(而不是 %AppData%\Felix\attachments):
 *   模型对工作区内的写操作默认放行,放工作区外则每次 edit 都要弹一次「工作区外写」确认条,
 *   「随时读取并修改」就无从谈起。
 * 为什么放在 .felix 子目录并排除版本管理:
 *   它是「输入材料」而不是某条回复的成果,不该出现在本轮 diff 卡片里,也不该随每次粘贴
 *   把大段文本塞进影子仓库;回退时像记忆文件一样原样保留(见 RevertWorkspaceCode)。
 */

// pasteDirName 粘贴文本的落盘目录(相对对话工作区根部,用 ToSlash 写法)
const pasteDirName = ".felix/pastes"

// pastePreserveLimit 回退时暂存粘贴文件的总字节上限(超过的部分不保护,避免回退卡在几十 MB 上)
const pastePreserveLimit = 32 << 20

// SavePastedText 把剪贴板里的大段纯文本落盘为工作区文件,返回可直接挂到消息上的附件。
// 文件名带时间戳,扩展名按内容嗅探(JSON / Markdown),同名自动加序号。
func (a *App) SavePastedText(convId, text string) (PickedFile, error) {
	if strings.TrimSpace(text) == "" {
		return PickedFile{}, errors.New("粘贴内容为空")
	}
	ws, err := workspaceFor(convId)
	if err != nil {
		return PickedFile{}, fmt.Errorf("工作区不可用:%w", err)
	}
	dir := pasteDir(ws)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return PickedFile{}, fmt.Errorf("创建粘贴目录失败:%w", err)
	}
	name := pasteFileName(text, dir, time.Now())
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		return PickedFile{}, fmt.Errorf("写入粘贴内容失败:%w", err)
	}
	return PickedFile{Path: path, Name: name}, nil
}

// pasteDir 返回某工作区的粘贴目录绝对路径
func pasteDir(ws string) string {
	return filepath.Join(ws, filepath.FromSlash(pasteDirName))
}

// pasteFileName 生成不重名的文件名:时间戳 + 内容嗅探出的扩展名
func pasteFileName(text, dir string, now time.Time) string {
	ext := ".md"
	if t := strings.TrimSpace(text); strings.HasPrefix(t, "{") || strings.HasPrefix(t, "[") {
		var v any
		if json.Unmarshal([]byte(t), &v) == nil {
			ext = ".json"
		}
	}
	base := "paste-" + now.Format("20060102-150405")
	name := base + ext
	for i := 2; ; i++ {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			return name
		}
		name = fmt.Sprintf("%s-%d%s", base, i, ext)
	}
}

// snapshotPasteFiles 回退前暂存粘贴目录里的全部文件:
// HardReset 会把目标版本里不存在的未跟踪文件一并删掉,不暂存就等于删掉用户粘贴过的材料。
func snapshotPasteFiles(ws string) map[string][]byte {
	root := pasteDir(ws)
	saved := make(map[string][]byte)
	total := 0
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d == nil || d.IsDir() {
			return nil
		}
		rel, rerr := filepath.Rel(root, p)
		if rerr != nil {
			return nil
		}
		data, rerr := os.ReadFile(p)
		if rerr != nil {
			return nil
		}
		if total+len(data) > pastePreserveLimit {
			return fs.SkipAll
		}
		total += len(data)
		saved[rel] = data
		return nil
	})
	return saved
}

// restorePasteFiles 回退后把暂存的粘贴文件原样写回(内容未变的不重写,免得改 mtime)。
// 写不回去必须留痕:这些路径已经被消息正文引用,静默失败在界面上只表现为「文件打不开」,
// 没有任何线索指向「回退时恢复失败」(多半是权限或磁盘满)。
func restorePasteFiles(convId, ws string, saved map[string][]byte) {
	if len(saved) == 0 {
		return
	}
	root := pasteDir(ws)
	for rel, data := range saved {
		target := filepath.Join(root, rel)
		if cur, err := os.ReadFile(target); err == nil && string(cur) == string(data) {
			continue
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			ctxlog.Emit(convId, "paste_restore_fail", map[string]any{"path": rel, "stage": "mkdir", "err": err.Error()})
			continue
		}
		if err := os.WriteFile(target, data, 0o644); err != nil {
			ctxlog.Emit(convId, "paste_restore_fail", map[string]any{"path": rel, "stage": "write", "err": err.Error()})
		}
	}
}
