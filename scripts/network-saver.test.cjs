#!/usr/bin/env node
'use strict';
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const root = path.resolve(__dirname, '..');
const read = (file) => fs.readFileSync(path.join(root, file), 'utf8');

const source = read('internal/server/web/network-saver.ts');
assert.match(source, /JSON\.stringify\(\{ networkSaver: next \}\)/);
assert.match(source, /disableReasoning/);
assert.match(source, /coalesceDeltas/);
assert.doesNotMatch(source, /reasoningEffort|temperature|enable_thinking/);
assert.match(source, /await refreshConfig\(\)/);
assert.match(source, /previous\.disableReasoning/);
assert.ok(fs.existsSync(path.join(root, 'internal/server/web/network-saver.js')), 'generated JavaScript is missing');

const schema = JSON.parse(read('internal/server/web/settings-schema.json'));
const model = schema.sections.find((page) => page.id === 'model');
assert.ok(model.children.some((page) => page.id === 'network-saver'), 'low-bandwidth page must be under model settings');
assert.match(read('internal/server/web/app.ts'), /'network-saver': \(\) => window\.AideNetworkSaver!\.render/);
assert.match(read('internal/server/web/index.html'), /network-saver\.js\?v=1/);
assert.match(read('internal/server/web/index.html'), /app\.js\?v=371/);
assert.match(read('internal/server/web/i18n.ts'), /en\.js\?v=252/);
const english = read('internal/server/web/locales/en.ts');
for (const text of ['低流量传输', '不传输模型思考过程', '低流量流式传输', '已保存。模型能力保持不变，仅减少界面接收的数据。']) {
  assert.ok(english.includes(JSON.stringify(text)), `missing English source key: ${text}`);
}

const backend = read('internal/server/network_saver.go');
assert.match(backend, /response copy/);
assert.match(backend, /DeepSeekReasoning = nil/);
assert.match(backend, /ResponseItems = nil/);
assert.doesNotMatch(backend, /ReasoningEffort\s*=/);
const gemini = read('internal/server/provider_gemini.go');
assert.match(gemini, /includeThoughts := effort != "off" && !cfg\.NetworkSaver\.DisableReasoning/);
const coalescer = read('internal/server/stream_coalescer.go');
assert.match(coalescer, /lowTrafficCoalesceWindow\s*=\s*40 \* time\.Millisecond/);
assert.match(coalescer, /kind == "reasoning" && c\.suppressReasoning/);
assert.match(read('internal/server/server.go'), /"networkSaver": a\.settings\.NetworkSaver/);

console.log('network-saver: PASS');
