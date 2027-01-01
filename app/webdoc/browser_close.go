package webdoc

/* 本文件 = 无头浏览器的收尾流程。
 *
 * 浏览器实例只有一种可靠的清理顺序:
 *   1. 通过 CDP browser target 发 Browser.close,让浏览器自己退出(最干净,
 *      会正常回收渲染进程与临时文件);
 *   2. 等进程真正退出(Wait 有结果),超时才 taskkill /T /F 强杀整棵树;
 *   3. 强杀后再确认一次,最后才删 user-data 配置目录。
 *
 * 旧实现直接 taskkill 就走、既不确认退出也不重试删目录,于是留下大量
 * 「进程还在 + 配置目录删不掉」的残留。
 */

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/exec"
	"time"
)

const (
	// gracefulCloseTimeout 发 Browser.close 后等浏览器自行退出的时间。
	gracefulCloseTimeout = 1500 * time.Millisecond
	// gracefulExitTimeout 等进程真正退出(Wait 返回)的时间。
	gracefulExitTimeout = 2000 * time.Millisecond
	// forceExitTimeout 强杀之后确认进程消失的时间。
	forceExitTimeout = 3000 * time.Millisecond
	// profileRemoveRetries 配置目录删除重试次数(进程刚退出时文件可能仍被占用)。
	profileRemoveRetries = 4
	// profileRemoveDelay 每次删除重试的间隔。
	profileRemoveDelay = 150 * time.Millisecond
)

// browserExit 跟踪浏览器进程退出。
// os/exec 的 Wait 只能调用一次且不可与其它操作并发,所以交给单个 goroutine,
// 其余调用方只等待 done 通道。
type browserExit struct {
	done chan struct{}
}

// newBrowserExit 启动后台 goroutine 收尸并返回退出信号。
func newBrowserExit(cmd *exec.Cmd) *browserExit {
	e := &browserExit{done: make(chan struct{})}
	go func() {
		_ = cmd.Wait()
		close(e.done)
	}()
	return e
}

// wait 在 timeout 内等待进程退出,返回是否已退出(<=0 表示无限等)。
func (e *browserExit) wait(timeout time.Duration) bool {
	if e == nil {
		return true
	}
	if timeout <= 0 {
		<-e.done
		return true
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-e.done:
		return true
	case <-timer.C:
		return false
	}
}

// stopBrowser 按「优雅关闭 → 强杀兜底 → 确认退出」的顺序结束浏览器。
func stopBrowser(cmd *exec.Cmd, exit *browserExit, port int) {
	if port > 0 {
		ctx, cancel := context.WithTimeout(context.Background(), gracefulCloseTimeout)
		_ = closeBrowserGracefully(ctx, port)
		cancel()
		if exit.wait(gracefulExitTimeout) {
			return
		}
	}
	killBrowserCmd(cmd)
	exit.wait(forceExitTimeout)
}

// closeBrowserGracefully 让浏览器通过 CDP 自己退出(Browser.close 发到 browser target)。
func closeBrowserGracefully(ctx context.Context, port int) error {
	wsURL, err := browserTargetURL(ctx, port)
	if err != nil {
		return err
	}
	conn, err := dialCDP(ctx, wsURL)
	if err != nil {
		return err
	}
	defer conn.Close()
	_, err = conn.call(ctx, "Browser.close", nil)
	return err
}

// browserTargetURL 取 browser target 的调试通道地址(/json/version)。
func browserTargetURL(ctx context.Context, port int) (string, error) {
	url := fmt.Sprintf("http://127.0.0.1:%d/json/version", port)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	client := &http.Client{Timeout: 3 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("读取浏览器调试地址失败: %w", err)
	}
	defer resp.Body.Close()
	var info struct {
		WebSocketDebuggerURL string `json:"webSocketDebuggerUrl"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&info); err != nil {
		return "", fmt.Errorf("解析浏览器调试地址失败: %w", err)
	}
	if info.WebSocketDebuggerURL == "" {
		return "", errors.New("浏览器未返回调试通道地址")
	}
	return info.WebSocketDebuggerURL, nil
}

// removeProfileDir 删除临时配置目录,失败时重试(浏览器刚退出时文件可能仍被占用)。
func removeProfileDir(dir string) error {
	return removeDirWithRetry(dir, profileRemoveRetries, profileRemoveDelay)
}

// removeDirWithRetry 以固定间隔重试删除目录(attempts 次,每次失败后等 delay)。
func removeDirWithRetry(dir string, attempts int, delay time.Duration) error {
	var err error
	for i := 0; i < attempts; i++ {
		if err = os.RemoveAll(dir); err == nil {
			return nil
		}
		time.Sleep(delay)
	}
	return err
}

// profileRetryDelays 后台继续重试删除的间隔序列(累计约 2.4 秒)。
var profileRetryDelays = []time.Duration{
	200 * time.Millisecond, 300 * time.Millisecond, 400 * time.Millisecond,
	500 * time.Millisecond, 500 * time.Millisecond, 500 * time.Millisecond,
}

// discardProfileDir 收尾删除配置目录:先同步重试,仍失败转后台继续退避重试。
//
// 实测(cancel 场景约 1/4 概率):浏览器主进程退出(Wait 返回)之后,它残留的子进程
// 或系统索引仍会短暂持有配置目录里的文件句柄,此时 RemoveAll 报「另一个程序正在使用」;
// 同步窗口只有 600ms(4×150ms),一旦超出就再没人尝试,于是每几十次抓取就在 %TEMP%
// 留下一个删不掉的 bee-webdoc-* 目录。所以失败后交给后台在更长窗口内继续退避重试:
// 收尾立即返回(不拖慢抓取)、目录最终仍会被删掉;后台也没删掉时留给下次启动的
// SweepLeftovers 兜底。
func discardProfileDir(dir string) {
	if err := removeProfileDir(dir); err == nil {
		return
	}
	go func() {
		if err := removeDirWithRetryDelays(dir, profileRetryDelays); err != nil {
			log.Printf("无头浏览器配置目录删除失败,留给下次启动清扫: %v", err)
		}
	}()
}

// removeDirWithRetryDelays 按给定的间隔序列重试删除目录。
func removeDirWithRetryDelays(dir string, delays []time.Duration) error {
	var err error
	for _, d := range delays {
		time.Sleep(d)
		if err = os.RemoveAll(dir); err == nil {
			return nil
		}
	}
	return err
}
