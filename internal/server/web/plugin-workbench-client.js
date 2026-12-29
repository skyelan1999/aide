"use strict";
'use strict';
// Bundle this source into a plugin HTML. Never load parent credentials or arbitrary host URLs.
(function () {
    function create(pluginId) {
        if (typeof pluginId !== 'string' || !/^[A-Za-z0-9_-]{1,64}$/.test(pluginId))
            throw Error('Invalid plugin id');
        let port = null, tools = [], capabilities = [], next = 0, connecting = null, settle = null, closed = false;
        const pending = new Map(), listeners = new Set();
        const revoke = (reason) => { closed = true; port?.close(); port = null; for (const p of pending.values()) {
            clearTimeout(p.timer);
            p.reject(Error(reason));
        } pending.clear(); if (settle) {
            settle.reject(Error(reason));
            clearTimeout(settle.timer);
            settle = null;
        } window.removeEventListener('message', receive); };
        function receive(e) {
            const m = e.data;
            if (closed || port || e.source !== window.parent || m?.type !== 'aide.workbench.connect' || m.protocol !== 1 || m.pluginId !== pluginId || !Array.isArray(m.tools) || m.tools.some((x) => typeof x !== 'string') || e.ports?.length !== 1)
                return;
            port = e.ports[0];
            tools = m.tools.slice();
            capabilities = Array.isArray(m.capabilities) ? m.capabilities.filter((x) => typeof x === 'string').slice(0, 32) : [];
            port.onmessage = (event) => { const value = event.data; if (value?.event === 'scope.revoked') {
                revoke('Host scope revoked; verify effects before retry');
                for (const listener of listeners) {
                    try {
                        listener(value);
                    }
                    catch (_) { }
                }
                return;
            } if (value?.event) {
                for (const listener of listeners)
                    listener(value);
                return;
            } const p = pending.get(value?.requestId); if (!p)
                return; pending.delete(value.requestId); clearTimeout(p.timer); if (value.status === 'error')
                p.reject(Error(value.error || 'Host call failed'));
            else
                p.resolve(value); };
            port.start();
            clearTimeout(settle?.timer);
            settle?.resolve({ protocol: 1, tools: tools.slice(), capabilities: capabilities.slice() });
            settle = null;
        }
        window.addEventListener('message', receive);
        function connect() { if (closed)
            return Promise.reject(Error('Client closed')); if (port)
            return Promise.resolve({ protocol: 1, tools: tools.slice(), capabilities: capabilities.slice() }); if (!connecting) {
            connecting = new Promise((resolve, reject) => { settle = { resolve, reject, timer: setTimeout(() => revoke('Host bridge unavailable'), 10000) }; });
            window.parent.postMessage({ type: 'aide.workbench.ready', protocol: 1, requestIds: 'monotonic' }, '*');
        } return connecting; }
        async function request(method, body) { await connect(); if (closed || !port)
            throw Error('Bridge closed'); const presence = method === 'file.presence'; if ([...pending.values()].some(p => p.presence === presence))
            throw Error('A call is already pending'); const requestId = 'r_' + (++next); return new Promise((resolve, reject) => { const timer = setTimeout(() => { pending.delete(requestId); reject(Error('Reply timeout; outcome uncertain, do not automatically retry')); }, presence ? 6000 : method === 'file.save.staged' || (method === 'files.select' && body.arguments?.source?.startsWith('source:')) ? 86400000 : method === 'tool.call' && body.tool?.startsWith('pp_') ? 1820000 : 320000); pending.set(requestId, { resolve, reject, timer, presence }); try {
            port.postMessage({ protocol: 1, requestId, method, ...body });
        }
        catch (e) {
            pending.delete(requestId);
            clearTimeout(timer);
            reject(e);
        } }); }
        async function markdownRequest(method, args) {
            const json = JSON.stringify(args);
            if (new TextEncoder().encode(json).length <= 180000)
                return request(method, { arguments: args });
            const { result: { id } } = await request('markdown.stage', { arguments: { action: 'begin' } });
            try {
                for (let offset = 0; offset < json.length;) {
                    const part = json.slice(offset, offset + 24000);
                    const r = await request('markdown.stage', { arguments: { action: 'chunk', id, offset, text: part } });
                    offset += part.length;
                    if (r.result.offset !== offset)
                        throw Error('Markdown transfer offset mismatch');
                }
                return await request(method, { arguments: { stageId: id } });
            }
            finally {
                try {
                    await request('markdown.stage', { arguments: { action: 'abort', id } });
                }
                catch { }
            }
        }
        return { connect,
            openMarkdown: (args) => markdownRequest('markdown.open', args),
            renderMarkdown: (markdown) => markdownRequest('markdown.render', { markdown }),
            replyMarkdownAsset: (args) => request('markdown.asset.reply', { arguments: args }),
            replyMarkdown: (args) => request('markdown.reply', { arguments: args }),
            openWindow: (args) => request('window.open', { arguments: args }),
            speech: (args) => request('speech.local', { arguments: args }),
            workflow: (args) => request('workflow.control', { arguments: args }),
            capture: (args) => request('capture.control', { arguments: args }),
            captureNetwork: (args) => request('capture.network', { arguments: args }),
            projectMessages: (args) => request('project.messages', { arguments: args }),
            presence: (args) => request('file.presence', { arguments: args }),
            files: (args) => request('files.select', { arguments: args }),
            fileTarget: (path) => request('file.target', { arguments: { path } }),
            saveFile: (path, content, hash, source) => request('file.save', { arguments: { path, content, hash, ...(source ? { source } : {}) } }),
            documentInfo: (asset = '', options = {}) => request('document.info', { arguments: { asset, metadataOnly: options.metadataOnly === true } }),
            readDocument: (args = {}) => request('document.read', { arguments: args }),
            pluginAssetInfo: (asset, options = {}) => request('document.package.info', { arguments: { asset, metadataOnly: options.metadataOnly === true } }),
            readPluginAsset: (args = {}) => request('document.package.read', { arguments: args }),
            failDocumentPreview: () => request('document.error', { arguments: {} }),
            setWorkbenchLabel: (label) => request('workbench.label', { arguments: { label } }),
            setDocumentDirty: (dirty) => request('document.dirty', { arguments: { dirty: dirty === true } }),
            abortDocumentSave: () => request('document.save.abort', { arguments: {} }),
            commitStagedFile: () => request('file.save.staged', { arguments: {} }),
            beginDocumentSave: (size, version) => request('document.save.begin', { arguments: { size, version } }),
            writeDocumentChunk: (offset, bytes) => { if (!(bytes instanceof Uint8Array) || bytes.byteLength > 524288)
                throw Error('Expected Uint8Array of at most 512KiB'); let binary = ''; for (let i = 0; i < bytes.length; i += 8192)
                binary += String.fromCharCode(...bytes.subarray(i, i + 8192)); return request('document.save.chunk', { arguments: { offset, data: btoa(binary) } }); },
            requestDocumentSave: () => request('document.save.request', { arguments: {} }),
            async saveDocument(bytes, version) { if (!(bytes instanceof Uint8Array))
                throw Error('Expected Uint8Array'); await request('document.save.begin', { arguments: { size: bytes.byteLength, version } }); for (let offset = 0; offset < bytes.byteLength; offset += 524288) {
                const chunk = bytes.subarray(offset, offset + 524288);
                let binary = '';
                for (let i = 0; i < chunk.length; i += 8192)
                    binary += String.fromCharCode(...chunk.subarray(i, i + 8192));
                await request('document.save.chunk', { arguments: { offset, data: btoa(binary) } });
            } return request('document.save.request', { arguments: {} }); },
            async call(tool, args = {}, attachments = []) { await connect(); if (!tools.includes(tool))
                throw Error('Tool not declared by this workbench'); return request('tool.call', { tool, arguments: args, attachments }); }, proposalStatus: (proposalId) => request('proposal.status', { proposalId }), onEvent(fn) { listeners.add(fn); return () => listeners.delete(fn); }, close() { revoke('Client closed; verify effects before retry'); } };
    }
    window.AideWorkbenchClient = { create };
})();
