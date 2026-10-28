package video

import (
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

/* ================= 输出:本地视频 → data URI =================
 *
 * 服务端的 video_url 既接受公网 URL 也接受 data URI(base64)。本地文件没有
 * 公网地址,统一走 base64;编码前先检查体积,避免拼出几十 MB 的请求体。
 */

// DataURI 把本地视频文件读成 data URI(base64),超过 MaxSourceBytes 直接报错。
func DataURI(path string) (string, error) {
	info, err := os.Stat(path)
	if err != nil {
		return "", fmt.Errorf("无法读取文件:%v", err)
	}
	if info.IsDir() {
		return "", fmt.Errorf("%s 是目录,不是视频", filepath.Base(path))
	}
	if info.Size() > MaxSourceBytes {
		return "", fmt.Errorf("视频体积 %d KB 超过 %d MB 上限,请先截短或调低抽帧帧率",
			info.Size()>>10, MaxSourceBytes>>20)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("读取失败:%v", err)
	}
	return "data:" + mimeOf(path) + ";base64," + base64.StdEncoding.EncodeToString(data), nil
}

// mimeOf 按扩展名给出视频 MIME。
func mimeOf(path string) string {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".mp4", ".m4v":
		return "video/mp4"
	case ".mov":
		return "video/quicktime"
	case ".webm":
		return "video/webm"
	case ".mkv":
		return "video/x-matroska"
	case ".avi":
		return "video/x-msvideo"
	case ".flv":
		return "video/x-flv"
	}
	return "video/mp4"
}
