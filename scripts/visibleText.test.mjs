// node --experimental-strip-types --test scripts/visibleText.test.mjs
import assert from 'node:assert/strict';
import test from 'node:test';
import { hasVisibleText } from '../app/frontend/src/utils/visibleText.ts';

test('空串与普通空白不算可见内容', () => {
  for (const s of ['', ' ', '\n', ' \t\r\n ', '\u3000', '\u00a0', undefined, null]) {
    assert.equal(hasVisibleText(s), false, JSON.stringify(s));
  }
});

test('零宽字符等不可见占位不算可见内容(模型空思考的典型形态)', () => {
  for (const s of ['\u200b', '\u200b\u200b', ' \u200b\n', '\u200c\u200d', '\u2060', '\ufeff', '\u00ad', '\u202a\u202c', '\ufe0f', '\u3164']) {
    assert.equal(hasVisibleText(s), false, JSON.stringify(s));
  }
});

test('有实际字符就算可见内容(不能误伤正常文本)', () => {
  for (const s of ['思考', 'a', '1', '。', '…', '🫡', '`code`', '\u200b思考\u200b']) {
    assert.equal(hasVisibleText(s), true, JSON.stringify(s));
  }
});
