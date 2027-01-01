// node --experimental-strip-types --test scripts/slashCommands.test.mjs
import assert from 'node:assert/strict';
import test from 'node:test';
import { filterSlashCommands } from '../app/frontend/src/utils/slashCommands.ts';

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

test('两条命令插入同一份完整的 system 前缀编写约束，保留各自的缺文件处理方向', () => {
  const init = filterSlashCommands('init')[0].prompt;
  const update = filterSlashCommands('update')[0].prompt;
  const shared = init.split(/\n\n/).find(block => block.includes('system'));
  assert.ok(shared);
  assert.deepEqual(update.split(/\n\n/).filter(block => block.includes('system')), [shared]);
  assert.ok(shared.split('\n').filter(line => line.startsWith('- ')).length > 1);
  for (const prompt of [init, update]) assert.doesNotMatch(prompt, /\$\{[^}]+\}/);
  assert.match(init, /\/update\b/);
  assert.match(update, /\/init\b/);
});
