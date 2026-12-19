// Package acp 实现 Agent Client Protocol v1 的 agent 侧协议层。
//
// 本包只负责「按行分隔的 JSON-RPC 收发 + 方法分发 + 会话管理」,不含任何对话、
// 工作区、工具逻辑:一轮对话怎么做由 Agent 接口注入(宿主侧实现见根包
// acp_bridge.go),因此本包可脱离 Wails 与 Felix 独立编译与测试。
//
// 分帧方式:每条 JSON-RPC 消息一行(以 \n 结尾)。这是 ACP 的标准 stdio 传输
// 形态,调试时肉眼可读,也便于用假客户端手工喂帧。
package acp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
)

// ProtocolVersion 本实现支持的 ACP 主版本(initialize 协商用)。
const ProtocolVersion = 1

// maxFrameBytes 单条 JSON-RPC 消息上限(工具结果/正文整段回传时会很长)。
const maxFrameBytes = 32 << 20

// JSON-RPC 错误码(只列本包会产生或需要识别的几个)。
const (
	CodeParseError     = -32700
	CodeInvalidRequest = -32600
	CodeMethodNotFound = -32601
	CodeInvalidParams  = -32602
	CodeInternalError  = -32603
)

// ErrCancelled 客户端取消了本轮(cancel 通知,或 request_permission 回 cancelled)。
var ErrCancelled = errors.New("acp: 客户端取消了本轮处理")

// RPCError 一个 JSON-RPC 错误对象。
type RPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *RPCError) Error() string { return fmt.Sprintf("acp 错误 %d: %s", e.Code, e.Message) }

// IsMethodNotFound 判断错误是否为「对端不支持该请求」。
// ACP 的能力探测就靠这个:agent 发 request_permission,客户端回 -32601 即表示
// 它不实现该方法,调用方据此降级(而不是当成失败)。
func IsMethodNotFound(err error) bool {
	var re *RPCError
	return errors.As(err, &re) && re.Code == CodeMethodNotFound
}

// frame 一条 JSON-RPC 消息(请求/响应/通知共用)。
type frame struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *RPCError       `json:"error,omitempty"`
}

// conn 双向 JSON-RPC 连接:读循环分发进来的请求/通知,
// 同时支持本端主动发请求并等待响应(agent → client 的 request_permission)。
type conn struct {
	r io.Reader
	w io.Writer

	wmu sync.Mutex // 写串行化(多 goroutine 同时回包/推通知)

	idmu   sync.Mutex
	nextID uint64

	pmu     sync.Mutex
	pending map[string]chan frame // 本端发出、尚未收到响应的请求 id → 响应通道

	// handler 处理对端发来的请求(在独立 goroutine 里跑,可长时间阻塞),
	// 返回结果或错误;rpcErr 非 nil 时回错误响应。
	handler func(ctx context.Context, method string, params json.RawMessage) (any, *RPCError)
	// notify 处理对端发来的通知(无 id,不回包)。只在连接开始 serve 之前赋值。
	notify func(method string, params json.RawMessage)
	// notifyOff 置位后不再派发对端通知(回包失败说明对端已断开)。
	// 用 atomic 标志而不是把 notify 字段置 nil:置 nil 会与读循环里的读构成
	// 无同步的跨 goroutine 读写(数据竞争)。
	notifyOff atomic.Bool

	// wg 在跑的对端请求数:读循环结束后要等它们收尾,否则对端刚发出请求就关闭
	// stdin 时,回包会被进程退出吞掉(实测 initialize 就这样丢过响应)。
	wg sync.WaitGroup
}

func newConn(r io.Reader, w io.Writer) *conn {
	return &conn{
		r:       r,
		w:       w,
		pending: map[string]chan frame{},
	}
}

// serve 读循环:直到对端关闭(EOF)或读取出错。
// cancel 在该连接不再有输入时被调用(取消在跑的请求),随后短暂等待它们收尾。
func (c *conn) serve(ctx context.Context, cancel context.CancelFunc) error {
	br := bufio.NewReaderSize(c.r, 1<<16)
	var readErr error
	for {
		line, err := br.ReadBytes('\n')
		if trimmed := bytes.TrimSpace(line); len(trimmed) > 0 {
			if len(trimmed) > maxFrameBytes {
				readErr = fmt.Errorf("acp: 单条消息超过 %d 字节上限", maxFrameBytes)
				break
			}
			c.dispatch(ctx, trimmed)
		}
		if err != nil {
			if !errors.Is(err, io.EOF) {
				readErr = err
			}
			break
		}
	}
	// 对端已关闭输入:取消仍在跑的请求,并等它们把回包写完再退出
	cancel()
	done := make(chan struct{})
	go func() {
		c.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
	}
	return readErr
}

// dispatch 解析一行并路由:请求 → handler,通知 → notify,响应 → 唤醒等待方。
func (c *conn) dispatch(ctx context.Context, line []byte) {
	var f frame
	if err := json.Unmarshal(line, &f); err != nil {
		_ = c.writeFrame(frame{Error: &RPCError{Code: CodeParseError, Message: "无法解析的 JSON-RPC 消息"}})
		return
	}
	switch {
	case f.Method != "" && len(f.ID) > 0 && string(f.ID) != "null":
		// 对端请求:独立 goroutine 处理(prompt 这类请求会阻塞整个回合)
		c.wg.Add(1)
		go func() {
			defer c.wg.Done()
			var result any
			var rpcErr *RPCError
			if c.handler == nil {
				rpcErr = &RPCError{Code: CodeMethodNotFound, Message: "未实现方法 " + f.Method}
			} else {
				result, rpcErr = c.handler(ctx, f.Method, f.Params)
			}
			if err := c.reply(f.ID, result, rpcErr); err != nil {
				// 回包失败通常意味着对端已断开,读循环随后也会退出:
				// 关掉通知入口(只置原子标志,不写 notify 字段)
				c.notifyOff.Store(true)
			}
		}()
	case f.Method != "":
		if fn := c.notify; fn != nil && !c.notifyOff.Load() {
			go fn(f.Method, f.Params)
		}
	case len(f.ID) > 0:
		c.pmu.Lock()
		ch := c.pending[string(f.ID)]
		c.pmu.Unlock()
		if ch != nil {
			select {
			case ch <- f:
			default:
			}
		}
	}
}

// reply 回一个响应(result 与 rpcErr 二选一)。
func (c *conn) reply(id json.RawMessage, result any, rpcErr *RPCError) error {
	f := frame{ID: id}
	if rpcErr != nil {
		f.Error = rpcErr
		return c.writeFrame(f)
	}
	if result != nil {
		raw, err := json.Marshal(result)
		if err != nil {
			f.Error = &RPCError{Code: CodeInternalError, Message: err.Error()}
			return c.writeFrame(f)
		}
		f.Result = raw
	} else {
		f.Result = json.RawMessage("null")
	}
	return c.writeFrame(f)
}

// call 主动发起一次请求并等待响应
// (对端不实现该方法时返回 *RPCError,IsMethodNotFound 为真)。
func (c *conn) call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	c.idmu.Lock()
	c.nextID++
	id := c.nextID
	c.idmu.Unlock()
	key := strconv.FormatUint(id, 10)

	ch := make(chan frame, 1)
	c.pmu.Lock()
	c.pending[key] = ch
	c.pmu.Unlock()
	defer func() {
		c.pmu.Lock()
		delete(c.pending, key)
		c.pmu.Unlock()
	}()

	raw, err := json.Marshal(params)
	if err != nil {
		return nil, err
	}
	if err := c.writeFrame(frame{ID: json.RawMessage(key), Method: method, Params: raw}); err != nil {
		return nil, err
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case f := <-ch:
		if f.Error != nil {
			return nil, f.Error
		}
		return f.Result, nil
	}
}

// notifyPeer 发一条通知(无 id,不等待响应)。
func (c *conn) notifyPeer(method string, params any) error {
	raw, err := json.Marshal(params)
	if err != nil {
		return err
	}
	return c.writeFrame(frame{Method: method, Params: raw})
}

// writeFrame 序列化并写出一行(带尾 \n),写失败立即返回错误。
func (c *conn) writeFrame(f frame) error {
	f.JSONRPC = "2.0"
	data, err := json.Marshal(f)
	if err != nil {
		return err
	}
	c.wmu.Lock()
	defer c.wmu.Unlock()
	_, err = c.w.Write(append(data, '\n'))
	return err
}
