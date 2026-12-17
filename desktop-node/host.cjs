'use strict';
// Runs inside a networkless container. Only the Go console can open this socket.
// One line of input per call, followed by raw SSE from Go only for an accepted turn.
const net = require('node:net');
const fs = require('node:fs');
const { once } = require('node:events');
const main = require('./main');
const origin = 'http://api.tiiny';
const ok = (value) => ({ ok: true, value });
const unavailable = { ok: false, error: 'unavailable' };
const docs = new Map();
const ttl = 30 * 60 * 1000;
function expire() {
  for (const [key, d] of docs)
    if (!d.active && Date.now() - d.at > ttl) {
      docs.delete(key);
      d.chat.dispose();
    }
}
setInterval(expire, 60000).unref();
function session() {
  return { device: { id: 'pocket', name: 'Tiiny Pocket', local: true }, authKey: 'isolated-transport' };
}
async function dashboard({ arg, week, agents }) {
  const ipc = new Map(),
    frame = {},
    identity = session();
  const host = main.createWorkspaceDashboardHost({
    ipcMain: { handle: (key, fn) => ipc.set(key, fn), removeHandler: (key) => ipc.delete(key) },
    isWorkspace: (e) => e.senderFrame === frame,
    readSession: () => identity,
    catalogOrigin: origin,
    request: async (url) => {
      const path = new URL(url).pathname;
      const value =
        path === '/api/v1/statistics/week_usage'
          ? week
          : path === '/api/v1/statistics/app_week_usage'
            ? agents
            : null;
      if (!value) throw Error('unavailable');
      return Response.json(value);
    },
  });
  try {
    return await ipc.get('tiinyos:dashboard:read')({ senderFrame: frame }, arg, true);
  } finally {
    host.close();
  }
}
async function createDocument(id) {
  const frame = {},
    scope = { device: 'pocket', session: crypto.randomUUID() };
  const grant = {},
    binding = { services: { catalogOrigin: origin }, session: session() };
  const model = {
    id,
    label: id,
    purpose: 'chat',
    installation: 'installed',
    runtime: 'running',
    capabilities: {
      text: 'supported',
      tools: 'unsupported',
      thinking: 'unsupported',
      image: 'unsupported',
    },
  };
  const state = { scope, status: 'ready', selectedId: id, canSend: true, models: [model] };
  const d = { at: Date.now(), frame, id, active: null, revision: 0, issued: 0 };
  const current = (g) => g === grant;
  const chat = main.createOrdinaryChatIntegration({
    isCurrentDocument: (f) => f === frame,
    publish: (_, change) => {
      d.revision = change.revision;
    },
    readModelGeneration: () => 1,
    models: {
      models: { getSnapshot: () => state, subscribe: () => () => {} },
      captureOrdinaryAdmission: (s, thinking) =>
        s === state && thinking === 'off'
          ? { grant, model: { catalogId: id, label: id, kind: 'text', runtimeTarget: id, thinking } }
          : undefined,
      resolveDispatch: (g) => (current(g) ? binding : undefined),
      isCurrent: current,
    },
    serviceOrigin: origin,
    fetch: async (url, init) => {
      const job = d.active;
      if (!job || job.dispatched || url !== origin + '/v1/chat/completions' || init.method !== 'POST')
        throw Error('unsupported');
      const body = JSON.parse(init.body);
      if (body.model !== id || body.stream !== true || !Array.isArray(body.messages))
        throw Error('invalid request');
      job.dispatched = true;
      job.ready({ model: id, messages: body.messages });
      return new Response(job.stream, { headers: { 'Content-Type': 'text/event-stream' } });
    },
  });
  d.chat = chat;
  chat.commitDocument(frame);
  const v = chat.read(frame, { kind: 'view' });
  const selected = await chat.newConversation(frame, {
    scopeEpoch: v.scopeEpoch,
    viewEpoch: v.viewEpoch,
    intentId: crypto.randomUUID(),
  });
  if (!selected.accepted) {
    chat.dispose();
    throw Error('document unavailable');
  }
  return d;
}
async function handle(req, socket, send) {
  const { op, arg, key } = req;
  if (op === 'ping') return ok({ version: 1, node: process.version });
  if (op === 'dashboard') return dashboard(req);
  if (op === 'storage') {
    const report = main.decodeStorageSpace(arg, req.data);
    return report ? ok(report) : unavailable;
  }
  if (op === 'agents') {
    if (!main.parseAgentCatalogReadRequest(arg)) return unavailable;
    const catalog = main.parseAgentCatalog(req.data);
    return catalog ? ok(ok(catalog)) : unavailable;
  }
  if (op === 'vault') {
    const input = main.parseVaultKnowledgeRequest(arg);
    if (!input) return unavailable;
    const applied = main.knowledgeFilterApplied(req.data, input.filter || {});
    if (applied !== 'applied') return ok({ ok: false, error: applied });
    if (input.metadataOnly && Array.isArray(req.data.items))
      for (const row of req.data.items) delete row.entry_ids;
    const page = main.parseKnowledgePage(req.data, 'desktop-files-v1', input.offset, 100);
    return page ? ok(ok(page)) : unavailable;
  }
  if (op === 'catalog') {
    const rows = main.decodeDesktopStoreDirectory(req.data);
    return rows ? ok(rows) : unavailable;
  }
  if (!/^[a-f0-9]{64}$/.test(key)) return unavailable;
  if (op === 'open') {
    expire();
    if (!docs.has(key)) {
      if (!req.model) return unavailable;
      if (docs.size >= 24) {
        // Reloads create new tabs from the host's point of view. Reclaim only
        // idle documents that never sent a prompt, preserving chat context.
        const vacant = [...docs].find(
          ([, d]) => d.issued === 0 && !d.active && Date.now() - d.at > 60000,
        );
        if (!vacant) return unavailable;
        docs.delete(vacant[0]);
        vacant[1].chat.dispose();
      }
      const slot = createDocument(req.model);
      docs.set(key, slot);
      try {
        docs.set(key, await slot);
      } catch (e) {
        docs.delete(key);
        throw e;
      }
    }
    return ok({ model: (await docs.get(key)).id });
  }
  const d = await docs.get(key);
  if (!d) return unavailable;
  d.at = Date.now();
  const { chat, frame } = d;
  if (op === 'transcript') {
    if (d.active) return unavailable;
    const view = chat.read(frame, { kind: 'view' });
    const ref = {
      scopeEpoch: view.scopeEpoch,
      viewEpoch: view.viewEpoch,
      conversationId: view.selectedConversationId,
    };
    const messages = [];
    const listing = chat.read(frame, { ...ref, kind: 'turns', offset: 0 });
    if (!listing || listing.nextOffset != null) return unavailable;
    for (const turn of listing.turns) {
      if (turn.status !== 'completed') continue;
      let prompt = '',
        answer = '',
        cursor = { segment: 0, offset: 0 };
      for (let i = 0; i < 128; i++) {
        const part = chat.read(frame, { ...ref, kind: 'text', runId: turn.runId, cursor });
        if (!part) return unavailable;
        for (const chunk of part.chunks) {
          if (chunk.kind === 'prompt') prompt += chunk.text;
          if (chunk.kind === 'text') answer += chunk.text;
        }
        if (part.caughtUp) break;
        if (i === 127 || !part.nextCursor) return unavailable;
        cursor = part.nextCursor;
      }
      if (!prompt || !answer) return unavailable;
      messages.push({ role: 'user', content: prompt }, { role: 'assistant', content: answer });
    }
    return ok({ messages, model: d.id });
  }
  if (op === 'read') {
    if (!main.parseReadInput(arg)) return unavailable;
    const value = chat.read(frame, arg);
    return value ? ok(value) : unavailable;
  }
  if (op === 'new') {
    if (!main.parseNewConversationInput(arg) || d.active) return unavailable;
    return ok(await chat.newConversation(frame, arg));
  }
  if (op !== 'submit' || !main.parseSubmitInput(arg)) return unavailable;
  if (
    d.active ||
    d.issued >= 64 ||
    arg.modelChoiceId !== d.id ||
    arg.thinking !== 'off' ||
    arg.webSearch ||
    arg.taskMode ||
    arg.vaultSearch === true ||
    arg.resources ||
    arg.attachmentIds ||
    arg.slashResources ||
    arg.connectorIds ||
    arg.retryRunId
  )
    return ok({ accepted: false, error: d.active ? 'busy' : 'admission' });
  let controller,
    cancelled = false;
  const job = {
    stream: new ReadableStream({
      start(c) {
        controller = c;
      },
      cancel() {
        cancelled = true;
      },
    }),
  };
  const ready = new Promise((resolve) => (job.ready = resolve));
  d.active = job;
  let timer;
  try {
    const reply = await chat.submitWithHistory(frame, arg);
    if (!reply.accepted) return ok(reply);
    const infer = await Promise.race([
      ready,
      new Promise((resolve) => (timer = setTimeout(resolve, 1500))),
    ]);
    if (!infer) return ok(reply); // duplicate intents never dispatch again
    d.issued++;
    send({ result: ok(reply), infer });
    let total = 0;
    await new Promise((resolve, reject) => {
      socket.on('data', (chunk) => {
        try {
          total += chunk.length;
          if (total > 4 * 1024 * 1024) throw Error('stream limit');
          if (!cancelled) controller.enqueue(chunk);
        } catch (e) {
          reject(e);
        }
      });
      socket.once('end', resolve);
      socket.once('close', () => reject(Error('closed')));
      socket.resume();
    });
    if (!cancelled) controller.close();
    for (let i = 0; i < 50; i++) {
      const turn = chat.read(frame, {
        kind: 'turns',
        scopeEpoch: arg.scopeEpoch,
        viewEpoch: arg.viewEpoch,
        conversationId: arg.conversationId,
        offset: 0,
      });
      if (
        turn?.turns.some(
          (t) => t.runId === reply.receipt.runId && t.status !== 'running' && t.status !== 'submitting',
        )
      )
        break;
      await new Promise((r) => setTimeout(r, 10));
    }
    return ok({ finished: true });
  } finally {
    clearTimeout(timer);
    try {
      controller.error(Error('retired'));
    } catch {}
    d.active = null;
  }
}
async function serve(socket) {
  socket.on('error', () => socket.destroy());

  const incomplete = () => socket.destroy();
  socket.once('end', incomplete);
  socket.setTimeout(65000, () => socket.destroy());
  const send = (packet) => socket.write(JSON.stringify(packet) + '\n');
  try {
    const chunks = [];
    let size = 0;
    for (;;) {
      const incoming = once(socket, 'data');
      socket.resume();
      const [chunk] = await incoming;
      socket.pause();
      size += chunk.length;
      if (size > 12 * 1024 * 1024) throw Error('limit');
      chunks.push(chunk);
      if (chunk.at(-1) === 10) break;
    }
    socket.off('end', incomplete);
    const req = JSON.parse(Buffer.concat(chunks));
    const result = await handle(req, socket, send);
    send({ result });
  } catch {
    if (!socket.destroyed) send({ result: unavailable });
  } finally {
    socket.end();
  }
}
const path = process.argv[2] || '/ipc/main.sock';
if (fs.existsSync(path) && fs.lstatSync(path).isSocket()) fs.unlinkSync(path);
const server = net.createServer({ allowHalfOpen: true }, serve);
server.maxConnections = 32;
server.listen(path, () => {
  // The private setgid directory assigns the console group to each new socket.
  fs.chmodSync(path, 0o660);
  console.log('TiinyOS main ready', process.version, process.arch);
});
