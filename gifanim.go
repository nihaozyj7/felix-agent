package main

import (
	"bytes"
	"os"
)

/* ================= 动图(GIF)帧数探测 =================
 *
 * GIF 走图片链路时,Go 的 image/gif 解码器与 OpenAI 兼容端点的 vision 输入都只取
 * 首帧——用户发来一段动效,模型看到的却是静止的第一格,而且没有任何迹象说明
 * 「动画被截断了」,模型会当成全貌自信描述。因此凡是要把 GIF 送进图片通道的地方,
 * 先用本文件判定帧数:多帧即改走视频链路(view_video 抽帧),单帧照旧当图片处理。
 *
 * 判定只看 GIF 块结构(数 Image Descriptor 个数),不解码像素:动图动辄几 MB、
 * 几十上百帧,DecodeAll 会把所有帧都解进内存;块扫描是纯字节游走,几毫秒完成。
 */

// gifScanMaxBytes 帧数扫描的读入上限,与 maxImageBytes 同口径(超过的图本来也进不来)。
const gifScanMaxBytes = 20 << 20

// gifFrameCount 返回 GIF 文件的帧数:多帧(动图)>1,单帧=1,结构不完整的损坏
// GIF 也按 1 帧处理(宁可当静态图,不要误报成动图);非 GIF / 读取失败=0。
func gifFrameCount(path string) int {
	info, err := os.Stat(path)
	if err != nil || info.IsDir() || info.Size() > gifScanMaxBytes {
		return 0
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	return countGIFrames(data)
}

// isAnimatedGIF 判断文件是否多帧 GIF(动图)。
func isAnimatedGIF(path string) bool {
	return gifFrameCount(path) > 1
}

// countGIFrames 按 GIF 规范(GIF87a/89a)扫描块结构,统计 Image Descriptor 数量。
//
// 结构回顾:
//
//	Header(6) + Logical Screen Descriptor(7) + [Global Color Table]
//	然后重复 { Image Descriptor(0x2C) | Extension(0x21) | Trailer(0x3B) }
//	Image Descriptor: 0x2C + left(2) + top(2) + w(2) + h(2) + packed(1)
//	                  + [Local Color Table] + LZW 最小码长(1) + 子块序列
//	Extension: 0x21 + 标签(1) + 子块序列
//	子块序列: { 长度(1) + 数据(长度) } ,长度 0 结束
func countGIFrames(data []byte) int {
	if len(data) < 13 || !bytes.HasPrefix(data, []byte("GIF8")) {
		return 0
	}
	// 逻辑屏幕描述符里的 packed 字节决定是否有全局色表
	pos := 13
	if packed := data[10]; packed&0x80 != 0 {
		pos += 3 << ((packed & 0x07) + 1)
	}
	frames := 0
	for pos < len(data) {
		switch data[pos] {
		case 0x3B: // Trailer:正常结束
			return gifFramesFloor(frames)
		case 0x2C: // Image Descriptor:一帧画面
			if pos+10 > len(data) {
				return frames
			}
			frames++
			packed := data[pos+9]
			pos += 10
			if packed&0x80 != 0 { // 局部色表
				pos += 3 << ((packed & 0x07) + 1)
			}
			pos++ // LZW 最小码长
			pos = skipGIFSubBlocks(data, pos)
		case 0x21: // Extension(注释、图形控制、应用扩展等):跳过
			pos += 2
			pos = skipGIFSubBlocks(data, pos)
		default:
			// 无法识别的字节:结构已不可信,已数到的帧数作为下界返回
			return gifFramesFloor(frames)
		}
	}
	return gifFramesFloor(frames) // 截断文件:没有 Trailer 也返回已数到的帧数
}

// gifFramesFloor 把「已数到的帧数」规整成可信结论:文件头已确认是 GIF,
// 只是结构不完整(截断/损坏)时按 1 帧处理——宁可当静态图,也不要误报成动图。
func gifFramesFloor(frames int) int {
	if frames < 1 {
		return 1
	}
	return frames
}

// skipGIFSubBlocks 跳过 GIF 子块序列,返回下一个块的起始偏移。
func skipGIFSubBlocks(data []byte, pos int) int {
	for pos < len(data) {
		n := int(data[pos])
		pos++
		if n == 0 {
			return pos
		}
		pos += n
	}
	return pos
}
