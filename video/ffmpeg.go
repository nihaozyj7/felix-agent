package video

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

/* ================= ffmpeg 定位与探测 =================
 *
 * 抽帧、合成、转码全部依赖外部 ffmpeg(Go 没有可用的原生视频解码器)。
 * 这里只做三件事:找到可用的 ffmpeg/ffprobe、用 ffprobe 探元信息、
 * 静默执行子进程(不闪黑窗)。
 */

const (
	// MaxHeight 视频统一压到的最大高度(480P)。模型侧按帧计 token,480P 已足够
	// 看清画面与动作,再高只是烧 token。
	MaxHeight = 480
	// MaxSourceBytes 源视频/合成后视频的体积上限(约 32MB)。
	// base64 后约 42MB,仍低于多数服务端 50MB 的 base64 上限。
	MaxSourceBytes = 32 << 20
	// MaxFrames 单次输入图片序列的帧数上限(图片合成视频用)。
	MaxFrames = 300
	// MaxDurationSec 单次送入上下文/合成视频的时长上限(秒)。
	// 视频按帧计 token:2fps × 60s = 120 帧已是中等规模,再长会让单条消息
	// 吃掉大半个上下文窗口(且压缩只能整段丢弃,信息损失极大)。
	// 超出部分直接截掉,由调用方(工具侧)在描述里告知模型「只有前 60s」。
	MaxDurationSec = 60
)

// Tool 一组已定位的 ffmpeg/ffprobe 可执行文件。
type Tool struct {
	FFmpeg  string
	FFprobe string
}

// Info 视频元信息(ffprobe 结果子集)。
type Info struct {
	Duration time.Duration
	Width    int
	Height   int
	Format   string // 容器格式(如 mp4 / mov / matroska)
	HasAudio bool
}

// NewTool 按设置解析 ffmpeg/ffprobe:
//   - hint 为空 → 在 PATH 中查找,再试几个常见安装位置;
//   - hint 是目录 → 目录下的 ffmpeg(.exe);
//   - hint 是文件 → 直接使用(同目录找 ffprobe)。
//
// 找不到 ffmpeg 时返回的错误带上用户可读的处置建议(工具会原样回填给模型)。
func NewTool(hint string) (Tool, error) {
	hint = strings.TrimSpace(hint)
	ffmpeg, err := resolveTool(hint, "ffmpeg")
	if err != nil {
		return Tool{}, err
	}
	ffprobe := ""
	if p, err := resolveTool(hint, "ffprobe"); err == nil {
		ffprobe = p
	}
	return Tool{FFmpeg: ffmpeg, FFprobe: ffprobe}, nil
}

// exeSuffix Windows 下可执行文件后缀。
func exeSuffix() string {
	if runtime.GOOS == "windows" {
		return ".exe"
	}
	return ""
}

// resolveTool 解析单个可执行文件:显式路径 > PATH > 常见安装位置。
func resolveTool(hint, name string) (string, error) {
	if hint != "" {
		if info, err := os.Stat(hint); err == nil {
			if info.IsDir() {
				p := filepath.Join(hint, name+exeSuffix())
				if _, err := os.Stat(p); err == nil {
					return p, nil
				}
				return "", fmt.Errorf("目录 %s 下没有 %s", hint, name+exeSuffix())
			}
			// hint 是文件:用户通常只填 ffmpeg.exe 的路径,ffprobe 就在它旁边。
			// 必须按 name 到同目录找,不能直接返回 hint——否则 ffprobe 被解析成
			// ffmpeg.exe,Probe 用 ffprobe 的参数跑必然失败(时长/尺寸/音轨全丢)。
			if p := filepath.Join(filepath.Dir(hint), name+exeSuffix()); fileExists(p) {
				return p, nil
			}
			// 兜底:hint 自身名字就是所需程序(如用户直接填 ffprobe.exe)
			if strings.EqualFold(strings.TrimSuffix(filepath.Base(hint), filepath.Ext(hint)), name) {
				return hint, nil
			}
			return "", fmt.Errorf("目录 %s 下没有 %s", filepath.Dir(hint), name+exeSuffix())
		}
		if p, err := exec.LookPath(hint); err == nil {
			return p, nil
		}
		return "", fmt.Errorf("设置中的 ffmpeg 路径无效:%s(请检查「设置 → 模型 → ffmpeg 路径」)", hint)
	}
	if p, err := exec.LookPath(name); err == nil {
		return p, nil
	}
	for _, cand := range commonToolPaths(name) {
		if _, err := os.Stat(cand); err == nil {
			return cand, nil
		}
	}
	return "", fmt.Errorf("未找到 %s:请在「设置 → 模型 → ffmpeg 路径」指定 ffmpeg 可执行文件,或把它加入 PATH", name)
}

// fileExists 判断路径是否为存在的文件。
func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

// commonToolPaths 常见安装位置(尽力而为,不保证命中)。
func commonToolPaths(name string) []string {
	exe := name + exeSuffix()
	var out []string
	if runtime.GOOS == "windows" {
		if la := os.Getenv("LOCALAPPDATA"); la != "" {
			out = append(out,
				filepath.Join(la, "Microsoft", "WinGet", "Links", exe),
				filepath.Join(la, "Programs", "ffmpeg", "bin", exe),
			)
		}
		out = append(out,
			`C:\ffmpeg\bin\`+exe,
			`C:\Program Files\ffmpeg\bin\`+exe,
			`C:\ProgramData\chocolatey\bin\`+exe,
		)
	} else {
		out = append(out, "/usr/bin/"+name, "/usr/local/bin/"+name, "/opt/homebrew/bin/"+name)
	}
	return out
}

// run 静默执行子进程(不闪黑窗),失败时把 stderr 末尾几行作为错误信息返回——
// ffmpeg 的报错原因基本都在 stderr 末尾。
func run(ctx context.Context, name string, args ...string) error {
	cmd := exec.CommandContext(ctx, name, args...)
	hideConsole(cmd)
	var stderr bytes.Buffer
	cmd.Stdout = nil
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := tailLines(stderr.String(), 6)
		if msg == "" {
			msg = err.Error()
		}
		return fmt.Errorf("%v", msg)
	}
	return nil
}

// runOutput 静默执行并返回 stdout。
func runOutput(ctx context.Context, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	hideConsole(cmd)
	var out, errb bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errb
	if err := cmd.Run(); err != nil {
		msg := tailLines(errb.String(), 6)
		if msg == "" {
			msg = err.Error()
		}
		return nil, fmt.Errorf("%v", msg)
	}
	return out.Bytes(), nil
}

// tailLines 取文本末尾 n 行(压掉 ffmpeg 的版本横幅与进度噪音)。
func tailLines(s string, n int) string {
	lines := strings.Split(strings.TrimRight(s, "\r\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	out := make([]string, 0, len(lines))
	for _, l := range lines {
		if t := strings.TrimSpace(l); t != "" {
			out = append(out, t)
		}
	}
	return strings.Join(out, " | ")
}

// Probe 用 ffprobe 读元信息;ffprobe 不可用时返回错误(调用方可按需要降级)。
func (t Tool) Probe(ctx context.Context, path string) (Info, error) {
	if t.FFprobe == "" {
		return Info{}, fmt.Errorf("ffprobe 不可用")
	}
	out, err := runOutput(ctx, t.FFprobe, "-v", "error", "-print_format", "json",
		"-show_format", "-show_streams", path)
	if err != nil {
		return Info{}, err
	}
	var raw struct {
		Format struct {
			Duration string `json:"duration"`
			Format   string `json:"format_name"`
		} `json:"format"`
		Streams []struct {
			Type   string `json:"codec_type"`
			Width  int    `json:"width"`
			Height int    `json:"height"`
		} `json:"streams"`
	}
	if err := json.Unmarshal(out, &raw); err != nil {
		return Info{}, fmt.Errorf("解析 ffprobe 输出失败:%v", err)
	}
	info := Info{Format: raw.Format.Format}
	if secs, err := parseFloat(raw.Format.Duration); err == nil {
		info.Duration = time.Duration(secs * float64(time.Second))
	}
	for _, s := range raw.Streams {
		switch s.Type {
		case "video":
			if info.Width == 0 && s.Width > 0 {
				info.Width, info.Height = s.Width, s.Height
			}
		case "audio":
			info.HasAudio = true
		}
	}
	return info, nil
}

// parseFloat 容错解析 ffprobe 的字符串型数值(N/A 或空视为失败)。
func parseFloat(s string) (float64, error) {
	s = strings.TrimSpace(s)
	if s == "" || s == "N/A" {
		return 0, fmt.Errorf("无效数值")
	}
	var f float64
	if _, err := fmt.Sscanf(s, "%g", &f); err != nil {
		return 0, err
	}
	return f, nil
}

// fitSize 把尺寸等比缩到高度不超过 maxHeight,并保证宽高都是偶数(H.264 要求)。
func fitSize(w, h, maxHeight int) (int, int) {
	if w <= 0 || h <= 0 {
		return 0, 0
	}
	if h > maxHeight {
		w = int(float64(w)*float64(maxHeight)/float64(h) + 0.5)
		h = maxHeight
	}
	if w%2 != 0 {
		w++
	}
	if h%2 != 0 {
		h--
		if h <= 0 {
			h = 2
		}
	}
	if w < 2 {
		w = 2
	}
	return w, h
}
