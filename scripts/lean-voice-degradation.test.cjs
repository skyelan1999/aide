'use strict';
// lean 构建语音/SIP 前端降级的行为测试。
// 函数经 fixtures/app-source.cjs 的 TypeScript AST 提取（不做 app.js 文本切片），
// 用 stub 注入依赖，直接验证「lean 下不发这些 API、默认构建路径不变」。
const assert = require('node:assert/strict');
const vm = require('node:vm');
const test = require('node:test');
const {readAppSource, sourceFunction} = require('./fixtures/app-source.cjs');

const source = readAppSource();
const compactOf = name => sourceFunction(source, name).replace(/\s+/g, '');

test('ttsWantsEdge refuses backend synthesis in lean and keeps the default decision tree', () => {
  const context = {
    state: {config: {ttsProvider: 'auto', sherpaAvailable: true, edgeAvailable: true}},
    assetMissing: () => false,
  };
  vm.createContext(context);
  vm.runInContext([
    sourceFunction(source, 'effectiveVoiceProvider'),
    sourceFunction(source, 'ttsWantsEdge'),
  ].join('\n'), context);

  // 默认构建：auto + 有可用后端 → 走后端合成（与改动前一致）。
  assert.equal(context.ttsWantsEdge(), true, 'default build still uses backend synthesis');
  context.state.config.ttsProvider = 'webspeech';
  assert.equal(context.ttsWantsEdge(), false, 'explicit webspeech still bypasses the backend');
  context.state.config.ttsProvider = 'auto';
  context.state.config.sherpaAvailable = false;
  context.state.config.edgeAvailable = false;
  context.state.config.azureConfigured = false;
  assert.equal(context.ttsWantsEdge(), false, 'auto with no available backend still falls back locally');

  // lean：无论显式指定哪个后端 provider，都必须转浏览器 Web Speech。
  context.assetMissing = feature => feature === 'voice';
  context.state.config.sherpaAvailable = true;
  context.state.config.edgeAvailable = true;
  assert.equal(context.ttsWantsEdge(), false, 'lean never asks for backend synthesis');
  assert.equal(context.ttsWantsEdge('openai'), false, 'lean ignores an explicit backend override');
  assert.equal(context.ttsWantsEdge('qwen'), false);
});

test('voiceFilterOne sends the transcript locally in lean without calling /voice-filter', async () => {
  const calls = [];
  const sent = [];
  const context = {
    window: {},
    state: {config: null},
    voice: {halted: false},
    t: value => value,
    toast: () => {},
    voiceLog: () => {},
    assetMissing: feature => feature === 'voice',
    api: async (...args) => { calls.push(args); throw new Error('lean must not call the API'); },
    buildAideContextText: () => { throw new Error('lean must not build server filter context'); },
    voiceSend: async (text, queued) => { sent.push([text, queued]); },
    typeIntoPrompt: async () => { throw new Error('voiceReplyEnabled is off in this fixture'); },
    $: () => { throw new Error('lean path must not touch the voice panel'); },
  };
  vm.createContext(context);
  vm.runInContext(sourceFunction(source, 'voiceFilterOne'), context);

  await context.voiceFilterOne('帮我整理这个会话');
  assert.equal(calls.length, 0, 'lean issues no /voice-filter request');
  assert.deepEqual(sent, [['帮我整理这个会话', true]], 'transcript is sent as an instruction, queued by default');

  // 默认构建：仍然走服务端甄别，结果驱动原有发送路径。
  context.assetMissing = () => false;
  context.buildAideContextText = () => '近期对话上下文';
  context.api = async (path, options) => {
    calls.push([path, options]);
    return {action: 'send', text: '整理会话', mode: 'queue'};
  };
  await context.voiceFilterOne('帮我整理这个会话');
  assert.equal(calls.length, 1);
  assert.equal(calls[0][0], '/voice-filter', 'default build keeps the server filter');
  assert.deepEqual(sent[1], ['整理会话', true], 'server-filtered text is what gets sent');
});

test('gateOptionalVoiceControl renders an explanation instead of issuing list/upload requests', () => {
  const context = {
    controlRenderers: {},
    assetMissing: () => false,
    t: value => value,
    el: (tag, cls, text) => ({tag, cls, text: text || '', children: [], append(...nodes) { this.children.push(...nodes); }}),
  };
  vm.createContext(context);
  vm.runInContext(sourceFunction(source, 'gateOptionalVoiceControl'), context);

  let originals = 0;
  context.controlRenderers['voice-clone'] = () => { originals++; return 'ORIGINAL_FORM'; };
  context.gateOptionalVoiceControl('voice-clone', ['voice'], '精简构建未包含声音克隆、语音样本与语音历史。');

  context.assetMissing = feature => feature === 'voice';
  const note = context.controlRenderers['voice-clone']();
  assert.equal(originals, 0, 'lean never runs the original renderer (no /voice-samples list or upload)');
  assert.equal(note.children[0].text, '精简构建未包含声音克隆、语音样本与语音历史。', 'lean shows the explanation');

  context.assetMissing = () => false;
  assert.equal(context.controlRenderers['voice-clone'](), 'ORIGINAL_FORM', 'default build returns the original control');
  assert.equal(originals, 1);
});

test('lean gates are wired at every realtime, narration, filter and settings entry', () => {
  // 实时通话：realtime socket 与通话按钮两个入口都必须被同一旗标挡住。
  const live = compactOf('initAssistantLive');
  const gates = live.split("!assetMissing('assistant-realtime')").length - 1;
  assert.equal(gates, 2, 'both AideAssistantRealtime and AideAssistantCall creation are gated');
  assert.ok(live.includes("window.AideAssistantRealtime.create({"), 'realtime creation still exists for the default build');
  assert.ok(live.includes("window.AideAssistantCall.create({"), 'call panel creation still exists for the default build');

  // 讲解：lean 直接跳过 /voice-narrate，沿用 st.text 兜底文案。
  const narration = compactOf('startNarration');
  assert.ok(narration.includes("if(!assetMissing('voice'))try{"), 'narration skips the server rewrite in lean');
  assert.ok(narration.indexOf("assetMissing('voice')") < narration.indexOf("api('/voice-narrate'"), 'gate precedes the request');

  // 语音指令甄别：lean 分支在请求之前返回本地结果。
  const filter = compactOf('voiceFilterOne');
  assert.ok(filter.includes("if(assetMissing('voice')){"), 'voice filter has a local lean branch');
  assert.ok(filter.indexOf("assetMissing('voice')") < filter.indexOf("api('/voice-filter'"), 'local branch precedes the request');

  // 设置面板：四类入口都注册降级。
  for (const name of ['sip-phone-guide', 'open-voip', 'voice-clone', 'tts-engine']) {
    assert.ok(source.includes("gateOptionalVoiceControl('" + name + "'"), name + ' must be gated');
  }
  // 注册必须发生在各控件原始赋值之后，否则会被覆盖。
  assert.ok(source.indexOf("controlRenderers['voice-clone'] = renderVoiceCloneControl") < source.indexOf("gateOptionalVoiceControl('voice-clone'"), 'gate registration runs after the original renderer assignment');
});
