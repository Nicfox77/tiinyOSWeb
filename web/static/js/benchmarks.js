/* Observe accepted benchmarks. Only the explicit form submit starts work. */
(function () {
  'use strict';
  function init() {
    const root = document.querySelector('[data-benchmarks-page]');
    if (!root || root.dataset.bound) return;
    root.dataset.bound = 'yes';
    const results = root.querySelector('[data-benchmark-results]');
    if (!results) return;
    const picker = root.querySelector('[data-benchmark-picker]');
    if (picker) {
      const choose = () => root.querySelectorAll('[data-benchmark-model]').forEach(panel => {
        panel.hidden = panel.dataset.benchmarkModel !== picker.value;
        panel.open = !panel.hidden;
      });
      picker.addEventListener('change', choose);
      choose();
    }
    let timer, request, disposed = false;
    const notice = root.querySelector('#benchmark-notice');
    async function refresh() {
      clearTimeout(timer);
      if (disposed || document.hidden || request || !document.contains(root)) return;
      // Preserve keyboard interaction with the comparison controls and stop form.
      if (results.contains(document.activeElement)) { timer = setTimeout(refresh, 2000); return; }
      request = new AbortController();
      try {
        const url = new URL('/benchmarks/state', location.origin);
        url.search = location.search;
        const response = await fetch(url, {cache: 'no-store', signal: request.signal});
        if (!response.ok || response.redirected || !(response.headers.get('Content-Type') || '').includes('text/html')) throw Error('Progress unavailable. Sign in again or refresh to inspect the existing run.');
        const html = await response.text();
        if (disposed || document.hidden || !document.contains(root)) return;
        const open = new Set(Array.from(results.querySelectorAll('details[open]'), d => d.id));
        results.innerHTML = html; // Authenticated, server-rendered, escaped templates.
        results.querySelectorAll('details').forEach(d => { d.open = open.has(d.id); });
        notice.textContent = '';
      } catch (error) {
        if (error.name !== 'AbortError' && !disposed) notice.textContent = error.message;
      } finally {
        request = null;
        if (!disposed && !document.hidden && results.querySelector('[data-benchmark-active]')?.dataset.benchmarkActive) timer = setTimeout(refresh, 2000);
      }
    }
    function visibility() {
      clearTimeout(timer);
      if (document.hidden) { if (request) request.abort(); }
      else refresh();
    }
    function dispose() {
      disposed = true;
      clearTimeout(timer);
      if (request) request.abort();
      document.removeEventListener('visibilitychange', visibility);
      document.removeEventListener('pocket:leave', dispose);
      window.removeEventListener('pagehide', dispose);
    }
    document.addEventListener('visibilitychange', visibility);
    document.addEventListener('pocket:leave', dispose);
    window.addEventListener('pagehide', dispose);
    if (results.querySelector('[data-benchmark-active]')?.dataset.benchmarkActive) timer = setTimeout(refresh, 2000);
  }
  document.addEventListener('pocket:screen', init);
  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', init);
  else init();
}());
