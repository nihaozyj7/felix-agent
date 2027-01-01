// 直接读取 TS 接口和实际运行时默认值,不另写 TS 解析器。
import { createRequire } from 'node:module';
import { readFileSync } from 'node:fs';
import { fileURLToPath } from 'node:url';
const root = new URL('../app/frontend/', import.meta.url);
const require = createRequire(new URL('package.json', root));
const ts = require('typescript');
const source = ts.createSourceFile('types.ts', readFileSync(new URL('src/types.ts', root), 'utf8'), ts.ScriptTarget.Latest);
const settings = source.statements.find((s) => ts.isInterfaceDeclaration(s) && s.name.text === 'Settings');
if (!settings || settings.heritageClauses) throw new Error('需要可直接枚举的 Settings 接口');
const fields = settings.members.map((member) => {
  if (!ts.isPropertySignature(member) || !member.name.text) throw new Error('无法识别 Settings 属性');
  return member.name.text;
});
const { outputFiles } = await require('esbuild').build({
  entryPoints: [fileURLToPath(new URL('src/composables/useSettings.ts', root))],
  bundle: true, write: false, format: 'esm', platform: 'browser',
});
const { DEFAULT_SETTINGS } = await import('data:text/javascript;base64,' + Buffer.from(outputFiles[0].contents).toString('base64'));
process.stdout.write(JSON.stringify({ fields, defaults: DEFAULT_SETTINGS }));
