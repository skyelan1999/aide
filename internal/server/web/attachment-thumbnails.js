"use strict";
// All preview content is rendered as text or as a locally generated bitmap.
// No document markup, links or embedded scripts are inserted into the page.
(function exposeAttachmentThumbnails(root) {
    const extensions = {
        pp: 'project', md: 'markdown', markdown: 'markdown', mdown: 'markdown', csv: 'table', tsv: 'table',
        txt: 'text', log: 'text', json: 'text', jsonl: 'text', yaml: 'text', yml: 'text', toml: 'text', ini: 'text',
        xml: 'text', html: 'text', css: 'text', js: 'text', ts: 'text', tsx: 'text', jsx: 'text', go: 'text', py: 'text',
        java: 'text', c: 'text', h: 'text', cpp: 'text', rs: 'text', sh: 'text', sql: 'text', rb: 'text', swift: 'text', kt: 'text',
        png: 'image', jpg: 'image', jpeg: 'image', gif: 'image', webp: 'image', bmp: 'image',
        pdf: 'pdf', docx: 'docx', xlsx: 'xlsx', pptx: 'pptx'
    };
    function kindFor(path) {
        const effective = root.AideFileTypes?.effectiveTypePath(path) || path;
        const ext = (effective.split(/[\\/]/).pop() || '').match(/\.([^.]+)$/)?.[1]?.toLowerCase() || '';
        return Object.prototype.hasOwnProperty.call(extensions, ext) ? extensions[ext] : null;
    }
    const clip = (s, n = 100) => String(s ?? '').replace(/\s+/g, ' ').trim().slice(0, n);
    // Read one complete JSON value from a prefix. Incomplete values are ignored.
    function jsonValue(text, start) {
        let i = start;
        while (/\s/.test(text[i] || '') && i < text.length)
            i++;
        const begin = i, first = text[i];
        if (!first)
            return null;
        if (first === '{' || first === '[' || first === '"') {
            let depth = 0, quoted = false, escaped = false;
            for (; i < text.length; i++) {
                const c = text[i];
                if (quoted) {
                    if (escaped)
                        escaped = false;
                    else if (c === '\\')
                        escaped = true;
                    else if (c === '"') {
                        quoted = false;
                        if (!depth) {
                            i++;
                            break;
                        }
                    }
                }
                else if (c === '"')
                    quoted = true;
                else if (c === '{' || c === '[')
                    depth++;
                else if ((c === '}' || c === ']') && --depth === 0) {
                    i++;
                    break;
                }
            }
        }
        else {
            while (i < text.length && !/[\s,\]}]/.test(text[i]))
                i++;
        }
        try {
            return { value: JSON.parse(text.slice(begin, i)), end: i };
        }
        catch {
            return null;
        }
    }
    function topField(text, name) {
        let i = text.indexOf('{') + 1;
        if (!i || text.slice(0, i - 1).trim())
            return null;
        while (i < text.length) {
            while (i < text.length && /[\s,]/.test(text[i]))
                i++;
            if (text[i] !== '"')
                return null;
            const key = jsonValue(text, i);
            if (!key || typeof key.value !== 'string')
                return null;
            i = key.end;
            while (i < text.length && /\s/.test(text[i]))
                i++;
            if (text[i++] !== ':')
                return null;
            while (i < text.length && /\s/.test(text[i]))
                i++;
            const start = i;
            const value = jsonValue(text, i);
            if (key.value === name)
                return { value: value?.value, start, end: value?.end ?? start };
            if (!value)
                return null;
            i = value.end;
        }
        return null;
    }
    function projectSummary(text) {
        if (topField(text, 'format')?.value !== 'professional-project')
            return null;
        const version = topField(text, 'schemaVersion')?.value;
        if (version !== 1 && version !== 3)
            return null;
        const header = version === 3 ? topField(text, 'header')?.value : null;
        const name = clip(header?.name || topField(text, 'name')?.value);
        if (!name)
            return null;
        const tasks = [];
        if (version === 3) {
            // The v3 stream emits one JSON record per line.
            for (const line of text.split(/\r?\n/)) {
                if (tasks.length >= 4)
                    break;
                const candidate = line.trim().replace(/,$/, '');
                if (!candidate.startsWith('{') || !candidate.includes('"tasks"'))
                    continue;
                try {
                    const record = JSON.parse(candidate);
                    if (record.collection === 'tasks' && record.value)
                        tasks.push(record.value);
                }
                catch { }
            }
        }
        else {
            const field = topField(text, 'tasks');
            if (field && text[field.start] === '[') {
                let i = field.start + 1;
                while (tasks.length < 4 && i < text.length) {
                    while (i < text.length && /[\s,]/.test(text[i]))
                        i++;
                    if (text[i] !== '{')
                        break;
                    const task = jsonValue(text, i);
                    if (!task)
                        break;
                    tasks.push(task.value);
                    i = task.end;
                }
            }
        }
        return { kind: 'project', title: name, lines: tasks.map(task => {
                const duration = Number(task?.durationMinutes);
                const detail = Number.isFinite(duration) && duration >= 0 ? ' · ' + duration + ' min' : '';
                return { text: clip(task?.name || task?.title || task?.id, 60) + detail };
            }).filter(line => !!line.text) };
    }
    function textSummary(kind, text, path) {
        text = text.replace(/^\uFEFF/, '');
        if (text.includes('\u0000'))
            return null;
        if (kind === 'project')
            return projectSummary(text);
        if (kind === 'table') {
            const separator = /\.tsv$/i.test(root.AideFileTypes?.effectiveTypePath(path) || path) ? '\t' : ',';
            const rows = [];
            let row = [], field = '', quoted = false;
            for (let i = 0; i < text.length && rows.length < 5; i++) {
                const c = text[i];
                if (c === '"') {
                    if (quoted && text[i + 1] === '"') {
                        field += '"';
                        i++;
                    }
                    else
                        quoted = !quoted;
                }
                else if (!quoted && (c === separator || c === '\n' || c === '\r')) {
                    row.push(clip(field, 30));
                    field = '';
                    if (c !== separator) {
                        rows.push(row.slice(0, 5));
                        row = [];
                        if (c === '\r' && text[i + 1] === '\n')
                            i++;
                    }
                }
                else if (field.length < 300)
                    field += c;
            }
            if ((field || row.length) && rows.length < 5)
                rows.push([...row, clip(field, 30)].slice(0, 5));
            return { kind, rows: rows.filter(r => r.some(Boolean)) };
        }
        const lines = [];
        for (const raw of text.split(/\r?\n/).slice(0, 30)) {
            if (lines.length >= 7)
                break;
            const line = raw.trim();
            if (!line)
                continue;
            const heading = kind === 'markdown' && /^(#{1,6})\s+/.test(line);
            const value = heading ? line.replace(/^#{1,6}\s+/, '') : line;
            lines.push({ text: clip(value, 85), style: heading ? 'heading' : kind === 'text' ? 'code' : undefined });
        }
        return lines.length ? { kind, lines } : null;
    }
    function xml(bytes) {
        if (/<!\s*(?:DOCTYPE|ENTITY)\b/i.test(bytes))
            throw Error('XML');
        const doc = new DOMParser().parseFromString(bytes, 'application/xml');
        if (doc.getElementsByTagName('parsererror').length)
            throw Error('XML');
        return doc;
    }
    const elements = (node, name) => Array.from(node.getElementsByTagNameNS('*', name));
    async function officeSummary(kind, bytes, services, signal) {
        const Zip = await services.zip();
        await services.checkZip(bytes, Zip);
        if (signal.aborted)
            return null;
        const zip = await Zip.loadAsync(bytes, { createFolders: false });
        if (kind === 'docx' || kind === 'pptx') {
            const thumbnail = zip.file('docProps/thumbnail.jpeg') || zip.file('docProps/thumbnail.png') || zip.file('docProps/thumbnail.jpg');
            if (thumbnail) {
                const image = await bitmapSummary(await thumbnail.async('uint8array'), signal).catch(() => null);
                if (image?.image)
                    return { kind, image: image.image };
            }
        }
        const read = async (name) => {
            const entry = zip.file(name);
            if (!entry)
                throw Error('missing');
            return xml(await entry.async('string'));
        };
        if (kind === 'docx') {
            const doc = await read('word/document.xml');
            const lines = elements(doc, 'p').slice(0, 20).map(p => ({ text: clip(elements(p, 't').map(n => n.textContent).join(''), 85) }))
                .filter(l => l.text).slice(0, 7);
            return lines.length ? { kind, lines } : null;
        }
        if (kind === 'pptx') {
            const slides = Object.keys(zip.files).filter(n => /^ppt\/slides\/slide\d+\.xml$/.test(n))
                .sort((a, b) => Number(a.match(/(\d+)\.xml$/)?.[1]) - Number(b.match(/(\d+)\.xml$/)?.[1]));
            if (!slides.length)
                return null;
            const doc = await read(slides[0]);
            const lines = elements(doc, 'p').map(p => ({ text: clip(elements(p, 't').map(n => n.textContent).join(''), 85) }))
                .filter(l => l.text).slice(0, 7);
            return lines.length ? { kind, lines } : null;
        }
        const sheets = Object.keys(zip.files).filter(n => /^xl\/worksheets\/sheet\d+\.xml$/.test(n))
            .sort((a, b) => Number(a.match(/(\d+)\.xml$/)?.[1]) - Number(b.match(/(\d+)\.xml$/)?.[1]));
        if (!sheets.length)
            return null;
        const shared = zip.file('xl/sharedStrings.xml') ? elements(await read('xl/sharedStrings.xml'), 'si')
            .map(si => elements(si, 't').map(t => t.textContent || '').join('')) : [];
        const doc = await read(sheets[0]);
        const rows = elements(doc, 'row').slice(0, 5).map(row => elements(row, 'c').slice(0, 5).map(cell => {
            const value = elements(cell, 'v')[0]?.textContent || '';
            return clip(cell.getAttribute('t') === 's' ? shared[Number(value)] :
                cell.getAttribute('t') === 'inlineStr' ? elements(cell, 't').map(t => t.textContent).join('') : value, 30);
        })).filter(r => r.some(Boolean));
        return rows.length ? { kind, rows } : null;
    }
    function canvasPreview(canvas, kind) {
        try {
            return { kind, image: canvas.toDataURL('image/png') };
        }
        catch {
            return null;
        }
    }
    // Check dimensions before asking the browser to decode a compressed image.
    function imageSize(bytes) {
        const v = new DataView(bytes.buffer, bytes.byteOffset, bytes.byteLength), n = bytes.length;
        const ascii = (i, s) => i + s.length <= n && [...s].every((c, j) => bytes[i + j] === c.charCodeAt(0));
        if (n >= 24 && bytes[0] === 137 && ascii(1, 'PNG\r\n\x1a\n') && ascii(12, 'IHDR'))
            return [v.getUint32(16), v.getUint32(20)];
        if (n >= 10 && (ascii(0, 'GIF87a') || ascii(0, 'GIF89a')))
            return [v.getUint16(6, true), v.getUint16(8, true)];
        if (n >= 26 && ascii(0, 'BM') && v.getUint32(14, true) >= 40)
            return [Math.abs(v.getInt32(18, true)), Math.abs(v.getInt32(22, true))];
        if (n >= 25 && ascii(0, 'RIFF') && ascii(8, 'WEBP')) {
            if (n >= 30 && ascii(12, 'VP8X'))
                return [1 + bytes[24] + (bytes[25] << 8) + (bytes[26] << 16), 1 + bytes[27] + (bytes[28] << 8) + (bytes[29] << 16)];
            if (n >= 30 && ascii(12, 'VP8 ') && bytes[23] === 0x9d && bytes[24] === 0x01 && bytes[25] === 0x2a)
                return [v.getUint16(26, true) & 0x3fff, v.getUint16(28, true) & 0x3fff];
            if (ascii(12, 'VP8L') && bytes[20] === 0x2f) {
                const bits = v.getUint32(21, true);
                return [1 + (bits & 0x3fff), 1 + ((bits >>> 14) & 0x3fff)];
            }
        }
        if (n >= 4 && bytes[0] === 0xff && bytes[1] === 0xd8) {
            let i = 2;
            while (i + 3 < n) {
                if (bytes[i++] !== 0xff)
                    return null;
                while (i < n && bytes[i] === 0xff)
                    i++;
                if (i >= n)
                    return null;
                const marker = bytes[i++];
                if (marker === 0xda || marker === 0xd9)
                    return null;
                if (marker === 0x01 || marker >= 0xd0 && marker <= 0xd7)
                    continue;
                if (i + 2 > n)
                    return null;
                const length = v.getUint16(i);
                if (length < 2 || i + length > n)
                    return null;
                if ([0xc0, 0xc1, 0xc2, 0xc3, 0xc5, 0xc6, 0xc7, 0xc9, 0xca, 0xcb, 0xcd, 0xce, 0xcf].includes(marker) && length >= 8)
                    return [v.getUint16(i + 5), v.getUint16(i + 3)];
                i += length;
            }
        }
        return null;
    }
    async function bitmapSummary(bytes, signal) {
        const size = imageSize(bytes);
        if (!size || size[0] < 1 || size[1] < 1 || size[0] > 16384 || size[1] > 16384 || size[0] * size[1] > 24 * 1024 * 1024)
            return null;
        const blob = new Blob([bytes]);
        let bitmap;
        let objectUrl = '';
        try {
            if (typeof createImageBitmap !== 'function')
                throw Error('image decoder');
            bitmap = await createImageBitmap(blob);
        }
        catch {
            if (signal.aborted)
                return null;
            objectUrl = URL.createObjectURL(blob);
            const img = new Image();
            try {
                await new Promise((resolve, reject) => { img.onload = () => resolve(); img.onerror = () => reject(Error('image decoder')); img.src = objectUrl; });
                bitmap = img;
            }
            catch (error) {
                URL.revokeObjectURL(objectUrl);
                throw error;
            }
        }
        try {
            const width = bitmap instanceof HTMLImageElement ? bitmap.naturalWidth : bitmap.width;
            const height = bitmap instanceof HTMLImageElement ? bitmap.naturalHeight : bitmap.height;
            if (signal.aborted || width < 1 || height < 1 || width * height > 24 * 1024 * 1024)
                return null;
            const scale = Math.min(320 / width, 180 / height, 1);
            const canvas = document.createElement('canvas');
            canvas.width = Math.max(1, Math.round(width * scale));
            canvas.height = Math.max(1, Math.round(height * scale));
            const ctx = canvas.getContext('2d');
            if (!ctx)
                return null;
            ctx.drawImage(bitmap, 0, 0, canvas.width, canvas.height);
            return canvasPreview(canvas, 'image');
        }
        finally {
            if ('close' in bitmap)
                bitmap.close();
            if (objectUrl)
                URL.revokeObjectURL(objectUrl);
        }
    }
    async function pdfSummary(bytes, services, signal) {
        const pdfjs = await services.pdf();
        if (signal.aborted)
            return null;
        const task = pdfjs.getDocument({ data: bytes, disableEmbeddedFiles: true, useSystemFonts: false,
            cMapUrl: '/vendor/pdfjs/cmaps/', cMapPacked: true, standardFontDataUrl: '/vendor/pdfjs/standard_fonts/',
            maxImageSize: 16 * 1024 * 1024, canvasMaxAreaInBytes: 4 * 1024 * 1024 });
        let render;
        const abort = () => { try {
            render?.cancel();
        }
        catch { } try {
            Promise.resolve(task.destroy()).catch(() => { });
        }
        catch { } };
        signal.addEventListener('abort', abort, { once: true });
        try {
            const pdf = await task.promise;
            if (signal.aborted)
                return null;
            const page = await pdf.getPage(1), base = page.getViewport({ scale: 1 });
            if (!Number.isFinite(base.width) || !Number.isFinite(base.height) || base.width <= 0 || base.height <= 0)
                return null;
            const viewport = page.getViewport({ scale: Math.min(320 / base.width, 180 / base.height) });
            const canvas = document.createElement('canvas');
            canvas.width = Math.max(1, Math.ceil(viewport.width));
            canvas.height = Math.max(1, Math.ceil(viewport.height));
            const ctx = canvas.getContext('2d');
            if (!ctx)
                return null;
            render = page.render({ canvasContext: ctx, viewport });
            await render.promise;
            return signal.aborted ? null : canvasPreview(canvas, 'pdf');
        }
        finally {
            signal.removeEventListener('abort', abort);
            try {
                await task.destroy();
            }
            catch { }
        }
    }
    async function summarize(kind, bytes, path, services, signal) {
        if (signal.aborted)
            return null;
        try {
            if (kind === 'image')
                return await bitmapSummary(bytes, signal);
            if (kind === 'pdf')
                return await pdfSummary(bytes, services, signal);
            if (kind === 'docx' || kind === 'xlsx' || kind === 'pptx')
                return await officeSummary(kind, bytes, services, signal);
            return textSummary(kind, new TextDecoder().decode(bytes), path);
        }
        catch {
            return null;
        }
    }
    function mount(host, preview) {
        host.replaceChildren();
        if (!preview)
            return;
        const make = (tag, cls, text) => {
            const el = document.createElement(tag);
            el.className = cls;
            if (text)
                el.textContent = text;
            return el;
        };
        if (preview.image) {
            const img = document.createElement('img');
            img.src = preview.image;
            img.alt = '';
            img.draggable = false;
            host.append(img);
            return;
        }
        const paper = make('div', 'attachment-thumbnail-paper');
        if (preview.title)
            paper.append(make('div', 'attachment-thumbnail-title', preview.title));
        if (preview.rows) {
            const table = make('div', 'attachment-thumbnail-table');
            for (const row of preview.rows.slice(0, 5)) {
                const tr = make('div', 'attachment-thumbnail-row');
                for (const cell of row.slice(0, 5))
                    tr.append(make('span', '', cell));
                table.append(tr);
            }
            paper.append(table);
        }
        for (const line of (preview.lines || []).slice(0, 7)) {
            paper.append(make('div', 'attachment-thumbnail-line ' + (line.style || ''), line.text));
        }
        host.append(paper);
    }
    // Entries survive composer rerenders. Removed files and workspace changes
    // cancel their work; at most two previews run concurrently.
    function createQueue(max = 2) {
        const entries = new Map(), waiting = [];
        let active = 0;
        const pump = () => {
            while (active < max && waiting.length) {
                const entry = waiting.shift();
                if (entry.controller.signal.aborted) {
                    entry.finish(null);
                    continue;
                }
                active++;
                entry.started = true;
                entry.run();
            }
        };
        function get(key, load) {
            const known = entries.get(key);
            if (known)
                return known.promise;
            const controller = new AbortController();
            let finish = () => { };
            const promise = new Promise(resolve => { finish = resolve; });
            const entry = { controller, promise, finish, started: false, run: () => {
                    Promise.resolve().then(() => load(controller.signal)).catch(() => null).then(v => finish(controller.signal.aborted ? null : v))
                        .finally(() => { active--; pump(); });
                } };
            entries.set(key, entry);
            waiting.push(entry);
            pump();
            return promise;
        }
        function retain(keys) {
            for (const [key, entry] of entries)
                if (!keys.has(key)) {
                    entries.delete(key);
                    entry.controller.abort();
                    entry.finish(null);
                }
            pump();
        }
        return { get, retain, clear: () => retain(new Set()) };
    }
    const api = { kindFor, projectSummary, textSummary, imageSize, summarize, mount, createQueue };
    if (typeof module !== 'undefined' && module.exports)
        module.exports = api;
    else
        root.AideAttachmentThumbnails = api;
})(globalThis);
