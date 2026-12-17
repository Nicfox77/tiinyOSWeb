(() => {
  const dialog = document.querySelector('dialog'),
    status = dialog.querySelector('[role=status]');
  const element = (tag, label, props = {}) =>
    Object.assign(document.createElement(tag), label == null ? {} : { textContent: label }, props);
  const text = (v) => element('p', v);
  const unavailable = () => {
    status.textContent = 'This step needs a connected Pocket. Nothing was sent.';
  };
  function action(label, fn, primary = false) {
    const b = element('button', label, { type: 'button', className: primary ? 'primary' : '' });
    b.onclick = async () => {
      status.textContent = '';
      if (
        label.startsWith('Confirm ') ||
        [
          'Terminal',
          'Files',
          'Power',
          'Import',
          'Benchmarks',
          'Installed apps',
          'Custom apps',
          'Device account',
          'Networks',
          'Wi-Fi',
          'Access and API keys',
          'Device details',
        ].includes(label)
      ) {
        unavailable();
        return;
      }
      b.disabled = true;
      try {
        await fn();
      } catch (e) {
        status.textContent = e.message || 'Unavailable';
      } finally {
        b.disabled = false;
      }
    };
    return b;
  }
  dialog.querySelector('#close').onclick = () => dialog.close();
  dialog.onclose = () => dialog.querySelector('section')?.remove();
  function screen(title) {
    dialog.querySelector('section')?.remove();
    dialog.querySelector('h2').textContent = title;
    status.textContent = '';
    const section = element('section');
    dialog.append(section);
    if (!dialog.open) dialog.showModal();
    dialog.scrollTop = 0;
    return section;
  }
  const rows = [
    {
      name: 'sandbox',
      managed: true,
      status: 'Stopped',
      cpu: '4',
      memory: '8GiB',
      tasks: '2048',
      nesting: true,
      resources: '4 CPU · 8 GiB RAM · 2048 tasks',
      snapshots: ['clean', 'before-upgrade'],
    },
    { name: 'studio', managed: true, status: 'Running', canInstall: true },
    {
      name: 'writer',
      managed: true,
      status: 'Running',
      resources: '2 CPU · 4 GiB RAM · 1024 tasks',
      agent: 'ZeroClaw CLI installed',
    },
  ];
  const service = { state: 'active', policy: 'enabled' };
  const demo = {
    '/healthz': { version: '0.1.0-alpha.2' },
    '/desktop/manage/zero-docker': { state: 'available', version: '0.9.1' },
    '/desktop/manage/host': { ready: true, image: true, rows },
    '/desktop/manage/mesh': {
      state: 'Running',
      profiles: [{ name: 'Example network', selected: true }],
    },
    '/desktop/manage/usage': {
      free: 289 * 2 ** 30,
      total: 512 * 2 ** 30,
      guests: [{ name: 'writer', status: 'Running', memory: 373 * 2 ** 20, tasks: 21 }],
      docker: [{ name: 'memory', cpu: '14%', memory: '1.9 GiB / 6 GiB', tasks: 63 }],
    },
    '/desktop/manage/apps': {
      message: 'Simulated catalog',
      apps: [
        {
          ID: 'example',
          Name: 'Example agent',
          Target: 'Pocket',
          Version: '1.0',
          Status: 'Available',
          Actions: ['install'],
        },
      ],
    },
    '/desktop/manage/custom': [
      { name: 'Project wiki', status: 'Running', backups: 2, persistent: true },
    ],
    '/desktop/manage/comfy': { state: 'exited' },
    '/desktop/manage/services': {
      containers: {
        kb_service: 'running',
        'vault-llama': 'running',
        'vault-ocr': 'running',
        'pocket-hindsight': 'running',
      },
      units: {
        'Model residency': service,
        'Memory gateway': service,
        'Graphical desktop': { state: 'inactive', policy: 'masked' },
        'Console gateway': service,
        Tailscale: service,
      },
    },
    '/desktop/models': {
      Simulation: true,
      BudgetUsed: 64,
      Budget: '64 / 100 used · 36 units free',
      Installed: [
        {
          ID: 'sample/chat',
          Name: 'Chat model',
          Cost: '56',
          Status: 'ready',
          Resident: true,
          Capabilities: 'Text',
        },
        {
          ID: 'sample/audio',
          Name: 'Transcriber',
          Cost: '8',
          Status: 'ready',
          Resident: true,
          Capabilities: 'Audio',
        },
        {
          ID: 'sample/code',
          Name: 'Coding model',
          Cost: '78',
          Status: 'absent',
          Resident: false,
          Capabilities: 'Text, code',
        },
        {
          ID: 'sample/image',
          Name: 'Image model',
          Cost: '70',
          Status: 'absent',
          Resident: false,
          Capabilities: 'Image',
        },
      ],
      Online: [],
      Storage: '113 GiB in models',
      FreeSpace: '289 GiB free',
    },
    '/desktop/chat': { models: [] },
    '/desktop/memory': { enabled: true, online: true, retain: false },
    '/firmware/status': { Installed: '0.1.62', Reachable: true },
  };
  let i = 0;
  async function read(path) {
    if (path === '/desktop/resources') {
      i++;
      return {
        ram: 48 + Math.cos(i) * 3,
        npu: 65 + Math.sin(i) * 26,
        soc: 17 + Math.cos(i / 2) * 13,
        temperature: 47,
        watts: 16,
      };
    }
    if (!Object.hasOwn(demo, path)) throw Error('This service is unavailable in the walkthrough.');
    return structuredClone(demo[path]);
  }
  const saved = new Map([
    [
      'pocket.residency.v1',
      JSON.stringify([
        { name: 'Coding', ids: ['sample/code', 'sample/audio'] },
        { name: 'Creative', ids: ['sample/image'] },
      ]),
    ],
  ]);
  const ui = createPocketManagement({
    action,
    element,
    text,
    screen,
    status,
    read,
    dialog,
    link: (label) => action(label, unavailable),
    post: async () => {
      throw Error('No device connected.');
    },
    firmware: unavailable,
    memory: unavailable,
    modelPreference: unavailable,
    profileStorage: () => ({
      getItem: (key) => saved.get(key),
      setItem: (key, val) => saved.set(key, val),
    }),
  });
  document.addEventListener(
    'click',
    (event) => {
      if (event.target.closest('a')) {
        event.preventDefault();
        unavailable();
      }
    },
    true,
  );
  for (const [n, [label, description, fn]] of [
    ['Setup guide', 'Check the device, private access, models and memory.', ui.setup],
    ['Resources', 'Watch sample utilization and inspect guest and Docker usage.', ui.resources],
    [
      'Models',
      'Open Profiles and review the Coding plan against a 100-unit budget.',
      () => ui.models(),
    ],
    ['Apps and agents', 'Browse Docker apps and agents in Incus environments.', () => ui.apps()],
    [
      'Environments',
      'Choose a development template and review limits or a snapshot.',
      ui.environments,
    ],
    ['Host services', 'Inspect Vault, Hindsight and automatic model restoration.', ui.services],
  ].entries()) {
    const b = action(label, fn);
    b.replaceChildren(
      element('span', '0' + (n + 1)),
      element('span', '↗'),
      element('strong', label),
      element('small', description),
    );
    document.querySelector('nav').append(b);
  }
})();
