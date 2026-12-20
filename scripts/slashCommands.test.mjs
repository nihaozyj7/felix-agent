// node --experimental-strip-types --test scripts/slashCommands.test.mjs
import assert from 'node:assert/strict';
import test from 'node:test';
import { filterSlashCommands } from '../frontend/src/utils/slashCommands.ts';

test('输入框按命令前缀分别选出初始化和更新的 AGENTS.md 消息模板', () => {
  const prompts = new Set();
  for (const key of ['init', 'update']) {
    const matches = filterSlashCommands(` ${key.slice(0, 3).toUpperCase()} `);
    assert.deepEqual(matches.map(c => c.key), [key]);
    const { prompt } = matches[0];
    assert.ok(prompt.includes('AGENTS.md'));
    assert.equal(filterSlashCommands(key)[0].prompt, prompt);
    prompts.add(prompt);
  }
  assert.equal(prompts.size, 2);
});
