// Browser host for the private TiinyOS preload. No Electron or general IPC endpoint.
window.installPocketDesktop = (start, stats) => {
  'use strict';
  delete window.installPocketDesktop;
  if (!location.hash) history.replaceState(null, '', '#/dashboard');
  const ok = (value) => ({ ok: true, value });
  const unavailable = { ok: false, error: 'unavailable' };
  const entry = {
    revision: 1,
    authorityGeneration: 1,
    targetGeneration: 1,
    workspaceSessionGeneration: 1,
    sessionReady: true,
    page: 'workspace',
    phase: 'idle',
    target: { id: 'pocket', name: 'Tiiny Pocket', local: true },
    profile: { name: 'Administrator', avatarId: null },
    cooldownSeconds: 0,
    notice: null,
    fieldError: null,
  };
  const layout = { revision: 1, sidebarExpanded: innerWidth > 760, fullscreen: false };
  const prefs = matchMedia('(prefers-color-scheme: dark)');
  let preference = localStorage.getItem('pocket-console.theme') || 'system';
  const appearance = () => ({
    preference,
    resolved: preference === 'system' ? (prefs.matches ? 'dark' : 'light') : preference,
  });
  const listeners = new Map();
  function emit(channel, value) {
    for (const f of listeners.get('tiinyos:' + channel) || []) f(null, structuredClone(value));
  }
  prefs.addEventListener('change', () => emit('appearance:changed', appearance()));
  async function read(path) {
    const r = await fetch(path, { mode: 'same-origin', redirect: 'error', cache: 'no-store' });
    if (!r.ok || !r.headers.get('content-type')?.includes('application/json'))
      throw Error('Unavailable');
    return r.json();
  }
  const nonce = uuid().slice(0, 36).replaceAll('-', '');
  async function main(op, arg = null) {
    const response = await fetch('/desktop/main', {
      method: 'POST',
      mode: 'same-origin',
      redirect: 'error',
      cache: 'no-store',
      body: new URLSearchParams({
        csrf: document.querySelector('meta[name=csrf]').content,
        document: nonce,
        op,
        arg: JSON.stringify(arg),
      }),
    });
    if (!response.ok || !response.headers.get('content-type')?.includes('application/x-ndjson'))
      throw Error('Main unavailable');
    if (response.headers.get('X-Pocket-Partial') === 'true')
      document.dispatchEvent(new Event('pocket-partial-storage'));
    const reader = response.body.pipeThrough(new TextDecoderStream()).getReader();
    let pending = '';
    async function line() {
      while (!pending.includes('\n')) {
        const chunk = await reader.read();
        if (chunk.done) return null;
        pending += chunk.value;
      }
      const end = pending.indexOf('\n');
      const result = JSON.parse(pending.slice(0, end));
      pending = pending.slice(end + 1);
      return result;
    }
    const first = await line();
    if (op === 'submit' && first?.value?.accepted) {
      const timer = setInterval(refreshChat, 450);
      line()
        .catch(() => null)
        .finally(() => {
          clearInterval(timer);
          refreshChat();
        });
    } else if (op === 'new' && first?.value?.accepted) refreshChat();
    return first || unavailable;
  }
  let lastRevision = -1;
  async function refreshChat() {
    try {
      const { value } = await main('read', { kind: 'view' });
      if (!value || value.revision <= lastRevision) return;
      const { scopeEpoch, viewEpoch, revision } = value;
      lastRevision = revision;
      emit('ordinary-chat:changed', { scopeEpoch, viewEpoch, revision });
    } catch {}
  }
  // Bind once so a failed submission can never be replayed through the fallback.
  let binding;
  function bindChat() {
    return (binding ??= main('open')
      .then((r) => r.ok)
      .catch(() => false));
  }
  async function storage(arg) {
    const result = await main('storage', arg).catch(() => null);
    if (result?.ok) return result;
    const { section, value, partial } = await read('/desktop/report/' + arg);
    if (partial) document.dispatchEvent(new Event('pocket-partial-storage'));
    return ok({ section, value });
  }
  async function dashboard(start) {
    const original = await main('dashboard', start).catch(() => null);
    if (original?.ok) return original;
    const result = { weekStart: start, week: [], agents: [], sections: {} };
    await Promise.all(
      ['week', 'agents'].map(async (key) => {
        try {
          const data = await read(
            '/desktop/usage?start=' + encodeURIComponent(start) + '&section=' + key,
          );
          result[key] =
            key === 'week'
              ? stats.parseWeeklyStatistics(data, start)
              : stats.parseAgentStatistics(data);
          result.sections[key] = { status: 'ready', acceptedAt: Date.now() };
        } catch {
          result.sections[key] = { status: 'failed' };
        }
      }),
    );
    return ok(result);
  }
  let presentation = { revision: 0, request: 0, open: false };
  function settings(open, shortcut) {
    presentation = {
      revision: presentation.revision + 1,
      request: presentation.request + Number(open),
      open,
      shortcut,
    };
    emit('settings:presentation-changed', presentation);
    emit('window:settings-visibility-changed', { revision: presentation.revision, visible: open });
    return ok(true);
  }
  function uuid() {
    const bytes = crypto.getRandomValues(new Uint8Array(16));
    bytes[6] = (bytes[6] & 15) | 64;
    bytes[8] = (bytes[8] & 63) | 128;
    const hex = Array.from(bytes, (b) => b.toString(16).padStart(2, '0')).join('');
    return hex.replace(/(.{8})(.{4})(.{4})(.{4})(.{12})/, '$1-$2-$3-$4-$5:0000000000000001');
  }
  const streamId = uuid();
  let store,
    storeRevision = 0,
    catalog;
  async function models() {
    if (!catalog)
      catalog = read('/models/store/state').finally(() => {
        catalog = null;
      });
    return catalog;
  }
  async function storeRequest(text) {
    const req = JSON.parse(text);
    if (req.op === 'prepare') {
      store = {
        v: 1,
        streamId,
        interestId: uuid(),
        contextId: uuid(),
        controlsVersion: 1,
        controls: req.controls,
      };
      return ok(
        JSON.stringify({
          v: 1,
          kind: 'ticket',
          streamId,
          interestId: store.interestId,
          intentSeq: req.intentSeq,
        }),
      );
    }
    if (!store || req.interestId !== store.interestId) return unavailable;
    if (req.controls)
      Object.assign(store, { controls: req.controls, controlsVersion: req.controlsVersion });
    const original = await main('catalog', '').catch(() => null);
    const data = original?.ok ? { online: original.value } : await models();
    if (req.interestId !== store.interestId) return unavailable;
    const query = store.controls.query.toLowerCase().trim();
    const rows = data.online
      .filter((r) => (r.label || r.id).toLowerCase().includes(query))
      .map((r) => ({ rowId: uuid(), data: original?.ok ? r : { label: r.label || r.id } }));
    return ok(
      JSON.stringify({
        ...store,
        kind: 'snapshot',
        revision: ++storeRevision,
        directory: data.onlineError
          ? { status: 'unavailable' }
          : { status: 'ready', publication: { kind: 'full', publicationId: uuid(), rows } },
        categories: { status: 'ready', data: [] },
        groups: rows.length
          ? [{ kind: 'other', showHeading: false, rowIds: rows.map((r) => r.rowId) }]
          : [],
        categoryOptions: {
          options: [{ filter: { kind: 'all' }, label: 'All types' }],
          overflow: false,
        },
      }),
    );
  }
  const services = window.createPocketServices({ main, read });
  const chat = window.createPocketChat({ ok, unavailable, read, emit });
  async function modelSnapshot() {
    const [data, session] = await Promise.all([models(), chat.loadModels().catch(() => null)]);
    const live = new Map(session?.choices.map((choice) => [choice.modelId, choice]));
    const choices = data.installed.map((row) => {
      const ready = live.get(row.id);
      const model = ready?.model || {
        id: row.id,
        installation: 'installed',
        purpose: 'unknown',
        runtime: row.resident ? 'running' : row.status === 'unknown' ? 'unknown' : 'stopped',
        capabilities: { text: 'unknown', tools: 'unknown', thinking: 'unknown', image: 'unknown' },
      };
      return { modelId: row.id, owned: {}, model: { ...model, label: row.label || row.id } };
    });
    const selectedId = choices.some((c) => c.modelId === session?.selectedId)
      ? session.selectedId
      : null;
    return {
      revision: session?.revision || 1,
      generation: 1,
      availability: 'connected',
      catalogStatus: 'ready',
      runtimeStatus: session ? 'available' : 'unavailable',
      choices,
      selectedId,
    };
  }
  let resourceRevision = 0,
    resourceFlight;
  function resources() {
    if (!resourceFlight)
      resourceFlight = read('/desktop/resources')
        .then((data) => {
          const sections = {};
          for (const key of ['npu', 'soc', 'ram']) {
            const percent = data[key];
            if (!Number.isFinite(percent) || percent < 0 || percent > 100) return unavailable;
            sections[key] = { percent, acceptedAt: Date.now(), state: 'fresh' };
          }
          return ok({
            scope: 'pocket',
            revision: ++resourceRevision,
            status: 'ready',
            pending: false,
            sections,
          });
        })
        .finally(() => {
          resourceFlight = null;
        });
    return resourceFlight;
  }
  setInterval(async () => {
    if (document.hidden || !listeners.get('tiinyos:device-resources:changed')?.size) return;
    try {
      const r = await resources();
      if (r.ok) emit('device-resources:changed', r.value);
    } catch {}
  }, 10000);
  async function firmware(status) {
    const f = await read('/firmware/status');
    if (!f.Reachable || !f.Installed) return unavailable;
    if (status)
      return ok({
        checkAvailable: true,
        checkpoint: f.Pending || f.Active ? 'unavailable' : 'none',
        ...(f.UpdateAvailable && f.Available
          ? { deviceUpdate: { phase: 'available', target: f.Available } }
          : {}),
      });
    return ok({
      revision: 1,
      generation: 1,
      observation: { status: 'candidate', profile: 'version-catalog', currentVersion: f.Installed },
    });
  }
  async function details() {
    const { serial, ...metadata } = await read('/desktop/details');
    if (!serial) return unavailable;
    return ok({
      revision: 1,
      generation: 1,
      identity: { status: 'current', serial, connection: 'unknown' },
      metadata: {
        status: 'candidate',
        value: Object.fromEntries(Object.entries(metadata).filter(([, v]) => v)),
      },
      accountName: { status: 'empty' },
    });
  }
  let wifiFlight;
  async function wifi(channel, view) {
    if (!wifiFlight) wifiFlight = read('/desktop/report/wifi').finally(() => (wifiFlight = null));
    const data = await wifiFlight;
    if (channel === 'tiinyos:networks:status') {
      if (data.is_connected && !Number.isFinite(data.signal_strength)) return unavailable;
      return ok({
        ethernetConnected: false,
        wifiConnected: data.is_connected,
        signalStrength: data.signal_strength ?? 0,
      });
    }
    const snapshot = {
      enabled: data.enabled,
      connected: data.is_connected ? data.connected_wifi_name : null,
      radioReadFailed: false,
      readHealth: 'partial',
      rows: [],
      busy: null,
      target: null,
      dialog: null,
      feedback: null,
    };
    return ok(
      channel === 'tiinyos:workspace-wifi:read' ? snapshot : { view, revision: 1, snapshot },
    );
  }
  // The original preload verifies a raster envelope and constructs its own
  // object URL. Only cached, re-encoded images can cross this boundary.
  const captions = new Map();
  const receipt = () =>
    Array.from(crypto.getRandomValues(new Uint8Array(32)), (x) =>
      x.toString(16).padStart(2, '0'),
    ).join('');
  let available;
  async function agents(arg) {
    const reply = await main('agents', arg);
    const catalog = reply.value?.value;
    if (catalog) {
      for (const app of catalog.apps)
        for (const ref of [app.icon, app.smallIcon, ...app.screenshots])
          if (ref) captions.set(ref, app.name);
      for (const item of catalog.promotions) captions.set(item.image, 'TiinyOS');
    }
    return reply;
  }
  async function artwork({ reference: ref, requestId, v, use }) {
    const title = captions.get(ref);
    if (!title || !crypto.subtle)
      return { payload: { v, requestId, ok: false, reason: 'unavailable' } };
    const hash = Array.from(
      new Uint8Array(await crypto.subtle.digest('SHA-256', new TextEncoder().encode(ref))),
      (x) => x.toString(16).padStart(2, '0'),
    ).join('');
    const file = 'agent-' + hash + '.webp';
    const names = await (available ??= read('/desktop/artwork').catch(() => []));
    let blob;
    if (names.includes(file)) {
      const r = await fetch('/desktop/assets/' + file, { redirect: 'error', mode: 'same-origin' });
      if (r.ok) blob = await r.blob();
    }
    if (!blob) {
      const canvas = document.createElement('canvas');
      const icon = use === 'icon';
      canvas.width = icon ? 128 : 840;
      canvas.height = icon ? 128 : 320;
      const ctx = canvas.getContext('2d');
      const hue = parseInt(hash.slice(0, 4), 16) % 360;
      ctx.fillStyle = 'hsl(' + hue + ' 48% 92%)';
      ctx.fillRect(0, 0, canvas.width, canvas.height);
      ctx.fillStyle = 'hsl(' + hue + ' 42% 28%)';
      ctx.font = '600 ' + (icon ? 56 : 30) + 'px system-ui';
      ctx.textAlign = 'center';
      ctx.textBaseline = 'middle';
      ctx.fillText(
        icon ? title.slice(0, 2) : title,
        canvas.width / 2,
        canvas.height / 2,
        canvas.width * 0.9,
      );
      blob = await new Promise((resolve) => canvas.toBlob(resolve));
    }
    const img = await createImageBitmap(blob);
    const { width, height } = img;
    img.close();
    return {
      payload: {
        v,
        requestId,
        ok: true,
        leaseId: requestId,
        width,
        height,
        mime: blob.type,
        bytes: new Uint8Array(await blob.arrayBuffer()),
      },
      rawReceipt: receipt(),
      deliveryReceipt: receipt(),
    };
  }
  function dispatch(channel, arg, extra) {
    switch (channel) {
      case 'tiinyos:auto-power:observe':
      case 'tiinyos:auto-power:read':
      case 'tiinyos:auto-power:write':
        return services.ac(arg, extra);
      case 'tiinyos:auto-power:release':
        return ok(true);
      case 'tiinyos:device-power:read':
      case 'tiinyos:device-power:start':
        return services.devicePower(extra);
      case 'tiinyos:appearance:initial':
      case 'tiinyos:appearance:get':
        return ok(appearance());
      case 'tiinyos:appearance:set':
        if (!['dark', 'light', 'system'].includes(arg)) return unavailable;
        preference = arg;
        localStorage.setItem('pocket-console.theme', arg);
        emit('appearance:changed', appearance());
        return ok(appearance());
      case 'tiinyos:entry:initial':
      case 'tiinyos:entry:get':
        return ok(entry);
      case 'tiinyos:window:initial':
        return ok({ workspaceLayout: layout });
      case 'tiinyos:window:layout':
        return ok({ ...layout });
      case 'tiinyos:window:sidebar':
        layout.sidebarExpanded = arg;
        layout.revision++;
        emit('window:layout-changed', layout);
        return ok(true);
      case 'tiinyos:window:settings':
        return settings(true, arg);
      case 'tiinyos:settings:close':
        return settings(false);
      case 'tiinyos:settings:presentation':
        return ok(presentation);
      case 'tiinyos:window:settings-visibility':
        return ok({ revision: presentation.revision, visible: presentation.open });
      case 'tiinyos:window:settings-presented':
        return ok(true);
      case 'tiinyos:app-info':
        return ok({
          version: '1.1.1',
          platform: 'linux',
          processArchitecture: 'arm64',
          nativeArchitecture: 'arm64',
        });
      case 'tiinyos:presence:read':
        return ok(null);
      case 'tiinyos:agent-catalog:read':
        return agents(arg);
      case 'tiinyos:agent-artwork:acquire':
        return artwork(arg);
      case 'tiinyos:vault-knowledge:read':
        return main('vault', arg);
      case 'tiinyos:agent-catalog:cancel':
      case 'tiinyos:vault-knowledge:cancel':
        return ok(true);
      case 'tiinyos:device-details:copy-serial':
        return details().then((r) =>
          r.ok
            ? navigator.clipboard.writeText(r.value.identity.serial).then(() => ok(true))
            : unavailable,
        );
      case 'tiinyos:device-details:refresh':
        return details().then((r) => {
          if (r.ok) emit('device-details:changed', r.value);
          return ok(r.ok);
        });
      case 'tiinyos:dashboard:read':
        return dashboard(arg);
      case 'tiinyos:model-store:prepare':
      case 'tiinyos:model-store:activate':
      case 'tiinyos:model-store:read':
      case 'tiinyos:model-store:controls':
        return storeRequest(arg);
      case 'tiinyos:models:management':
        return modelSnapshot().then((snapshot) => ok({ generation: 1, entries: snapshot.choices }));
      case 'tiinyos:models:read':
      case 'tiinyos:models:refresh':
        return modelSnapshot().then(ok);
      case 'tiinyos:storage-space:read':
        if (!['overview', 'agents', 'models'].includes(arg)) return unavailable;
        return storage(arg);
      case 'tiinyos:storage-space:open-models':
        services.models();
        return ok(true);
      case 'tiinyos:settings-wifi:attach':
      case 'tiinyos:workspace-wifi:read':
      case 'tiinyos:networks:status':
        return wifi(channel, arg);
      case 'tiinyos:settings-wifi:release':
      case 'tiinyos:workspace-wifi:close':
        return ok(true);
      case 'tiinyos:workspace-wifi:action':
      case 'tiinyos:settings-wifi:command':
        services.panel('/network/wifi');
        return unavailable;
      case 'tiinyos:networks:open':
        services.panel('/network');
        return ok(true);
      case 'tiinyos:clipboard:write-text':
        return navigator.clipboard.writeText(arg).then(() => ok(true));
      case 'tiinyos:ordinary-chat:read':
        return chat.inspect(arg);
      case 'tiinyos:ordinary-chat:new-conversation':
        return chat.command(arg, true);
      case 'tiinyos:ordinary-chat:submit':
        return chat.command(arg, false);
      case 'tiinyos:device-resources:acquire':
      case 'tiinyos:device-resources:read':
      case 'tiinyos:device-resources:retry':
        return resources();
      case 'tiinyos:device-resources:visibility':
        return ok(true);
      case 'tiinyos:device-details:demand':
        return ok(true);
      case 'tiinyos:device-details:get':
        return details();
      case 'tiinyos:device-version:get':
        return firmware(false);
      case 'tiinyos:device-version:refresh':
        return firmware(false).then((r) => {
          if (r.ok) emit('device-version:changed', r.value);
          return ok(r.ok);
        });
      case 'tiinyos:upgrade:settings-status':
        return firmware(true);
      case 'tiinyos:upgrade:check-release':
      case 'tiinyos:upgrade:device-action':
        services.firmware(channel === 'tiinyos:upgrade:check-release');
        return unavailable;
      default:
        return unavailable;
    }
  }
  const ipcRenderer = {
    on(key, f) {
      if (!listeners.has(key)) listeners.set(key, new Set());
      listeners.get(key).add(f);
    },
    removeListener(key, f) {
      listeners.get(key)?.delete(f);
    },
    send() {},
    sendSync: dispatch,
    async invoke(...args) {
      try {
        const [channel, arg] = args;
        const op = new Map([
          ['tiinyos:ordinary-chat:read', 'read'],
          ['tiinyos:ordinary-chat:new-conversation', 'new'],
          ['tiinyos:ordinary-chat:submit', 'submit'],
        ]).get(channel);
        if (op === 'submit')
          return await services.submit(arg, async (input) =>
            (await bindChat()) ? main(op, input) : chat.command(input, false),
          );
        if (op && (await bindChat())) return await main(op, arg);
        return await dispatch(...args);
      } catch {
        return unavailable;
      }
    },
  };
  start(
    {
      ipcRenderer,
      webUtils: { getPathForFile: () => '' },
      contextBridge: {
        exposeInMainWorld(key, api) {
          if (key === 'tiinyDesktop') window.tiinyDesktop = api;
        },
      },
    },
    { argv: ['--tiiny-window=workspace'], platform: 'linux' },
  );
  addEventListener('DOMContentLoaded', () => {
    services.mount();
    bindChat().then((bound) => services.chatStatus(bound));
    const notice = document.createElement('div');
    notice.id = 'pocket-notice';
    notice.role = 'status';
    notice.hidden = true;
    document.body.append(notice);
    let timer;
    function explain(message) {
      notice.textContent = message;
      notice.hidden = false;
      clearTimeout(timer);
      timer = setTimeout(() => (notice.hidden = true), 5500);
    }
    document.addEventListener('pocket-partial-storage', () =>
      explain(
        'The Pocket reported partial storage information. Some categories may be incomplete.',
      ),
    );
    document.addEventListener(
      'click',
      (event) => {
        const button = event.target.closest('button,.knowledge-upload');
        if (services.intercept(button)) {
          event.preventDefault();
          event.stopImmediatePropagation();
          return;
        }
        const row = event.target.closest('.model-store-row');
        if (row && !event.target.closest('a')) {
          const label = row.querySelector('.model-store-row-name')?.textContent;
          if (label) {
            event.preventDefault();
            event.stopPropagation();
            services.models(label.trim());
          }
        }
      },
      true,
    );
  });
};
