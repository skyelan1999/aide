'use strict';
// Positive conformance only: both encodings are produced by an encoder from
// the same normal image, using legal complete or trailing-empty-packet form.
const fs = require('node:fs');
const assert = require('node:assert/strict');
const {test} = require('node:test');
const {images} = require('./fixtures/pdf-jpx-empty-packet-tail.json');

test('whole trailing empty packets do not change JPEG 2000 pixels', async () => {
  const worker = fs.readFileSync('internal/server/web/vendor/pdfjs/pdf.worker.min.mjs', 'utf8');
  const {JpxImage} = await import('data:text/javascript;base64,' + Buffer.from(worker + ';export {JpxImage};').toString('base64'));
  for (const {scene, full, compact} of images) {
    const a = Buffer.from(full, 'base64'), b = Buffer.from(compact, 'base64');
    assert(b.length < a.length, scene + ' has whole trailing packets omitted');
    const decodedFull = JpxImage.decode(a, {numComponents: 1});
    const decodedCompact = JpxImage.decode(b, {numComponents: 1});
    assert(decodedFull instanceof Uint8ClampedArray, scene + ' decodes to bytes');
    assert.deepEqual(decodedCompact, decodedFull, scene + ' decoded pixels agree');
    assert.equal(decodedFull.length, 128 * 128);
    for (let y = 0; y < 128; y++) {
      for (let x = 0; x < 128; x++) {
        const index = y * 128 + x;
        const expected = scene === 'flat' ? 80 : (x + y) % 256;
        assert.equal(decodedFull[index], expected);
      }
    }
  }
});
