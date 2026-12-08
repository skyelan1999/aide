'use strict';

const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');

const root = path.resolve(__dirname, '..');
const read = (file) => fs.readFileSync(path.join(root, file), 'utf8');
const source = read('internal/server/web/app.ts');
const generated = read('internal/server/web/app.js');
const presetPattern = /\{ id: 'volcengine-ark'[^}]+\}/g;
const expected = "{ id: 'volcengine-ark', name: '火山方舟 / Volcengine Ark', baseURL: 'https://ark.cn-beijing.volces.com/api/v3' }";

for (const [label, text] of [['TypeScript source', source], ['generated runtime', generated]]) {
  const matches = text.match(presetPattern) || [];
  assert.equal(matches.length, 1, `${label}: expected exactly one Volcengine Ark preset`);
  assert.equal(matches[0], expected, `${label}: unexpected preset fields`);
  assert.ok(!matches[0].includes('starterModel'), `${label}: must not invent a model version`);
  assert.ok(text.includes("const isVolcengineArk = normalizedBaseURL === 'https://ark.cn-beijing.volces.com/api/v3';"), `${label}: endpoint hint must match the exact Ark address`);
  assert.ok(text.includes('也支持 ep- 开头的推理接入点 ID'), `${label}: missing model/endpoint ID guidance`);
}

for (const file of ['internal/server/web/locales/en.ts', 'internal/server/web/locales/en.js']) {
  const translations = read(file);
  assert.ok(translations.includes('"火山方舟 / Volcengine Ark": "Volcengine Ark"'), `${file}: missing provider translation`);
  assert.ok(translations.includes('"使用方舟 API Key；可自动获取或手工添加模型 ID，也支持 ep- 开头的推理接入点 ID。实际可用模型以账号为准。"'), `${file}: missing endpoint-hint translation`);
}

assert.ok(read('docs/user-guide.md').includes('**火山方舟**'), 'Chinese user guide is missing Ark setup');
assert.ok(read('docs/en/user-guide.md').includes('**Volcengine Ark.**'), 'English user guide is missing Ark setup');
assert.ok(read('docs/PRD.md').includes('通义、火山方舟、Moonshot'), 'PRD provider list is missing Ark');

console.log('PASS: Volcengine Ark preset, generated runtime, exact endpoint hint, translations and documentation; no model traffic');
