'use strict';
// Actual Aide settings UI and persisted model selection. No Gemini traffic or credential.
const assert = require('node:assert/strict');
const {chromium} = require('./browser-runtime/node_modules/playwright');
const base = process.env.AIDE_TEST_URL, token = process.env.AIDE_TEST_TOKEN;
if (!base || !token) throw Error('Run via the isolated Go Gemini browser test');
(async () => {
  const browser = await chromium.launch({headless:true});
  try {
    const page = await browser.newPage();
    await page.addInitScript(value => localStorage.setItem('aide-token', value), token);
    await page.goto(base, {waitUntil:'domcontentloaded'});
    await page.locator('#settings-button').click();
    await page.locator('#provider-preset').selectOption('gemini-openai');
    await page.locator('#add-model-provider').click();
    const cards = page.locator('#model-list .model-provider-card');
    const gemini = cards.last();
    assert.equal(await gemini.locator('.model-provider-name').inputValue(), 'Google Gemini (OpenAI compatible)');
    assert.equal(await gemini.locator('input[type=url]').inputValue(), 'https://generativelanguage.googleapis.com/v1beta/openai/');
    assert.equal(await gemini.locator('.model-id-input').inputValue(), 'gemini-flash-latest');
    assert.equal(await gemini.locator('.model-row-compact .model-key-select').getAttribute('aria-pressed'), 'false');
    await gemini.locator('.model-row-compact .model-key-select').click();
    const saved = page.waitForResponse(r => new URL(r.url()).pathname === '/api/settings' && r.request().method() === 'PUT');
    await page.locator('#settings-form button.primary').click();
    const response = await saved;
    assert.equal(response.status(), 200);
    const config = response.request().postDataJSON();
    assert.equal(config.activeModel, 'gemini-flash-latest');
    assert.equal(config.models.find(model => model.id === 'gemini-flash-latest').providerId, 'gemini-openai');
    await page.reload({waitUntil:'domcontentloaded'});
    await page.locator('#settings-button').click();
    const savedGemini = page.locator('#model-list .model-provider-card').last();
    await savedGemini.locator('.model-provider-expand').click();
    assert.equal(await savedGemini.locator('.model-row-compact .model-key-select').getAttribute('aria-pressed'), 'true');
    console.log('PASS: Gemini preset, active model preserved on add, select/save/reload, no live calls');
  } finally {
    await browser.close();
  }
})().catch(err => { console.error(err); process.exitCode = 1; });
