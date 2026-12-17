// One browser tab owns a temporary conversation. No prompts go to local storage.
window.createPocketChat = ({ ok, unavailable, read, emit }) => {
  const id = () =>
    Array.from(crypto.getRandomValues(new Uint32Array(4)), (x) => x.toString(16).padStart(8, '0')).join(
      '',
    );
  const scope = { scopeEpoch: id(), viewEpoch: id() };
  let conversationId = id(),
    revision = 1,
    turns = [],
    busy = false,
    models = [],
    csrf = '',
    pending;
  const receipts = new Map();
  const changed = () => emit('ordinary-chat:changed', { ...scope, revision: ++revision });
  const reject = (error) => ok({ accepted: false, error });
  function loadModels() {
    if (!pending)
      pending = read('/desktop/chat')
        .then((data) => {
          csrf = data.csrf;
          models = data.models.map(({ id }) => id);
          return {
            revision: ++revision,
            generation: 1,
            availability: 'connected',
            catalogStatus: 'ready',
            runtimeStatus: 'available',
            selectedId: models[0] || null,
            choices: models.map((id) => ({
              modelId: id,
              model: {
                id,
                label: id,
                installation: 'installed',
                purpose: 'chat',
                runtime: 'running',
                capabilities: {
                  text: 'supported',
                  tools: 'unsupported',
                  thinking: 'unsupported',
                  image: 'unsupported',
                },
              },
            })),
          };
        })
        .finally(() => {
          pending = null;
        });
    return pending;
  }
  function inspect(a) {
    const common = { ...scope, revision, kind: a.kind };
    if (a.kind === 'view')
      return ok({
        ...common,
        status: 'ready',
        selectedConversationId: conversationId,
        conversations: [conversationId],
        canSubmit: !busy,
        block: busy ? 'busy' : 'none',
      });
    if (a.kind === 'intent') {
      const receipt = receipts.get(a.intentId);
      return ok({
        ...common,
        intentId: a.intentId,
        ...(receipt ? { state: receipt.kind, receipt } : { state: 'absent' }),
      });
    }
    if (a.conversationId !== conversationId) return unavailable;
    if (a.kind === 'turns')
      return ok({
        ...common,
        conversationId,
        offset: a.offset,
        turns: turns.slice(a.offset, a.offset + 16).map((t) => ({ ...t.head })),
        nextOffset: a.offset + 16 < turns.length ? a.offset + 16 : null,
      });
    const t = turns.find((t) => t.head.runId === a.runId);
    if (!t) return unavailable;
    let { segment, offset } = a.cursor;
    const chunks = [];
    const parts = [t.prompt, t.answer];
    for (; segment < parts.length; segment++, offset = 0) {
      const text = parts[segment];
      if (!text) break;
      while (offset < text.length && chunks.length < 8) {
        let end = Math.min(offset + 1800, text.length);
        if (end < text.length && /[\uD800-\uDBFF]/.test(text[end - 1])) end--;
        chunks.push({
          segment,
          offset,
          kind: segment ? 'text' : 'prompt',
          text: text.slice(offset, end),
        });
        offset = end;
      }
      if (offset < text.length) break;
    }
    return ok({
      ...common,
      conversationId,
      runId: a.runId,
      head: { ...t.head },
      chunks,
      nextCursor: { segment, offset },
      caughtUp: segment >= parts.length || !parts[segment],
    });
  }
  async function complete(t, messages) {
    try {
      const r = await fetch('/desktop/chat', {
        method: 'POST',
        mode: 'same-origin',
        redirect: 'error',
        body: new URLSearchParams({
          csrf,
          model: t.head.modelLabel,
          messages: JSON.stringify(messages),
        }),
      });
      if (!r.ok) throw Error();
      t.answer = (await r.json()).answer;
      Object.assign(t.head, { status: 'completed', completedAt: Date.now(), contentComplete: true });
    } catch {
      Object.assign(t.head, {
        status: 'unknown',
        localDetach: 'transport-error',
        dispatchPhase: 'possibly-dispatched',
      });
    } finally {
      busy = false;
      changed();
    }
  }
  function command(a, newChat) {
    if (receipts.has(a.intentId)) return ok({ accepted: true, receipt: receipts.get(a.intentId) });
    if (busy) return reject('busy');
    if (a.viewEpoch !== scope.viewEpoch || a.scopeEpoch !== scope.scopeEpoch)
      return reject('stale-view');
    if (newChat) {
      turns = [];
      conversationId = id();
    } else {
      if (!models.includes(a.modelChoiceId) || a.conversationId !== conversationId)
        return reject('admission');
      if (
        a.taskMode ||
        a.vaultSearch === true ||
        a.webSearch ||
        a.resources ||
        a.attachmentIds ||
        a.retryRunId ||
        a.slashResources ||
        a.connectorIds
      )
        return reject('unavailable');
      if (turns.length >= 16) return reject('capacity');
      const t = {
        prompt: a.draft,
        answer: '',
        head: {
          ...scope,
          conversationId,
          runId: id(),
          modelLabel: a.modelChoiceId,
          createdAt: Date.now(),
          status: 'running',
          contentComplete: false,
          localIssue: 'none',
          localDetach: 'none',
          dispatchPhase: 'none',
          historyWrite: 'session-only',
        },
      };
      const messages = turns
        .filter((x) => x.answer)
        .flatMap((x) => [
          { role: 'user', content: x.prompt },
          { role: 'assistant', content: x.answer },
        ]);
      messages.push({ role: 'user', content: a.draft });
      if (new TextEncoder().encode(JSON.stringify(messages)).length > 65536) return reject('context');
      turns.push(t);
      busy = true;
      void complete(t, messages);
    }
    const receipt = {
      ...scope,
      conversationId,
      revision: revision + 1,
      intentId: a.intentId,
      ...(newChat ? { kind: 'selected' } : { kind: 'reserved', runId: turns.at(-1).head.runId }),
    };
    receipts.set(a.intentId, receipt);
    changed();
    return ok({ accepted: true, receipt });
  }
  return { loadModels, inspect, command };
};
