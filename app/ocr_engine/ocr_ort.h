// 包一层再引入 onnxruntime：ORT 头会重定义 sal.h 里的 SAL 宏（_Check_return_ 等），
// GCC 会对每个重定义报警。这里把头标成 system header，让这些不可控的上游警告静默。
#pragma GCC system_header
#include "onnxruntime_c_api.h"
