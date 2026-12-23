//go:build windows

package main

/*
#cgo CXXFLAGS: -std=c++17 -O2 -I${SRCDIR}/ocr_engine
// note:显式写 -lstdc++ 会先绑定 libstdc++.dll.a 的导入库,-static-libstdc++ 只对 g++ 驱动隐式添加的那次生效,
// 结果 exe 仍依赖 libstdc++-6.dll;改用 -static 把 libstdc++/libgcc/libwinpthread 全静态,产物只依赖系统 DLL。
#cgo LDFLAGS: -static
#include <stdlib.h>

int felix_ocr_load(const unsigned short* dirPtr, char* errBuf, int errCap);
int felix_ocr_recognize(const unsigned int* px, int w, int h, int strideBytes, char** outJson);
void felix_ocr_free(char* p);
void felix_ocr_unload();
*/
import "C"

import (
	"fmt"
	"syscall"
	"unsafe"
)

/* ================= OCR 原生引擎桥(cgo → ONNX Runtime C API) =================
 *
 * C++ 推理实现(ocr_engine.cpp)参考 PP-OCRv6 Tiny 的 det+rec+CTC 方案:
 * 运行时由 C++ 侧 LoadLibrary 动态加载 %AppData%\Felix\ocr\onnxruntime.dll,
 * 不把推理引擎/模型编进 exe;未下载模型时本桥不会被调用。
 */

func ocrEngineLoad(dir string) error {
	p, err := syscall.UTF16PtrFromString(dir)
	if err != nil {
		return err
	}
	var errBuf [1024]C.char
	rc := C.felix_ocr_load((*C.ushort)(unsafe.Pointer(p)), &errBuf[0], C.int(len(errBuf)))
	if rc != 0 {
		return fmt.Errorf("%s", C.GoString(&errBuf[0]))
	}
	return nil
}

func ocrEngineUnload() {
	C.felix_ocr_unload()
}

// ocrEngineRecognize 识别 ARGB32 图像(pix 每像素内存字节序 B,G,R,A),返回引擎 JSON。
func ocrEngineRecognize(pix []uint32, w, h int) (string, error) {
	if len(pix) < w*h || w <= 0 || h <= 0 {
		return "", fmt.Errorf("图像缓冲区无效")
	}
	var out *C.char
	rc := C.felix_ocr_recognize((*C.uint)(unsafe.Pointer(&pix[0])), C.int(w), C.int(h), C.int(w*4), &out)
	if rc != 0 {
		switch int(rc) {
		case -2:
			return "", fmt.Errorf("OCR 引擎尚未加载")
		case -3:
			return "", fmt.Errorf("图像参数无效")
		case -4:
			return "", fmt.Errorf("OCR 识别失败(模型推理返回错误)")
		case -5:
			return "", fmt.Errorf("OCR 结果内存不足")
		default:
			return "", fmt.Errorf("OCR 识别失败(错误码 %d)", int(rc))
		}
	}
	if out == nil {
		return "", fmt.Errorf("OCR 未返回结果")
	}
	defer C.felix_ocr_free(out)
	return C.GoString(out), nil
}
