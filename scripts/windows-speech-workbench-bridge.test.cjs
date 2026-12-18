const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const test = require('node:test');
const vm = require('node:vm');

const header = fs.readFileSync(path.join(__dirname, '../native/windows-launcher/desktop.hpp'), 'utf8');
const script = /const wchar_t\* workbenchSpeechScript=LR"JS\(([\s\S]*?)\)JS";/.exec(header)?.[1];
assert.ok(script, 'The production workbench speech bridge must be present');

function fixture(hash, { child = false, search = '', pathname = '/', native = true } = {}) {
    const messages = [], timers = new Map(), listeners = [];
    let sequence = 0;
    const webview = {
        addEventListener: (name, fn) => { if (name === 'message') listeners.push(fn); },
        postMessage: value => messages.push(value),
    };
    const context = vm.createContext({
        location: { hash, search, pathname }, URLSearchParams, DOMException,
        setTimeout: fn => { const id = ++sequence; timers.set(id, fn); return id; },
        clearTimeout: id => timers.delete(id),
        ...(native ? { chrome: { webview } } : {}),
    });
    context.window = context;
    context.top = child ? {} : context;
    vm.runInContext(script, context);
    return { context, messages, timers, reply: data => listeners.forEach(fn => fn({ data })) };
}

test('speech is exposed only to top-level plugin workbench pages', () => {
    const hash = '#pluginWorkbench=speech-acceptance&workspace=local%7C%7C';
    const f = fixture(hash);
    assert.equal(typeof f.context.AideNativeSpeech, 'function');
    for (const name of ['AideNativeBiometrics', 'AideNativeCapture', 'AideNativeWorkbenchWindow'])
        assert.equal(f.context[name], undefined);
    for (const [route, options] of [
        ['', {}], ['#pluginWorkbench=../bad&workspace=local', {}],
        ['#pluginWorkbench=valid', {}], [hash + '&file=x', {}],
        [hash, { child: true }], [hash, { search: '?x=1' }],
        [hash, { pathname: '/plugin-workbench/frame' }], [hash, { native: false }],
    ]) assert.equal(fixture(route, options).context.AideNativeSpeech, undefined);
});

test('requests correlate replies, reject native errors and expire', async () => {
    const f = fixture('#pluginWorkbench=terminal&workspace=local');
    const started = f.context.AideNativeSpeech({ action: 'start', session: 'session' });
    const sent = f.messages[0];
    assert.equal(sent.operation, 'speech');
    assert.match(sent.id, /^7[0-9]{8}$/);
    f.reply({ aideBiometrics: true, id: sent.id, result: { state: 'recording' } });
    assert.equal((await started).state, 'recording');
    assert.equal(f.timers.size, 0);

    const denied = f.context.AideNativeSpeech({ action: 'start', session: 'other' });
    f.reply({ aideBiometrics: true, id: f.messages[1].id, result: { error: 'Permission denied' } });
    await assert.rejects(denied, { name: 'NotAllowedError', message: 'Permission denied' });

    const expired = f.context.AideNativeSpeech({ action: 'status', session: 'session' });
    [...f.timers.values()][0]();
    await assert.rejects(expired, { name: 'NotAllowedError' });
    assert.equal(f.timers.size, 1); // The real timer has already fired.
});
