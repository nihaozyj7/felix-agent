// PP-OCRv6 Tiny 的 C++ 实现：onnxruntime C API + DB 检测后处理 + CTC 解码。
// 运行时才 LoadLibrary onnxruntime.dll，因此不依赖任何导入库。
#include "ocr.h"

#include "ocr_ort.h"

#include <memory>
#include <mutex>
#include <cstdlib>

// Felix 侧无 SnapCpp 的追踪基础设施;保留空实现让上游算法代码零改动复用。
template <typename... Args>
inline void Trace(const wchar_t*, Args&&...) {}

#include <algorithm>
#include <array>
#include <cmath>
#include <cstdio>
#include <cstring>
#include <fstream>
#include <sstream>
#include <thread>

namespace sc {
namespace ocr {
namespace {

// ---------- 可调参数（来自 bundle/normalized-config.json）----------
constexpr float kDetMean[3] = {0.485f, 0.456f, 0.406f};  // B,G,R 通道顺序
constexpr float kDetStd[3] = {0.229f, 0.224f, 0.225f};
constexpr int kDetMaxSide = 960;
constexpr int kDetMinShortSide = 64;
constexpr int kDetMultiple = 32;
constexpr float kDetThreshold = 0.3f;
constexpr float kDetBoxThreshold = 0.6f;
constexpr float kUnclipRatio = 1.5f;
constexpr int kDetMaxCandidates = 3000;
constexpr int kMinBoxSide = 3;
constexpr int kRecHeight = 48;
constexpr int kRecMinWidth = 320;
constexpr int kRecMaxWidth = 3200;

std::string ReadFileText(const std::wstring& path) {
    FILE* f = nullptr;
    if (_wfopen_s(&f, path.c_str(), L"rb") != 0 || !f) return {};
    std::string out;
    char buf[65536];
    size_t n;
    while ((n = fread(buf, 1, sizeof(buf), f)) > 0) out.append(buf, n);
    fclose(f);
    return out;
}

std::wstring DirName(const std::wstring& p) {
    size_t k = p.find_last_of(L"\\/");
    return k == std::wstring::npos ? L"" : p.substr(0, k);
}

std::wstring ExeDir() {
    wchar_t buf[MAX_PATH * 2]{};
    GetModuleFileNameW(nullptr, buf, MAX_PATH * 2);
    return DirName(buf);
}

bool FileExists(const std::wstring& p) {
    DWORD a = GetFileAttributesW(p.c_str());
    return a != INVALID_FILE_ATTRIBUTES && !(a & FILE_ATTRIBUTE_DIRECTORY);
}

// ---------- 词典 ----------
std::vector<std::wstring> ParseDict(const std::string& s) {
    std::vector<std::wstring> out;
    size_t i = 0;
    while (i < s.size() && s[i] != '[') i++;
    if (i < s.size()) i++;
    while (i < s.size()) {
        while (i < s.size() && (s[i] == ',' || (unsigned char)s[i] <= ' ')) i++;
        if (i >= s.size() || s[i] == ']') break;
        if (s[i] != '"') { i++; continue; }
        i++;
        std::wstring w;
        while (i < s.size() && s[i] != '"') {
            unsigned char c = (unsigned char)s[i];
            if (c == '\\' && i + 1 < s.size()) {
                char e = s[i + 1];
                i += 2;
                if (e == 'u') {
                    unsigned cp = 0;
                    for (int k = 0; k < 4 && i < s.size(); k++) {
                        char h = s[i++];
                        cp <<= 4;
                        if (h >= '0' && h <= '9') cp |= (unsigned)(h - '0');
                        else if (h >= 'a' && h <= 'f') cp |= (unsigned)(h - 'a' + 10);
                        else if (h >= 'A' && h <= 'F') cp |= (unsigned)(h - 'A' + 10);
                    }
                    w.push_back((wchar_t)cp);  // 代理对保持相邻两单元
                } else if (e == 'n') w.push_back(L'\n');
                else if (e == 't') w.push_back(L'\t');
                else if (e == 'r') w.push_back(L'\r');
                else w.push_back((wchar_t)(unsigned char)e);
                continue;
            }
            if (c < 0x80) { w.push_back((wchar_t)c); i++; }
            else if ((c >> 5) == 0x6 && i + 1 < s.size()) {
                w.push_back((wchar_t)(((c & 0x1F) << 6) | (s[i + 1] & 0x3F)));
                i += 2;
            } else if ((c >> 4) == 0xE && i + 2 < s.size()) {
                w.push_back((wchar_t)(((c & 0x0F) << 12) | ((s[i + 1] & 0x3F) << 6) | (s[i + 2] & 0x3F)));
                i += 3;
            } else if ((c >> 3) == 0x1E && i + 3 < s.size()) {
                unsigned cp = ((c & 0x07u) << 18) | ((s[i + 1] & 0x3Fu) << 12) | ((s[i + 2] & 0x3Fu) << 6) |
                              (s[i + 3] & 0x3Fu);
                i += 4;
                cp -= 0x10000;
                w.push_back((wchar_t)(0xD800 + (cp >> 10)));
                w.push_back((wchar_t)(0xDC00 + (cp & 0x3FF)));
            } else {
                i++;
            }
        }
        i++;
        out.push_back(w);
    }
    return out;
}

// ---------- 图像工具 ----------
struct Img {
    int w = 0, h = 0;
    std::vector<uint32_t> px;  // ARGB
};

// stride 为字节数（与 GDI+ BitmapData.Stride 一致）
Img Crop(const uint32_t* src, int w, int h, int stride, RECT r) {
    r.left = std::max(0L, r.left);
    r.top = std::max(0L, r.top);
    r.right = std::min((long)w, r.right);
    r.bottom = std::min((long)h, r.bottom);
    Img o;
    if (r.right <= r.left || r.bottom <= r.top) return o;
    o.w = r.right - r.left;
    o.h = r.bottom - r.top;
    o.px.resize((size_t)o.w * o.h);
    for (int y = 0; y < o.h; y++) {
        const uint32_t* row = (const uint32_t*)((const BYTE*)src + (size_t)(r.top + y) * stride);
        memcpy(&o.px[(size_t)y * o.w], row + r.left, (size_t)o.w * 4);
    }
    return o;
}

// 双线性缩放到 dst 尺寸，输出 BGR float（不做归一化）
void ResizeToBgrFloat(const Img& src, int dw, int dh, std::vector<float>& out) {
    out.assign((size_t)dw * dh * 3, 0.f);
    const float sx = (float)src.w / dw, sy = (float)src.h / dh;
    for (int y = 0; y < dh; y++) {
        float fy = (y + 0.5f) * sy - 0.5f;
        if (fy < 0) fy = 0;
        int y0 = (int)fy;
        int y1 = std::min(y0 + 1, src.h - 1);
        float wy = fy - y0;
        for (int x = 0; x < dw; x++) {
            float fx = (x + 0.5f) * sx - 0.5f;
            if (fx < 0) fx = 0;
            int x0 = (int)fx;
            int x1 = std::min(x0 + 1, src.w - 1);
            float wx = fx - x0;
            const uint32_t p00 = src.px[(size_t)y0 * src.w + x0], p01 = src.px[(size_t)y0 * src.w + x1];
            const uint32_t p10 = src.px[(size_t)y1 * src.w + x0], p11 = src.px[(size_t)y1 * src.w + x1];
            for (int c = 0; c < 3; c++) {
                auto ch = [c](uint32_t p) -> float {
                    // c: 0=B 1=G 2=R
                    if (c == 0) return (float)(p & 0xff);
                    if (c == 1) return (float)((p >> 8) & 0xff);
                    return (float)((p >> 16) & 0xff);
                };
                float v = ch(p00) * (1 - wx) * (1 - wy) + ch(p01) * wx * (1 - wy) + ch(p10) * (1 - wx) * wy +
                          ch(p11) * wx * wy;
                out[((size_t)c * dh + y) * dw + x] = v;
            }
        }
    }
}

// ---------- 几何 ----------
struct PtF {
    float x, y;
};

float Cross(const PtF& o, const PtF& a, const PtF& b) { return (a.x - o.x) * (b.y - o.y) - (a.y - o.y) * (b.x - o.x); }

std::vector<PtF> ConvexHull(std::vector<PtF> pts) {
    if (pts.size() < 3) return pts;
    std::sort(pts.begin(), pts.end(), [](const PtF& a, const PtF& b) {
        return a.x < b.x || (a.x == b.x && a.y < b.y);
    });
    std::vector<PtF> h(pts.size() * 2);
    size_t k = 0;
    for (size_t i = 0; i < pts.size(); i++) {
        while (k >= 2 && Cross(h[k - 2], h[k - 1], pts[i]) <= 0) k--;
        h[k++] = pts[i];
    }
    for (size_t i = pts.size() - 1, t = k + 1; i-- > 0;) {
        while (k >= t && Cross(h[k - 2], h[k - 1], pts[i]) <= 0) k--;
        h[k++] = pts[i];
    }
    h.resize(k - 1);
    return h;
}

// 最小外接旋转矩形（枚举凸包每条边作为轴），返回 4 点
bool MinAreaRect(const std::vector<PtF>& hull, PtF out[4]) {
    if (hull.size() < 3) return false;
    float best = 1e30f;
    PtF bestRect[4];
    for (size_t i = 0; i < hull.size(); i++) {
        const PtF& a = hull[i];
        const PtF& b = hull[(i + 1) % hull.size()];
        float dx = b.x - a.x, dy = b.y - a.y;
        float len = std::sqrt(dx * dx + dy * dy);
        if (len < 1e-6f) continue;
        dx /= len;
        dy /= len;
        float nx = -dy, ny = dx;
        float s0 = 1e30f, s1 = -1e30f, t0 = 1e30f, t1 = -1e30f;
        for (const PtF& p : hull) {
            float s = p.x * dx + p.y * dy;
            float t = p.x * nx + p.y * ny;
            s0 = std::min(s0, s); s1 = std::max(s1, s);
            t0 = std::min(t0, t); t1 = std::max(t1, t);
        }
        float area = (s1 - s0) * (t1 - t0);
        if (area < best) {
            best = area;
            auto mk = [&](float s, float t) { return PtF{s * dx + t * nx, s * dy + t * ny}; };
            bestRect[0] = mk(s0, t0);
            bestRect[1] = mk(s1, t0);
            bestRect[2] = mk(s1, t1);
            bestRect[3] = mk(s0, t1);
        }
    }
    if (best > 1e29f) return false;
    // 极角排序成 左上→右上→右下→左下
    float cx = 0, cy = 0;
    for (int i = 0; i < 4; i++) { cx += bestRect[i].x; cy += bestRect[i].y; }
    cx /= 4; cy /= 4;
    std::sort(bestRect, bestRect + 4, [&](const PtF& p, const PtF& q) {
        return std::atan2(p.y - cy, p.x - cx) < std::atan2(q.y - cy, q.x - cx);
    });
    // 排序后为顺时针或逆时针：找左上起点（x+y 最小）
    int start = 0;
    float minsum = 1e30f;
    for (int i = 0; i < 4; i++) {
        float s = bestRect[i].x + bestRect[i].y;
        if (s < minsum) { minsum = s; start = i; }
    }
    for (int i = 0; i < 4; i++) out[i] = bestRect[(start + i) % 4];
    // 若为屏幕坐标下的逆时针（左上→左下→右下→右上），交换成 左上→右上→右下→左下
    float c1 = Cross(out[0], out[1], out[2]);
    if (c1 < 0) std::swap(out[1], out[3]);
    return true;
}

bool SolveLinear(double A[8][9], double x[8]) {
    for (int col = 0; col < 8; col++) {
        int piv = col;
        for (int r = col + 1; r < 8; r++)
            if (std::fabs(A[r][col]) > std::fabs(A[piv][col])) piv = r;
        if (std::fabs(A[piv][col]) < 1e-12) return false;
        if (piv != col)
            for (int c = col; c < 9; c++) std::swap(A[piv][c], A[col][c]);
        double d = A[col][col];
        for (int c = col; c < 9; c++) A[col][c] /= d;
        for (int r = 0; r < 8; r++) {
            if (r == col) continue;
            double f = A[r][col];
            if (f == 0) continue;
            for (int c = col; c < 9; c++) A[r][c] -= f * A[col][c];
        }
    }
    for (int i = 0; i < 8; i++) x[i] = A[i][8];
    return true;
}

// 求把 src 4 点映射到 dst 4 点的单应矩阵
bool Homography(const PtF src[4], const PtF dst[4], double H[9]) {
    double A[8][9]{};
    for (int i = 0; i < 4; i++) {
        double x = src[i].x, y = src[i].y, u = dst[i].x, v = dst[i].y;
        A[i * 2][0] = x; A[i * 2][1] = y; A[i * 2][2] = 1;
        A[i * 2][6] = -u * x; A[i * 2][7] = -u * y; A[i * 2][8] = u;
        A[i * 2 + 1][3] = x; A[i * 2 + 1][4] = y; A[i * 2 + 1][5] = 1;
        A[i * 2 + 1][6] = -v * x; A[i * 2 + 1][7] = -v * y; A[i * 2 + 1][8] = v;
    }
    double p[8];
    if (!SolveLinear(A, p)) return false;
    H[0] = p[0]; H[1] = p[1]; H[2] = p[2];
    H[3] = p[3]; H[4] = p[4]; H[5] = p[5];
    H[6] = p[6]; H[7] = p[7]; H[8] = 1.0;
    return true;
}

uint32_t SampleBilinear(const uint32_t* px, int w, int h, float x, float y) {
    if (x < 0) x = 0;
    if (y < 0) y = 0;
    if (x > w - 1) x = (float)(w - 1);
    if (y > h - 1) y = (float)(h - 1);
    int x0 = (int)x, y0 = (int)y;
    int x1 = std::min(x0 + 1, w - 1), y1 = std::min(y0 + 1, h - 1);
    float fx = x - x0, fy = y - y0;
    int ch[4] = {0, 1, 2, 3};
    uint32_t o = 0;
    for (int i = 0; i < 4; i++) {
        int c = ch[i];
        float a = (float)((px[(size_t)y0 * w + x0] >> (c * 8)) & 0xff);
        float b = (float)((px[(size_t)y0 * w + x1] >> (c * 8)) & 0xff);
        float cc = (float)((px[(size_t)y1 * w + x0] >> (c * 8)) & 0xff);
        float dd = (float)((px[(size_t)y1 * w + x1] >> (c * 8)) & 0xff);
        float v = a * (1 - fx) * (1 - fy) + b * fx * (1 - fy) + cc * (1 - fx) * fy + dd * fx * fy;
        o |= ((uint32_t)(v + 0.5f) & 0xff) << (c * 8);
    }
    return o;
}

}  // namespace

// ================= 引擎实现 =================
struct Engine::Impl {
    HMODULE ortDll = nullptr;
    const OrtApi* api = nullptr;
    OrtEnv* env = nullptr;
    OrtSessionOptions* so = nullptr;
    OrtMemoryInfo* mem = nullptr;
    OrtSession* det = nullptr;
    OrtSession* rec = nullptr;
    OrtAllocator* alloc = nullptr;
    std::string detIn, detOut, recIn, recOut;
    std::vector<std::wstring> dict;

    ~Impl() { /* 由 Engine::Unload 负责释放 */ }

    void Release() {
        if (!api) return;
        if (det) { api->ReleaseSession(det); det = nullptr; }
        if (rec) { api->ReleaseSession(rec); rec = nullptr; }
        if (mem) { api->ReleaseMemoryInfo(mem); mem = nullptr; }
        if (so) { api->ReleaseSessionOptions(so); so = nullptr; }
        if (env) { api->ReleaseEnv(env); env = nullptr; }
        api = nullptr;
        if (ortDll) { FreeLibrary(ortDll); ortDll = nullptr; }
    }
};

Engine::Engine() : d_(new Impl()) {}
Engine::~Engine() {
    Unload();
    delete d_;
}

void Engine::Unload() {
    if (d_) d_->Release();
    state_ = State::Idle;
}

bool LocateModelDir(const std::wstring& exeDir, std::wstring& out) {
    const wchar_t* subs[] = {L"\\models\\ocr", L"\\ocr", L""};
    for (auto s : subs) {
        std::wstring p = exeDir + s;
        if (FileExists(p + L"\\det.onnx") && FileExists(p + L"\\rec.onnx")) {
            out = p;
            return true;
        }
    }
    return false;
}

bool Engine::Load(const std::wstring& dir) {
    Unload();
    dir_ = dir;
    error_.clear();
    state_ = State::Loading;

    // onnxruntime.dll：模型目录 → exe 目录
    std::vector<std::wstring> dlls;
    if (!dir.empty()) dlls.push_back(dir + L"\\onnxruntime.dll");
    dlls.push_back(ExeDir() + L"\\onnxruntime.dll");
    std::wstring dllDir;
    for (auto& c : dlls) {
        if (FileExists(c)) {
            d_->ortDll = LoadLibraryW(c.c_str());
            if (d_->ortDll) { dllDir = DirName(c); break; }
        }
    }
    if (!d_->ortDll) {
        error_ = L"找不到 onnxruntime.dll（应与 exe 或模型放同一目录）";
        state_ = State::Failed;
        return false;
    }
    // 依赖 dll 需要能按相对路径找到
    if (!dllDir.empty()) AddDllDirectory(dllDir.c_str());

    // 用 memcpy 取函数地址：直接 cast FARPROC 会触发 -Wcast-function-type
    using GetApiBaseFn = const OrtApiBase* (*)(void);
    GetApiBaseFn getBase = nullptr;
    {
        FARPROC raw = GetProcAddress(d_->ortDll, "OrtGetApiBase");
        static_assert(sizeof(raw) == sizeof(getBase), "function pointer size mismatch");
        memcpy(&getBase, &raw, sizeof(getBase));
    }
    if (!getBase) {
        error_ = L"onnxruntime.dll 缺少 OrtGetApiBase";
        d_->Release();
        state_ = State::Failed;
        return false;
    }
    const OrtApiBase* base = getBase();
    d_->api = base->GetApi(ORT_API_VERSION);
    if (!d_->api) {
        error_ = L"onnxruntime 版本不匹配（需要 API 24 / 1.24.x）";
        d_->Release();
        state_ = State::Failed;
        return false;
    }
    const OrtApi* api = d_->api;

    auto fail = [&](const wchar_t* what, OrtStatus* st) {
        error_ = what;
        if (st) {
            const char* m = api->GetErrorMessage(st);
            std::string s = m ? m : "";
            error_ += L"：" + std::wstring(s.begin(), s.end());
            api->ReleaseStatus(st);
        }
        d_->Release();
        state_ = State::Failed;
        return false;
    };

    if (OrtStatus* st = api->CreateEnv(ORT_LOGGING_LEVEL_ERROR, "SnapCpp", &d_->env))
        return fail(L"创建 ORT 环境失败", st);
    if (OrtStatus* st = api->CreateSessionOptions(&d_->so))
        return fail(L"创建会话选项失败", st);
    unsigned hw = std::thread::hardware_concurrency();
    // 识别是"一次一张图"的任务：核多时开太多线程只是让整机 CPU 抖动（吞吐并不涨），
    // 而并行度由调用方的作业串行化保证。封顶 4，并锁死 inter-op。
    unsigned intra = std::max(1u, hw / 2);
    if (intra > 4) intra = 4;
    api->SetIntraOpNumThreads(d_->so, (int)intra);
    if (OrtStatus* st = api->SetInterOpNumThreads(d_->so, 1)) api->ReleaseStatus(st);
    api->SetSessionGraphOptimizationLevel(d_->so, ORT_ENABLE_ALL);
    if (OrtStatus* st = api->CreateCpuMemoryInfo(OrtArenaAllocator, OrtMemTypeDefault, &d_->mem))
        return fail(L"创建内存信息失败", st);

    OrtSession* det = nullptr;
    if (OrtStatus* st = api->CreateSession(d_->env, (dir + L"\\det.onnx").c_str(), d_->so, &det))
        return fail(L"加载 det.onnx 失败", st);
    d_->det = det;
    OrtSession* rec = nullptr;
    if (OrtStatus* st = api->CreateSession(d_->env, (dir + L"\\rec.onnx").c_str(), d_->so, &rec))
        return fail(L"加载 rec.onnx 失败", st);
    d_->rec = rec;

    if (OrtStatus* st = api->GetAllocatorWithDefaultOptions(&d_->alloc))
        return fail(L"取分配器失败", st);

    auto ioName = [&](OrtSession* s, bool input, size_t idx) -> std::string {
        char* nm = nullptr;
        if (input) {
            if (d_->api->SessionGetInputName(s, idx, d_->alloc, &nm) != nullptr) return {};
        } else {
            if (d_->api->SessionGetOutputName(s, idx, d_->alloc, &nm) != nullptr) return {};
        }
        std::string r = nm ? nm : "";
        if (nm) d_->alloc->Free(d_->alloc, nm);
        return r;
    };
    d_->detIn = ioName(d_->det, true, 0);
    d_->detOut = ioName(d_->det, false, 0);
    d_->recIn = ioName(d_->rec, true, 0);
    d_->recOut = ioName(d_->rec, false, 0);

    d_->dict = ParseDict(ReadFileText(dir + L"\\dictionary.json"));
    if (d_->dict.size() < 100) return fail(L"dictionary.json 解析失败", nullptr);

    state_ = State::Ready;
    Trace(L"ocr: 引擎就绪 dir=%s dict=%zu detIn=%hs recIn=%hs", dir.c_str(), d_->dict.size(), d_->detIn.c_str(),
          d_->recIn.c_str());
    return true;
}

// ---------- 检测 ----------
namespace {

struct DetResult {
    std::vector<std::array<PtF, 4>> quads;
    std::vector<float> scores;
};

void DbPostProcess(const float* prob, int pw, int ph, float sx, float sy, DetResult& out) {
    std::vector<uint8_t> mask((size_t)pw * ph, 0);
    for (size_t i = 0; i < mask.size(); i++) mask[i] = prob[i] > kDetThreshold ? 1 : 0;

    std::vector<int> stack;
    stack.reserve(4096);
    std::vector<PtF> boundary;
    for (int y = 0; y < ph; y++) {
        for (int x = 0; x < pw; x++) {
            size_t idx = (size_t)y * pw + x;
            if (mask[idx] != 1) continue;
            // BFS 收集连通域
            stack.clear();
            stack.push_back((int)idx);
            mask[idx] = 2;
            boundary.clear();
            double sumProb = 0;
            int count = 0;
            int minx = x, maxx = x, miny = y, maxy = y;
            while (!stack.empty()) {
                int cur = stack.back();
                stack.pop_back();
                int cy = cur / pw, cx = cur % pw;
                sumProb += prob[cur];
                count++;
                minx = std::min(minx, cx); maxx = std::max(maxx, cx);
                miny = std::min(miny, cy); maxy = std::max(maxy, cy);
                bool edge = false;
                for (int dy = -1; dy <= 1; dy++) {
                    for (int dx = -1; dx <= 1; dx++) {
                        if (!dx && !dy) continue;
                        int nx = cx + dx, ny = cy + dy;
                        if (nx < 0 || ny < 0 || nx >= pw || ny >= ph) { edge = true; continue; }
                        size_t ni = (size_t)ny * pw + nx;
                        if (mask[ni] == 1) { mask[ni] = 2; stack.push_back((int)ni); }
                        else if (mask[ni] == 0) edge = true;
                    }
                }
                if (edge) boundary.push_back(PtF{(float)cx + 0.5f, (float)cy + 0.5f});
            }
            if (count < 8 || boundary.size() < 3) continue;
            float score = (float)(sumProb / count);
            if (score < kDetBoxThreshold) continue;
            auto hull = ConvexHull(boundary);
            PtF rect[4];
            if (!MinAreaRect(hull, rect)) continue;

            // unclip：沿矩形各边法线方向外扩 dist（对矩形等价于宽高各 +2d）
            float w = std::hypot(rect[1].x - rect[0].x, rect[1].y - rect[0].y);
            float h = std::hypot(rect[3].x - rect[0].x, rect[3].y - rect[0].y);
            if (w < 1.f || h < 1.f) continue;
            float dist = w * h * kUnclipRatio / (2.f * (w + h));
            float cx = (rect[0].x + rect[1].x + rect[2].x + rect[3].x) / 4.f;
            float cy = (rect[0].y + rect[1].y + rect[2].y + rect[3].y) / 4.f;
            // 长边单位向量 u、短边单位向量 v
            float ux = (rect[1].x - rect[0].x) / w, uy = (rect[1].y - rect[0].y) / w;
            float vx = (rect[3].x - rect[0].x) / h, vy = (rect[3].y - rect[0].y) / h;
            std::array<PtF, 4> q;
            for (int i = 0; i < 4; i++) {
                float dx = rect[i].x - cx, dy = rect[i].y - cy;
                float a = dx * ux + dy * uy;   // 沿 u 的投影（±w/2）
                float b = dx * vx + dy * vy;   // 沿 v 的投影（±h/2）
                a += (a >= 0 ? dist : -dist);
                b += (b >= 0 ? dist : -dist);
                q[i] = PtF{cx + a * ux + b * vx, cy + a * uy + b * vy};
            }
            // 映射回原图
            float minx2 = 1e30f, maxx2 = -1e30f, miny2 = 1e30f, maxy2 = -1e30f;
            for (int i = 0; i < 4; i++) {
                q[i].x *= sx;
                q[i].y *= sy;
                minx2 = std::min(minx2, q[i].x); maxx2 = std::max(maxx2, q[i].x);
                miny2 = std::min(miny2, q[i].y); maxy2 = std::max(maxy2, q[i].y);
            }
            if (maxx2 - minx2 < kMinBoxSide || maxy2 - miny2 < kMinBoxSide) continue;
            out.quads.push_back(q);
            out.scores.push_back(score);
            if ((int)out.quads.size() >= kDetMaxCandidates) return;
        }
    }
}

}  // namespace

bool Engine::Recognize(const uint32_t* px, int w, int h, int stride, std::vector<Line>& out) {
    out.clear();
    if (state_ != State::Ready || !px || w <= 0 || h <= 0) return false;
    Img img;
    img.w = w;
    img.h = h;
    img.px.assign((size_t)w * h, 0u);
    for (int y = 0; y < h; y++) {
        const uint32_t* row = (const uint32_t*)((const BYTE*)px + (size_t)y * stride);
        memcpy(&img.px[(size_t)y * w], row, (size_t)w * 4);
    }
    const uint32_t* tight = img.px.data();
    const int tightStride = w * 4;

    const OrtApi* api = d_->api;

    // ---- 检测尺寸（bounded：maxSide 上限 + 短边下限 + 32 对齐）----
    float scale = 1.f;
    if ((float)std::max(w, h) > kDetMaxSide) scale = (float)kDetMaxSide / std::max(w, h);
    if (std::min(w, h) * scale < kDetMinShortSide) scale = (float)kDetMinShortSide / std::min(w, h);
    int dw = (int)std::ceil(w * scale / kDetMultiple) * kDetMultiple;
    int dh = (int)std::ceil(h * scale / kDetMultiple) * kDetMultiple;
    if (dw < 32) dw = 32;
    if (dh < 32) dh = 32;

    std::vector<float> input;
    ResizeToBgrFloat(img, dw, dh, input);
    for (size_t i = 0; i < input.size(); i++) {
        int c = (int)(i / ((size_t)dw * dh));
        input[i] = (input[i] / 255.f - kDetMean[c]) / kDetStd[c];
    }

    int64_t detShape[4] = {1, 3, dh, dw};
    OrtValue* inT = nullptr;
    if (OrtStatus* st = api->CreateTensorWithDataAsOrtValue(d_->mem, input.data(), input.size() * sizeof(float),
                                                            detShape, 4, ONNX_TENSOR_ELEMENT_DATA_TYPE_FLOAT, &inT)) {
        api->ReleaseStatus(st);
        return false;
    }
    const char* inNames[1] = {d_->detIn.c_str()};
    const char* outNames[1] = {d_->detOut.c_str()};
    OrtValue* outT = nullptr;
    OrtStatus* st = api->Run(d_->det, nullptr, inNames, (const OrtValue* const*)&inT, 1, outNames, 1, &outT);
    api->ReleaseValue(inT);
    if (st) {
        std::string m = api->GetErrorMessage(st);
        api->ReleaseStatus(st);
        Trace(L"ocr: det 推理失败 %hs", m.c_str());
        return false;
    }
    float* prob = nullptr;
    api->GetTensorMutableData(outT, (void**)&prob);
    OrtTensorTypeAndShapeInfo* tsi = nullptr;
    api->GetTensorTypeAndShape(outT, &tsi);
    size_t nd = 0;
    api->GetDimensionsCount(tsi, &nd);
    int64_t dims[4] = {0, 0, 0, 0};
    api->GetDimensions(tsi, dims, nd < 4 ? nd : 4);
    api->ReleaseTensorTypeAndShapeInfo(tsi);
    int ph = (int)dims[2], pw = (int)dims[3];
    if (ph <= 0 || pw <= 0) {
        api->ReleaseValue(outT);
        return false;
    }
    DetResult det;
    DbPostProcess(prob, pw, ph, (float)w / pw, (float)h / ph, det);
    api->ReleaseValue(outT);
    Trace(L"ocr: det %dx%d -> %zu 框", dw, dh, det.quads.size());
    if (det.quads.empty()) return true;

    // ---- 识别 ----
    // 按高度聚类成行并排序，保证批量顺序可读
    struct Item {
        RECT rc;
        const std::array<PtF, 4>* q;
        float score;
        int order;
    };
    std::vector<Item> items;
    for (size_t i = 0; i < det.quads.size(); i++) {
        auto& q = det.quads[i];
        int l = INT_MAX, t = INT_MAX, r = INT_MIN, b = INT_MIN;
        for (int k = 0; k < 4; k++) {
            l = std::min(l, (int)std::floor(q[k].x));
            t = std::min(t, (int)std::floor(q[k].y));
            r = std::max(r, (int)std::ceil(q[k].x));
            b = std::max(b, (int)std::ceil(q[k].y));
        }
        items.push_back({RECT{std::max(0, l), std::max(0, t), std::min(w, r), std::min(h, b)}, &q, det.scores[i],
                         (int)i});
    }
    std::sort(items.begin(), items.end(), [](const Item& a, const Item& b) {
        int dy = (int)(a.rc.top - b.rc.top);
        int ha = (int)(a.rc.bottom - a.rc.top), hb = (int)(b.rc.bottom - b.rc.top);
        if (std::abs(dy) <= std::max(6, std::min(ha, hb) / 2)) return a.rc.left < b.rc.left;
        return dy < 0;
    });

    for (auto& it : items) {
        int bw = it.rc.right - it.rc.left, bh = it.rc.bottom - it.rc.top;
        if (bw <= 0 || bh <= 0) continue;
        float ratio = (float)bw / bh;
        int tw = (int)std::ceil(kRecHeight * ratio);
        if (tw < kRecMinWidth) tw = kRecMinWidth;
        if (tw > kRecMaxWidth) tw = kRecMaxWidth;

        // 目标矩形 → 原图四点的反向单应
        PtF dst[4] = {{0, 0}, {(float)tw, 0}, {(float)tw, (float)kRecHeight}, {0, (float)kRecHeight}};
        PtF src[4];
        for (int i = 0; i < 4; i++) src[i] = (*it.q)[i];
        double H[9];
        std::vector<float> rinput((size_t)tw * kRecHeight * 3, -1.f);
        if (Homography(dst, src, H)) {
            for (int y = 0; y < kRecHeight; y++) {
                for (int x = 0; x < tw; x++) {
                    double u = x + 0.5, v = y + 0.5;
                    double den = H[6] * u + H[7] * v + H[8];
                    if (std::fabs(den) < 1e-12) continue;
                    double sxx = (H[0] * u + H[1] * v + H[2]) / den;
                    double syy = (H[3] * u + H[4] * v + H[5]) / den;
                    if (sxx < -1 || syy < -1 || sxx > w || syy > h) continue;
                    uint32_t c = SampleBilinear(tight, w, h, (float)sxx, (float)syy);
                    for (int ch = 0; ch < 3; ch++) {
                        float val = (float)((c >> (ch * 8)) & 0xff);
                        rinput[((size_t)ch * kRecHeight + y) * tw + x] = (val / 255.f - 0.5f) / 0.5f;
                    }
                }
            }
        } else {
            // 退化：轴对齐裁剪后双线性缩放
            Img sub = Crop(tight, w, h, tightStride, it.rc);
            if (sub.w <= 0) continue;
            std::vector<float> tmp;
            ResizeToBgrFloat(sub, tw, kRecHeight, tmp);
            for (size_t i = 0; i < tmp.size(); i++) rinput[i] = (tmp[i] / 255.f - 0.5f) / 0.5f;
        }

        int64_t recShape[4] = {1, 3, kRecHeight, tw};
        OrtValue* rin = nullptr;
        if (api->CreateTensorWithDataAsOrtValue(d_->mem, rinput.data(), rinput.size() * sizeof(float), recShape, 4,
                                                ONNX_TENSOR_ELEMENT_DATA_TYPE_FLOAT, &rin)) {
            continue;
        }
        const char* rInNames[1] = {d_->recIn.c_str()};
        const char* rOutNames[1] = {d_->recOut.c_str()};
        OrtValue* rout = nullptr;
        OrtStatus* rst = api->Run(d_->rec, nullptr, rInNames, (const OrtValue* const*)&rin, 1, rOutNames, 1, &rout);
        api->ReleaseValue(rin);
        if (rst) {
            api->ReleaseStatus(rst);
            continue;
        }
        float* logits = nullptr;
        api->GetTensorMutableData(rout, (void**)&logits);
        OrtTensorTypeAndShapeInfo* rtsi = nullptr;
        api->GetTensorTypeAndShape(rout, &rtsi);
        size_t rnd = 0;
        api->GetDimensionsCount(rtsi, &rnd);
        int64_t rd[3] = {0, 0, 0};
        api->GetDimensions(rtsi, rd, rnd < 3 ? rnd : 3);
        api->ReleaseTensorTypeAndShapeInfo(rtsi);
        int T = (int)rd[1], C = (int)rd[2];

        std::wstring text;
        float scoreSum = 0.f;
        int scoreCnt = 0;
        int prev = 0;
        for (int t = 0; t < T; t++) {
            const float* row = logits + (size_t)t * C;
            int best = 0;
            float bestV = row[0];
            for (int c = 1; c < C; c++) {
                if (row[c] > bestV) { bestV = row[c]; best = c; }
            }
            if (best != 0 && best != prev) {
                // 词典 0 号位是 blank，字符从 1 开始
                size_t di = (size_t)best - 1;
                if (di < d_->dict.size()) text += d_->dict[di];
                scoreSum += bestV;  // 模型输出已含 softmax，直接取概率
                scoreCnt++;
            }
            prev = best;
        }
        api->ReleaseValue(rout);
        if (text.empty()) continue;

        Line ln;
        for (int i = 0; i < 4; i++) ln.quad[i] = POINT{(LONG)std::lround((*it.q)[i].x), (LONG)std::lround((*it.q)[i].y)};
        ln.left = it.rc.left;
        ln.top = it.rc.top;
        ln.right = it.rc.right;
        ln.bottom = it.rc.bottom;
        ln.text = text;
        ln.score = scoreCnt ? scoreSum / scoreCnt : 0.f;
        out.push_back(ln);
    }
    Trace(L"ocr: 识别完成 %zu 行", out.size());
    return true;
}

std::wstring Engine::JoinText(const std::vector<Line>& lines) {
    std::wstring s;
    for (size_t i = 0; i < lines.size(); i++) {
        if (i) s += L"\n";
        s += lines[i].text;
    }
    return s;
}

// ---------------- 行分组：把折行片段并回整句 ----------------

namespace {

bool IsCjkCode(wchar_t c) {
    unsigned u = (unsigned)c;
    return (u >= 0x2E80 && u <= 0x9FFF) || (u >= 0xF900 && u <= 0xFAFF) || (u >= 0xFF00 && u <= 0xFFEF) ||
           (u >= 0x3000 && u <= 0x303F);
}

bool IsDigit(wchar_t c) { return c >= L'0' && c <= L'9'; }

bool IsAsciiLetter(wchar_t c) {
    return (c >= L'a' && c <= L'z') || (c >= L'A' && c <= L'Z');
}

bool IsUpperAscii(wchar_t c) { return c >= L'A' && c <= L'Z'; }

int LineH(const Line& l) { return std::max(1, l.height()); }

// 垂直重叠比例（相对较矮的那一行）
float VCover(const Line& a, const Line& b) {
    int t = std::max(a.top, b.top), bo = std::min(a.bottom, b.bottom);
    int ov = std::max(0, bo - t);
    return (float)ov / (float)std::min(LineH(a), LineH(b));
}

// 水平间距；两框重叠时返回负的重叠宽度
int HSep(const Line& a, const Line& b) {
    if (a.right < b.left) return b.left - a.right;
    if (b.right < a.left) return a.left - b.right;
    return -std::min(a.right, b.right) + std::max(a.left, b.left);
}

void UnionLine(Line& dst, const Line& src) {
    dst.left = std::min(dst.left, src.left);
    dst.top = std::min(dst.top, src.top);
    dst.right = std::max(dst.right, src.right);
    dst.bottom = std::max(dst.bottom, src.bottom);
    dst.quad[0] = POINT{dst.left, dst.top};
    dst.quad[1] = POINT{dst.right, dst.top};
    dst.quad[2] = POINT{dst.right, dst.bottom};
    dst.quad[3] = POINT{dst.left, dst.bottom};
}

// det 偶尔把一行切成两半：同一视觉行、水平只差一点点
bool SameVisualLine(const Line& a, const Line& b) {
    if (VCover(a, b) < 0.65f) return false;
    float ha = (float)LineH(a), hb = (float)LineH(b);
    if (std::fabs(ha - hb) > 0.5f * std::max(ha, hb)) return false;
    int sep = HSep(a, b);
    float h = (ha + hb) * 0.5f;
    if ((float)sep < -h * 0.8f) return false;   // 重叠太多，不是同一行的碎片
    return (float)sep <= std::max(2.f, h * 0.9f);
}

// 行尾是可续接的标点：这句话还得往下读
bool EndsOpen(const std::wstring& t) {
    size_t n = t.size();
    while (n > 0 && (t[n - 1] == L' ' || t[n - 1] == L'\t')) n--;
    if (n == 0) return true;
    wchar_t c = t[n - 1];
    static const std::wstring kOpen = L"，,、；;：:—–-…/（(【[《“‘\"'+＋=&";
    if (kOpen.find(c) != std::wstring::npos) return true;
    // 英文：小写字母或数字结尾 → 句子没完
    if ((IsAsciiLetter(c) && !IsUpperAscii(c)) || IsDigit(c)) return true;
    return false;
}

bool StartsWithBullet(const std::wstring& t) {
    size_t i = 0;
    while (i < t.size() && (t[i] == L' ' || t[i] == L'\t')) i++;
    if (i >= t.size()) return false;
    wchar_t c = t[i];
    static const std::wstring kBullets = L"•·●○▪■□◆◇►▸→※★☆-–—*";
    if (kBullets.find(c) != std::wstring::npos) return true;
    if (c >= 0x2460 && c <= 0x24FF) return true;  // ①…⑳
    size_t k = i;
    if (c == L'(' || c == L'（') k++;
    size_t d0 = k;
    while (k < t.size() && IsDigit(t[k])) k++;
    if (k > d0 && k < t.size()) {
        wchar_t d = t[k];
        if (d == L'.' || d == L')' || d == L'）' || d == L'、' || d == L'．') return true;
    }
    return false;
}

// 行尾是硬句末（句号/问号/叹号等）：紧接着的大间距才算段落分隔
bool EndsHard(const std::wstring& t) {
    size_t n = t.size();
    while (n > 0 && (t[n - 1] == L' ' || t[n - 1] == L'\t')) n--;
    if (n == 0) return false;
    wchar_t c = t[n - 1];
    static const std::wstring kHard = L"。．.！!？?…；;:：";
    return kHard.find(c) != std::wstring::npos;
}

// 孤立短标签（菜单项、按钮文字、列表条目）：几乎没有标点、词很少、明显短于整块最宽行
bool IsIsolatedLabel(const std::wstring& t, int width, float refW, float h) {
    if (refW < 1.f) return false;
    if ((float)width > refW * 0.45f + h * 1.5f) return false;   // 够宽 → 正常的正文行
    int words = 0, punct = 0;
    bool inWord = false;
    for (wchar_t c : t) {
        bool space = (c == L' ' || c == L'\t');
        if (space) {
            inWord = false;
        } else if (!inWord) {
            words++;
            inWord = true;
        }
        if (IsCjkCode(c)) {
            words++;  // 中文按字计
            inWord = true;
        }
        static const std::wstring kP = L"，,。.！!？?；;：:、…\"'“”‘’（）()《》";
        if (kP.find(c) != std::wstring::npos) punct++;
    }
    if (punct > 0) return false;
    return words <= 5;
}

struct Item {
    Line ln;
    std::vector<int> src;  // 对应的原始行下标（碎片合并后可能多个）
};

// 判断 next 是否是 prev 所在段落的续行
bool SameParagraph(const Line& prev, const Line& next, const Group& g, float refW) {
    float hp = (float)LineH(prev), hn = (float)LineH(next);
    float h = (hp + hn) * 0.5f;
    int vgap = next.top - prev.bottom;
    // 上一行以句号结尾时，稍大的行距就按段落分隔处理
    float gapLimit = EndsHard(prev.text) ? 0.68f : 0.85f;
    if ((float)vgap > h * gapLimit) return false;
    if ((float)vgap < -h * 0.35f) return false;  // 垂直重叠过多 = 并排
    if (std::fabs(hp - hn) > 0.55f * std::max(hp, hn)) return false;  // 字号跳变 = 换层级

    float gl = (float)g.left;
    if ((float)next.left < gl - h * 2.6f) return false;  // 回到更左侧：新列/新段
    if ((float)next.left > gl + h * 2.2f) return false;  // 缩进 = 新段的首行

    // 短标签两边都断开，避免把“菜单/列表”并成一段
    if (IsIsolatedLabel(prev.text, prev.width(), refW, h)) return false;
    if (IsIsolatedLabel(next.text, next.width(), refW, h)) return false;

    // 上一行没写满 → 视觉上就是段落末行
    bool full = (float)prev.right >= (float)g.right - h * 1.6f;
    if (!full && !EndsOpen(prev.text)) return false;

    if (StartsWithBullet(next.text)) return false;
    // 下一行比上一行宽很多：多半是新段落顶格
    if ((float)next.width() > (float)prev.width() * 1.45f + h * 3.f) return false;
    return true;
}

}  // namespace

std::wstring JoinRuns(const std::wstring& a, const std::wstring& b) {
    if (a.empty()) return b;
    if (b.empty()) return a;
    const wchar_t last = a.back(), first = b.front();
    // 行尾连字符 + 下一行小写开头 = 单词被切开，直接拼
    if ((last == L'-' || last == 0x2010 || last == 0x2011) && IsAsciiLetter(first) && !IsUpperAscii(first)) {
        return a.substr(0, a.size() - 1) + b;
    }
    if (IsCjkCode(last) || IsCjkCode(first)) return a + b;  // 中文不加空格
    if (last == L' ' || last == L'\t' || first == L' ' || first == L'\t') return a + b;
    static const std::wstring kTight = L"，,。.！!？?；;：:、…）)】]》”’";
    if (kTight.find(first) != std::wstring::npos) return a + b;  // 标点不前置空格
    if (kTight.find(last) != std::wstring::npos) return a + L" " + b;
    return a + L" " + b;
}

std::wstring JoinGroups(const std::vector<Group>& groups) {
    std::wstring s;
    for (size_t i = 0; i < groups.size(); i++) {
        if (groups[i].text.empty()) continue;
        if (!s.empty()) s += L"\n";
        s += groups[i].text;
    }
    return s;
}

std::vector<Group> Engine::GroupLines(const std::vector<Line>& input) {
    // ---- 1) 合并同一视觉行被切开的多段 ----
    std::vector<Item> it;
    it.reserve(input.size());
    for (size_t i = 0; i < input.size(); i++) {
        if (input[i].text.empty()) continue;
        Item x;
        x.ln = input[i];
        x.src.push_back((int)i);
        it.push_back(std::move(x));
    }
    for (bool again = true; again;) {
        again = false;
        for (size_t i = 0; i < it.size() && !again; i++) {
            for (size_t j = i + 1; j < it.size(); j++) {
                if (!SameVisualLine(it[i].ln, it[j].ln)) continue;
                Item& a = it[i];
                Item& b = it[j];
                if (b.ln.left < a.ln.left) {
                    a.ln.text = JoinRuns(b.ln.text, a.ln.text);
                    a.src.insert(a.src.begin(), b.src.begin(), b.src.end());
                } else {
                    a.ln.text = JoinRuns(a.ln.text, b.ln.text);
                    a.src.insert(a.src.end(), b.src.begin(), b.src.end());
                }
                UnionLine(a.ln, b.ln);
                a.ln.score = std::min(a.ln.score, b.ln.score);
                it.erase(it.begin() + (ptrdiff_t)j);
                again = true;
                break;
            }
        }
    }

    // ---- 2) 每行找“最近的上一行”，顺着连成段落 ----
    // 不用“行带 + 从左到右”的阅读顺序：多列/侧栏布局里右栏的行会插到左栏折行的中间，
    // 把同一段落的折行片段拆散。这里只在“横向确实压在上一行范围内”的行之间连边。
    std::vector<size_t> byTop(it.size());
    for (size_t i = 0; i < byTop.size(); i++) byTop[i] = i;
    std::sort(byTop.begin(), byTop.end(), [&](size_t a, size_t b) {
        if (it[a].ln.top != it[b].ln.top) return it[a].ln.top < it[b].ln.top;
        return it[a].ln.left < it[b].ln.left;
    });

    // 参考行宽：整块最宽的一行，用来判断“这一行是不是明显短于正文”（菜单项/列表条目）
    float refW = 1.f;
    for (const Item& x : it) refW = std::max<float>(refW, (float)x.ln.width());

    std::vector<Group> out;
    std::vector<int> gid(it.size(), -1);   // 每个 item 所属的段号
    for (size_t oi = 0; oi < byTop.size(); oi++) {
        size_t i = byTop[oi];
        const Line& cur = it[i].ln;
        // 候选上一行：在它上方、横向有足够重叠、左边距接近，取最靠下的那个
        int best = -1;
        int bestBottom = INT_MIN;
        for (size_t oj = 0; oj < oi; oj++) {
            size_t j = byTop[oj];
            const Line& p = it[j].ln;
            float h = (float)(LineH(p) + LineH(cur)) * 0.5f;
            if ((float)cur.top < (float)p.bottom - h * 0.4f) continue;   // 不是“在下面”
            if ((float)cur.top > (float)p.bottom + h * 1.3f) continue;   // 隔得太远
            int ov = std::min(p.right, cur.right) - std::max(p.left, cur.left);
            float ratio = (float)ov / (float)std::max(1, std::min(p.width(), cur.width()));
            if (ratio < 0.55f) continue;                                 // 横向没压住：多半是另一栏
            if (std::abs(cur.left - p.left) > (int)(h * 3.2f)) continue;  // 左边距差太多
            if (p.bottom > bestBottom) {
                bestBottom = p.bottom;
                best = (int)j;
            }
        }
        if (best >= 0 && gid[(size_t)best] >= 0 &&
            SameParagraph(it[(size_t)best].ln, cur, out[(size_t)gid[(size_t)best]], refW)) {
            Group& g = out[(size_t)gid[(size_t)best]];
            g.text = JoinRuns(g.text, cur.text);
            g.lines.insert(g.lines.end(), it[i].src.begin(), it[i].src.end());
            g.left = std::min(g.left, cur.left);
            g.top = std::min(g.top, cur.top);
            g.right = std::max(g.right, cur.right);
            g.bottom = std::max(g.bottom, cur.bottom);
            gid[i] = gid[(size_t)best];
            continue;
        }
        Group g;
        g.text = cur.text;
        g.lines = it[i].src;
        g.left = cur.left;
        g.top = cur.top;
        g.right = cur.right;
        g.bottom = cur.bottom;
        gid[i] = (int)out.size();
        out.push_back(std::move(g));
    }

    // 输出按阅读顺序（自上而下、自左而右），段内成员保持行序
    std::sort(out.begin(), out.end(), [](const Group& a, const Group& b) {
        if (a.top != b.top) return a.top < b.top;
        return a.left < b.left;
    });
    Trace(L"ocr: 分组 %zu 行 -> %zu 段", input.size(), out.size());
    return out;
}

}  // namespace ocr
}  // namespace sc

// ================= Felix C 接口:加载/识别/释放 =================
extern "C" {

static std::mutex g_felix_ocr_mu;
static std::unique_ptr<sc::ocr::Engine> g_felix_engine;

static std::string FelixWideToUtf8(const std::wstring& w) {
    if (w.empty()) return {};
    int n = WideCharToMultiByte(CP_UTF8, 0, w.c_str(), (int)w.size(), nullptr, 0, nullptr, nullptr);
    if (n <= 0) return {};
    std::string s((size_t)n, '\0');
    WideCharToMultiByte(CP_UTF8, 0, w.c_str(), (int)w.size(), &s[0], n, nullptr, nullptr);
    return s;
}

static std::string FelixJsonEscape(const std::string& in) {
    std::string out;
    out.reserve(in.size() + 8);
    for (unsigned char c : in) {
        switch (c) {
            case '"': out += "\\\""; break;
            case '\\': out += "\\\\"; break;
            case '\n': out += "\\n"; break;
            case '\r': out += "\\r"; break;
            case '\t': out += "\\t"; break;
            default:
                if (c < 0x20) {
                    char buf[8];
                    snprintf(buf, sizeof(buf), "\\u%04x", (unsigned)c);
                    out += buf;
                } else {
                    out.push_back((char)c);
                }
        }
    }
    return out;
}

static void FelixSetErr(char* errBuf, int errCap, const std::string& msg) {
    if (!errBuf || errCap <= 0) return;
    size_t n = msg.size();
    if (n >= (size_t)errCap) n = (size_t)errCap - 1;
    memcpy(errBuf, msg.data(), n);
    errBuf[n] = 0;
}

// 加载(或复用)模型:dir 下需有 onnxruntime.dll / det.onnx / rec.onnx / dictionary.json
int felix_ocr_load(const unsigned short* dirPtr, char* errBuf, int errCap) {
    std::lock_guard<std::mutex> lk(g_felix_ocr_mu);
    std::wstring dir = dirPtr ? std::wstring(reinterpret_cast<const wchar_t*>(dirPtr)) : std::wstring();
    if (dir.empty()) {
        FelixSetErr(errBuf, errCap, "OCR 模型目录为空");
        return -1;
    }
    if (g_felix_engine && g_felix_engine->ready() && g_felix_engine->dir() == dir) return 0;
    auto eng = std::make_unique<sc::ocr::Engine>();
    if (!eng->Load(dir)) {
        FelixSetErr(errBuf, errCap, FelixWideToUtf8(eng->error()));
        return -1;
    }
    g_felix_engine = std::move(eng);
    return 0;
}

// 识别 ARGB32(内存字节序 B,G,R,A;stride 为字节数)图片,返回 malloc 的 JSON 字符串。
int felix_ocr_recognize(const uint32_t* px, int w, int h, int strideBytes, char** outJson) {
    if (outJson) *outJson = nullptr;
    std::lock_guard<std::mutex> lk(g_felix_ocr_mu);
    if (!g_felix_engine || !g_felix_engine->ready()) return -2;
    if (!px || w <= 0 || h <= 0 || strideBytes <= 0) return -3;
    std::vector<sc::ocr::Line> lines;
    if (!g_felix_engine->Recognize(px, w, h, strideBytes, lines)) return -4;
    std::string json;
    json.reserve(256 + lines.size() * 128);
    json += "{\"width\":" + std::to_string(w) + ",\"height\":" + std::to_string(h) + ",\"lines\":[";
    for (size_t i = 0; i < lines.size(); i++) {
        const auto& ln = lines[i];
        if (i) json += ",";
        json += "{\"text\":\"" + FelixJsonEscape(FelixWideToUtf8(ln.text)) + "\"";
        char num[64];
        snprintf(num, sizeof(num), ",\"score\":%.4f", ln.score);
        json += num;
        snprintf(num, sizeof(num), ",\"box\":{\"left\":%d,\"top\":%d,\"right\":%d,\"bottom\":%d}", ln.left, ln.top,
                 ln.right, ln.bottom);
        json += num;
        json += ",\"quad\":[";
        for (int k = 0; k < 4; k++) {
            if (k) json += ",";
            json += "[" + std::to_string((long long)ln.quad[k].x) + "," + std::to_string((long long)ln.quad[k].y) + "]";
        }
        json += "]}";
    }
    json += "]}";
    char* out = (char*)malloc(json.size() + 1);
    if (!out) return -5;
    memcpy(out, json.data(), json.size());
    out[json.size()] = 0;
    if (outJson) *outJson = out;
    return 0;
}

void felix_ocr_free(char* p) {
    if (p) free(p);
}

void felix_ocr_unload() {
    std::lock_guard<std::mutex> lk(g_felix_ocr_mu);
    if (g_felix_engine) {
        g_felix_engine->Unload();
        g_felix_engine.reset();
    }
}

}  // extern "C"
