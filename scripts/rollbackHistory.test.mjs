// node --test scripts/rollbackHistory.test.mjs
// 用 esbuild 把前端 TS 模块打成临时 ESM 再断言(streamModel/resumeHistory 未走 tsc 编译)。
import assert from 'node:assert/strict';
import test from 'node:test';
import { mkdtempSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import path from 'node:path';
import { pathToFileURL, fileURLToPath } from 'node:url';
import esbuild from '../app/frontend/node_modules/esbuild/lib/main.js';

const here = path.dirname(fileURLToPath(import.meta.url));
const src = (name) => path.resolve(here, '../app/frontend/src', name);
const work = mkdtempSync(path.join(tmpdir(), 'felix-rollback-test-'));
test.after(() => rmSync(work, { recursive: true, force: true }));

const entry = path.join(work, 'entry.ts');
writeFileSync(
  entry,
  `export { useMessageReplay } from ${JSON.stringify(src('composables/useMessageReplay.ts'))};\n` +
  `export { applyStreamEvent, replayEvents, emptyStreamModel, segmentsToFullText } from ${JSON.stringify(src('streamModel.ts'))};\n` +
    `export { resumeHistory, INTERRUPTED_TOOL_RESULT } from ${JSON.stringify(src('utils/resumeHistory.ts'))};\n`
);
const outfile = path.join(work, 'bundle.mjs');
await esbuild.build({ entryPoints: [entry], bundle: true, format: 'esm', platform: 'node', outfile, logLevel: 'silent' });
const { useMessageReplay, applyStreamEvent, replayEvents, emptyStreamModel, segmentsToFullText, resumeHistory, INTERRUPTED_TOOL_RESULT } =
  await import(pathToFileURL(outfile).href);

const ev = (kind, extra = {}) => ({ kind, convId: 'c', requestId: 'r', ...extra });

/** 模拟一次失败尝试(半截思考+正文+工具占位)随后被 rollback 回滚、重试成功。 */
test('rollback 只移除失败尝试的段,已完成的历史段不受影响', () => {
  let m = emptyStreamModel();
  // 第 0 轮:成功回复 + 完成的工具调用
  for (const e of [
    ev('think_begin', { segId: 'think-0-1', round: 0 }),
    ev('think_delta', { segId: 'think-0-1', delta: '先读文件', round: 0 }),
    ev('think_end', { segId: 'think-0-1', round: 0 }),
    ev('text_begin', { segId: 'text-0', round: 0 }),
    ev('text_delta', { segId: 'text-0', delta: '我先看一下仓库。', round: 0 }),
    ev('text_end', { segId: 'text-0', round: 0 }),
    ev('tool_begin', { callId: 'stream-0-0', tool: 'read', args: '{"path":"a.go"}', round: 0 }),
    ev('tool_result', { callId: 'stream-0-0', tool: 'read', result: 'package main', round: 0 }),
    // 第 1 轮:流式尝试失败前吐出了半截思考/正文/工具占位
    ev('think_begin', { segId: 'think-1-1', round: 1 }),
    ev('think_delta', { segId: 'think-1-1', delta: '半截思考', round: 1 }),
    ev('text_begin', { segId: 'text-1', round: 1 }),
    ev('text_delta', { segId: 'text-1', delta: '问题出在数据库连接……', round: 1 }),
    ev('tool_begin', { callId: 'stream-1-0', tool: 'write', round: 1 }),
    ev('rollback', { segIds: ['think-1-1', 'text-1', 'stream-1-0'], round: 1 }),
    // 同轮重试成功(段 id 带 -r1)
    ev('text_begin', { segId: 'text-1-r1', round: 1 }),
    ev('text_delta', { segId: 'text-1-r1', delta: '问题出在缓存模块。', round: 1 }),
    ev('text_end', { segId: 'text-1-r1', round: 1 }),
  ]) {
    m = applyStreamEvent(m, e);
  }
  assert.deepEqual(
    m.segments.map((s) => s.id),
    ['think-0-1', 'text-0', 'stream-0-0', 'text-1-r1']
  );
  assert.equal(segmentsToFullText(m.segments), '我先看一下仓库。\n\n---\n\n问题出在缓存模块。');
  assert.ok(!segmentsToFullText(m.segments).includes('数据库连接'));
});

test('rollback 之后的段事件与乱序重放结果一致', () => {
  const events = [
    ev('text_begin', { segId: 'text-0', round: 0, seq: 1 }),
    ev('text_delta', { segId: 'text-0', delta: '失败尝试正文', round: 0, seq: 2 }),
    ev('rollback', { segIds: ['text-0'], round: 0, seq: 3 }),
    ev('text_begin', { segId: 'text-0-r1', round: 0, seq: 4 }),
    ev('text_delta', { segId: 'text-0-r1', delta: '成功正文', round: 0, seq: 5 }),
  ];
  const replay = replayEvents([...events].reverse(), []);
  assert.deepEqual(replay.segments.map((s) => s.id), ['text-0-r1']);
  assert.equal(replay.segments[0].text, '成功正文');
});

test('rollback 不影响之前已完成的工具轮次', () => {
  let m = emptyStreamModel();
  for (const e of [
    ev('tool_begin', { callId: 'stream-0-0', tool: 'read', args: '{"path":"a.go"}', round: 0 }),
    ev('tool_result', { callId: 'stream-0-0', tool: 'read', result: 'ok', round: 0 }),
    ev('text_begin', { segId: 'text-1', round: 1 }),
    ev('text_delta', { segId: 'text-1', delta: '半截', round: 1 }),
    ev('rollback', { segIds: ['text-1'], round: 1 }),
  ]) {
    m = applyStreamEvent(m, e);
  }
  assert.deepEqual(m.segments.map((s) => s.id), ['stream-0-0']);
  assert.equal(m.segments[0].status, 'done');
});

/** 构造一条被中断的 AI 气泡:segment 数据即前端持久化形态。 */
const aiMsg = (segments) => ({ id: 'm1', role: 'ai', time: '10:00', segments });

test('继续执行:已完成工具原样带回、不重复', () => {
  const hist = resumeHistory(
    aiMsg([
      { type: 'text', id: 'text-0', text: '先读文件', open: false, round: 0 },
      { type: 'tool', id: 'stream-0-0', tool: 'read', args: '{"path":"a.go"}', status: 'done', result: 'A', round: 0 },
      { type: 'tool', id: 'stream-0-1', tool: 'read', args: '{"path":"b.go"}', status: 'error', error: '不存在', round: 0 },
      { type: 'tool', id: 'stream-0-2', tool: 'write', args: '{"path":"c"}', status: 'denied', error: '用户拒绝', round: 0 },
      // 失败轮只有半截正文、没有工具 → 不携带(半截正文不进历史)
      { type: 'text', id: 'text-1', text: '半截失败正文', open: false, round: 1 },
    ])
  );
  assert.equal(hist.length, 4);
  assert.equal(hist[0].role, 'assistant');
  assert.equal(hist[0].content, '先读文件');
  assert.equal(hist[0].toolCalls.length, 3);
  assert.deepEqual(hist[0].toolCalls.map((t) => t.id), ['stream-0-0#r0', 'stream-0-1#r0', 'stream-0-2#r0']);
  assert.deepEqual(hist.slice(1).map((t) => [t.role, t.toolCallId, t.content]), [
    ['tool', 'stream-0-0#r0', 'A'],
    ['tool', 'stream-0-1#r0', '不存在'],
    ['tool', 'stream-0-2#r0', '用户拒绝'],
  ]);
  assert.ok(!JSON.stringify(hist).includes('半截失败正文'));
});

test('继续执行:已开始的被中断工具带合成结果,未开始/虚拟工具丢弃', () => {
  const hist = resumeHistory(
    aiMsg([
      // 同轮三个工具:一个完成、一个执行中被中断(有 args)、一个仅流式占位(无 args、未开始)
      { type: 'text', id: 'text-0', text: '并行处理', open: false, round: 0 },
      { type: 'tool', id: 'stream-0-0', tool: 'read', args: '{"path":"a.go"}', status: 'done', result: 'A', round: 0 },
      { type: 'tool', id: 'stream-0-1', tool: 'pwsh', args: '{"command":"npm test"}', status: 'interrupted', round: 0 },
      { type: 'tool', id: 'stream-0-2', tool: 'write', status: 'interrupted', round: 0 },
      // 虚拟工具(压缩卡片)与验收工具不得进历史
      { type: 'tool', id: 'compact-0', tool: 'compact_context', status: 'done', result: 'x', virtual: true, round: 0 },
      { type: 'tool', id: 'loop-tool-0', tool: 'loop_verify', status: 'done', result: 'y', round: 0 },
      // 只有流式占位工具(未开始执行)的轮次 → 整轮不携带,连同该轮正文
      { type: 'text', id: 'text-1', text: '半截正文', open: false, round: 1 },
      { type: 'tool', id: 'stream-1-0', tool: 'write', status: 'interrupted', round: 1 },
    ])
  );
  assert.equal(hist.length, 3);
  assert.equal(hist[0].role, 'assistant');
  assert.equal(hist[0].content, '并行处理');
  assert.deepEqual(hist[0].toolCalls.map((t) => t.function.name), ['read', 'pwsh']);
  assert.deepEqual(hist.slice(1).map((t) => [t.toolCallId, t.content]), [
    ['stream-0-0#r0', 'A'],
    ['stream-0-1#r0', INTERRUPTED_TOOL_RESULT],
  ]);
  const joined = JSON.stringify(hist);
  assert.ok(!joined.includes('write'), '未开始/未完成的调用不该出现在历史里');
  assert.ok(!joined.includes('compact_context') && !joined.includes('loop_verify'));
  assert.ok(!joined.includes('半截正文'));
});

test('继续执行:续写多次的 round 前缀不会让调用 id 冲突', () => {
  const hist = resumeHistory(
    aiMsg([
      { type: 'tool', id: 'r0-stream-0-0', tool: 'read', args: '{}', status: 'done', result: 'old', round: 0 },
      { type: 'tool', id: 'r2-stream-0-0', tool: 'read', args: '{}', status: 'done', result: 'new', round: 2 },
    ])
  );
  const ids = [hist[0].toolCalls[0].id, hist[2].toolCalls[0].id];
  assert.equal(new Set(ids).size, 2);
});

test('重发按目标会话截断,继续保留气泡,三条路径都重发附件', () => {
  const user = { role: 'user', id: 'u', text: '问题', images: [{ name: '图', path: 'p' }],
    files: [{ name: '目录', path: 'd', isDir: true }] };
  const messages = [user, { role: 'assistant', id: 'a', text: '半截回复' }];
  const events = [];
  const replay = useMessageReplay({
    stopConvStream: (id) => events.push(['stop', id]),
    findConversation: (id) => id === 'c' ? { messages } : undefined,
    toHistory: (items) => items.map((m) => m.text),
    truncate: (...args) => events.push(['truncate', ...args]),
    toastMsg: () => events.push(['toast']),
    sendPrompt: (...args) => events.push(['send', ...args]),
  });
  const options = { history: ['问题'], appendUser: false, isFirst: false,
    images: [{ path: 'p', name: '图', dataUri: '', error: '' }], files: user.files };
  for (const [mode, target] of [['regenerate', 'a'], ['reanswer', 'u']]) {
    replay[mode]('c', target);
    assert.deepEqual(events.splice(0), [['stop', 'c'], ['truncate', 'c', 1], ['send', 'c', '问题', options]]);
  }
  replay.continueReply('c', 'a');
  assert.deepEqual(events.splice(0), [['stop', 'c'], ['toast'],
    ['send', 'c', '', { ...options, resumeMsgId: 'a', loopOriginal: '问题' }]]);
  messages.push({ role: 'user', id: 'next', text: '下一轮' });
  replay.continueReply('c', 'a');
  assert.deepEqual(events, [['stop', 'c'], ['toast']]);
});
