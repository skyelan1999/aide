type StarMapQuoteKind = 'map-file' | 'map-symbol' | 'map-document' | 'map-session';
type SessionQuoteKind = 'prompt' | 'steer' | 'stage' | 'step' | 'assistant-input' | StarMapQuoteKind;
type SessionQuotePart = { type: 'text'; text: string } | { type: 'quote'; token: string; kind: SessionQuoteKind; text: string };
interface Window {
  AideSessionQuotes?: Readonly<{
    key: (session: string, run: string, kind: SessionQuoteKind, source: string) => string;
    fingerprint: (value: string) => string;
    insert: (token: string, label: string, text: string) => string;
    parts: (value: string) => SessionQuotePart[];
    belongs: (token: string, session: string) => boolean;
  }>;
}
(function () {
  'use strict';
  const field = /^[A-Za-z0-9_-]{1,100}$/;
  const pattern = /^([A-Za-z0-9_-]{1,100}):([A-Za-z0-9_-]{1,100}):(prompt|steer|stage|step|assistant-input|map-file|map-symbol|map-document|map-session):([A-Za-z0-9_-]{1,100})$/;
  const header = /^> (.{1,160}) \[aide-quote:([^\]\s]{1,330})\]$/u;
  // The locator is only for in-session navigation. It is not a security token.
  function key(session: string, run: string, kind: SessionQuoteKind, source: string): string {
    return [session, run, kind, source].every(value => typeof value === 'string' && field.test(value))
      ? [session,run,kind,source].join(':') : '';
  }
  function fingerprint(value: string): string {
    let a = 0x811c9dc5, b = 0x9e3779b9;
    for (let i = 0; i < value.length; i++) {
      const unit = value.charCodeAt(i);
      a = Math.imul(a ^ unit, 16777619);
      b = Math.imul(b ^ unit, 1597334677);
    }
    return value.length.toString(36)+'-'+(a>>>0).toString(36)+'-'+(b>>>0).toString(36);
  }
  function insert(token: string, label: string, text: string): string {
    const match = pattern.exec(token);
    if (!match || !text.trim()) return '';
    const reference = match[3].startsWith('map-');
    const excerpt = (reference ? text : text.trim()).replace(/\r\n?/g, '\n');
    // A map hit is already bounded by its source. Do not trim away its
    // provenance or excerpt; the composer checks the total prompt byte budget.
    let bounded = excerpt;
    if (!reference) {
      bounded = '';
      let count = 0;
      for (const char of excerpt) { if (count++ === 1600) { bounded += '…'; break; } bounded += char; }
    }
    const rows = bounded.split('\n');
    return '> '+label.replace(/[\r\n]+/g,' ').slice(0,160)+' [aide-quote:'+token+']\n'+rows.map(line=>'> '+line).join('\n');
  }
  function parts(value: string): SessionQuotePart[] {
    const rows = value.replace(/\r\n?/g,'\n').split('\n');
    const results: SessionQuotePart[] = [];
    let plain: string[] = [];
    function flush() { if (plain.length) results.push({type:'text',text:plain.join('\n')}); plain=[]; }
    for (let i = 0; i < rows.length; i++) {
      const match = header.exec(rows[i]);
      const token = match?.[2] || '';
      const ref = pattern.exec(token);
      if (!ref || !rows[i+1]?.startsWith('> ')) { plain.push(rows[i]); continue; }
      const body: string[] = [];
      while (rows[i+1]?.startsWith('> ')) body.push(rows[++i].slice(2));
      if (!body.length) { plain.push(rows[i]); continue; }
      flush();
      results.push({type:'quote',token,kind:ref[3] as SessionQuoteKind,text:body.join('\n')});
    }
    flush();
    return results;
  }
  function belongs(token: string, session: string): boolean {
    const match = pattern.exec(token);
    return !!session && match?.[1] === session && !match[3].startsWith('map-');
  }
  const api = Object.freeze({key, fingerprint, insert, parts, belongs});
  if (typeof window !== 'undefined') window.AideSessionQuotes = api;
  if (typeof module !== 'undefined' && module.exports) module.exports = api;
})();
