/* Private tiinyOS 1.1.1 renderer bridge. No native IPC or device credentials. */
(() => {
  'use strict';
  const base = '/models/store/';
  const ok = value => ({ok: true, value});
  const unavailable = async () => ({ok: false, error: 'unavailable'});
  const subscribe = () => () => {};
  const layout = {sidebarExpanded: true, revision: 1};
  let mode = 'system';
  try { mode = localStorage.getItem('pocket-console.theme') || mode; } catch {}
  const resolved = ['dark','light'].includes(mode) ? mode : matchMedia('(prefers-color-scheme: dark)').matches ? 'dark' : 'light';
  const appearance = {mode, resolved};
  document.documentElement.setAttribute('data-theme',resolved);
  // randomUUID is unavailable on a plain LAN origin.
  function uuid() {
    const bytes = crypto.getRandomValues(new Uint8Array(16));
    bytes[6] = (bytes[6] & 15) | 64;
    bytes[8] = (bytes[8] & 63) | 128;
    const hex = Array.from(bytes, b => b.toString(16).padStart(2, '0')).join('');
    return hex.replace(/(.{8})(.{4})(.{4})(.{4})(.{12})/, '$1-$2-$3-$4-$5:0000000000000001');
  }
  let publication = 0, revision = 0, state, stream, flight;
  async function read(url, options) {
    const response = await fetch(url, {mode: 'same-origin', redirect: 'error', cache: 'no-store', ...options});
    if (!response.ok || !response.headers.get('content-type')?.includes('application/json')) throw Error('Request rejected');
    return response.json();
  }
  function refresh() {
    if (!flight) flight = read(base + 'state').then(data => {
      for (const row of [...data.installed, ...data.online]) row.label ||= row.id;
      state = data;
      revision++;
      return data;
    }).catch(err => { state = undefined; revision++; throw err; }).finally(() => { flight = undefined; });
    return flight;
  }
  const choices = data => data.installed.map(row => ({modelId: row.id, model: {
    id: row.id, label: `${row.label} — ${row.status}`, name: row.label, displayName: row.label,
    installation: 'installed', runtime: row.resident ? 'running' : 'stopped'
  }, owned: {}}));
  async function getModels() {
    try {
      const data = await refresh();
      return ok({revision, generation: 1, availability: 'connected', catalogStatus: 'ready',
        runtimeStatus: data.blocked ? 'unavailable' : 'available', choices: choices(data)});
    } catch { return unavailable(); }
  }
  async function publish(current, fetchState = true) {
    try { if (fetchState) await refresh(); } catch { /* publish unavailable, not a successful empty catalog */ }
    if (stream !== current) return;
    const controls = current.controls;
    const query = (controls.query || '').trim().toLowerCase();
    const rows = (state?.online || []).filter(row => row.label.toLowerCase().includes(query))
      .map(row => ({rowId: uuid(), data: {label: row.label}}));
    current.receive(ok(JSON.stringify({v: 1, kind: 'snapshot', streamId: current.id,
      interestId: current.interest, contextId: current.context, revision: ++publication, controlsVersion: current.version, controls,
      directory: !state || state.onlineError ? {status: 'unavailable'} : {
        status: 'ready', publication: {kind: 'full', publicationId: uuid(), rows}
      }, categories: {status: 'ready', data: []},
      groups: rows.length ? [{kind: 'other', showHeading: false, rowIds: rows.map(row => row.rowId)}] : [],
      categoryOptions: {options: [{filter: {kind: 'all'}, label: 'All types'}], overflow: false}
    })));
  }
  window.tiinyDesktop = new Proxy({windowRole: 'workspace', platform: 'linux', initialAppearance: appearance,
    modelDownloads: undefined, webAgentDownloads: undefined, clientBackup: undefined,
    storeImages: {acquireModelStoreImage: unavailable, releaseModelStoreImage() {}, acknowledgeModelStoreImageDelivery() {}, onModelStoreImageRetired: subscribe},
    initialWorkspaceLayout: layout, getAppearance: async () => ok(appearance), getWorkspaceLayout: async () => ok(layout),
    getModels, getModelManagement: async () => {
      const result = await getModels();
      return result.ok ? ok({generation: 1, revision, entries: result.value.choices}) : result;
    },
    openModelStore(controls, receive) {
      const current = {controls, receive, id: uuid(), interest: uuid(), context: uuid(), version: 1};
      stream = current;
      void publish(current);
      return () => { if (stream === current) stream = undefined; };
    },
    readModelStore: unavailable, setModelStoreControls: unavailable, resolveModelStoreRow: unavailable,
    acknowledgeModelStoreView() {},
  }, {get(target, key) {
    if (Object.hasOwn(target, key)) return target[key];
    return typeof key === 'string' && key.startsWith('on') ? subscribe : unavailable;
  }});
  if (location.hash !== '#/model-store') location.replace(base + '#/model-store');

  // Keep the desktop catalog in its own viewport. Commands go through the
  // existing confirmation route and never depend on vendor DOM row order.
  addEventListener('DOMContentLoaded', () => {
    const root = document.getElementById('root');
    const panel = document.createElement('main');
    panel.className = 'pocket-store-controls';
    panel.innerHTML = `<nav><strong>TiinyOS</strong><a href="/">Overview</a>
      <a href="/models/store/" aria-current="page">Models</a><a href="/apps">Apps</a>
      <a href="/network">Network</a><a href="/settings">Settings</a></nav>
      <section><header><div><button aria-pressed="true">Discover</button><button aria-pressed="false">Owned</button></div>
      <input type="search" placeholder="Search models" aria-label="Search models"><button id="refresh">Refresh</button></header>
      <p role="status"></p><ul></ul><footer><a href="/models">Controls</a><a href="/models#model-store">Downloads</a>
      <a href="/models/imports">Import</a><a href="/models/benchmarks">Benchmarks</a></footer></section>`;
    document.body.append(panel);
    const status = panel.querySelector('[role=status]');
    const rows = panel.querySelector('ul');
    const reload = panel.querySelector('#refresh');
    const search = panel.querySelector('input');
    const tabs = panel.querySelectorAll('header div button');
    let busy = false, owned = false, fallback = false;
    // A renderer version mismatch must not leave an empty browser page.
    const checkCatalog = () => setTimeout(() => {
      if (!root.hidden && !root.querySelector('.model-store-row-name')) {
        fallback = true;
        render();
      }
    }, 1800);
    root.addEventListener('click', event => {
      const title = event.target.closest('.model-store-row')?.querySelector('.model-store-row-name');
      if (!title) return;
      event.preventDefault();
      event.stopPropagation();
      search.value = title.textContent.trim();
      render();
    }, true);
    const small = matchMedia('(max-width: 760px)');
    function render() {
      const query = search.value.trim().toLowerCase();
      const nativeList = !fallback && !owned && !small.matches && !query && state?.online.length && !state.onlineError;
      root.hidden = !nativeList;
      rows.hidden = !!nativeList;
      rows.replaceChildren();
      reload.disabled = busy;
      tabs.forEach((tab, i) => tab.setAttribute('aria-pressed', String(i === Number(owned))));
      if (nativeList) { checkCatalog(); return; }
      for (const row of (owned ? state?.installed : state?.online) || []) {
        if (!row.label.toLowerCase().includes(query) && !row.id.toLowerCase().includes(query)) continue;
        const li = document.createElement('li');
        const name = document.createElement('div');
        name.textContent = row.label;
        const detail = document.createElement('small');
        detail.textContent = row.id;
        if (owned) {
          const residency = row.status === 'unknown' ? 'Status unknown' :
            row.resident ? 'Loaded' : row.status === 'absent' ? 'Not loaded' : row.status || 'Status unknown';
          detail.textContent = residency + (row.id === row.label ? '' : ' · ' + row.id);
        }
        name.append(detail);
        li.append(name);
        if (!owned) {
          const link = document.createElement('a');
          link.textContent = 'View';
          link.href = '/models?' + new URLSearchParams({q: row.id}) + '#model-store';
          li.append(link);
        }
        if (row.action) {
          const button = document.createElement('button');
          button.textContent = row.action === 'load' ? 'Load' : 'Unload';
          button.disabled = busy;
          button.onclick = () => operate(row);
          li.append(button);
        }
        rows.append(li);
      }
      if (state && !rows.children.length) rows.textContent = 'No matching models.';
    }
    async function update(message) {
      busy = true; render();
      try {
        const data = await refresh();
        status.textContent = [message, data.blocked, data.pending ? 'Model operation pending. Refresh to check residency.' : '', data.onlineError].filter(Boolean).join(' ') || 'Device state refreshed.';
        if (stream && message) void publish(stream, false);
      } catch { status.textContent = `${message || ''} Live state unavailable. Sign in again or return to Console Models.`; }
      finally { busy = false; render(); }
    }
    async function operate(row) {
      if (busy || !confirm(`${row.action === 'load' ? 'Load' : 'Unload'} ${row.label}?`)) return;
      busy = true; render();
      let message = 'Request submitted to Pocket model controls.';
      try {
        const accept = {Accept: 'application/json'};
        const query = new URLSearchParams({area: 'models', id: row.id, action: row.action});
        const ticket = await read('/controls/confirm?' + query, {headers: accept});
        await read('/controls/action', {method: 'POST', headers: accept, body: new URLSearchParams(ticket)});
      } catch { message = 'Operation rejected or outcome unverified. No automatic retry was made.'; }
      await update(message);
    }
    tabs.forEach((tab, i) => tab.onclick = () => { owned = !!i; render(); });
    small.addEventListener('change', render);
    search.oninput = render;
    reload.onclick = () => update('Device state refreshed.');
    void update();
  });
})();
