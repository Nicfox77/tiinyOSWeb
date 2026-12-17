'use strict';
window.createPocketManagement = ({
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
  modelPreference,
  download,
  showEnvironments = () => environments(),
  profileStorage = () => localStorage,
}) => {
  delete window.createPocketManagement;
  const manage = '/desktop/manage/';
  function group(parent, name, info) {
    const node = element('article', null, { className: 'pc-group' });
    node.append(element('h3', name));
    if (info) node.append(element('small', info));
    parent.append(node);
    return node;
  }
  function panel(path) {
    const names = {
      '/settings': 'Device settings',
      '/settings/account': 'Device account',
      '/settings/access': 'Access and API keys',
      '/network': 'Networks',
      '/network/wifi': 'Wi-Fi',
      '/apps': 'Installed apps',
      '/apps/manage': 'App maintenance',
      '/models/imports': 'Import models',
      '/models/benchmarks': 'Benchmarks',
      '/models': 'All model operations',
    };
    const key = path.split(/[?#]/)[0];
    if (!Object.hasOwn(names, key)) return;
    const box = screen(names[key]);
    box.className = 'pc-panel';
    const frame = element('iframe', null, { title: names[key] });
    const back = action('Back', () =>
      key.startsWith('/models') ? models() : key.startsWith('/apps') ? apps() : settings(),
    );
    box.append(back, frame);
    status.textContent = 'Loading…';
    frame.onload = () => {
      if (!box.isConnected) return;
      const doc = frame.contentDocument;
      status.textContent = doc?.getElementById('main')
        ? ''
        : 'Panel unavailable. Check your connection or sign in again.';
      if (doc?.querySelector('h1'))
        dialog.querySelector('h2').textContent = doc.querySelector('h1').textContent;
    };
    frame.src = path;
  }
  async function change(op, id, option = '') {
    const args = { op, id, option };
    const { ticket } = await post(manage + 'review', args);
    return post(manage + 'apply', { ...args, ticket });
  }
  function review(label, description, op, id, option, back) {
    const box = screen(label);
    box.append(text(description), element('strong', id), element('br'));
    const risky = ['mesh-login', 'mesh-down', 'mesh-switch'].includes(op);
    if (risky) {
      const label = element('label');
      label.append(
        element('input', null, { type: 'checkbox' }),
        'I have LAN, USB or owner SSH access without this mesh connection.',
      );
      box.append(
        text(
          'This can disconnect the current browser. Mesh-only services including Hindsight may need reconfiguration on a new network.',
        ),
        label,
      );
    }
    if (['remove', 'snapshot-restore', 'snapshot-delete'].includes(op)) {
      const check = element('input', null, {
        placeholder: 'Type ' + id,
        ariaLabel: 'Confirm environment name',
        autocomplete: 'off',
      });
      box.append(check);
    }
    box.append(
      action('Cancel', back),
      action(
        'Confirm ' + label.toLowerCase(),
        async () => {
          if (risky && !box.querySelector('input').checked)
            throw Error('Confirm an independent way back to the Pocket first.');
          if (!risky && box.querySelector('input') && box.querySelector('input').value !== id)
            throw Error('Enter the exact environment name.');
          status.textContent = 'Request in progress…';
          try {
            const result = await change(op, id, option);
            if (!box.isConnected) return;
            if (result?.url) {
              const authLink = loginLink(result);
              if (!authLink) throw Error('Check the login server.');
              box.replaceChildren(authLink, action('Refresh', back));
              status.textContent = 'Complete sign-in in the new tab, then refresh.';
              return;
            }
            await back();
          } catch (e) {
            if (box.isConnected) {
              box.replaceChildren(action('Check status', back));
              status.textContent = 'Change unconfirmed. Check status before retrying.';
            }
          }
        },
        true,
      ),
    );
  }
  async function models(query = '', tab = 'all') {
    const box = screen('Manage models');
    box.className = 'pc-wide';
    const search = element('input', null, {
      type: 'search',
      placeholder: 'Search by name, ID or capability',
      value: query,
      ariaLabel: 'Filter models',
    });
    const controls = element('div'),
      body = element('div'),
      summary = element('div'),
      jobs = element('div');
    body.className = 'pc-model-list';
    controls.className = 'pc-filters';
    controls.setAttribute('role', 'group');
    controls.ariaLabel = 'Model status';
    box.append(summary, search, controls, jobs, body);
    let data,
      filter = tab,
      timer;
    const labels = {
      load: 'Load',
      unload: 'Unload',
      delete: 'Delete model',
      download: 'Download',
      'cancel-download': 'Cancel download',
      interrupt: 'Interrupt generation',
      'unload-all': 'Unload all',
      'interrupt-all': 'Interrupt all',
    };
    const back = () => models(search.value, filter);
    function button(op, id) {
      return action(
        labels[op] || op,
        async () => {
          const current = dialog.querySelector('section');
          const params = new URLSearchParams({ area: 'models', id, action: op });
          const res = await fetch('/controls/confirm?' + params, {
            cache: 'no-store',
            redirect: 'error',
          });
          if (!res.ok) throw Error('Model status changed. Refresh before continuing.');
          const section = new DOMParser()
            .parseFromString(await res.text(), 'text/html')
            .querySelector('[aria-labelledby=confirm-heading]');
          const form = section?.querySelector('form[action="/controls/action"]');
          if (
            !current?.isConnected ||
            !form ||
            form.elements.namedItem('id').value !== id ||
            form.elements.namedItem('action').value !== op
          )
            return;
          const confirm = screen('Review model change');
          form.querySelector('a')?.remove();
          form.onsubmit = async (e) => {
            e.preventDefault();
            const values = new URLSearchParams(new FormData(form));
            form.querySelector('button').disabled = true;
            status.textContent = 'Submitting…';
            try {
              const r = await fetch('/controls/action', {
                method: 'POST',
                body: values,
                mode: 'same-origin',
              });
              if (
                !r.ok ||
                new URL(r.url).pathname !== '/models' ||
                new URL(r.url).searchParams.has('operation')
              )
                throw Error();
              if (confirm.isConnected) await back();
            } catch {
              if (confirm.isConnected) {
                status.textContent = 'Change unconfirmed. Check operations before retrying.';
                confirm.replaceChildren(action('Check status', back));
              }
            }
          };
          confirm.append(section, action('Cancel', back));
        },
        ['load', 'download'].includes(op),
      );
    }
    function profiles() {
      const page = screen('Model profiles');
      page.className = 'pc-wide';
      page.append(
        action('Back', back),
        text(
          'Save a target set in this browser. Each load or unload requires review. Reopen the profile after each change. Startup rules stay unchanged.',
        ),
      );
      const key = 'pocket.residency.v1';
      let saved;
      try {
        saved = JSON.parse(profileStorage().getItem(key) || '[]');
        if (
          !Array.isArray(saved) ||
          saved.length > 20 ||
          !saved.every(
            (p) =>
              typeof p.name === 'string' &&
              Array.isArray(p.ids) &&
              p.ids.every((x) => typeof x === 'string'),
          )
        )
          throw Error();
      } catch {
        page.append(text('Browser profile storage unavailable.'));
        return;
      }
      const store = (rows) => {
        profileStorage().setItem(key, JSON.stringify(rows));
        profiles();
      };
      const editor = group(page, 'New profile');
      const name = element('input', null, {
        placeholder: 'Coding',
        ariaLabel: 'Profile name',
        maxLength: 40,
      });
      editor.append(name);
      const installed = data.Installed || [];
      const cost = (m) =>
        typeof m.Cost === 'string' &&
        m.Cost.trim() !== '' &&
        Number(m.Cost) >= 0 &&
        Number(m.Cost) <= 100
          ? Number(m.Cost)
          : NaN;
      const options = installed
        .filter((m) => ['ready', 'absent', 'Load blocked by residency budget'].includes(m.Status))
        .map((m) => {
          const box = element('input', null, { type: 'checkbox', checked: m.Resident });
          const label = element('label', m.Name + ' · ' + m.Cost + ' units');
          label.prepend(box);
          editor.append(label);
          box.onchange = estimate;
          return { m, box };
        });
      const total = element('strong');
      function selected() {
        return options.filter((o) => o.box.checked).map((o) => o.m);
      }
      function estimate() {
        const sum = selected().reduce((n, m) => n + cost(m), 0);
        total.textContent = Number.isFinite(sum)
          ? +sum.toFixed(3) + ' / 100 units'
          : 'Unknown cost';
        return sum;
      }
      estimate();
      editor.append(
        total,
        action('Save profile', () => {
          const title = name.value.trim();
          if (!title || saved.length >= 20 || saved.some((p) => p.name === title))
            throw Error('Use a unique name. Limit 20 profiles.');
          if (!selected().length || !(estimate() <= 100))
            throw Error('Choose models with known costs totaling up to 100 units.');
          store([...saved, { name: title, ids: selected().map((m) => m.ID) }]);
        }),
      );
      for (const p of saved) {
        const card = group(page, p.name, p.ids.join(' · '));
        card.append(
          action('Review plan', async () => {
            const fresh = await read('/desktop/models');
            if (!page.isConnected) return;
            const rows = fresh.Installed || [],
              target = rows.filter((m) => p.ids.includes(m.ID));
            const units = target.reduce((n, m) => n + cost(m), 0);
            if (
              !p.ids.length ||
              target.length !== p.ids.length ||
              !(units <= 100) ||
              target.some(
                (m) => !['ready', 'absent', 'Load blocked by residency budget'].includes(m.Status),
              )
            )
              throw Error('Profile unavailable. Check installed models and current costs.');
            if (
              fresh.Pending ||
              fresh.Jobs?.length ||
              fresh.Tasks?.length ||
              !Number.isFinite(fresh.BudgetUsed) ||
              rows.some((m) => m.Resident && m.Status !== 'ready')
            )
              throw Error('Check current model operations and budget before switching.');
            const steps = [
              ...rows.filter((m) => m.Resident && !target.includes(m)).map((m) => ['unload', m]),
              ...target.filter((m) => !m.Resident).map((m) => ['load', m]),
            ];
            const plan = screen('Review profile');
            plan.append(
              action('Back', back),
              element('h3', p.name),
              text('NPU capacity · ' + fresh.BudgetUsed + ' now → ' + +units.toFixed(3) + ' / 100 after switching'),
            );
            const kept = target.filter((m) => m.Resident);
            if (kept.length) plan.append(text('Keep loaded · ' + kept.map((m) => m.Name).join(', ')));
            for (const [op, m] of steps)
              plan.append(text(labels[op] + ' · ' + m.Name + ' · ' + m.ID));
            if (!steps.length) {
              plan.append(text('Profile already active.'));
              return;
            }
            if (fresh.Simulation === true) {
              plan.append(text('Offline example. These steps show how the profile would switch models. Nothing runs on your Pocket.'));
              return;
            }
            if (fresh.Blocked || document.querySelector('meta[name=pocket-observe]')) {
              plan.append(
                text(fresh.Blocked || 'Read-only preview. No changes will be submitted.'),
              );
              return;
            }
            const [op, m] = steps[0];
            if (!(m.Actions?.length ? m.Actions.includes(op) : m.Action === op)) {
              plan.append(text('Cannot ' + op + ' ' + m.Name + ' right now. Return to Manage models and open Operations to check for active work.'));
              return;
            }
            plan.append(
              text(
                'Only the first step will be submitted. Check running services before unloading.',
              ),
              button(op, m.ID),
            );
          }),
          action('Forget', () => store(saved.filter((other) => other !== p))),
        );
      }
    }
    function draw() {
      if (!data) return;
      controls.replaceChildren();
      for (const [key, label] of Object.entries({
        all: 'All',
        loaded: 'Loaded',
        installed: 'Installed',
        online: 'Downloadable',
      }))
        controls.append(
          action(
            label,
            () => {
              filter = key;
              draw();
            },
            key === filter,
          ),
        );
      const expanded = new Set(
        [...body.querySelectorAll('details[open]')].map((d) => d.dataset.id),
      );
      body.replaceChildren();
      const q = search.value.trim().toLowerCase();
      const local = new Set(data.Installed.map((r) => r.ID));
      const rows = [
        ...data.Installed,
        ...(data.Online || []).filter((r) => !local.has(r.ID)),
      ].filter(
        (r) =>
          (filter === 'all' ||
            (filter === 'loaded' && r.Resident) ||
            (filter === 'installed' && local.has(r.ID)) ||
            (filter === 'online' && !local.has(r.ID))) &&
          [r.ID, r.Name, r.Capabilities, r.Kind].join(' ').toLowerCase().includes(q),
      );
      rows.sort(
        (a, b) =>
          Number([b.Name, b.ID].includes(search.value)) -
          Number([a.Name, a.ID].includes(search.value)),
      );
      if (!rows.length) body.append(text('No models match this filter.'));
      for (const m of rows) {
        const card = group(body, m.Name || m.ID, m.Name && m.Name !== m.ID ? m.ID : null);
        const tag = element(
          'span',
          m.Resident ? m.Status || 'Loaded' : local.has(m.ID) ? 'Installed' : 'Online',
          { className: 'pc-tag' },
        );
        const actions = element('div', null, { className: 'pc-model-actions' });
        card.append(actions);
        actions.append(tag);
        card.append(
          text(
            [
              m.Kind,
              m.Capabilities,
              m.Size,
              m.Cost && m.Cost !== 'Unknown' ? m.Cost + ' NPU units' : 'NPU cost unknown',
            ]
              .filter(Boolean)
              .join(' · '),
          ),
        );
        const acts = m.Actions?.length
          ? m.Actions
          : m.Action && !data.Pending && !data.Blocked
            ? [m.Action]
            : [];
        for (const op of acts) actions.append(button(op, m.ID));
        if (m.Resident && data.chat?.models.some((x) => x.id === m.ID)) {
          if (data.chat.preferred === m.ID) card.append(element('small', 'Default chat model'));
          else
            actions.append(
              action('Set as default', async () => {
                await post('/desktop/preference', { model: m.ID });
                data.chat.preferred = m.ID;
                draw();
                status.textContent =
                  'Default saved. Reload after saving any temporary conversation.';
              }),
            );
        }
        if (m.Details?.length) {
          const d = element('details');
          d.dataset.id = m.ID;
          d.open = expanded.has(m.ID);
          d.append(element('summary', 'Model details'));
          for (const f of m.Details) d.append(element('p', f.Label + ' · ' + f.Value));
          card.append(d);
        }
      }
    }
    async function update() {
      clearTimeout(timer);
      if (!box.isConnected) return;
      const [next, chat] = await Promise.all([
        read('/desktop/models'),
        read('/desktop/chat').catch(() => null),
      ]);
      next.chat = chat;
      if (!box.isConnected) return;
      data = next;
      status.textContent = [data.Blocked, data.Message, data.OnlineError].filter(Boolean).join(' ');
      summary.replaceChildren(
        element('strong', 'NPU residency · ' + data.Budget),
        element('small', [data.Storage, data.FreeSpace].filter(Boolean).join(' · ')),
      );
      if (data.BudgetUsed != null)
        summary.append(
          element('meter', null, {
            max: 100,
            value: data.BudgetUsed,
            ariaLabel: 'Reserved NPU units',
          }),
        );
      summary.append(
        action('Refresh', update),
        action('Profiles', profiles),
        action('Import', () => panel('/models/imports')),
        action('Benchmarks', () => panel('/models/benchmarks')),
        action('Operations', () => {
          const page = screen('Model operations');
          page.append(action('Back', back), text(data.TasksMessage));
          for (const task of data.Tasks || [])
            group(page, task.Name, task.ModelID + ' · ' + task.Source);
          if (data.UnloadAllID) page.append(button('unload-all', data.UnloadAllID));
          if (data.CanInterruptAll) page.append(button('interrupt-all', 'all'));
          page.append(element('h3', 'Recent operations'));
          for (const item of [...(data.Jobs || []), ...(data.History || [])])
            group(
              page,
              item.Action + ' · ' + item.ModelID,
              [item.State, item.Started, item.Message].filter(Boolean).join(' · '),
            );
        }),
      );
      jobs.replaceChildren();
      for (const j of data.Jobs || []) {
        const card = group(jobs, j.Action + ' · ' + j.ModelID, j.State + ' · ' + j.Message);
        if (j.Progress != null)
          card.append(element('progress', null, { max: 100, value: j.Progress }));
        if (j.Action === 'download') card.append(button('cancel-download', j.ModelID));
      }
      draw();
      if (data.Pending || data.Watch || data.Jobs?.length)
        timer = setTimeout(
          () =>
            update().catch(() => {
              if (box.isConnected) status.textContent = 'Refresh failed. Check status.';
            }),
          5000,
        );
    }
    search.oninput = draw;
    status.textContent = 'Reading models…';
    try {
      await update();
    } catch {
      if (box.isConnected) status.textContent = 'Cannot read model status.';
    }
  }
  async function comfy() {
    const box = screen('ComfyUI');
    status.textContent = 'Checking the Pocket…';
    const [app, catalog] = await Promise.all([
      read(manage + 'comfy').catch(() => null),
      read('/desktop/models').catch(() => null),
    ]);
    if (!box.isConnected) return;
    const state = app?.state;
    status.textContent =
      {
        healthy: 'Running',
        starting: 'Starting…',
        created: 'Stopped',
        exited: 'Stopped',
        unhealthy: 'Health check failed',
        restarting: 'Restarting…',
      }[state] ||
      state ||
      'Unavailable';
    const card = group(
      box,
      'Tiiny Image Generation',
      'ComfyUI runs in Docker. The Tiiny node sends image generation to the Pocket NPU. Other workflow nodes run on CPU.',
    );
    const images = catalog?.Installed?.filter((m) => m.Capabilities?.includes('image'));
    const loaded = images?.filter((m) => m.Resident).map((m) => m.Name);
    card.append(
      text(
        !catalog
          ? 'Check image model status in Models.'
          : loaded?.length
            ? 'Loaded: ' + loaded.join(', ')
            : 'Load an image model before running a workflow.',
      ),
    );
    if (state === 'healthy' && app.origin) {
      const url = app.origin + '/';
      for (const [label, query] of [
        ['Open ComfyUI ↗', ''],
        ['Krea starter ↗', '?tiiny=krea'],
      ]) {
        const a = link(label, url + query);
        a.target = '_blank';
        a.rel = 'noopener noreferrer';
        card.append(a);
      }
      card.append(
        element(
          'small',
          'Use the private mesh and sign in to TiinyOS first. Choose the Krea starter for the Pocket node. Close Templates if it opens.',
        ),
      );
    }
    if (state === 'healthy' && !app.origin)
      card.append(text('Configure a private HTTPS hostname in site.json to open this workspace.'));
    card.append(
      action('Image models', () => models('image')),
      action('Refresh', comfy),
    );
    const op =
      state === 'Available'
        ? 'Install'
        : ['created', 'exited'].includes(state)
          ? 'Start'
          : ['healthy', 'unhealthy', 'starting', 'restarting'].includes(state)
            ? 'Stop'
            : '';
    if (op)
      card.append(
        action(op, () =>
          review(
            op + ' ComfyUI',
            op === 'Stop'
              ? 'Stopping can interrupt queued workflows. Wait for active jobs to finish. Saved files are kept.'
              : 'Start the packaged app on the private mesh. No models will be loaded or downloaded.',
            'comfy-' + op.toLowerCase(),
            'pocket-comfyui',
            '',
            comfy,
          ),
        ),
      );
    if (state === 'Not packaged')
      card.append(text('The Pocket needs the ARM64 image and gateway package first.'));
  }
  async function zeroClaw() {
    const box = screen('ZeroClaw');
    const refresh = () => zeroClaw();
    box.append(action('Refresh', refresh));
    status.textContent = 'Checking installation targets…';
    const [host, docker] = await Promise.all(
      ['host', 'zero-docker'].map((section) => read(manage + section).catch(() => null)),
    );
    if (!box.isConnected) return;
    status.textContent = '';
    const guest = group(
      box,
      'Incus · Command line',
      'Install the latest official CLI in a managed environment.',
    );
    const rows = (host?.rows || []).filter((row) => row.managed);
    const eligible = rows.filter(
      (row) =>
        row.status === 'Running' && row.canInstall && !row.agent && row.tools !== 'installing',
    );
    if (eligible.length) {
      const select = element('select', null, { ariaLabel: 'Install in environment' });
      select.append(new Option('Choose environment…', ''));
      for (const row of eligible) select.append(new Option(row.name, row.name));
      const install = action(
        'Install CLI',
        () => {
          if (!select.value) return;
          review(
            'Install ZeroClaw CLI',
            'Download the latest official release inside this guest. Installs curl and CA certificates if needed. Existing binaries are preserved. Run zeroclaw quickstart in the guest terminal after installation.',
            'zeroclaw',
            select.value,
            '',
            refresh,
          );
        },
        true,
      );
      install.disabled = true;
      select.onchange = () => {
        install.disabled = !select.value;
      };
      guest.append(select, install);
    } else
      guest.append(
        text(
          host?.ready
            ? 'No running environment is available for installation.'
            : 'Incus status unavailable.',
        ),
      );
    for (const row of rows.filter((row) => !eligible.includes(row))) {
      const label =
        row.agent || (row.tools === 'installing' ? 'Installing development tools' : row.status);
      guest.append(element('small', row.name + ' · ' + label));
      if (row.agent && row.browser && row.status === 'Running') {
        guest.append(
          element('a', 'Terminal · ' + row.name + ' ↗', {
            target: '_blank',
            rel: 'noopener noreferrer',
            href: '/desktop/terminal?id=' + encodeURIComponent(row.name),
          }),
        );
      }
    }
    guest.append(action('Manage environments', showEnvironments));
    const service = group(
      box,
      'Pocket · Docker',
      docker
        ? 'Official Debian ARM64 image · ' + docker.version + ' · ' + docker.state
        : 'Docker status unavailable. Check the Pocket host helper.',
    );
    if (!docker) return;
    if (docker.state === 'conflict') {
      service.append(
        text(
          'The container name is already in use by a different configuration. No changes will be made.',
        ),
      );
      return;
    }
    const operation = {
      available: [
        'Install Docker service',
        'zero-install',
        'Pull the official ZeroClaw ' +
          docker.version +
          ' image from GHCR and start it on this Pocket with a separate Docker volume. Uses up to 2 CPUs and 1 GiB RAM. Restarts at boot unless stopped. No Incus data or model credentials are copied.',
      ],
      running: [
        'Stop service',
        'zero-stop',
        'Interrupt active work. The Docker volume is preserved.',
      ],
      restarting: [
        'Stop service',
        'zero-stop',
        'Stop the restarting service. The Docker volume is preserved.',
      ],
      created: ['Start service', 'zero-start', 'Start the existing ZeroClaw container.'],
      exited: ['Start service', 'zero-start', 'Start the existing ZeroClaw container.'],
    }[docker.state];
    service.append(
      text(
        'Local port 42617 · Access requires an SSH tunnel and ZeroClaw pairing. Configure your model separately.',
      ),
    );
    if (operation) {
      const [title, op, description] = operation;
      service.append(
        action(
          title,
          () => review(title, description, op, 'pocket-zeroclaw', '', refresh),
          op !== 'zero-stop',
        ),
      );
    }
    const instructions = element('details');
    instructions.append(
      element('summary', 'Connect to ZeroClaw'),
      text(
        'From your computer, replace USER@POCKET with your Pocket SSH login and leave this tunnel open.',
      ),
      element('code', 'ssh -N -L 127.0.0.1:42617:127.0.0.1:42617 USER@POCKET'),
      text(
        'Open http://127.0.0.1:42617 on that computer. For the pairing code, run this command in a separate Pocket SSH session. Keep the output private.',
      ),
      element('code', 'sudo docker logs --tail 100 pocket-zeroclaw'),
    );
    service.append(instructions);
  }
  async function apps(label = '') {
    const box = screen('Agent Store');
    box.className = 'pc-wide';
    const search = element('input', null, {
      type: 'search',
      ariaLabel: 'Filter apps',
      placeholder: 'Search apps and agents',
      value: label,
    });
    const body = element('div');
    const back = () => apps(search.value);
    box.append(
      action('Resources', resources),
      action('Installed apps', () => panel('/apps')),
      action('Custom apps', () => panel('/apps/manage')),
      action('Environments', showEnvironments),
      action('Refresh', back),
      search,
      body,
    );
    status.textContent = 'Reading the Pocket catalog…';
    let custom, guests, workflow;
    const optional = (section) => read(manage + section).catch(() => null);
    const extra = Promise.all([optional('custom'), optional('host'), optional('comfy')]);
    const data = await optional('apps');
    if (!box.isConnected) return;
    status.textContent = data ? data.message : 'Catalog unavailable. Check your connection.';
    if (data?.uncertain)
      box.insertBefore(
        action('Review interrupted operation', () =>
          review(
            'Acknowledge',
            'Check the installed apps and vendor status first. This clears only the local warning. It does not stop or repeat the previous request.',
            'acknowledge',
            'reviewed',
            '',
            back,
          ),
        ),
        search,
      );
    function draw() {
      body.replaceChildren();
      const q = search.value.toLowerCase().trim();
      if ('comfyui image workflows tiiny npu docker'.includes(q))
        group(
          body,
          'ComfyUI',
          'Docker · Tiiny image API · ' + (workflow?.state || 'Status unavailable'),
        ).append(action('Manage ComfyUI', comfy));
      if ('zeroclaw incus official cli docker'.includes(q))
        group(body, 'ZeroClaw', 'Incus CLI or Pocket Docker service').append(
          action('Choose installation', zeroClaw),
        );
      for (const app of custom || []) {
        if (!('custom docker ' + app.name).toLowerCase().includes(q)) continue;
        group(
          body,
          app.name,
          [
            'Custom Docker',
            app.status,
            app.persistent ? 'Persistent data' : '',
            app.backups + ' backups',
          ]
            .filter(Boolean)
            .join(' · '),
        ).append(action('App maintenance', () => panel('/apps/manage')));
      }
      for (const row of guests?.rows || []) {
        if (!row.managed || !('incus ' + row.name + ' ' + row.agent).toLowerCase().includes(q))
          continue;
        group(
          body,
          row.name,
          ['Incus', row.status, row.agent, row.resources].filter(Boolean).join(' · '),
        ).append(action('Manage environment', showEnvironments));
      }
      for (const a of data?.apps || []) {
        if (![a.ID, a.Name, a.Target].join(' ').toLowerCase().includes(q)) continue;
        const card = group(
          body,
          a.Name,
          [
            'Vendor Docker',
            a.Target,
            a.Version,
            a.Bytes ? Math.ceil(a.Bytes / 1048576) + ' MiB' : '',
            a.Status,
          ]
            .filter(Boolean)
            .join(' · '),
        );
        for (const op of a.Actions || []) {
          const title = { start: 'Start', stop: 'Stop', install: 'Install' }[op];
          if (!data.uncertain)
            card.append(
              action(
                title,
                () =>
                  review(
                    title + ' ' + a.Name,
                    op === 'install'
                      ? 'Download ' +
                          a.Version +
                          ' from Tiiny and install it on this Pocket using Docker. The vendor controls the image and service configuration.'
                      : op === 'stop'
                        ? 'This interrupts active users of this service.'
                        : 'Start this Docker service on the Pocket.',
                    op,
                    a.ID,
                    a.Version + '|' + a.Service,
                    back,
                  ),
                op !== 'stop',
              ),
            );
        }
      }
      if (!body.children.length)
        body.append(text('No matching listing. Clear the search to see the whole catalog.'));
    }
    search.oninput = draw;
    draw();
    [custom, guests, workflow] = await extra;
    if (box.isConnected) draw();
  }
  async function services() {
    const box = screen('Host services');
    box.className = 'pc-wide';
    status.textContent = 'Reading host state…';
    const data = await read(manage + 'services').catch(() => null);
    if (!box.isConnected) return;
    box.append(action('Refresh', services), action('Pocket settings', settings));
    if (!data) {
      status.textContent = 'Host service unavailable.';
      return;
    }
    const { containers, units, usb, display } = data;
    const state = (name) => containers[name] || 'missing';
    const unit = (name) =>
      [units[name]?.state, units[name]?.policy].filter(Boolean).join(' · ') || 'unknown';
    const failures = Object.keys(units).filter((name) => units[name].state === 'failed');
    status.textContent = failures.length
      ? 'Failed units · ' + failures.join(', ')
      : 'No monitored unit failures';
    function control(card, id, start, label, description) {
      const op = start ? 'service-start' : 'service-stop';
      card.append(action(label, () => review(label, description, op, id, '', services)));
    }
    const timer = units['Model residency'];
    const models = group(box, 'Model residency', unit('Model residency'));
    models.append(
      text(
        'Remember the last idle set of models and restore it after a reboot and storage unlock.',
      ),
    );
    if (['enabled', 'disabled'].includes(timer?.policy)) {
      const enable = timer.policy === 'disabled';
      control(
        models,
        'residency',
        enable,
        enable ? 'Enable automatic restore' : 'Disable automatic restore',
        enable
          ? data.standalone
            ? 'Remember the next idle model set. After restart and unlock, load any missing models one at a time.'
            : 'Resume tracking and restoration. A previously saved set may load if the Pocket has rebooted.'
          : 'Stop tracking and automatic restore. Running models stay loaded and any restore already in progress can finish.',
      );
    }
    if (data.standalone) {
      status.textContent = 'Standalone management';
      models.append(text(data.pending ? 'Restore pending. Check running models before making changes.' :
        data.models ? 'Last saved models · ' + (data.models.join(', ') || 'None') :
        timer.policy === 'enabled' ? 'Waiting for an idle model inventory.' : 'Automatic restore is off.'));
      if (!containers) return;
    }
    const names = ['kb_service', 'vault-llama', 'vault-ocr'];
    const vault = group(
      box,
      'Tiiny Vault',
      names.filter((n) => state(n) === 'running').length + ' of 3 running',
    );
    vault.append(
      text(names.map((n) => n + ' · ' + state(n)).join('\n')),
      element(
        'small',
        'Vendor startup can restore Vault after unlock. Legacy stop rule · ' +
          unit('Legacy Vault stop rule'),
      ),
    );
    if (names.every((n) => ['running', 'exited', 'created'].includes(state(n)))) {
      if (names.some((n) => state(n) !== 'running'))
        control(
          vault,
          'vault',
          true,
          'Start Vault',
          'Start the three vendor services. Allow time for indexing and health checks. The default memory provider stays unchanged.',
        );
      if (names.some((n) => state(n) === 'running'))
        control(
          vault,
          'vault',
          false,
          'Stop Vault',
          'Stop the knowledge base, Vault inference and OCR. This interrupts indexing and disables vendor Vault for all clients. Data stays on disk. This applies until manually started or restored by vendor startup.',
        );
    }
    const memory = group(
      box,
      'Hindsight',
      state('pocket-hindsight') + ' · Memory gateway ' + unit('Memory gateway'),
    );
    memory.append(
      text(
        'The shared bank serves chat and connected agents. The database stays on disk when stopped.',
      ),
    );
    if (state('pocket-hindsight') === 'running')
      control(
        memory,
        'hindsight',
        false,
        'Stop Hindsight',
        'Recall, uploads, retention and agent access will be unavailable. Wait for active requests to finish first. This stays stopped across reboots until started again.',
      );
    if (['exited', 'created'].includes(state('pocket-hindsight')))
      control(
        memory,
        'hindsight',
        true,
        'Start Hindsight',
        'Start the shared CPU memory service. Allow time for the database and local models to become ready.',
      );
    const uploader = group(
      box,
      'USB model uploader',
      state('ainode-local-models') + ' · ' + (usb ? 'USB connected' : 'Waiting for USB'),
    );
    uploader.append(
      text(
        data.usbAddress
          ? 'USB only · ' + data.usbAddress + ':18433'
          : 'USB uploader address not configured',
      ),
      element('small', 'Address check · ' + unit('USB uploader gate')),
    );
    const desktop = group(box, 'Graphical desktop', unit('Graphical desktop'));
    desktop.append(
      text(
        display
          ? 'A display device is present.'
          : 'No display device detected. Keep GDM masked to avoid repeated login attempts.',
      ),
    );
    const other = group(box, 'System status', 'Read only');
    for (const name of [
      'Console gateway',
      'Signed maintenance',
      'Incus watchdog',
      'Tailscale',
      'Resume preparation',
    ]) {
      other.append(text(name + ' · ' + unit(name)));
    }
    other.append(
      text('TiinyOS desktop service · ' + state('pocket-tiinyos-services')),
      text('Pocket Audio · ' + state('wa-pocket-audio')),
    );
  }
  function setup() {
    const box = screen('Set up this Pocket');
    box.className = 'pc-wide';
    box.append(
      action('Back', settings),
      action('Check again', setup),
      text(
        'Review each step at your own pace. Checks are read-only. Optional services can stay off.',
      ),
    );
    group(
      box,
      '1 · Administrator',
      'Signed in. Keep independent recovery access and use a separate console password.',
    ).append(action('Account', () => panel('/settings/account')));
    const results = new Map();
    const support = action('Preview diagnostics', () => {
      const page = screen('Review diagnostics');
      const state = (path) => results.get(path);
      const firmware = state('/firmware/status');
      const models = state('/desktop/models');
      const host = state(manage + 'host');
      const memory = state('/desktop/memory');
      const mesh = state(manage + 'mesh');
      const build = state('/healthz');
      const version = (value) =>
        typeof value === 'string' && /^\d{1,3}\.\d{1,3}\.\d{1,3}(?:-(?:alpha|preview)\.\d{1,3})?$/.test(value)
          ? value
          : 'unknown';
      const report = {
        format: 'pocket-support-v1',
        console: version(build?.version),
        firmware: version(firmware?.Installed),
        mode: document.querySelector('meta[name=pocket-observe]') ? 'observation' : 'standard',
        viewport: window.innerWidth < 720 ? 'narrow' : 'wide',
        updater: !firmware?.Reachable
          ? 'unavailable'
          : firmware.Active || firmware.Pending
            ? 'busy'
            : 'idle',
        modelStatus: !models
          ? 'unavailable'
          : models.Pending || models.Jobs?.length
            ? 'busy'
            : models.Blocked
              ? 'restricted'
              : 'available',
        incus: !host?.ready ? 'unavailable' : host.image ? 'ready' : 'image required',
        mesh: !mesh ? 'unavailable' : mesh.state === 'Running' ? 'running' : 'inactive',
        hindsight: !memory
          ? 'unavailable'
          : memory.configured === false
            ? 'unconfigured'
            : memory.online
              ? 'online'
              : 'offline',
      };
      const content = JSON.stringify(report, null, 2);
      page.append(
        text(
          'Review these fields before sharing. The report stays in your browser until you save it. No logs or account details are included.',
        ),
        element('pre', content),
        action('Back', setup),
      );
      if (download)
        page.append(action('Save report', () => download('pocket-support.json', content)));
    });
    support.disabled = true;
    box.append(support);
    let pending = 0;
    function observe(path) {
      pending++;
      const result = read(path).then((data) => {
        results.set(path, data);
        return data;
      });
      const done = () => {
        if (--pending === 0) support.disabled = false;
      };
      result.then(done, done);
      return result;
    }
    observe('/healthz').catch(() => {});
    function check(title, path, describe, links) {
      const card = group(box, title, 'Checking…');
      card.append(...links);
      observe(path)
        .then((data) => {
          if (box.isConnected) card.querySelector('small').textContent = describe(data);
        })
        .catch(() => {
          if (box.isConnected)
            card.querySelector('small').textContent =
              'Status unavailable. Check the service and try again.';
        });
    }
    check(
      '2 · Device',
      '/firmware/status',
      (d) =>
        d.Reachable
          ? 'Firmware ' + d.Installed + (d.UpdateAvailable ? ' · Update available' : '')
          : 'Device offline',
      [action('Firmware', () => firmware()), action('Resources', resources)],
    );
    check('3 · Private access', manage + 'mesh', (d) => 'Tailscale · ' + d.state + ' · optional', [
      action('Console access', consoleAccess),
      action('Networks', () => panel('/network')),
      action('Tailscale', mesh),
    ]);
    check(
      '4 · Models',
      '/desktop/models',
      (d) =>
        d.Blocked ||
        (d.Installed || []).filter((m) => m.Resident).length +
          ' resident · ' +
          (d.Budget || 'Unknown budget'),
      [action('Manage models', () => models()), action('Default chat model', modelPreference)],
    );
    check(
      '5 · Memory',
      '/desktop/memory',
      (d) =>
        (d.enabled ? 'Hindsight selected' : 'Vault selected') +
        ' · Hindsight ' +
        (d.online ? 'online' : 'offline') +
        (d.enabled ? (d.retain ? ' · Chat retention on' : ' · Chat retention off') : ''),
      [action('Choose memory', memory)],
    );
    check(
      '6 · Agent environments',
      manage + 'host',
      (d) =>
        !d.ready
          ? 'Optional Incus helper unavailable'
          : !d.image
            ? 'Missing Debian image'
            : d.rows.filter((r) => r.managed).length + ' managed environments',
      [action('Environments', environments), action('Apps and agents', () => apps())],
    );
  }

  function resources() {
    const box = screen('Resources');
    box.className = 'pc-wide';
    const live = element('div'),
      extra = element('div'),
      history = [];
    const gib = (n) =>
      Number.isFinite(n) && n >= 0 ? (n / 2 ** 30).toFixed(2) + ' GiB' : 'Unavailable';
    box.append(
      action('Back', settings),
      action('Benchmarks', () => panel('/models/benchmarks')),
      text(
        'Live utilization · Up to 60 samples, every five seconds while visible. History clears on close.',
      ),
      live,
      action('Refresh workloads', workloads),
      extra,
    );
    async function tick() {
      if (!box.isConnected) return;
      if (!document.hidden) {
        const data = await read('/desktop/resources').catch(() => null);
        if (!box.isConnected) return;
        live.replaceChildren();
        if (!data) live.append(text('Readings unavailable. Retrying…'));
        else {
          history.push(data);
          if (history.length > 60) history.shift();
          const grid = element('div', null, { className: 'pc-samples' });
          live.append(grid);
          for (const [key, label] of [
            ['soc', 'CPU'],
            ['ram', 'RAM'],
            ['npu', 'NPU'],
          ]) {
            const valid = (n) => Number.isFinite(n) && n >= 0 && n <= 100;
            const val = data[key];
            const card = group(grid, label, valid(val) ? val.toFixed(1) + '%' : 'Unavailable');
            const bars = element('div', null, { className: 'pc-history' });
            const samples = history.map((r) => r[key]).filter(valid);
            if (samples.length)
              card.append(element('small', 'Peak ' + Math.max(...samples).toFixed(1) + '%'));
            for (const v of samples)
              bars.append(
                element('progress', null, {
                  value: v,
                  max: 100,
                  title: v.toFixed(1) + '%',
                  ariaLabel: label + ' sample',
                }),
              );
            card.append(bars);
          }
          if (data.passive) {
            live.append(
              element('small', 'Read-only system counters · Dedicated NPU polling is off.'),
            );
            if (data.diskTotal > 0)
              live.append(
                element('p', 'Storage · ' + gib(data.diskUsed) + ' used of ' + gib(data.diskTotal)),
              );
          }
          const facts = [];
          if (data.totalMB > 0 && Number.isFinite(data.usedMB))
            facts.push(data.usedMB + ' / ' + data.totalMB + ' MB');
          if (Number.isFinite(data.temperature)) facts.push(data.temperature + ' °C');
          if (Number.isFinite(data.watts)) facts.push(data.watts + ' W');
          live.append(
            element(
              'small',
              'NPU · ' +
                (facts.join(' · ') || 'No additional telemetry') +
                ' · ' +
                new Date().toLocaleTimeString(),
            ),
          );
        }
      }
      setTimeout(tick, 5000);
    }
    async function workloads() {
      extra.replaceChildren(text('Reading host counters…'));
      const [u, speed] = await Promise.all([
        read(manage + 'usage').catch(() => null),
        read(manage + 'speed').catch(() => null),
      ]);
      if (!box.isConnected) return;
      extra.replaceChildren();
      if (speed?.model) {
        const rate = (v) => (Number.isFinite(v) ? v.toFixed(2) + ' tok/s' : 'Unavailable');
        const result = group(
          extra,
          'Last sustained benchmark',
          speed.model + ' · ' + new Date(speed.at).toLocaleString(),
        );
        result.append(
          text('Prompt processing · ' + rate(speed.prefill)),
          text('Decode · ' + rate(speed.decode)),
          element('small', 'Saved engine timings. Current power readings are separate.'),
        );
      }
      if (!u) {
        extra.append(text('Host counters unavailable. Check the host helper.'));
        return;
      }
      group(
        extra,
        'Data storage',
        gib(u.free) + ' free of ' + gib(u.total) + ' · ' + new Date().toLocaleTimeString(),
      );
      for (const [title, rows] of [
        ['Docker', u.docker],
        ['Incus', u.guests],
      ]) {
        const card = group(
          extra,
          title,
          !rows
            ? 'Unavailable'
            : !rows.length
              ? 'No workloads'
              : title === 'Docker'
                ? 'CPU across all cores · RAM used / limit · tasks'
                : 'Managed guests · RAM used · processes',
        );
        for (const r of rows || [])
          card.append(
            element(
              'p',
              [r.name, r.cpu || r.status, r.cpu ? r.memory : gib(r.memory), r.tasks]
                .filter((v) => v != null)
                .join(' · '),
            ),
          );
      }
    }
    tick();
    workloads();
  }
  async function consoleAccess() {
    const box = screen('Console access');
    status.textContent = 'Checking HTTPS addresses…';
    const data = await read(manage + 'access').catch(() => null);
    if (!box.isConnected) return;
    box.append(action('Pocket settings', settings), action('Refresh', consoleAccess));
    if (!data) {
      status.textContent = 'Enable automatic startup in setup to manage network access.';
      return;
    }
    const methods = {
      lan: 'Local network', usb: 'USB Ethernet', mesh: 'Tailscale or Headscale',
    };
    const choices = { ssh: [], lan: ['lan'], usb: ['usb'], mesh: ['mesh'],
      local: ['lan', 'usb'], 'lan-mesh': ['lan', 'mesh'], 'usb-mesh': ['usb', 'mesh'],
      all: ['lan', 'usb', 'mesh'] };
    const selected = new Set(choices[data.mode]);
    status.textContent = data.failed ? 'An HTTPS listener failed. Check port 18443 and refresh.' :
      'Connected through ' + (methods[data.current] || 'SSH recovery');
    const card = group(box, 'Network access', 'SSH recovery always stays available. Clear all options for SSH only.');
    const apply = action('Review changes', () => {
      const mode = Object.keys(choices).find(k => choices[k].length === selected.size &&
        choices[k].every(kind => selected.has(kind)));
      const summary = mode === 'ssh' ? 'Only SSH recovery will be available.' :
        'Allow HTTPS on ' + choices[mode].map(k => methods[k]).join(', ') + '. Other direct connections will close.';
      review('Change console access', summary, 'console-access', 'console', mode, consoleAccess);
    });
    apply.disabled = true;
    for (const [kind, name] of Object.entries(methods)) {
      const line = element('label', null, {className:'pc-access-line'});
      const check = element('input', null, {type:'checkbox',checked:selected.has(kind),disabled:data.current===kind});
      check.onchange = () => {
        if (check.checked) selected.add(kind); else selected.delete(kind);
        apply.disabled = Object.keys(methods).every(k => selected.has(k) === choices[data.mode].includes(k));
      };
      line.append(check, name + (data.current === kind ? ' · In use' : ''));
      card.append(line);
    }
    card.append(apply);
    if (data.current) card.append(text('Use another connection or SSH recovery before disabling the current network.'));
    if (data.fingerprint && data.addresses.length) {
      const identity = group(box, 'Device certificate', 'Compare the SHA-256 fingerprint with the one shown over trusted SSH before entering a password.');
      identity.append(element('code', data.fingerprint.match(/../g).join(':'), {className:'pc-fingerprint'}));
    }
    for (const row of data.addresses) {
      const item = group(box, methods[row.kind], row.device);
      const url = new URL(row.url);
      if (url.protocol !== 'https:' || url.port !== '18443') continue;
      item.append(element('a', row.url, {href:row.url, target:'_blank', rel:'noopener noreferrer'}));
      if (window.pocketQR) item.append(window.pocketQR(row.url));
      if (row.kind === 'lan' && data.hostname)
        item.append(text('If your network supports mDNS, try https://' + data.hostname + ':18443/'));
    }
    if (data.names?.length) box.append(text('Custom certificate names · ' + data.names.join(', ')));
    if (!data.addresses.length) box.append(text(data.mode==='ssh'?'Direct HTTPS is off.':'Waiting for a selected network. Check the connection, then refresh.'));
  }
  function settings() {
    const box = screen('Pocket settings');
    box.append(action('Setup guide', setup), action('Resources', resources));
    group(box, 'Device', 'Power, firmware and connectivity').append(
      action('Power', power),
      action('Host services', services),
      action('Firmware', () => firmware()),
      action('Console access', consoleAccess),
      action('Networks', () => panel('/network')),
      action('Wi-Fi', () => panel('/network/wifi')),
      action('Tailscale', mesh),
    );
    group(box, 'Security', 'Account, sessions and credentials').append(
      action('Device account', () => panel('/settings/account')),
      action('Access and API keys', () => panel('/settings/access')),
      element('a', 'Maintenance ↗', { href: '/maintenance/', target: '_blank', rel: 'noopener' }),
    );
    group(box, 'Workspace').append(
      action('Default chat model', modelPreference),
      action('Environments', environments),
      action('Device details', () => panel('/settings')),
    );
  }
  async function power() {
    const box = screen('Power');
    const p = await read(manage + 'power').catch(() => null);
    if (!box.isConnected) return;
    if (!p) {
      box.append(text('Power settings unavailable.'), action('Retry', power));
      return;
    }
    group(
      box,
      'Auto power-on',
      'Start when connected to power. Encrypted storage still needs unlocking.',
    ).append(
      action(p.enabled ? 'Turn off' : 'Turn on', () =>
        review(
          p.enabled ? 'Disable auto power-on' : 'Enable auto power-on',
          'Change the Pocket’s behavior when external power is connected.',
          p.enabled ? 'ac-off' : 'ac-on',
          'pocket',
          '',
          power,
        ),
      ),
    );
    status.textContent = 'Checking for active operations…';
    const state = await read(manage + 'readiness').catch(() => null);
    if (!box.isConnected) return;
    status.textContent = state?.blocked ?? 'Could not verify device state.';
    box.append(action('Refresh', power));
    if (!state || state.blocked) return;
    for (const op of ['restart', 'shutdown'])
      box.append(action(op === 'restart' ? 'Restart' : 'Shut down', () => confirmPower(op)));
  }
  async function confirmPower(op) {
    const box = screen(op === 'restart' ? 'Restart the Pocket?' : 'Shut down the Pocket?');
    box.append(
      text(
        'All apps and agents will be interrupted. Save work first. Storage requires unlocking after startup.',
      ),
      action('Cancel', power),
      action(op === 'restart' ? 'Restart' : 'Shut down', () => sendPower(op), true),
    );
  }
  async function sendPower(op) {
    const box = screen('Pocket power');
    status.textContent = 'Checking for active operations…';
    try {
      await change(op, 'pocket');
      if (box.isConnected) status.textContent = 'Power request accepted.';
    } catch (e) {
      if (e.message.startsWith('Changed')) {
        status.textContent = 'Device busy or idle state unavailable. No power request sent.';
        return;
      }
      status.textContent = 'Power request unconfirmed. Waiting for device status…';
    }
    if (!box.isConnected) return;
    box.append(
      text(
        op === 'restart'
          ? 'Watching for restart. This page will reconnect after the Pocket returns.'
          : 'Waiting for disconnect. If the device turns off, power it on locally to reconnect.',
      ),
    );
    let offline = false;
    for (let n = 0; n < 75 && box.isConnected; n++) {
      await new Promise((resolve) => setTimeout(resolve, 2000));
      try {
        const r = await fetch('/unlock/state', {
          cache: 'no-store',
          signal: AbortSignal.timeout(3000),
        });
        const s = await r.json();
        if (s.storage === 'locked' || (offline && s.ready)) {
          location.assign('/');
          return;
        }
        if (!s.ready) offline = true;
      } catch {
        offline = true;
      }
      if (offline) status.textContent = 'Connection lost. Waiting for the Pocket…';
    }
    if (box.isConnected)
      box.append(text('Could not verify the final power state.'), link('Reconnect', '/'));
  }
  async function host(box) {
    const data = await read(manage + 'host').catch(() => null);
    if (!box.isConnected) return;
    if (!data)
      box.append(
        text('The native management service is unavailable. Check the host installation.'),
      );
    return data;
  }
  const standardServer = 'https://controlplane.tailscale.com';
  function loginLink(m) {
    if (!m.url) return null;
    const url = new URL(m.url);
    if (
      url.protocol !== 'https:' ||
      url.username ||
      url.password ||
      !(
        url.origin === m.server ||
        (m.server === standardServer && url.origin === 'https://login.tailscale.com')
      )
    )
      return null;
    return element('a', 'Continue sign-in ↗', {
      href: url.href,
      target: '_blank',
      rel: 'noopener noreferrer',
      className: 'pc-login',
    });
  }
  async function mesh() {
    const box = screen('Tailscale');
    status.textContent = 'Checking connection…';
    const m = await read(manage + 'mesh').catch(() => null);
    if (!box.isConnected) return;
    status.textContent = '';
    box.append(action('Refresh', mesh));
    if (!m) {
      status.textContent = 'Could not contact the host service.';
      return;
    }
    const profile = m.profiles?.find((p) => p.selected);
    const current = group(
      box,
      m.state === 'Running' ? 'Connected' : m.state,
      profile?.name || 'Private network',
    );
    if (m.server) current.append(text(m.server === standardServer ? 'Tailscale' : m.server));
    if (m.state === 'Running' && m.ips?.length) current.append(text(m.ips.join('\n')));
    const signIn = loginLink(m);
    if (signIn)
      current.append(
        signIn,
        element('small', 'Complete authorization in the new tab, then refresh here.'),
      );
    if (m.state === 'Not installed') {
      box.append(
        action('Install Tailscale', () =>
          review(
            'Install Tailscale',
            'Download the verified ARM64 package and enable the native client at startup. Refresh after installation.',
            'install-mesh',
            'pocket',
            '',
            mesh,
          ),
        ),
      );
      return;
    }
    if (m.limited) {
      current.append(text('Profile details unavailable. Check the native Tailscale client.'));
      return;
    }
    const choose = (target, label, description, op, option = '') =>
      target.append(action(label, () => review(label, description, op, 'pocket', option, mesh)));
    if (m.state === 'Service offline') {
      choose(current, 'Start Tailscale', 'Start the existing native client.', 'tailscale');
      return;
    }
    if (m.state === 'Stopped')
      choose(
        current,
        'Reconnect',
        'Reconnect using the saved account and network settings.',
        'tailscale',
      );
    if (['Running', 'Starting', 'NeedsMachineAuth'].includes(m.state))
      choose(
        current,
        'Disconnect',
        'Disconnect this Pocket from its private network. Your current account and settings will be kept.',
        'mesh-down',
      );
    if (m.state === 'NeedsMachineAuth')
      current.append(text('Ask the network administrator to approve this device, then refresh.'));
    if (!m.server) return;
    const others = m.profiles?.filter((p) => !p.selected) || [];
    if (others.length) {
      const saved = group(box, 'Saved accounts', 'Switch without entering credentials again.');
      for (const p of others)
        choose(
          saved,
          'Switch to ' + p.name,
          'Use saved account ' + p.name + ' (' + p.id + ').',
          'mesh-switch',
          p.id,
        );
    }
    if (!['Stopped', 'Running', 'NeedsLogin', 'NeedsMachineAuth'].includes(m.state)) return;
    const login = group(
      box,
      'Connect an account',
      'Signing in starts a new profile. Your saved profiles remain available.',
    );
    choose(
      login,
      'Sign in to Tailscale',
      'Sign in to the standard Tailscale service in your browser.',
      'mesh-login',
      standardServer,
    );
    const custom = element('details');
    custom.append(element('summary', 'Custom server (Headscale)'));
    const server = element('input', null, {
      type: 'url',
      placeholder: 'https://headscale.example.org',
      ariaLabel: 'Custom server URL',
      autocomplete: 'off',
      maxLength: 255,
    });
    if (m.server !== standardServer) server.value = m.server;
    custom.append(
      server,
      element(
        'small',
        'Enter an HTTPS server name with an optional port. Do not paste an authentication key.',
      ),
    );
    custom.append(
      action('Use custom server', () => {
        const raw = server.value.trim();
        if (
          !/^https:\/\/(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,63}(:[0-9]{1,5})?\/?$/i.test(
            raw,
          )
        )
          throw Error('Enter an HTTPS hostname without a path.');
        let url;
        try {
          url = new URL(raw);
        } catch {
          throw Error('Check the server and port.');
        }
        if (url.port === '0' || /\.(localhost|localdomain)$/.test(url.hostname))
          throw Error('Check the server and port.');
        review(
          'Use custom server',
          'Start a new sign-in with ' + url.origin + '. Only use a server you trust.',
          'mesh-login',
          'pocket',
          url.origin,
          mesh,
        );
      }),
    );
    login.append(custom);
  }
  async function environments() {
    const box = screen('Environments');
    box.className = 'pc-wide';
    const data = await host(box);
    if (!data) return;
    box.append(action('Refresh', environments));
    if (!data.ready) {
      box.append(text('Incus is unavailable. Check the host setup.'));
      return;
    }
    function sizes(row) {
      const fields = element('div', null, { className: 'pc-limits' });
      function field(title, choices, initial) {
        const label = element('label', title);
        const select = element('select', null, { ariaLabel: title });
        for (const value of choices) select.append(new Option(value, value));
        select.value = initial;
        if (!select.value) select.prepend(new Option('Choose…', '', true, true));
        label.append(select);
        fields.append(label);
        return select;
      }
      const cpu = field(
        'CPUs',
        Array.from({ length: 10 }, (_, i) => i + 1),
        row ? row.cpu : 1,
      );
      const ram = field(
        'RAM (GiB)',
        Array.from({ length: 19 }, (_, i) => i + 2),
        row ? row.memory?.replace(/GiB$/, '') : 2,
      );
      const tasks = field('Tasks', [512, 1024, 2048, 4096], row ? row.tasks : 512);
      return {
        fields,
        get value() {
          return [cpu.value, ram.value, tasks.value].join('-');
        },
        get description() {
          if (!cpu.value || !ram.value || !tasks.value) throw Error('Choose all three limits.');
          return (
            cpu.value +
            (cpu.value === '1' ? ' CPU' : ' CPUs') +
            ' · ' +
            ram.value +
            ' GiB · ' +
            tasks.value +
            ' tasks'
          );
        },
      };
    }
    box.append(
      element(
        'small',
        'Limits are per guest. CPU and RAM are shared with models and other services. Tasks include processes and threads.',
      ),
    );
    const devWarning =
      'Allows nested containers in this unprivileged guest. It shares the Pocket kernel and has no host Docker socket. Install development tools separately after starting.';
    const guests = element('div');
    if (data.image) {
      const draft = element('details', null, { className: 'pc-create', open: !data.rows.length });
      draft.append(element('summary', 'New Debian environment'));
      box.append(draft);
      const create = group(
        draft,
        'Workspace template',
        'Unprivileged ARM64 container · shared storage pool · no host folders or device passthrough',
      );
      const name = element('input', null, {
        placeholder: 'workspace',
        ariaLabel: 'Environment name',
        maxLength: 28,
      });
      const size = sizes();
      const preset = element('select', null, { ariaLabel: 'Workspace template' });
      for (const title of ['Minimal', 'Agent', 'Container development'])
        preset.append(new Option(title, title));
      preset.onchange = () => {
        const values = {
          Minimal: ['1', '2', '512'],
          Agent: ['2', '4', '1024'],
          'Container development': ['4', '8', '2048'],
        }[preset.value];
        size.fields.querySelectorAll('select').forEach((s, i) => (s.value = values[i]));
        dev.checked = preset.selectedIndex === 2;
        browser.checked = preset.selectedIndex > 0;
      };
      create.append(preset);
      const browser = element('input', null, { type: 'checkbox' });
      const dev = element('input', null, { type: 'checkbox' });
      const development = element('label', 'Container development');
      development.prepend(dev);
      development.append(element('small', devWarning));
      const access = element('label', 'Browser terminal and file transfers');
      access.prepend(browser);
      access.append(
        element(
          'small',
          'Console administrators can manage files and run commands as root inside this guest. Uses the Pocket’s connection. No guest SSH or Tailscale required.',
        ),
      );
      create.append(
        name,
        access,
        development,
        size.fields,
        action(
          'Create',
          () => {
            if (name.value === 'pocket-dev')
              throw Error('This name is reserved for the owner workspace.');
            if (!/^[a-z](?:[a-z0-9-]{0,26}[a-z0-9])?$/.test(name.value))
              throw Error(
                'Use 1–28 lowercase letters, digits or hyphens. Start with a letter and end with a letter or digit.',
              );
            review(
              'Create environment',
              'Debian · ' +
                size.description +
                ' · created stopped on the Pocket.' +
                (dev.checked ? ' Container development enabled. ' + devWarning : '') +
                (browser.checked
                  ? ' Browser access grants guest root to console administrators.'
                  : ' Browser access is off.'),
              'create',
              name.value,
              size.value + (dev.checked ? '-dev' : '') + (browser.checked ? '-browser' : ''),
              environments,
            );
          },
          true,
        ),
      );
    } else box.append(text('No compatible local Debian image available.'));
    box.append(guests);
    for (const row of data.rows) {
      const card = group(
        guests,
        row.name,
        [row.status, row.resources, row.agent].filter(Boolean).join(' · '),
      );
      if (!row.managed) {
        card.append(element('small', 'Protected · view only'));
        continue;
      }
      if (row.nesting) {
        card.append(element('small', 'Container development enabled'));
        const detail = {
          available: 'Ready for development tools.',
          installing: 'Installing packages inside Debian. Refresh to check progress.',
          ready: 'Docker active · docker-compose, Git, Make, SSH client and kubectl installed.',
          offline: 'Development tools installed. Docker is stopped.',
          failed:
            'Setup incomplete. Check journalctl -u pocket-dev-tools in Terminal before retrying.',
          existing: 'Existing Docker installation. Manage it in Terminal.',
          unknown: 'Tool status unavailable. Refresh after the guest finishes starting.',
        }[row.tools];
        if (detail) card.append(element('p', detail));
      }
      const add = (name, op, description, target = card) =>
        target.append(
          action(name, () => review(name, description, op, row.name, '', environments)),
        );
      if (row.browser)
        add(
          'Disable browser access',
          'disable-browser',
          'Disconnect terminals and disable guest file transfers. Existing services can keep running.',
        );
      else
        add(
          'Enable browser access',
          'enable-browser',
          'Grant console administrators root access inside this guest for terminal commands and file transfers. No additional network ports will open.',
        );
      if (row.status === 'Running') {
        if (row.browser)
          card.append(
            element('a', 'Terminal ↗', {
              target: '_blank',
              rel: 'noopener noreferrer',
              href: '/desktop/terminal?id=' + encodeURIComponent(row.name),
            }),
          );
        card.append(action('Files', () => files(row.name, '/', row.browser)));
        if (row.nesting && ['available', 'failed'].includes(row.tools))
          add(
            row.tools === 'failed' ? 'Retry development tools' : 'Install development tools',
            'dev-tools',
            'Install Debian Docker, docker-compose, Git, Make, curl, SSH client and kubectl in this guest. Switch guest iptables to legacy mode and enable Docker at guest boot. Use a fresh guest without custom firewall rules. No server credentials or Kubernetes cluster are configured.',
          );
        if (row.tools === 'installing') continue;
        add('Stop', 'halt', 'Request a graceful stop. This interrupts work in this environment.');
      }
      if (row.status === 'Stopped') {
        add('Start', 'boot', 'Start this environment with its configured resource limits.');
        if (row.nesting)
          add(
            'Disable container development',
            'disable-dev',
            'Disable nesting. Guest packages and data stay in place. Nested workloads may no longer start.',
          );
        else add('Enable container development', 'enable-dev', devWarning);
        const options = element('details');
        options.append(element('summary', 'Resource limits, snapshots and removal'));
        card.append(options);
        const size = sizes(row);
        options.append(
          size.fields,
          action('Change limits', () =>
            review('Change limits', size.description, 'resize', row.name, size.value, environments),
          ),
        );
        const snapshots = row.snapshots || [];
        if (!row.snapshots) options.append(text('Update the host helper to manage snapshots.'));
        const label = element('input', null, {
          ariaLabel: 'Snapshot name',
          placeholder: 'before-update',
          maxLength: 28,
        });
        if (row.snapshots && snapshots.length < 8)
          options.append(
            label,
            action('Take snapshot', () => {
              const value = label.value.trim() || 'recovery';
              if (
                !/^[a-z](?:[a-z0-9-]{0,26}[a-z0-9])?$/.test(value) ||
                value === 'pocket-dev' ||
                snapshots.includes(value)
              )
                throw Error('Choose a unique lowercase snapshot name.');
              review(
                'Take snapshot',
                'Save ' + value + ' on this device. This consumes shared storage.',
                'snapshot-create',
                row.name,
                value,
                environments,
              );
            }),
          );
        for (const value of snapshots)
          options.append(
            action('Restore ' + value, () =>
              review(
                'Restore snapshot',
                'Replace files and settings with ' +
                  value +
                  '. Later changes will be lost. Browser access and container development will be disabled.',
                'snapshot-restore',
                row.name,
                value,
                environments,
              ),
            ),
            action('Delete snapshot ' + value, () =>
              review(
                'Delete snapshot',
                'Permanently delete the recovery point ' +
                  value +
                  '. The stopped environment and other snapshots stay in place.',
                'snapshot-delete',
                row.name,
                value,
                environments,
              ),
            ),
          );
        add(
          'Remove',
          'remove',
          'Permanently delete this stopped environment, including all files and snapshots.',
          options,
        );
      }
    }
  }
  const partSize = 512 * 1024,
    fileLimit = 128 * 1024 * 1024;
  const guestNonce = () => crypto.randomUUID().replaceAll('-', '');
  function pack(bytes) {
    let data = '';
    for (let i = 0; i < bytes.length; i += 8192)
      data += String.fromCharCode(...bytes.subarray(i, i + 8192));
    return btoa(data);
  }
  async function files(id, path, access) {
    const box = screen('Files · ' + id);
    box.className = 'pc-wide';
    const show = (p) => files(id, p, access);
    const child = (name) => (path === '/' ? '' : path) + '/' + name;
    box.append(
      action('Environments', environments),
      action('Refresh', () => show(path)),
      element('p', path),
    );
    if (path !== '/')
      box.append(action('Up', () => show(path.slice(0, path.lastIndexOf('/')) || '/')));
    const data = await (
      access
        ? post('/desktop/guest', { id, path, action: 'list', nonce: guestNonce() })
        : read('/desktop/manage/files?' + new URLSearchParams({ id, path }))
    ).catch(() => null);
    if (!box.isConnected) return;
    if (!data) {
      box.append(text('Cannot read this directory. Check guest permissions and browser access.'));
      return;
    }
    let busy = false;
    async function transfer(name, size, file) {
      if (busy) return;
      const nonce = guestNonce(),
        parts = [];
      const label = file ? 'Uploading' : 'Downloading';
      busy = true;
      const inputs = box.querySelectorAll('button,input');
      inputs.forEach((b) => (b.disabled = true));
      const progress = element('progress', null, { max: Math.max(1, size), value: 0 });
      box.prepend(progress);
      try {
        if (size > fileLimit || !name || name.includes('/') || ['.', '..'].includes(name))
          throw Error();
        for (let offset = 0; offset < size || offset === 0; offset += partSize) {
          if (!box.isConnected) return;
          status.textContent =
            label + ' ' + name + ' · ' + Math.floor((offset * 100) / Math.max(1, size)) + '%';
          const args = {
            action: file ? 'upload' : 'download',
            id,
            path: child(name),
            size,
            offset,
            nonce,
          };
          if (file)
            args.data = pack(
              new Uint8Array(await file.slice(offset, offset + partSize).arrayBuffer()),
            );
          const result = await post('/desktop/guest', args);
          if (!file) {
            const bytes = Uint8Array.from(atob(result.data), (c) => c.charCodeAt(0));
            if (bytes.length !== Math.min(size - offset, partSize)) throw Error();
            parts.push(bytes);
          }
          progress.value = Math.min(size, offset + partSize);
        }
        if (!box.isConnected) return;
        if (file) {
          await show(path);
          if (dialog.open && dialog.querySelector('#service-title').textContent === 'Files · ' + id)
            status.textContent = 'Uploaded ' + name;
        } else {
          const href = URL.createObjectURL(new Blob(parts, { type: 'application/octet-stream' }));
          element('a', null, { download: name, href }).click();
          setTimeout(() => URL.revokeObjectURL(href), 60000);
          status.textContent = 'Download ready · ' + name;
        }
      } catch {
        if (box.isConnected)
          status.textContent = file
            ? 'Upload unconfirmed. Choose a new name if the file exists. Check for a partial .pocket-upload file.'
            : 'Download interrupted. Refresh and check the file.';
      } finally {
        progress.remove();
        inputs.forEach((b) => (b.disabled = false));
        busy = false;
      }
    }
    if (access) {
      const input = element('input', null, { type: 'file', ariaLabel: 'Upload a file' });
      input.onchange = () => {
        const file = input.files[0];
        input.value = '';
        if (!file) return;
        if (file.size > fileLimit) {
          status.textContent = 'Choose a file up to 128 MiB.';
          return;
        }
        if (data.some((r) => r.name === file.name)) {
          status.textContent = 'A file with this name already exists. Choose a new name.';
          return;
        }
        if (confirm('Upload ' + file.name + ' into ' + id + ' at ' + path + '?'))
          transfer(file.name, file.size, file);
      };
      box.append(
        text(
          'Guest root · 128 MiB per file · existing files are preserved. Keep this panel open during transfer.',
        ),
        input,
      );
    } else
      box.append(text('Read only. Enable browser access to use the terminal and transfer files.'));
    if (data.length === 200) box.append(text('Showing the first 200 entries.'));
    for (const row of data) {
      if (row.directory) box.append(action(row.name + ' /', () => show(child(row.name))));
      else {
        const line = element('div', null, { className: 'pc-file' });
        line.append(element('span', row.name), element('small', row.size.toLocaleString() + ' B'));
        if (access && row.regular && row.size <= fileLimit)
          line.append(action('Download', () => transfer(row.name, row.size)));
        box.append(line);
      }
    }
  }
  let rev = 0;
  async function ac(context, value) {
    let notice = 'none';
    if (typeof value === 'boolean') {
      try {
        await change(value ? 'ac-on' : 'ac-off', 'pocket');
        notice = value ? 'enabled' : 'disabled';
      } catch {
        notice = 'unconfirmed';
      }
    }
    const state = await read(manage + 'power').catch(() => null);
    return {
      ok: true,
      value: {
        revision: ++rev,
        phase: state ? 'ready' : 'error',
        value: state?.enabled ?? null,
        pending: null,
        busy: false,
        notice,
      },
    };
  }
  let issued = false;
  async function devicePower(op) {
    if (op === undefined)
      return {
        ok: true,
        value: { revision: ++rev, available: !issued, busy: issued, operation: null },
      };
    if (!['restart', 'shutdown'].includes(op) || issued) return { ok: false, error: 'unavailable' };
    issued = true;
    await sendPower(op);
    issued = false;
    return { ok: true, value: { revision: ++rev, available: true, busy: false, operation: null } };
  }
  return {
    setup,
    resources,
    models,
    apps,
    zeroClaw,
    comfy,
    panel,
    settings,
    services,
    environments,
    mesh,
    ac,
    devicePower,
    power,
  };
};
