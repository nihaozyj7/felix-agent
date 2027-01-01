#pragma once
#include <windows.h>
#include <cstdint>
#include <string>
#include <vector>

namespace sc {
namespace ocr {

// 一条识别结果：quad 为原图坐标下的四边形（顺序 左上→右上→右下→左下），
// box 为其轴对齐外接矩形，便于排版与命中测试。
struct Line {
    POINT quad[4]{};
    int left = 0, top = 0, right = 0, bottom = 0;
    std::wstring text;
    float score = 0.f;
    // 排版时显式指定的字号（>0 生效）；0 = 按行高/行宽自动推算。
    // 译文行靠它把“绘制字号”和“命中/高亮字号”钉在同一值上，避免二次压缩错位。
    float fontSize = 0.f;

    int width() const { return right - left; }
    int height() const { return bottom - top; }
};

// 逻辑段落：把视觉上被折行切开的片段合并回一整段。
// lines 为成员行索引（按阅读顺序），text 为合并后的整段文本。
// 判断依据：行距、字号、左边距/缩进、上一行是否撑满、下一行是否以项目符号开头。
struct Group {
    std::vector<int> lines;
    std::wstring text;
    int left = 0, top = 0, right = 0, bottom = 0;
};

enum class State { Idle, Loading, Ready, Failed };

// PP-OCRv6 Tiny（det + rec + CTC）引擎。所有推理串行：调用方保证同一时刻只有一个线程进入 Recognize。
class Engine {
public:
    Engine();
    ~Engine();

    // dir 下需有 det.onnx / rec.onnx / dictionary.json；ortDll 为空时按 dir、exe 目录顺序查找 onnxruntime.dll
    bool Load(const std::wstring& dir);
    void Unload();
    bool ready() const { return state_ == State::Ready; }
    State state() const { return state_; }
    const std::wstring& dir() const { return dir_; }
    const std::wstring& error() const { return error_; }

    // px 为 32bpp ARGB（与 Canvas 一致），stride 以像素计
    bool Recognize(const uint32_t* px, int w, int h, int stride, std::vector<Line>& out);

    // 把若干行按阅读顺序拼成整段文本（行内已有换行）
    static std::wstring JoinText(const std::vector<Line>& lines);

    // 把 OCR 的视觉行按“逻辑段落”分组：折行片段并回整句，独立句子各自成组。
    // 纯函数，不依赖引擎，可单独测试（--group 自检）。
    static std::vector<Group> GroupLines(const std::vector<Line>& lines);

private:
    struct Impl;
    Impl* d_{nullptr};
    State state_{State::Idle};
    std::wstring dir_, error_;
};

// 在 dir 下探测模型目录（<dir>\models\ocr、<dir>\ocr 等），返回第一个可用的
bool LocateModelDir(const std::wstring& exeDir, std::wstring& out);

// 相邻两行拼成一行的规则：中文直接连；拉丁文按需补空格；行尾连字符要去掉
std::wstring JoinRuns(const std::wstring& a, const std::wstring& b);

// 把分组按“每组一行”拼起来（翻译请求按段落提交）
std::wstring JoinGroups(const std::vector<Group>& groups);

}  // namespace ocr
}  // namespace sc
