package main

import (
	"log"
	"runtime/debug"
)

/* ================= goroutine panic 隔离 =================
 * Go 里任意 goroutine 的 panic 若未被 recover,会直接终止整个进程。
 * 桌面端表现就是「应用突然闪退」,且用户没有任何可读的错误。
 * 常驻 goroutine(MCP 保活、后台任务等待、命令超时看门狗)尤其危险:
 * 它们活得很久、出错时机随机,一旦 panic 就等于整个聊天窗口消失。
 * 这里提供统一兜底:记日志(带堆栈)后让该 goroutine 安静结束,不影响主流程。
 */

// recoverPanic 兜住当前 goroutine 的 panic(用法:goroutine 首行 defer recoverPanic("作用域"))。
func recoverPanic(scope string) {
	if r := recover(); r != nil {
		log.Printf("[panic] %s: %v\n%s", scope, r, debug.Stack())
	}
}

// safeGo 启动带 panic 兜底的 goroutine。scope 用于日志定位出错来源。
func safeGo(scope string, fn func()) {
	go func() {
		defer recoverPanic(scope)
		fn()
	}()
}
