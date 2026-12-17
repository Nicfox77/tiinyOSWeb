'use strict';
(() => {
  const el = (id) => document.getElementById(id);
  const id = el('guest').textContent;
  const csrf = document.querySelector('meta[name=csrf]').content;
  const term = new Terminal({
    cursorBlink: true,
    scrollback: 3000,
    fontSize: innerWidth < 600 ? 12 : 15,
    fontFamily: 'ui-monospace, SFMono-Regular, Menlo, Consolas, monospace',
    theme: { background: '#101216', foreground: '#e4e9ef', cursor: '#a5f3cf' },
    allowProposedApi: false,
  });
  const fit = new FitAddon.FitAddon();
  term.loadAddon(fit);
  term.open(el('terminal'));
  const encoder = new TextEncoder();
  let active;
  const resize = () => {
    if (el('terminal').clientWidth > 100) fit.fit();
  };
  new ResizeObserver(resize).observe(el('terminal'));
  resize();
  function state(message, live = false) {
    el('state').textContent = message;
    el('state').toggleAttribute('data-live', live);
    el('connect').disabled = !!active;
    el('disconnect').disabled = !active;
  }
  async function send(s, action, data = '', keepalive = false) {
    const body = new URLSearchParams({
      csrf,
      id,
      nonce: s.nonce,
      action,
      data,
      cols: Math.min(500, Math.max(10, term.cols)),
      rows: Math.min(240, Math.max(2, term.rows)),
    });
    const r = await fetch('/desktop/guest', {
      method: 'POST',
      mode: 'same-origin',
      redirect: 'error',
      body,
      keepalive,
      signal: AbortSignal.timeout(28000),
    });
    if (!r.ok) throw Error();
    return r.json();
  }
  function close(message) {
    const s = active;
    active = null;
    state(message);
    if (!s) return;
    clearTimeout(s.timer);
    send(s, 'close', '', true).catch(() => {});
  }
  function schedule(s, delay) {
    clearTimeout(s.timer);
    s.timer = setTimeout(() => pump(s), delay);
  }
  async function pump(s) {
    if (active !== s || s.busy) return;
    s.busy = true;
    try {
      const input = s.queue.splice(0, 16384);
      const result = await send(s, 'poll', input.length ? btoa(String.fromCharCode(...input)) : '');
      if (active !== s) return;
      if (result.data) {
        const bytes = Uint8Array.from(atob(result.data), (c) => c.charCodeAt(0));
        await new Promise((resolve) => term.write(bytes, resolve));
      }
      if (result.ended) {
        close('Shell exited');
        return;
      }
      s.busy = false;
      s.idle = input.length || result.data ? 0 : Math.min(8, s.idle + 1);
      schedule(s, s.queue.length ? 0 : document.hidden ? 1250 : 15 + s.idle * 40);
    } catch {
      if (active === s) close('Connection lost. Check guest status before reconnecting.');
    }
  }
  function input(data) {
    if (!active) return;
    const bytes = encoder.encode(data);
    if (active.queue.length + bytes.length > 65536) {
      state('Paste too large. Use Files to upload.', true);
      return;
    }
    for (const b of bytes) active.queue.push(b);
    if (!active.busy) schedule(active, 0);
  }
  term.onData(input);
  for (const b of document.querySelectorAll('[data-key]'))
    b.onclick = () => {
      const k = b.dataset.key;
      input(Number(k) ? String.fromCharCode(Number(k)) : '\x1b[' + k);
      term.focus();
    };
  el('connect').onclick = async () => {
    if (active) return;
    const s = (active = {
      nonce: crypto.randomUUID().replaceAll('-', ''),
      idle: 0,
      busy: true,
      queue: [],
    });
    state('Connecting…');
    term.reset();
    resize();
    try {
      await send(s, 'open');
      if (active !== s) {
        send(s, 'close').catch(() => {});
        return;
      }
      state('Connected', true);
      term.focus();
      s.busy = false;
      pump(s);
    } catch {
      if (active === s) close('Could not connect. Check browser access and login.');
    }
  };
  el('disconnect').onclick = () => close('Disconnected');
  window.addEventListener('pagehide', () => close('Disconnected'));
  document.addEventListener('visibilitychange', () => {
    if (active && !active.busy) schedule(active, 0);
  });
  term.writeln('Connect to a root shell inside ' + id + '.');
  term.writeln('Closing this tab ends the shell. Use a service for persistent agents.');
})();
