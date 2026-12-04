/**
 * 轮末压缩「未压缩历史」拼装的自检脚本(项目没有前端测试框架,这里用 node 直接跑断言)。
 *
 *   cd frontend && npm run test:gap
 *
 * 跑法:用 esbuild 把 src/utils/roundDigest.ts 打成临时 ESM 文件后 import,
 * 断言打的是产品代码本身。
 *
 * 固定的行为不变式(2026-12 修掉的静默丢内容 bug):
 *   覆盖条数前移 = 后端按条数丢掉前面的历史原文。所以「上一份摘要之后、本轮之前」
 *   那段未压缩历史必须先一并喂进摘要;拼不下就整轮不压缩,绝不截断后照旧前移。
 */
import { build } from 'esbuild';
import { mkdtemp, rm } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const here = path.dirname(fileURLToPath(import.meta.url));
const root = path.resolve(here, '..');
const outDir = await mkdtemp(path.join(tmpdir(), 'felix-gap-'));
const outFile = path.join(outDir, 'roundDigest.mjs');

const results = [];
const ok = (name, cond, detail = '') => {
  results.push({ name, pass: !!cond, detail });
  console.log(`${cond ? 'PASS' : 'FAIL'}  ${name}${cond ? '' : '  ← ' + detail}`);
};

try {
  await build({
    entryPoints: [path.join(root, 'src/utils/roundDigest.ts')],
    bundle: true,
    format: 'esm',
    outfile: outFile,
    logLevel: 'silent',
  });
  const { buildGapDigest, ROUND_GAP_MAX } = await import('file://' + outFile.replace(/\\/g, '/'));

  /* ---------- 用例 1:没有缺口 → 空串(调用方提交给后端的就是原 digest) ---------- */
  {
    const out = buildGapDigest([]);
    ok('无未压缩历史时返回空串', out === '', `实际=${JSON.stringify(out)}`);
  }

  /* ---------- 用例 2:缺口内容原样进摘要输入,用户与助手都带角色 ---------- */
  {
    const out = buildGapDigest([
      { role: 'user', content: '上一轮的需求原文' },
      { role: 'assistant', content: '上一轮的结论' },
    ]);
    ok(
      '缺口内容进入摘要输入',
      typeof out === 'string' && out.includes('上一轮的需求原文') && out.includes('上一轮的结论'),
      `实际=${JSON.stringify(out)}`
    );
    ok(
      '标注了未压缩历史且区分了角色',
      typeof out === 'string' && out.includes('未压缩历史') && out.includes('[用户]') && out.includes('[助手]'),
      `实际=${JSON.stringify(out)}`
    );
  }

  /* ---------- 用例 3:缺口过长 → null(整轮不压缩,不截断) ---------- */
  {
    const long = '长'.repeat(ROUND_GAP_MAX); // 加上标注后必然超预算
    const out = buildGapDigest([{ role: 'assistant', content: long }]);
    ok('缺口超出上限时返回 null(整轮放弃压缩)', out === null, `实际类型=${typeof out} 长度=${out?.length}`);
  }

  /* ---------- 用例 4:刚好在预算内仍然拼得下 ---------- */
  {
    const fit = '短'.repeat(1000);
    const out = buildGapDigest([{ role: 'assistant', content: fit }]);
    ok('预算内的缺口正常返回', typeof out === 'string' && out.includes(fit), `实际类型=${typeof out}`);
  }
} finally {
  await rm(outDir, { recursive: true, force: true });
}

const failed = results.filter((r) => !r.pass);
console.log(`\n${results.length - failed.length}/${results.length} 通过`);
process.exit(failed.length ? 1 : 0);
