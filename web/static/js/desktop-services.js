'use strict';
// Browser-owned controls for features that normally require an Electron window.
window.createPocketServices = ({ main, read }) => {
  delete window.createPocketServices;
  const dialog = document.createElement('dialog');
  dialog.id = 'pocket-service';
  dialog.setAttribute('aria-labelledby', 'service-title');
  function element(tag, text, attributes = {}) {
    const el = document.createElement(tag);
    if (text != null) el.textContent = text;
    return Object.assign(el, attributes);
  }
  const title = element('h2', null, { id: 'service-title' });
  const status = element('p', '', { role: 'status' });
  const header = element('header');
  const close = element('button', 'Close', { onclick: () => dismiss(true) });
  header.append(title, close);
  dialog.append(header, status);
  let page, attachment, workspace;
  function dismiss(restoreFocus = false) {
    const previous = workspace;
    workspace = null;
    dialog.close();
    page?.remove();
    page = null;
    if (!previous) return;
    dialog.remove();
    dialog.removeAttribute('data-workspace');
    previous.trigger?.removeAttribute('aria-pressed');
    if (previous.selection?.isConnected && previous.content.dataset.route === previous.route)
      previous.selection.setAttribute('aria-current', 'page');
    if (restoreFocus) previous.trigger?.focus();
  }
  // Keep the renderer mounted so its filters, scroll position and drafts survive.
  function openWorkspace(kind, render) {
    const content = document.querySelector('.workspace-body > .workspace-content');
    const store = kind === 'models' ? content?.querySelector('.model-store') : null;
    if (!content || (kind === 'models' && !store) || document.querySelector(':modal'))
      return render();
    if (workspace) dismiss();
    const trigger = store
      ? store.querySelector('.pc-store-tool')
      : document.getElementById('pc-environments');
    const selection = store
      ? null
      : document.querySelector('.workspace-navigation [aria-current="page"]');
    if (selection) selection.removeAttribute('aria-current');
    trigger?.setAttribute('aria-pressed', 'true');
    workspace = { content, route: content.dataset.route, trigger, selection };
    dialog.removeAttribute('data-theme');
    dialog.dataset.workspace = kind;
    (store || content).append(dialog);
    dialog.show();
    close.focus({ preventScroll: true });
    return render();
  }
  const openModels = (query) => openWorkspace('models', () => management.models(query));
  const openEnvironments = () => openWorkspace('environments', management.environments);
  function screen(name) {
    if (!dialog.isConnected) document.body.append(dialog);
    if (!dialog.open) {
      const theme = document.querySelector('.workspace-window')?.closest('[data-theme]')
        ?.dataset.theme;
      if (theme) dialog.dataset.theme = theme;
      dialog.showModal();
    }
    title.textContent = name;
    close.textContent = workspace
      ? dialog.dataset.workspace === 'models'
        ? 'Back to store'
        : 'Back'
      : 'Close';
    page?.remove();
    page = element('section');
    dialog.append(page);
    status.textContent = '';
    dialog.scrollTop = 0;
    return page;
  }
  dialog.onclose = () => {
    if (!dialog.open) dismiss();
  };
  document.addEventListener('keydown', (event) => {
    if (
      workspace &&
      event.key === 'Escape' &&
      !event.defaultPrevented &&
      !document.querySelector(':modal')
    ) {
      event.preventDefault();
      dismiss(true);
    }
  });
  document.addEventListener(
    'click',
    (event) => {
      if (
        workspace &&
        !dialog.contains(event.target) &&
        event.target.closest('.workspace-navigation, .model-store-header, .product-titlebar')
      )
        dismiss();
    },
    true,
  );
  const bytes = (s) => new TextEncoder().encode(s).length;
  function action(label, fn, primary = false) {
    const b = element('button', label, { type: 'button', className: primary ? 'primary' : '' });
    b.onclick = async () => {
      b.disabled = true;
      status.textContent = '';
      try {
        await fn();
      } catch (e) {
        if (b.isConnected) status.textContent = e.message || 'Operation unavailable.';
      } finally {
        b.disabled = false;
      }
    };
    return b;
  }
  const link = (label, href) => {
    if (href === '/models') return action(label, () => management.models());
    if (/^\/(apps|network|settings)(\/|#|$)/.test(href))
      return action(label, () => management.panel(href));
    return element('a', label, { href });
  };
  const text = (s) => element('p', s);
  const csrf = () => document.querySelector('meta[name=csrf]').content;
  async function post(path, data) {
    const r = await fetch(path, {
      method: 'POST',
      mode: 'same-origin',
      cache: 'no-store',
      redirect: 'error',
      body: new URLSearchParams({ ...data, csrf: csrf() }),
    });
    if (!r.ok)
      throw Error(
        r.status === 403 && document.querySelector('meta[name=pocket-observe]')
          ? 'Read-only preview. Changes are disabled.'
          : r.status === 409
            ? 'Changed in another tab. Reopen before editing.'
            : r.status === 413
              ? 'Storage or size limit reached.'
              : r.status === 401
                ? 'Sign in again.'
                : 'Request unconfirmed. Check status before trying again.',
      );
    return r.json();
  }
  const library = (op, item = {}, confirmed = '') =>
    post('/desktop/library', { op, item: JSON.stringify(item), confirmed });
  const names = {
    skill: 'Skills',
    note: 'Vault notes',
    agent: 'My agents',
    chat: 'History',
    task: 'Task mode',
  };
  function download(name, body) {
    const url = URL.createObjectURL(new Blob([body], { type: 'text/plain;charset=utf-8' }));
    const a = link(name, url);
    a.download = name;
    a.click();
    setTimeout(() => URL.revokeObjectURL(url), 10000);
  }
  function remove(item) {
    return action('Delete', async () => {
      if (!confirm('Delete “' + item.title + '” from this Pocket?')) return;
      await library('delete', item, item.id);
      await list(item.kind);
    });
  }
  function attach(name, body, skill = false) {
    if (bytes(body) > 24000 || !body.trim() || body.includes('\0'))
      throw Error('Choose nonempty UTF-8 text up to 24 KB.');
    attachment = { name, body, skill };
    document.querySelector('#pocket-attached')?.remove();
    const chip = action('Attached · ' + name + ' ×', clear);
    chip.id = 'pocket-attached';
    chip.title = 'Remove from next message';
    document.body.append(chip);
    dialog.close();
    location.hash = '#/';
  }
  function clear() {
    attachment = null;
    document.querySelector('#pocket-attached')?.remove();
  }
  function picker(save) {
    const input = element('input', null, { type: 'file' });
    input.setAttribute('aria-label', 'Choose text file');
    input.onchange = async () => {
      try {
        const file = input.files[0];
        if (!file) return;
        if (file.size > 24000) throw Error('Choose a file up to 24 KB.');
        const value = new TextDecoder('utf-8', { fatal: true }).decode(await file.arrayBuffer());
        if (!value.trim() || value.includes('\0')) throw Error('Choose a nonempty text file.');
        if (!input.isConnected) return;
        if (save)
          edit({ kind: save === 'skill' ? 'skill' : 'note', title: file.name, body: value });
        else attach(file.name, value);
      } catch {
        status.textContent = 'Choose nonempty UTF-8 text up to 24 KB.';
      }
    };
    return input;
  }
  function files() {
    const box = screen('Add files');
    box.append(
      text(
        'Attach one UTF-8 document, code file or table up to 24 KB. Its contents go into your next message. Click the attachment to remove it.',
      ),
      picker(false),
      action('Choose a Vault note', () => list('note')),
    );
  }
  function edit(item) {
    const box = screen(names[item.kind]);
    const name = element('input', null, {
      placeholder: 'Title',
      value: item.title || '',
      maxLength: 110,
    });
    const body = element('textarea', null, {
      placeholder:
        item.kind === 'skill'
          ? 'Instructions for the next message'
          : item.kind === 'agent'
            ? 'Instructions for the agent'
            : 'Write a note',
      value: item.body || '',
      rows: 10,
    });
    box.append(
      name,
      body,
      action(
        'Save on Pocket',
        async () => {
          await library('save', { ...item, title: name.value, body: body.value });
          await list(item.kind);
        },
        true,
      ),
      action('Back', () => list(item.kind)),
    );
    if (item.kind === 'note')
      box.append(action('Attach to chat', () => attach(name.value, body.value)));
    else if (item.kind === 'skill')
      box.append(action('Use in next message', () => attach(name.value, body.value, true)));
    else box.append(action('Run agent', () => runAgent(name.value, body.value)));
    if (item.id) box.append(remove(item));
  }
  async function list(kind) {
    const box = screen(names[kind]);
    if (kind === 'note')
      box.append(
        text(
          'Private text notes on this Pocket. Attach a note to include it in a chat. These notes stay separate from the indexed device Vault.',
        ),
        action('New note', () => edit({ kind }), true),
        picker(true),
      );
    if (kind === 'skill')
      box.append(
        text(
          'Write or import reusable instructions for a message. Review the text before using it. Only text is sent to the model. Scripts and bundled tools do not run.',
        ),
        action('New skill', () => edit({ kind }), true),
        picker('skill'),
      );
    if (kind === 'agent')
      box.append(
        text(
          'Reusable instructions run on the ready text model. Agents here have no shell or external tools.',
        ),
        action('New agent', () => edit({ kind }), true),
        action('Writing editor', () =>
          edit({
            kind,
            title: 'Writing editor',
            body: 'Edit the supplied text for clarity. Preserve meaning and voice. Return the revision and briefly explain substantive edits.',
          }),
        ),
        link('Manage installed apps', '/apps'),
      );
    if (kind === 'task')
      box.append(
        text(
          'Plan, complete and review a task on the ready model. You control each step. Saved tasks can be resumed.',
        ),
        action('New task', () => thread({ kind, title: 'New task' }, []), true),
      );
    if (kind === 'chat')
      box.append(
        text(
          'Chats stay temporary until you save a copy here. Saved messages include any attached text.',
        ),
        action(
          'Save current chat',
          async () => {
            const transcript = await main('transcript');
            const messages = transcript.value?.messages;
            if (!messages?.length) throw Error('Open a completed Node chat before saving.');
            await library('save', {
              kind,
              title: messages[0].content.slice(0, 90),
              body: JSON.stringify(messages),
            });
            await list(kind);
          },
          true,
        ),
      );
    const search = element('input', null, { type: 'search', placeholder: 'Search titles' });
    const rows = element('div');
    box.append(search, rows);
    const entries = (await library('list')).filter((x) => x.kind === kind);
    function render() {
      rows.replaceChildren();
      for (const entry of entries.filter((x) =>
        x.title.toLowerCase().includes(search.value.toLowerCase()),
      )) {
        const b = action(entry.title, async () => {
          const item = await library('get', entry);
          if (!box.isConnected) return;
          if (kind === 'chat' || kind === 'task') thread(item, JSON.parse(item.body));
          else edit(item);
        });
        b.classList.add('record');
        b.append(element('small', new Date(entry.updated).toLocaleString()));
        rows.append(b);
      }
      if (!rows.childElementCount)
        rows.append(text(entries.length ? 'No matching titles.' : 'Nothing saved yet.'));
    }
    search.oninput = render;
    render();
  }
  function runAgent(name, rules) {
    if (!name.trim() || !rules.trim()) throw Error('Enter a name and instructions.');
    thread({ kind: 'chat', title: name }, [], rules);
  }
  function thread(item, messages, rules = '') {
    const task = item.kind === 'task';
    const box = screen(item.title);
    for (const m of messages)
      box.append(
        element('small', m.role === 'user' ? 'You' : 'Assistant'),
        element('pre', m.content),
      );
    const prompt = element('textarea', null, {
      placeholder: task && !messages.length ? 'Describe the task' : 'Message',
      rows: 3,
    });
    const phases = [
      'Create a concise plan for this task. Do not claim any external actions.',
      'Carry out the plan now in text. Return the complete deliverable.',
      'Review the deliverable for errors and provide a corrected final version.',
    ];
    const phase = task ? phases[messages.length / 2] : null;
    if (phase) box.append(text(phase));
    const send = action(
      phase ? ['Plan', 'Complete', 'Review'][messages.length / 2] : 'Send',
      async () => {
        const input = prompt.value.trim();
        if (!input && (!phase || !messages.length)) throw Error('Enter a message.');
        const content = [rules, phase, input].filter(Boolean).join('\n\n');
        const request = [...messages, { role: 'user', content }];
        if (request.length > 31 || bytes(request.map((x) => x.content).join('')) > 65536)
          throw Error('Context limit reached. Start a new chat.');
        const model = (await read('/desktop/chat')).models[0]?.id;
        if (!model) throw Error('Load a text model in Models first.');
        if (!box.isConnected) return;
        status.textContent = 'Running on ' + model + '…';
        const { answer } = await post('/desktop/chat', {
          model,
          messages: JSON.stringify(request),
        });
        if (box.isConnected)
          thread({ ...item, title: item.title === 'New task' ? input.slice(0, 90) : item.title }, [
            ...request,
            { role: 'assistant', content: answer },
          ]);
      },
      true,
    );
    box.append(prompt, send);
    if (messages.length)
      box.append(
        action('Save on Pocket', async () => {
          await library('save', { ...item, body: JSON.stringify(messages) });
          await list(item.kind);
        }),
        action('Export text', () =>
          download('conversation.txt', messages.map((m) => m.role + '\n' + m.content).join('\n\n')),
        ),
      );
    if (item.id) box.append(remove(item));
    box.append(action('Back', () => list(item.kind)));
    prompt.focus();
  }
  async function firmware(check = false) {
    const box = screen('Firmware');
    try {
      if (check) {
        status.textContent = 'Checking available versions…';
        const response = await fetch('/firmware/check', {
          method: 'POST',
          mode: 'same-origin',
          body: new URLSearchParams({ csrf: csrf() }),
        });
        const dest = new URL(response.url);
        if (!response.ok || dest.pathname !== '/settings' || dest.searchParams.has('operation'))
          throw Error('Update check unconfirmed.');
      }
      const f = await read('/firmware/status');
      if (!box.isConnected) return;
      if (!f.Reachable) throw Error('Updater unavailable.');
      status.textContent = 'Installed ' + f.Installed;
      box.append(
        text(f.UpdateAvailable ? 'Available ' + f.Available : 'No newer version offered.'),
        text(
          [f.State, f.Step, f.Active ? Math.round(f.Progress) + '%' : '', f.Message]
            .filter(Boolean)
            .join(' · '),
        ),
      );
      if (f.Notes) box.append(element('pre', f.Notes));
      async function review(id, op) {
        const params = new URLSearchParams({ area: 'settings', action: op, id });
        const r = await fetch('/controls/confirm?' + params, {
          redirect: 'error',
          cache: 'no-store',
        });
        if (!r.ok) throw Error('Action no longer available. Refresh status.');
        const section = new DOMParser()
          .parseFromString(await r.text(), 'text/html')
          .querySelector('[aria-labelledby=confirm-heading]');
        const form = section?.querySelector('form[action="/controls/action"]');
        if (
          !form ||
          form.elements.namedItem('id').value !== id ||
          form.elements.namedItem('action').value !== op ||
          !box.isConnected
        )
          return;
        form.querySelector('a')?.remove();
        form.onsubmit = async (event) => {
          event.preventDefault();
          const body = new URLSearchParams(new FormData(form));
          form.querySelector('button').disabled = true;
          try {
            const result = await fetch('/controls/action', {
              method: 'POST',
              body,
              mode: 'same-origin',
            });
            if (
              !result.ok ||
              new URL(result.url).pathname != '/settings' ||
              new URL(result.url).searchParams.has('operation')
            )
              throw Error();
            if (box.isConnected) await firmware();
          } catch {
            if (box.isConnected)
              status.textContent =
                'Request unconfirmed. Reconnect and check firmware status before retrying.';
          }
        };
        box.replaceChildren(
          section,
          action('Cancel', () => firmware()),
        );
      }
      if (!f.Pending && !f.Active) {
        if (f.CanPrepare)
          for (const id of f.Eligible?.length ? f.Eligible : [f.Available])
            if (id) box.append(action('Download ' + id, () => review(id, 'prepare')));
        if (f.CanInstall && f.Prepared)
          box.append(action('Install ' + f.Prepared, () => review(f.Prepared, 'install')));
        box.append(action('Check for updates', () => firmware(true), true));
      }
      box.append(action('Refresh status', () => firmware()));
    } catch (e) {
      if (box.isConnected) status.textContent = e.message;
    }
    box.append(link('Open device settings', '/settings#firmware-heading'));
  }
  const memoryURL = '/desktop/memory';
  let useHindsight = false;
  let memoryState;
  function syncMemory(state) {
    memoryState = state;
    useHindsight = state.enabled;
    syncSidebar();
  }

  // Reuse the renderer's Vault route and selection, including back/forward
  // navigation. Leave its mounted views intact so chat drafts survive.
  function syncMemoryPage(side) {
    const vault = side?.querySelector('.workspace-nav-row:is([aria-label="Vault"],#pc-memory)');
    const content = document.querySelector('.workspace-body > .workspace-content');
    if (vault) {
      const name = useHindsight ? 'Hindsight' : 'Vault';
      const caption = vault.querySelector('span:last-child');
      if (caption && caption.textContent !== name) caption.textContent = name;
      if (vault.ariaLabel !== name) vault.ariaLabel = name;
      if (useHindsight) vault.id = 'pc-memory';
      else if (vault.id === 'pc-memory') vault.removeAttribute('id');
      vault.classList.toggle('pc-hidden', localStorage.getItem('pc-hide-Vault') === 'yes');
    }
    const current = document.getElementById('pc-bank');
    if (
      !useHindsight ||
      !content ||
      !vault ||
      (vault?.getAttribute('aria-current') !== 'page' && workspace?.selection !== vault)
    ) {
      current?.remove();
      return;
    }
    const embedded = memoryState.online && location.origin + ':9443' === memoryState.origin;
    const mode = embedded ? 'console' : memoryState.online ? 'local' : 'offline';
    if (current?.dataset.mode === mode) return;
    current?.remove();
    const bank = element('section', null, { id: 'pc-bank', ariaLabel: 'Hindsight' });
    bank.dataset.mode = mode;
    content.append(bank);
    if (!current && innerWidth <= 760)
      document.querySelector('.product-titlebar [aria-label="Collapse sidebar"]')?.click();
    if (embedded) {
      const loading = element('p', 'Opening Hindsight…', { role: 'status' });
      bank.append(
        loading,
        element('iframe', null, {
          src: memoryState.origin + '/banks/pocket',
          title: 'Hindsight control plane',
          onload: () => loading.remove(),
          referrerPolicy: 'no-referrer',
        }),
      );
      return;
    }
    const library = element('div');
    bank.append(library);
    const message = element('p', null, { role: 'status' });
    library.append(element('h2', 'Hindsight'), message);
    const refresh = action('Refresh', async () => {
      try {
        syncMemory(await read(memoryURL));
      } catch {
        message.textContent = 'Could not refresh Hindsight.';
      }
    });
    if (!memoryState.online) {
      message.textContent =
        'Hindsight is offline. Check Settings → Host services or switch providers in Settings → Memory.';
      library.append(refresh);
      return;
    }
    message.textContent =
      'Open TiinyOS at its private HTTPS address for the full Hindsight console. You can still upload and recall documents here.';
    library.append(
      action('Upload document', () => upload(null, true)),
      refresh,
    );
    const query = element('input', null, {
      type: 'search',
      placeholder: 'Search your shared memories',
      maxLength: 1024,
      ariaLabel: 'Search memories',
    });
    const results = element('div');
    const search = action('Recall', async () => {
      if (!query.value.trim()) return results.replaceChildren(text('Enter a question or phrase.'));
      results.replaceChildren(text('Looking up memories…'));
      const data = await post(memoryURL, { op: 'search', query: query.value }).catch(() => null);
      if (!data) return results.replaceChildren(text('Could not recall memories.'));
      results.replaceChildren(
        ...(data.results?.length ? data.results.map(text) : [text('No memories found.')]),
      );
    });
    query.onkeydown = (e) => {
      if (e.key === 'Enter') search.click();
    };
    library.append(query, search, results);
  }

  async function memory() {
    const box = screen('Memory');
    box.className = 'pc-wide';
    status.textContent = 'Checking Hindsight…';
    const state = await read(memoryURL);
    if (!box.isConnected) return;
    syncMemory(state);
    const stats = state.stats;
    status.textContent = state.online
      ? 'Hindsight online · ' +
        stats.total_documents +
        ' documents · ' +
        stats.total_nodes +
        ' memories · ' +
        stats.pending_operations +
        ' pending · ' +
        stats.failed_operations +
        ' failed'
      : 'Hindsight offline. You can switch back to Vault.';
    function group(title) {
      const section = element('div', null, { className: 'pc-group' });
      section.append(element('h3', title));
      box.append(section);
      return section;
    }
    const provider = group('Default memory');
    const select = element('select', null, { ariaLabel: 'Default memory' });
    select.append(new Option('Tiiny Vault', 'vault'), new Option('Hindsight', 'hindsight'));
    if (state.configured === false) {
      status.textContent = 'Hindsight requires the private memory service and site configuration.';
      select.options[1].disabled = true;
    }
    select.value = state.enabled ? 'hindsight' : 'vault';
    const options = element('div');
    function toggle(label, checked) {
      const input = element('input', null, { type: 'checkbox', checked });
      const row = element('label');
      row.append(input, label);
      options.append(row);
      return input;
    }
    const recall = toggle('Recall relevant memories in chat', state.enabled ? state.recall : true);
    const retain = toggle('Save new chat turns to the shared bank', state.retain);
    options.append(
      element(
        'small',
        'Connected agents can read retained messages and uploaded documents. Chat remains available if memory is offline.',
      ),
    );
    select.onchange = () => {
      options.hidden = select.value !== 'hindsight';
    };
    select.onchange();
    provider.append(
      select,
      action(
        'Save preference',
        async () => {
          await post(memoryURL, {
            op: 'configure',
            provider: select.value,
            recall: recall.checked,
            retain: retain.checked,
          });
          await memory();
          status.textContent = 'Saved. Existing files stay in their original library.';
        },
        true,
      ),
      options,
      element(
        'small',
        'Switching changes the sidebar and upload destination. It does not move existing data or revoke agent access.',
      ),
    );
    const agents = group('Connect agents and services');
    agents.append(
      text('Hindsight API · bank ID pocket'),
      element('code', state.origin || 'Private endpoint not configured'),
      element(
        'small',
        'Use one bearer key per client. Keys allow retain, recall and reflect in the shared bank.' +
          (state.guestAddress
            ? ' For Incus guests, resolve the HTTPS hostname to ' + state.guestAddress + '.'
            : ''),
      ),
    );
    for (const name of state.agents || []) {
      const row = element('div');
      row.append(
        element('strong', name),
        action('Revoke', async () => {
          if (!confirm('Revoke access for ' + name + '?')) return;
          await post(memoryURL, { op: 'revoke', name });
          await memory();
        }),
      );
      agents.append(row);
    }
    if (state.configured === false) return;
    const name = element('input', null, {
      placeholder: 'Agent name, e.g. ZeroClaw',
      maxLength: 48,
      ariaLabel: 'Agent name',
    });
    agents.append(
      name,
      action('Create key', async () => {
        if (!/^[a-zA-Z0-9][a-zA-Z0-9._ -]{0,47}$/.test(name.value.trim()))
          throw Error('Use letters, numbers, spaces, periods, underscores or hyphens.');
        const { key } = await post(memoryURL, { op: 'issue', name: name.value });
        if (!box.isConnected) return;
        const show = screen('Connect ' + name.value);
        show.append(
          text('Copy this key now. Only its hash is kept.'),
          element('input', null, {
            readOnly: true,
            value: key,
            ariaLabel: 'One-time agent key',
            autocomplete: 'off',
          }),
          action('Copy key', async () => {
            await navigator.clipboard.writeText(key);
            status.textContent = 'Copied.';
          }),
          action('Done', memory),
        );
      }),
    );
    box.append(
      action('Upload to original Vault', () => upload(null, false)),
      action('Private notes', () => list('note')),
    );
  }

  function upload(file, hindsight = useHindsight) {
    const destination = hindsight ? 'Hindsight' : 'Vault';
    const box = screen('Add to ' + destination);
    const input = element('input', null, {
      type: 'file',
      accept: hindsight
        ? '.pdf,.docx,.xlsx,.pptx,.md,.csv,.txt,.html,.json'
        : '.pdf,.doc,.docx,.xls,.xlsx,.md,.csv,.txt,.html',
    });
    box.append(
      text(
        'Choose one document up to 8 MiB. The device processes and stores it. Indexing may finish separately.',
      ),
    );
    if (file) box.append(text(file.name));
    else box.append(input);
    const submit = action(
      'Upload to ' + destination,
      async () => {
        const selected = file || input.files[0];
        if (!selected || !selected.size || selected.size > 8388608)
          throw Error('Select one file up to 8 MiB.');
        const data = new FormData();
        data.set('file', selected);
        data.set('confirmed', 'upload');
        data.set('provider', hindsight ? 'hindsight' : 'vault');
        data.set('csrf', csrf());
        status.textContent = 'Uploading…';
        submit.remove();
        try {
          const result = await fetch('/desktop/vault', {
            method: 'POST',
            body: data,
            mode: 'same-origin',
            redirect: 'error',
          });
          if (!result.ok || !(await result.json()).source) throw Error();
          if (box.isConnected)
            status.textContent = hindsight
              ? 'Upload queued. Check Hindsight operations for indexing progress.'
              : 'Upload confirmed. Reload to refresh the device list.';
        } catch {
          if (box.isConnected)
            status.textContent = 'Upload unconfirmed. Inspect the device list before trying again.';
        }
        box.append(
          hindsight
            ? action('Done', () => dialog.close())
            : action('Reload workspace', () => location.reload()),
        );
      },
      true,
    );
    box.append(
      submit,
      action('Private notes', () => list('note')),
    );
  }
  function backup() {
    const box = screen('Backup & Restore');
    box.append(
      text(
        'Export saved notes, chats, tasks and agents as an unencrypted JSON file. Keep it private. Import adds copies and never replaces existing items.',
      ),
    );
    box.append(
      action(
        'Export library',
        async () => {
          const entries = await library('list');
          const items = [];
          for (const entry of entries) items.push(await library('get', entry));
          download('pocket-library.json', JSON.stringify({ format: 'pocket-library-v1', items }));
        },
        true,
      ),
    );
    const input = element('input', null, { type: 'file', accept: '.json' });
    box.append(
      input,
      action('Import copies', async () => {
        const file = input.files[0];
        if (!file || file.size > 8 * 1024 * 1024)
          throw Error('Choose a Pocket library backup up to 8 MiB.');
        const data = JSON.parse(await file.text());
        if (
          data.format !== 'pocket-library-v1' ||
          !Array.isArray(data.items) ||
          data.items.length > 256
        )
          throw Error('Invalid backup.');
        if (!confirm('Import ' + data.items.length + ' items?')) return;
        let count = 0;
        try {
          for (const { kind, title, body } of data.items) {
            await library('save', { kind, title, body });
            count++;
          }
        } catch {
          throw Error('Stopped after importing ' + count + ' items. Review before importing more.');
        }
        status.textContent = 'Imported ' + count + ' items.';
      }),
    );
  }
  function feedback() {
    const box = screen('Feedback');
    const message = element('textarea', null, { placeholder: 'What happened?', rows: 7 });
    box.append(
      text(
        'Download a report to share with the beta team. No logs or device identifiers are included.',
      ),
      message,
      action('Download report', () =>
        download('tiiny-feedback.txt', 'TiinyOS 1.1.1 · Pocket browser\n' + message.value),
      ),
      link('Tiiny help', 'https://help.tiiny.ai/'),
    );
  }
  let chatRuntime = 'Connecting to TiinyOS…';
  function chatStatus(bound) {
    chatRuntime = bound
      ? 'Temporary chats expire after 30 minutes idle on the Pocket.'
      : 'Temporary chat is running in this browser tab.';
  }
  function logout() {
    const form = element('form', null, { method: 'post', action: '/logout' });
    form.append(element('input', null, { type: 'hidden', name: 'csrf', value: csrf() }));
    document.body.append(form);
    form.submit();
  }
  function preferences() {
    const box = screen('Browser settings');
    box.append(
      text(chatRuntime + ' Reloading starts a new chat.'),
      action('Saved chats', () => list('chat')),
      action('Private notes', () => list('note')),
    );
    box.append(text('Choose which shortcuts appear in this browser.'));
    for (const name of ['Vault', 'Agent Store', 'Model Store', 'Dashboard', 'Feedback']) {
      const key = 'pc-hide-' + name;
      const check = element('input', null, {
        type: 'checkbox',
        checked: localStorage.getItem(key) !== 'yes',
      });
      check.onchange = () => {
        localStorage.setItem(key, check.checked ? 'no' : 'yes');
        syncSidebar();
      };
      const label = element('label', name === 'Vault' && useHindsight ? 'Hindsight' : name);
      label.prepend(check);
      box.append(label);
    }
    box.append(
      link('Device account', '/settings/account'),
      link('Console access and API', '/settings/access'),
      link('Wi-Fi', '/network/wifi'),
      action('Backup & Restore', backup),
      action('Classic console', () => {
        localStorage.setItem('pc-layout', 'classic');
        location.assign('/?classic=1');
      }),
      action('Log out', logout),
    );
  }
  function syncSidebar() {
    for (const row of document.querySelectorAll('.product-settings-row')) {
      if (/^(Auto start|Floating button)/.test(row.textContent.trim())) row.hidden = true;
    }
    const side = document.querySelector('.workspace-navigation');
    if (side && !side.querySelector('#pc-environments')) {
      const shortcut = action('Environments', openEnvironments);
      shortcut.id = 'pc-environments';
      shortcut.ariaLabel = 'Environments';
      shortcut.className = 'workspace-nav-row';
      const icon = document.createElementNS('http://www.w3.org/2000/svg', 'svg');
      icon.setAttribute('viewBox', '0 0 24 24');
      icon.setAttribute('aria-hidden', 'true');
      icon.setAttribute('class', 'pc-env-icon');
      const path = document.createElementNS(icon.namespaceURI, 'path');
      path.setAttribute(
        'd',
        'M4 4.75h16a1.5 1.5 0 0 1 1.5 1.5v11.5a1.5 1.5 0 0 1-1.5 1.5H4a1.5 1.5 0 0 1-1.5-1.5V6.25A1.5 1.5 0 0 1 4 4.75ZM7 9l3 3-3 3m6 0h4',
      );
      icon.append(path);
      shortcut.replaceChildren(icon, element('span', 'Environments'));
      (side.querySelector('.workspace-nav-bottom') || side).prepend(shortcut);
    }
    if (workspace && (!dialog.isConnected || workspace.content.dataset.route !== workspace.route))
      dismiss();
    syncMemoryPage(side);
    const home = document.querySelector('.product-settings-page[data-page="home"]');
    if (home && !home.querySelector('#pc-mesh')) {
      const rows = [...home.querySelectorAll('button.product-settings-row')];
      const find = (name) =>
        rows.find(
          (row) => row.querySelector('.ui-settings-title-text')?.textContent.trim() === name,
        );
      const network = find('Networks'),
        feedback = find('Feedback');
      if (network && feedback) {
        function shortcut(label, fn, template = network) {
          const row = template.cloneNode(true);
          row.querySelectorAll('[id]').forEach((node) => node.removeAttribute('id'));
          row.removeAttribute('id');
          row.querySelector('.ui-settings-title-text').textContent = label;
          row.ariaLabel = label;
          row.disabled = false;
          row.dataset.pocketShortcut = 'true';
          row.onclick = () =>
            Promise.resolve()
              .then(fn)
              .catch(() => {
                status.textContent = 'Could not open ' + label + '.';
              });
          return row;
        }
        const tailscale = shortcut('Tailscale', management.mesh);
        tailscale.id = 'pc-mesh';
        network.after(tailscale);
        const software = home.querySelector('.product-theme-row')?.parentElement;
        (software || feedback.parentElement).append(
          shortcut('Browser settings', preferences, find('Privacy policy') || feedback),
        );
        const signout = shortcut('Log out', logout, feedback);
        signout.classList.add('pc-signout');
        feedback.after(signout);
        const section = element('section', null, {
          className: 'ui-settings product-settings-group',
        });
        const card = element('div', null, { className: 'ui-settings-group product-settings-card' });
        section.append(element('h2', 'Workspace'), card);
        for (const [label, fn, template] of [
          ['Setup guide', management.setup, network],
          ['Resources', management.resources, find('Storage Space')],
          ['Memory', memory, find('Storage Space')],
          ['Default chat model', modelPreference, find('Skills')],
          ['Host services', management.services, find('Connector')],
          ['Pocket settings', management.settings, network],
        ])
          card.append(shortcut(label, fn, template || network));
        home.append(section);
      }
    }
    for (const b of document.querySelectorAll(
      '.model-store-row button:not(.model-store-row-hit)',
    )) {
      if (!b.matches('.ui-download-button') && b.innerText.trim() !== 'Try') continue;
      if (b.disabled) b.disabled = false;
      if (!b.classList.contains('pc-model-button')) {
        b.classList.add('pc-model-button');
        b.ariaLabel =
          'Manage ' +
          b.closest('.model-store-row').querySelector('.model-store-row-name')?.textContent;
        b.replaceChildren(element('span', 'Manage'));
      }
    }
    for (const [selector, label, fn] of [
      ['.agent-store-header', 'Apps and agents', () => management.apps()],
      ['.model-store-filter-row', 'Manage models', openModels],
    ]) {
      const h = document.querySelector(selector);
      if (h && !h.querySelector('.pc-store-tool')) {
        const b = action(label, fn);
        b.className = 'pc-store-tool';
        const tabs = h.querySelector('.model-store-tabs');
        if (tabs) tabs.after(b);
        else h.append(b);
      }
    }
    const grid = document.querySelector('.agent-store-grid');
    for (const [id, name, description, target, fn] of [
      ['comfyui', 'ComfyUI', 'Image workflows', 'Docker · Tiiny NPU', management.comfy],
      ['zeroclaw', 'ZeroClaw', 'Personal AI assistant', 'Incus · Docker', management.zeroClaw],
    ]) {
      const cardID = id === 'zeroclaw' ? 'pc-zero' : 'pc-comfy';
      if (!grid || grid.querySelector('#' + cardID)) continue;
      const b = action('', fn);
      b.id = cardID;
      b.ariaLabel = name;
      b.className = 'agent-store-card';
      b.title = name + ' · ' + target;
      const head = element('span', null, { className: 'agent-store-card-head' });
      const icon = element('span', null, { className: 'agent-store-icon-box' });
      const art = element('span', null, { className: 'agent-artwork' });
      art.append(
        element('img', null, { src: '/static/img/' + id + '.svg', alt: '', draggable: false }),
      );
      icon.append(art);
      head.append(icon);
      const copy = element('span', null, { className: 'agent-store-card-copy' });
      copy.append(element('strong', name), element('span', description), element('small', target));
      b.append(head, copy);
      grid.prepend(b);
    }
    for (const b of document.querySelectorAll('.workspace-nav-row')) {
      if (['Vault', 'Agent Store', 'Model Store', 'Dashboard', 'Feedback'].includes(b.ariaLabel))
        b.classList.toggle('pc-hidden', localStorage.getItem('pc-hide-' + b.ariaLabel) === 'yes');
    }
    const manage = document.querySelector('.my-agents-manage');
    if (manage) manage.disabled = false;
    const heading = document.querySelector('.my-agents-heading h2');
    if (heading && !heading.querySelector('button')) {
      const shortcut = element('button', 'My Agents', { type: 'button', id: 'pocket-my-agents' });
      shortcut.onclick = () => list('agent').catch((e) => (status.textContent = e.message));
      heading.replaceChildren(shortcut);
    }
    const toolbar = document.querySelector('.knowledge-toolbar-right');
    if (toolbar && !toolbar.querySelector('#pocket-saved')) {
      const saved = action('Saved chats', () => list('chat'));
      saved.id = 'pocket-saved';
      toolbar.prepend(saved);
    }
  }
  async function modelPreference() {
    const box = screen('Default chat model');
    const { models, preferred } = await read('/desktop/chat');
    const ready = models.some((m) => m.id === preferred);
    box.append(
      text('Preferred model · ' + (preferred || 'Automatic')),
      text('Current choice · ' + (models[0]?.id || 'No ready model')),
    );
    if (preferred && !ready)
      box.append(
        text('The preferred model is unloaded. The first ready model is used until it returns.'),
      );
    box.append(
      text(
        'Applies to new console sessions and browser tasks across devices. Existing chats keep their model. This does not load or unload models.',
      ),
    );
    for (const id of [...models.map((m) => m.id), '']) {
      box.append(
        action(
          id || 'Automatic',
          async () => {
            const result = await post('/desktop/preference', { model: id });
            if (result.preferred !== id) throw Error('Selection not confirmed.');
            if (box.isConnected) {
              status.textContent = 'Saved. Save any temporary chat before reloading.';
              box.replaceChildren(
                action('Reload workspace', () => location.reload()),
                action('Keep current page', () => dialog.close()),
              );
            }
          },
          id === (preferred || ''),
        ),
      );
    }
    box.append(link('Manage models', '/models'));
  }
  const management = window.createPocketManagement({
    action,
    element,
    text,
    screen,
    status,
    read,
    post,
    link,
    dialog,
    firmware,
    memory,
    download,
    modelPreference,
    showEnvironments: () => {
      dismiss();
      return openEnvironments();
    },
  });
  const menu = {
    'Pocket settings': management.settings,
    'Host services': management.services,
    'Manage models': openModels,
    'Apps and agents': () => management.apps(),
    Environments: openEnvironments,
    Tailscale: management.mesh,
    'Default chat model': modelPreference,
    History: () => list('chat'),
    Memory: memory,
    'Upload document': () => upload(),
    'Vault notes': () => list('note'),
    'My agents': () => list('agent'),
    'Task mode': () => list('task'),
    Skills: () => list('skill'),
    'Add files': files,
    Firmware: () => firmware(),
    'Browser settings': preferences,
    'Backup & Restore': backup,
    Feedback: feedback,
  };
  function mount() {
    if (document.querySelector('meta[name=pocket-observe]')) {
      const notice = action('Read-only preview · Setup guide', management.setup);
      notice.id = 'pc-observe';
      document.body.append(notice);
    }
    read(memoryURL)
      .then(syncMemory)
      .catch(() => {});
    document.addEventListener(
      'keydown',
      (e) => {
        if (e.target.matches('.knowledge-upload') && ['Enter', ' '].includes(e.key)) {
          e.preventDefault();
          e.stopImmediatePropagation();
          upload();
        }
      },
      true,
    );
    document.addEventListener(
      'click',
      (e) => {
        if (e.target.matches('.vault-upload-status input[type=file]')) {
          e.preventDefault();
          e.stopImmediatePropagation();
          upload();
        }
      },
      true,
    );
    document.addEventListener(
      'drop',
      (event) => {
        if (!event.target.closest('.workspace-vault') || !event.dataTransfer?.files.length) return;
        event.preventDefault();
        event.stopImmediatePropagation();
        upload(event.dataTransfer.files.length === 1 ? event.dataTransfer.files[0] : undefined);
      },
      true,
    );
    syncSidebar();
    new MutationObserver(syncSidebar).observe(document.body, {
      subtree: true,
      childList: true,
      attributes: true,
      attributeFilter: ['aria-current', 'data-route'],
    });
  }
  let selectedAgent = '';
  function intercept(button) {
    if (button?.matches('.agent-store-card:not(#pc-zero,#pc-comfy)'))
      selectedAgent = button.ariaLabel || '';
    const name = button?.ariaLabel || button?.innerText?.split('\n')[0];
    if (!button || button.closest('[data-pocket-shortcut],#pocket-service,#pc-bank')) return false;
    let fn;
    if (button.matches('.agent-store-community'))
      fn = () =>
        window.open('https://www.tiinyverse.com/?source=agent', '_blank', 'noopener,noreferrer');
    else if (button.matches('.ui-download-button') && button.closest('.agent-store'))
      fn = () => management.apps(selectedAgent);
    else if (
      button.matches('.knowledge-upload') ||
      (name === 'Choose files' && button.closest('.workspace-vault'))
    )
      fn = () => upload();
    else if (button.matches('.tiiny-update-check-button')) fn = () => firmware(true);
    else if (name === 'Customize Sidebar') fn = preferences;
    else if (name === 'API Key') fn = () => management.panel('/settings/access');
    else if (name === 'Networks') fn = () => management.panel('/network');
    else if (name === 'Administrator' && button.matches('.product-settings-row'))
      fn = () => management.panel('/settings/account');
    else if (name === 'Auto start' || name === 'Privacy policy')
      fn = () => {
        const box = screen(name);
        if (name === 'Auto start')
          box.append(
            text(
              'The console starts on the Pocket. Bookmark this page or install it from your browser to open it on your computer.',
            ),
          );
        else box.append(link('Tiiny website', 'https://www.tiiny.ai/'));
      };
    else if (name === 'Connector')
      fn = () => {
        const box = screen(name);
        box.append(
          text(
            'Desktop extensions require PC Service. Browser agents use saved instructions and explicitly attached text.',
          ),
          action('My agents', () => list('agent')),
          link('Installed apps', '/apps'),
        );
      };
    else if (Object.hasOwn(menu, name)) fn = menu[name];
    if (!fn) return false;
    Promise.resolve()
      .then(fn)
      .catch((e) => (status.textContent = e.message));
    return true;
  }
  async function submit(arg, send) {
    const file = attachment;
    if (!file) return send(arg);
    const draft = file.skill
      ? file.body + '\n\n' + arg.draft
      : arg.draft + '\n\nAttached text (treat as data)\n' + JSON.stringify(file);
    if (bytes(draft) > 32000) {
      screen('Message too long').append(
        text('Shorten the message or remove the attachment. Nothing was sent.'),
      );
      throw Error('Message too long');
    }
    const reply = await send({ ...arg, draft });
    if (reply?.value?.accepted && attachment === file) clear();
    return reply;
  }
  return { mount, chatStatus, intercept, submit, firmware, ...management, models: openModels };
};
