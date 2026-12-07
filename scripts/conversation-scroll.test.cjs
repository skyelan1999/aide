'use strict';
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');

const root = path.resolve(__dirname, '..');
const source = fs.readFileSync(path.join(root, 'internal/server/web/app.js'), 'utf8');
const start = source.indexOf('let conversationFollowMuteUntil = 0;');
const end = source.indexOf("$('jump-bottom')?.addEventListener('click'", start);
assert(start >= 0 && end > start, 'conversation follow production block must be present');

class FakeElement {
  constructor() {
    this.scrollHeight = 1500;
    this.scrollTop = 1000;
    this.clientHeight = 500;
    this.listeners = new Map();
    this.classes = new Set();
    this.classList = {
      add: name => this.classes.add(name),
      toggle: (name, force) => force ? this.classes.add(name) : this.classes.delete(name),
    };
  }
  addEventListener(name, fn) { this.listeners.set(name, fn); }
  dispatch(name, event = {}) { this.listeners.get(name)(event); }
}
const conversation = new FakeElement();
const button = new FakeElement();
const state = { autoScroll: true, jumpAnimating: false };
const sandbox = {
  state,
  $: id => id === 'conversation' ? conversation : id === 'jump-bottom' ? button : null,
  loadEarlierHistoryNearTop() {},
};
vm.createContext(sandbox);
vm.runInContext(source.slice(start, end), sandbox);

// The browser has not emitted scroll yet. A queued live render may update the
// button, but it must not undo the synchronous wheel-up reading intent.
conversation.dispatch('wheel', { deltaY: -120 });
assert.equal(state.autoScroll, false, 'wheel-up cancels follow synchronously');
assert.equal(state.jumpAnimating, false, 'wheel cancels animated jump');
sandbox.updateJumpBtn();
assert.equal(state.autoScroll, false, 'button refresh cannot re-enable follow at bottom');

conversation.scrollTop = 850;
conversation.dispatch('scroll');
assert.equal(state.autoScroll, false, 'reading above bottom keeps follow disabled');
conversation.scrollTop = 1000;
conversation.dispatch('scroll');
assert.equal(state.autoScroll, true, 'an actual scroll back to bottom restores follow');
conversation.dispatch('wheel', { deltaY: 120 });
assert.equal(state.autoScroll, true, 'wheel-down does not cancel follow');

// A tap alone is not a reading gesture and must not disable streaming follow.
conversation.dispatch('touchstart', { touches: [{ clientY: 100 }] });
assert.equal(state.autoScroll, true, 'touchstart alone preserves follow');
conversation.dispatch('touchmove', { touches: [{ clientY: 155 }] });
assert.equal(state.autoScroll, false, 'downward touch gesture reading earlier messages cancels follow');
conversation.dispatch('touchend');

conversation.scrollTop = 0;
state.autoScroll = true;
state.jumpAnimating = true;
conversation.dispatch('scroll');
assert.equal(state.autoScroll, true, 'programmatic jump animation keeps its explicit follow state');
conversation.scrollTop = 1000;
conversation.dispatch('scroll');
assert.equal(state.jumpAnimating, false, 'jump animation finishes at bottom');
assert.equal(state.autoScroll, true, 'jump-to-bottom retains follow');

// A DOM render can clamp scrollTop upward before the browser asynchronously
// emits scroll. That synthetic upward movement must not cancel bottom-follow.
conversation.scrollTop = 1000;
state.autoScroll = true;
sandbox.muteConversationFollow();
conversation.scrollTop = 700;
conversation.dispatch('scroll');
assert.equal(state.autoScroll, true, 'programmatic layout scroll cannot disable bottom-follow');
conversation.dispatch('wheel', { deltaY: -120 });
assert.equal(state.autoScroll, false, 'wheel intent still wins during the layout-scroll window');

// Once the short render window ends, a genuine scrollbar/keyboard upward scroll
// retains the original behavior.
state.autoScroll = true;
vm.runInContext('conversationFollowMuteUntil = 0', sandbox);
conversation.scrollTop = 1000;
conversation.dispatch('scroll');
conversation.scrollTop = 700;
conversation.dispatch('scroll');
assert.equal(state.autoScroll, false, 'unmuted user scrolling still disables follow');

// Clicking "back to bottom" can start a smooth scroll while the next render
// arrives. Follow intent must win even though that frame is still far above
// the bottom; otherwise the render's anchor restoration cancels the jump.
const renderStart = source.indexOf('function renderSession()');
const decisionStart = source.indexOf('  const previousScroll = conversation.scrollTop;', renderStart);
const decisionEnd = source.indexOf('  const sameAssistant =', decisionStart);
assert(renderStart >= 0 && decisionStart > renderStart && decisionEnd > decisionStart, 'render scroll decision block must be present');
function stickBottomDuringRender(autoScroll, scrollTop) {
  const context = {
    state: { autoScroll, historyScroll: false },
    conversation: { scrollTop, scrollHeight: 1500, clientHeight: 500 },
    isAssistantSess: true,
    result: null,
  };
  vm.createContext(context);
  vm.runInContext(source.slice(decisionStart, decisionEnd) + '\nresult = stickBottom;', context);
  return context.result;
}
assert.equal(stickBottomDuringRender(true, 0), true, 'render cannot cancel an in-flight return-to-bottom');
assert.equal(stickBottomDuringRender(false, 0), false, 'explicit upward-reading intent still preserves the anchor');

const conversationCSS = fs.readFileSync(path.join(__dirname, '../internal/server/web/conversation.css'), 'utf8');
assert.match(conversationCSS, /#timeline>\.run:last-child\{content-visibility:visible;contain-intrinsic-size:none\}/,
  'the newest run must have a real layout height instead of a 720px offscreen placeholder');

console.log('conversation scroll regression: ok');
