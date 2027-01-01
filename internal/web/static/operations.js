'use strict';
(() => {
  let state = {}, detailID = null, snapshot = '', detailSnapshot = '', loadingDetail = false, successTimer, followUpSource = null;
  const $ = id => document.getElementById(id);
  const el = (tag, text, className) => {
    const n = document.createElement(tag);
    if (text !== undefined) n.textContent = text;
    if (className) n.className = className;
    return n;
  };
  const label = value => String(value || '').replaceAll('_', ' ').replace(/^./, s => s.toUpperCase());
  const date = value => value ? new Date(value).toLocaleString(undefined, {month:'short', day:'numeric', hour:'numeric', minute:'2-digit'}) : 'Not scheduled';
  const agentName = id => (state.agents || []).find(a => a.id === id)?.name || 'Unassigned agent';
  const workflowName = id => (state.workflows || []).find(w => w.id === id)?.name || 'Workflow';
  const terminal = ['completed', 'failed', 'cancelled'];
  function error(e) {
    const target = document.querySelector('dialog[open] .form-error') || $('ops-error');
    target.hidden = false; target.textContent = e.message || String(e);
  }
  function success(message) { $('ops-success').hidden = false; $('ops-success').textContent = message; $('ops-error').hidden = true; clearTimeout(successTimer); successTimer = setTimeout(() => $('ops-success').hidden = true, 8000); }
  async function api(path = '', body) {
    const r = await fetch('/operations/api' + path, body === undefined ? {} : {method:'POST', headers:{'Content-Type':'application/json'}, body:JSON.stringify(body)});
    if (!r.ok) {
      let message = 'Request failed (' + r.status + '). Please try again.';
      try { message = (await r.json()).error || message; } catch {}
      throw new Error(message);
    }
    return r.json();
  }
  function button(text, fn, className = '') {
    const b = el('button', text, className); b.type = 'button';
    b.addEventListener('click', () => {
      b.disabled = true;
      Promise.resolve().then(fn).catch(error).finally(() => b.disabled = false);
    });
    return b;
  }
  function badge(value) {
    const kind = value === 'completed' ? 'ok' : ['failed','uncertain'].includes(value) ? 'bad' : ['running','awaiting_approval','blocked'].includes(value) ? 'wait' : 'off';
    return el('span', label(value), 'pill ' + kind);
  }
  function empty(target, title, description, actionText, fn) {
    const box = el('div', undefined, 'empty');
    box.append(el('div', '◇', 'empty-mark'), el('h3', title), el('p', description, 'muted'));
    if (fn) box.append(button(actionText, fn, 'primary'));
    target.append(box);
  }
  const editor = $('workflow-editor');
  const addStep = $('add-step');
  function updateStepLabels() {
    const rows = [...editor.children];
    rows.forEach((row, index) => {
      const title = row.querySelector('.step-title').value.trim();
      const references = editor.querySelectorAll('[data-source="' + index + '"]');
      for (const input of references) {
        input.nextElementSibling.textContent = (index + 1) + '. ' + (title || 'Untitled step');
      }
      const remove = row.querySelector('button');
      if (remove) {
        remove.disabled = [...references].some(input => input.checked);
        row.querySelector('.removal-note').hidden = !remove.disabled;
      }
    });
  }
  function editSteps(steps) {
    editor.replaceChildren();
    addStep.disabled = steps.length >= 32;
    const agents = (state.agents || []).filter(a => a.enabled);
    steps.forEach((step, index) => {
      const row = $('workflow-step').content.firstElementChild.cloneNode(true);
      const title = row.querySelector('.step-title'), agent = row.querySelector('select');
      const prompt = row.querySelector('textarea'), approval = row.querySelector('.step-approval');
      row.querySelector('legend').textContent = 'Step ' + (index + 1);
      title.value = step.title;
      title.oninput = updateStepLabels;
      prompt.value = step.prompt || '';
      prompt.oninput = () => prompt.setCustomValidity(prompt.value.trim() ? '' : 'Enter instructions for this step.');
      if (prompt.value) prompt.oninput();
      let requestedApproval = !!step.approval;
      approval.onchange = () => { requestedApproval = approval.checked; };
      options(agent, agents, 'Create an enabled agent first');
      if (step.agentId && !agents.some(a => a.id === step.agentId)) {
        agent.prepend(new Option(agentName(step.agentId) + ' (unavailable)', ''));
        agent.value = '';
      } else if (step.agentId) agent.value = step.agentId;
      else if (agents.length > 1) {
        agent.prepend(new Option('Choose an agent', ''));
        agent.value = '';
      }
      agent.onchange = () => {
        const required = agents.find(a => a.id === agent.value)?.approvalRequired;
        approval.disabled = !!required;
        approval.checked = !!required || requestedApproval;
        row.querySelector('small').hidden = !required;
      };
      agent.onchange();
      const deps = row.querySelector('.step-dependencies');
      steps.forEach((source, i) => {
        const selected = step.needs?.includes(source.key);
        if (i >= index && !selected) return;
        const choice = el('label', undefined, 'check'), input = el('input');
        input.type = 'checkbox'; input.checked = !!selected;
        input.dataset.source = i; input.value = source.key;
        input.onchange = updateStepLabels;
        choice.append(input, el('span')); deps.append(choice);
      });
      deps.hidden = !deps.querySelector('input');
      if (steps.length > 1) {
        const remove = button('Remove', () => {
          const remaining = readSteps();
          remaining.splice(index, 1);
          editSteps(remaining);
          editor.children[Math.min(index, remaining.length - 1)].querySelector('input').focus();
        }, 'quiet');
        remove.setAttribute('aria-label', 'Remove step ' + (index + 1));
        row.append(remove, el('small', 'To remove this step, uncheck it under Wait for in the steps that depend on it.', 'removal-note muted'));
      }
      row.readStep = () => ({
        ...step, title:title.value.trim(), agentId:agent.value, prompt:prompt.value, approval:requestedApproval,
        needs:[...deps.querySelectorAll('input:checked')].map(input => input.value)
      });
      editor.append(row);
    });
    updateStepLabels();
  }
  function readSteps() {
    return [...editor.children].map(row => row.readStep());
  }
  addStep.onclick = () => {
    const steps = readSteps();
    let n = steps.length + 1;
    while (steps.some(s => s.key === 'step-' + n)) n++;
    steps.push({key:'step-' + n, title:'', needs:[steps.at(-1).key]});
    editSteps(steps);
    editor.lastElementChild.querySelector('input').focus({preventScroll:true});
    editor.lastElementChild.scrollIntoView({block:'start'});
  };
  function openForm(kind, data) {
    const f = $(kind + '-form'); f.reset();
    delete f.dataset.idempotencyKey;
    if (f.elements.namedItem('id')) f.elements.namedItem('id').value = '';
    f.querySelector('.form-error').hidden = true;
    f.querySelectorAll('details').forEach(d => d.open = false);
    $(kind + '-dialog-title').textContent = (data?.id ? 'Edit ' : 'New ') + kind;
    if (data) for (const [key, value] of Object.entries(data)) {
      const field = f.elements.namedItem(key); if (!field) continue;
      if (field.type === 'checkbox') field.checked = value;
      else field.value = Array.isArray(value) ? (key === 'delegates' ? value.join(', ') : JSON.stringify(value, null, 2)) : (value ?? '');
    }
    if (kind === 'workflow') {
      const steps = data?.steps.map(s => ({...s, title:s.title || s.key}));
      editSteps(steps || [{key:'step-1', title:''}]);
    }
    if (kind === 'schedule') editSchedule(data);
    $(kind + '-dialog').showModal();
  }
  async function refresh() { state = await api(); snapshot = JSON.stringify(state); render(); }
  async function action(id, verb) {
    await api('/tasks/' + encodeURIComponent(id) + '/' + verb, {reason:''});
    await refresh(); if (detailID === id) await detail(id);
    success(({approve:'Task approved.', reject:'Task rejected.', cancel:'Task cancelled.', retry:'Task queued for retry.', queue:'Task queued.'})[verb] || 'Task updated.');
  }
  function taskActions(t, includeView = true) {
    const a = el('div', undefined, 'ops-actions');
    if (includeView) a.append(button(t.state === 'completed' ? 'Review result' : 'View task', () => detail(t.id)));
    if (t.state === 'awaiting_approval') {
      a.append(button('Approve', () => action(t.id, 'approve'), 'primary'), button('Reject', () => action(t.id, 'reject'), 'danger'));
    } else if (t.state === 'failed' && t.attempt_count < t.max_attempts) {
      a.append(button('Retry', () => action(t.id, 'retry'), 'primary'));
    } else if (t.state === 'draft') a.append(button('Queue task', () => action(t.id, 'queue'), 'primary'));
    if (['draft','queued','blocked','running','awaiting_approval','uncertain'].includes(t.state)) a.append(button('Cancel task', () => action(t.id, 'cancel'), 'quiet'));
    return a;
  }
  function taskCard(t) {
    const row = el('article', undefined, 'task-row');
    const main = el('div', undefined, 'task-main');
    main.append(el('h3', t.title), el('p', agentName(t.agent_id), 'muted'));
    const meta = el('div', undefined, 'task-meta');
    meta.append(badge(t.state), el('span', 'Attempt ' + t.attempt_count + ' of ' + t.max_attempts, 'muted'));
    row.append(main, meta, taskActions(t)); return row;
  }
  function feed(target, items) {
    target.replaceChildren();
    if (!items.length) { target.append(el('p', 'Activity will appear here as your agents work.', 'empty-inline')); return; }
    for (const a of items) {
      const row = el('div', undefined, 'ops-feed');
      const known = (state.tasks || []).find(t => t.id === a.reference)?.title || a.reference;
      const info = el('div'); info.append(el('strong', a.kind === 'task.follow_up_created' ? 'Follow-up created' : label(a.kind.replaceAll('.', ' '))), el('p', known, 'muted reference'));
      row.append(el('span', '', 'feed-dot'), info, el('time', date(a.created_at), 'muted')); target.append(row);
    }
  }
  function options(select, items, placeholder) {
    const signature = JSON.stringify(items.map(i => [i.id, i.name]));
    if (select.dataset.options === signature) return;
    select.dataset.options = signature;
    const old = select.value; select.replaceChildren();
    if (!items.length) { const o = el('option', placeholder); o.value = ''; select.append(o); }
    for (const i of items) { const o = el('option', i.name); o.value = i.id; select.append(o); }
    if (items.some(i => i.id === old)) select.value = old;
  }
  function entity(name, subtitle) {
    const card = el('article', undefined, 'entity-card');
    card.append(el('h2', name), el('p', subtitle, 'muted')); return card;
  }
  function renderOverview() {
    $('metrics').replaceChildren();
    for (const key of ['running','queued','completed','failed']) {
      const metric = el('a', undefined, 'ops-metric'); metric.href = '#tasks';
      metric.addEventListener('click', () => { $('task-status-filter').value = key; board(); });
      metric.append(el('span', label(key)), el('strong', String(state.counts?.[key] || 0))); $('metrics').append(metric);
    }
    const active = (state.tasks || []).filter(t => !terminal.includes(t.state));
    $('overview-tasks').replaceChildren(...active.slice(0, 5).map(taskCard));
    if (!active.length) empty($('overview-tasks'), 'Ready for your next task', 'Choose an agent and describe the outcome you need.', 'New task', () => openForm('task'));
    const finished = (state.tasks || []).filter(t => t.state === 'completed').slice(0, 3);
    $('recent-results').replaceChildren(...finished.map(t => {
      const row = el('div', undefined, 'result-row');
      const info = el('div'); info.append(el('h3', t.title), el('p', agentName(t.agent_id), 'muted'));
      row.append(info, button('Review result', () => detail(t.id))); return row;
    }));
    if (!finished.length) $('recent-results').append(el('p', 'Completed tasks will appear here. Open a result to continue the work or hand it to another agent.', 'empty-inline'));
    const pending = (state.approvals || []).length;
    const uncertain = state.counts?.uncertain || 0;
    $('attention').replaceChildren(el('strong', pending ? pending + (pending === 1 ? ' task needs approval' : ' tasks need approval') : 'No approvals pending'), el('p', pending ? 'Review the instructions before work begins.' : 'Tasks requiring your review will appear here.', 'muted'));
    if (pending) { const link = el('a', 'Review approvals', 'button'); link.href = '#approvals'; $('attention').append(link); }
    if (uncertain) $('attention').append(el('p', uncertain + ' uncertain tasks need review before retrying.', 'notice'));
    $('workspace-summary').replaceChildren();
    for (const [name, count] of [['Enabled agents', (state.agents || []).filter(a => a.enabled).length], ['Running workflows', (state.runs || []).filter(r => r.state === 'running').length], ['Active schedules', (state.schedules || []).filter(s => s.enabled).length]]) {
      const row = el('div', undefined, 'summary-row'); row.append(el('span', name), el('strong', String(count))); $('workspace-summary').append(row);
    }
  }
  function sourceReceipt(c, linkSource = false) {
    const box = el('div');
    box.append(el('span', 'Context from completed work', 'receipt-label'), el('h3', c.title), el('p', agentName(c.agentId) + ' / Attempt ' + c.attempt, 'muted'));
    if (linkSource && c.sourceAvailable) box.append(button('Open source task', () => detail(c.sourceId)));
    if (linkSource && !c.sourceAvailable) box.append(el('p', 'The original task has expired. This saved context remains available.', 'muted'));
    const preview = el('details', undefined, 'context-preview');
    preview.append(el('summary', 'Review attached context'), el('h4', 'Source instructions'), el('p', c.instructions, 'prompt-text'), el('h4', label(c.resultKind)), el('pre', c.result, 'output'));
    box.append(preview);
    if (c.truncated) box.append(el('p', 'Partial context: the beginning of the source instructions and result is included, up to 64 KiB total. Review it before continuing.', 'notice'));
    return box;
  }
  async function startFollowUp(id) {
    const c = await api('/tasks/' + encodeURIComponent(id) + '/follow-up-context');
    followUpSource = c;
    const f = $('follow-up-form'); f.reset(); delete f.dataset.idempotencyKey;
    f.querySelector('.form-error').hidden = true;
    f.elements.agentId.value = (state.agents || []).some(a => a.id === c.agentId && a.enabled) ? c.agentId : f.elements.agentId.options[0]?.value || '';
    f.elements.approvalRequired.checked = true;
    f.elements.approvalRequired.disabled = c.approvalRequired;
    $('follow-up-approval-help').textContent = c.approvalRequired ? 'The source required approval. This follow-up will also wait for review.' : 'Review the new instructions and attached context before work starts.';
    $('follow-up-source').replaceChildren(sourceReceipt(c));
    $('task-detail').close(); detailID = null;
    $('follow-up-dialog').showModal(); f.elements.title.focus({preventScroll:true}); $('follow-up-dialog').scrollTop = 0;
  }
  function renderAgents() {
    const list = $('agent-list'); list.replaceChildren();
    for (const a of state.agents || []) {
      const card = entity(a.name, 'Pool: ' + a.pool);
      const head = el('div', undefined, 'entity-meta'); head.append(el('span', a.enabled ? 'Enabled' : 'Disabled', 'pill ' + (a.enabled ? 'ok' : 'off')));
      if (a.approvalRequired) head.append(el('span', 'Approval required', 'muted'));
      card.append(head, el('p', a.instructions || 'No standing instructions added.', 'agent-instructions'));
      const details = el('details', undefined, 'entity-details'); details.append(el('summary', 'Agent ID'), el('p', a.id, 'reference')); card.append(details);
      const actions = el('div', undefined, 'ops-actions'); actions.append(button('Edit agent', () => openForm('agent', a)));
      if (a.enabled) {
        const chat = el('a', 'Start chat', 'button primary'); chat.href = '/chats?agent=' + encodeURIComponent(a.id) + '#new-chat';
        actions.append(chat, button('New task', () => openForm('task', {agentId:a.id})));
      }
      card.append(actions); list.append(card);
    }
    if (!(state.agents || []).length) empty(list, 'Give your first agent a role', 'Save reusable instructions, then assign a specific task.', 'New agent', () => openForm('agent'));
  }
  function renderWorkflows() {
    const list = $('workflow-list'); list.replaceChildren();
    for (const w of state.workflows || []) {
      const card = entity(w.name, w.steps.length + (w.steps.length === 1 ? ' step' : ' steps'));
      const steps = el('ol', undefined, 'workflow-steps');
      for (const step of w.steps) {
        const item = el('li'); item.append(el('strong', step.title || step.key), el('p', agentName(step.agentId), 'muted'));
        if (step.needs?.length) item.append(el('small', 'After ' + step.needs.map(key => w.steps.find(s => s.key === key)?.title || key).join(', ')));
        if (step.approval) item.append(el('small', 'Approval required'));
        steps.append(item);
      }
      const actions = el('div', undefined, 'ops-actions');
      actions.append(button('Edit workflow', () => openForm('workflow', w)), button('Run now', async () => { await api('/workflows/' + encodeURIComponent(w.id) + '/run', {}); await refresh(); success('Workflow started.'); }, 'primary'));
      card.append(steps, actions); list.append(card);
    }
    if (!(state.workflows || []).length) empty(list, 'Connect tasks into a workflow', 'Define the steps once and run them together whenever you need.', 'New workflow', () => openForm('workflow'));
    $('run-list').replaceChildren();
    for (const r of state.runs || []) {
      const card = entity(workflowName(r.workflow_id), date(r.created_at)); card.append(badge(r.state));
      const actions = el('div', undefined, 'ops-actions');
      for (const t of (state.tasks || []).filter(t => t.run_id === r.id)) actions.append(button(t.title + ': ' + label(t.state), () => detail(t.id)));
      if (r.state === 'running') actions.append(button('Cancel workflow', async () => { await api('/runs/' + encodeURIComponent(r.id) + '/cancel', {}); await refresh(); }, 'danger'));
      card.append(actions); $('run-list').append(card);
    }
    if (!(state.runs || []).length) $('run-list').append(el('p', 'Workflow runs will appear here.', 'empty-inline'));
  }
  function renderSchedules() {
    const list = $('schedule-list'); list.replaceChildren();
    for (const s of state.schedules || []) {
      const card = entity(s.name, workflowName(s.workflowId));
      card.append(el('span', s.enabled ? 'Enabled' : 'Disabled', 'pill ' + (s.enabled ? 'ok' : 'off')), el('p', scheduleLabel(s), 'schedule-expression'), el('p', s.at ? localZone : s.timezone, 'muted'), el('p', 'Next run (local time): ' + date(s.next), 'muted'));
      const actions = el('div', undefined, 'ops-actions');
      actions.append(button('Edit schedule', () => openForm('schedule', s)), button(s.enabled ? 'Disable' : 'Enable', async () => { await api('/schedules/' + encodeURIComponent(s.id) + '/enabled', {enabled:!s.enabled}); await refresh(); }), button('Run now', async () => { await api('/schedules/' + encodeURIComponent(s.id) + '/run', {}); await refresh(); success('Scheduled workflow started.'); }, 'primary'));
      card.append(actions); list.append(card);
    }
    if (!(state.schedules || []).length) empty(list, 'Put recurring work on a schedule', 'Choose a workflow and when it should run.', 'New schedule', () => openForm('schedule'));
    $('schedule-history').replaceChildren();
    for (const f of state.scheduleHistory || []) {
      const name = (state.schedules || []).find(s => s.id === f.schedule_id)?.name || 'Schedule';
      const row = el('div', undefined, 'ops-feed'); row.append(el('strong', name), el('span', f.run_id ? 'Workflow started' : 'Skipped or failed', 'muted'), el('time', date(f.due_at), 'muted')); $('schedule-history').append(row);
    }
    if (!(state.scheduleHistory || []).length) $('schedule-history').append(el('p', 'Scheduled executions will appear here.', 'empty-inline'));
  }
  function render() {
    const enabled = (state.agents || []).filter(a => a.enabled);
    document.querySelectorAll('.agent-select').forEach(s => options(s, enabled, 'Create an enabled agent first'));
    options($('workflow-select'), state.workflows || [], 'Create a workflow first');
    $('task-agent-note').hidden = enabled.length > 0; $('save-task').disabled = enabled.length === 0; $('save-follow-up').disabled = enabled.length === 0;
    const pending = (state.approvals || []).length;
    $('approval-count').hidden = !pending; $('approval-count').textContent = String(pending);
    renderOverview(); board(); renderAgents(); renderWorkflows(); renderSchedules();
    feed($('activity-list'), state.activity || []); feed($('recent-activity'), (state.activity || []).slice(0, 6));
    $('approval-list').replaceChildren(...(state.approvals || []).map(taskCard));
    if (!pending) empty($('approval-list'), 'You’re all caught up', 'Tasks that require approval will wait here for your review.');
    $('interactive-history').replaceChildren();
    for (const t of state.interactive || []) {
      const card = entity(t.claim, label(t.status) + ' / ' + date(t.started));
      card.append(button('View output', async () => {
        const v = await api('/interactive/' + encodeURIComponent(t.id)); detailID = null;
        $('detail-content').replaceChildren(el('h2', v.claim), el('p', v.error || label(v.status)), el('h3', 'Instructions'), el('p', v.prompt, 'prompt-text'), el('h3', 'Output'), el('pre', v.output || 'No retained output.', 'output'));
        $('detail-error').hidden = true; if (!$('task-detail').open) $('task-detail').showModal();
      })); $('interactive-history').append(card);
    }
    if (!(state.interactive || []).length) $('interactive-history').append(el('p', 'Completed sandbox conversations will appear here.', 'empty-inline'));
  }
  function board() {
    const q = $('task-search').value.toLowerCase(), status = $('task-status-filter').value;
    const tasks = (state.tasks || []).filter(t => (status === 'all' || t.state === status) && [t.title, agentName(t.agent_id), t.run_id].join(' ').toLowerCase().includes(q));
    $('task-count').textContent = tasks.length + (tasks.length === 1 ? ' task' : ' tasks');
    $('task-board').replaceChildren(...tasks.map(taskCard));
    if (!tasks.length) empty($('task-board'), q || status !== 'all' ? 'No matching tasks' : 'Your next task starts here', q || status !== 'all' ? 'Try another search or status filter.' : 'Assign an agent, describe the job, and follow its progress.', q || status !== 'all' ? 'Clear filters' : 'New task', () => { if (q || status !== 'all') { $('task-search').value = ''; $('task-status-filter').value = 'all'; board(); } else openForm('task'); });
  }
  async function detail(id, background = false) {
    if (background && (loadingDetail || $('task-detail').contains(document.activeElement) && document.activeElement.id !== 'close-detail')) return;
    detailID = id; loadingDetail = true;
    try {
      const d = await api('/tasks/' + encodeURIComponent(id)); if (detailID !== id) return;
      const nextDetail = JSON.stringify(d);
      if (background && detailSnapshot === nextDetail) return;
      detailSnapshot = nextDetail;
      const content = $('detail-content'), scrollTop = $('task-detail').scrollTop;
      const t = d.task;
      const head = el('div', undefined, 'task-detail-heading'); head.append(badge(t.state), el('h2', t.title), el('p', agentName(t.agent_id), 'muted'), taskActions(t, false));
      const facts = el('dl', undefined, 'detail-facts');
      for (const [name, value] of [['Created', date(t.created_at)], ['Attempts', t.attempt_count + ' of ' + t.max_attempts], ['Priority', String(t.priority)]]) { const group = el('div'); group.append(el('dt', name), el('dd', value)); facts.append(group); }
      content.replaceChildren(head, facts, el('h3', 'Task instructions'), el('p', t.prompt, 'prompt-text'));
      if (d.sourceContext) {
        const source = el('section', undefined, 'source-receipt'); source.append(sourceReceipt(d.sourceContext, true)); content.append(source);
      }
      if (t.state === 'completed') {
        const continuation = el('section', undefined, 'continue-work');
        const discuss = el('a', 'Discuss result', 'button primary'); discuss.href = '/chats?source=' + encodeURIComponent(t.id) + '#new-chat';
        continuation.append(el('h3', 'What comes next?'), el('p', 'Discuss the result in a chat, or assign a follow-up task.', 'muted'), discuss, button('Create follow-up task', () => startFollowUp(t.id)));
        content.append(continuation);
      }
      if (d.followUps?.length) {
        const followups = el('section', undefined, 'follow-up-list'); followups.append(el('h3', 'Work continued here'));
        for (const next of d.followUps) { const row = el('div', undefined, 'result-row'); row.append(button(next.title, () => detail(next.id)), badge(next.state)); followups.append(row); }
        content.append(followups);
      }
      if (t.attempt_count === 0 && !terminal.includes(t.state)) {
        const section = el('details', undefined, 'advanced'); section.append(el('summary', 'Change assigned agent'));
        const assignLabel = el('label', 'Assigned agent'), select = el('select'); options(select, (state.agents || []).filter(a => a.enabled), 'No enabled agents'); select.value = t.agent_id;
        assignLabel.append(select); section.append(assignLabel, button('Update assignment', async () => { await api('/tasks/' + encodeURIComponent(id) + '/assign', {agentId:select.value, priority:t.priority}); await refresh(); await detail(id); })); content.append(section);
      }
      content.append(el('h3', 'Execution output'));
      if (!d.attempts.length) content.append(el('p', t.state === 'awaiting_approval' ? 'Waiting for approval. No execution has started.' : 'Output will appear when the agent starts working.', 'empty-inline'));
      for (const a of d.attempts) {
        content.append(el('h4', 'Attempt ' + a.number + ': ' + label(a.state)), el('p', date(a.started_at) + (a.cleanup_pending ? ' / Cleanup pending' : ''), 'muted'), el('pre', a.output || 'No output yet.', 'output'));
        if (a.error) content.append(el('p', a.error, 'notice error-notice'));
        const metadata = el('details', undefined, 'advanced'); metadata.append(el('summary', 'Execution details'), el('p', 'Sandbox: ' + a.claim_name, 'reference'));
        if (a.result) metadata.append(el('h4', 'Structured result'), el('pre', JSON.stringify(a.result, null, 2)));
        content.append(metadata);
      }
      for (const [name, items, fallback] of [['Dependencies', d.dependencies, 'No dependencies.'], ['Messages', d.messages, 'No messages yet.']]) {
        const section = el('details', undefined, 'advanced'); section.append(el('summary', name + ' (' + (items || []).length + ')'));
        section.append(items?.length ? el('pre', JSON.stringify(items, null, 2)) : el('p', fallback, 'muted')); content.append(section);
      }
      if (!$('task-detail').open) { $('detail-error').hidden = true; $('task-detail').showModal(); }
      if (background) $('task-detail').scrollTop = scrollTop;
    } finally { loadingDetail = false; }
  }
  function form(id, path, transform, message) {
    let submitting = false;
    $(id).addEventListener('submit', async e => {
      e.preventDefault(); if (submitting) return;
      const f = e.target, submit = f.querySelector('button.primary'), original = submit.textContent;
      submitting = true; submit.disabled = true; submit.textContent = 'Saving…'; f.querySelector('.form-error').hidden = true;
      try {
        const data = Object.fromEntries(new FormData(f));
        await api(path, transform(data, f)); f.reset(); delete f.dataset.idempotencyKey;
        f.closest('dialog').close(); success(message);
        if (id === 'task-form') location.hash = 'tasks';
        await refresh();
      } catch (err) { error(err); } finally { submitting = false; submit.disabled = id === 'task-form' && !(state.agents || []).some(a => a.enabled); submit.textContent = original; }
    });
  }
  $('follow-up-form').addEventListener('submit', async e => {
    e.preventDefault(); const f = e.target, submit = $('save-follow-up');
    if (f.dataset.submitting || !followUpSource) return;
    f.dataset.submitting = 'true'; submit.disabled = true; submit.textContent = 'Creating…'; f.querySelector('.form-error').hidden = true;
    try {
      const data = Object.fromEntries(new FormData(f));
      const task = await api('/tasks/' + encodeURIComponent(followUpSource.sourceId) + '/follow-ups', {...data, approvalRequired:f.elements.approvalRequired.checked, contextHash:followUpSource.hash, idempotencyKey:(f.dataset.idempotencyKey ||= crypto.randomUUID())});
      $('follow-up-dialog').close(); delete f.dataset.idempotencyKey;
      await refresh(); location.hash = 'tasks'; await detail(task.id); success('Follow-up created. The source context is attached.');
    } catch (err) { error(err); }
    finally { delete f.dataset.submitting; submit.disabled = !(state.agents || []).some(a => a.enabled); submit.textContent = 'Create follow-up'; }
  });
  form('agent-form', '/agents', (d, f) => ({...d, enabled:f.enabled.checked, approvalRequired:f.approvalRequired.checked, delegates:d.delegates.split(',').map(s => s.trim()).filter(Boolean)}), 'Agent saved. You can now assign it a task.');
  form('task-form', '/tasks', (d, f) => ({...d, priority:Number(d.priority), maxAttempts:Number(d.maxAttempts), timeoutSeconds:Number(d.timeoutSeconds), approvalRequired:f.approvalRequired.checked, idempotencyKey:(f.dataset.idempotencyKey ||= crypto.randomUUID())}), 'Task created. Follow its progress in Tasks.');
  form('workflow-form', '/workflows', d => ({...d, steps:readSteps()}), 'Workflow saved.');
  const schedule = $('schedule-form'), frequency = $('frequency'), day = $('schedule-day');
  const firstRun = $('run-time'), secondRun = $('second-run'), once = $('run-once');
  const zone = schedule.elements.timezone, cron = schedule.elements.cron;
  const localZone = Intl.DateTimeFormat().resolvedOptions().timeZone;
  const weekdays = ['Sunday','Monday','Tuesday','Wednesday','Thursday','Friday','Saturday'];
  weekdays.forEach((name, i) => day.add(new Option(name, i)));
  for (const name of ['UTC', ...(Intl.supportedValuesOf?.('timeZone') || [])]) {
    $('timezones').append(new Option(name, name));
  }
  function scheduleFields(s) {
    if (s.at) return {mode:'once'};
    if (s.dailyTimes) return {mode:'twice', times:s.dailyTimes};
    const match = /^(\d{1,2}) (\d{1,2})(?:,(\d{1,2}))? \* \* (\*|1-5|[0-6])$/.exec(s.cron);
    if (!match) return {mode:'custom'};
    const [,minute,hour,other,days] = match;
    const time = h => h.padStart(2, '0') + ':' + minute.padStart(2, '0');
    if (other) return days === '*' && +hour !== +other
      ? {mode:'twice', times:[time(hour),time(other)]} : {mode:'custom'};
    return {mode:days === '*' ? 'daily' : days === '1-5' ? 'weekdays' : 'weekly', times:[time(hour)], days};
  }
  function describeSchedule({mode, times, days}) {
    const formatted = times.map(value => new Date('2000-01-01T' + value).toLocaleTimeString(undefined, {hour:'numeric', minute:'2-digit'}));
    const prefix = mode === 'weekly' ? 'Every ' + weekdays[days] : mode === 'weekdays' ? 'Weekdays' : 'Every day';
    return prefix + ' at ' + formatted.join(' and ');
  }
  function scheduleLabel(s) {
    const fields = scheduleFields(s);
    if (fields.mode === 'once') return 'Once on ' + date(s.at);
    return fields.mode === 'custom' ? s.cron : describeSchedule(fields);
  }
  function localDateTime(value) {
    const t = new Date(value);
    return new Date(t.getTime() - t.getTimezoneOffset() * 60000).toISOString().slice(0, 23);
  }
  function showScheduleField(input, show) {
    input.disabled = !show;
    input.closest('label').hidden = !show;
  }
  function updateSchedule() {
    const mode = frequency.value, twice = mode === 'twice';
    showScheduleField(zone, mode !== 'once');
    showScheduleField(once, mode === 'once');
    showScheduleField(cron, mode === 'custom');
    showScheduleField(day, mode === 'weekly');
    showScheduleField(firstRun, mode !== 'once' && mode !== 'custom');
    showScheduleField(secondRun, twice);
    firstRun.closest('.form-grid').classList.toggle('paired-times', twice);
    $('time-label').textContent = twice ? 'First run' : 'Run time';
    const times = twice ? [firstRun.value, secondRun.value] : [firstRun.value];
    const duplicate = twice && firstRun.value === secondRun.value;
    secondRun.setCustomValidity(duplicate ? 'Choose two different times.' : '');
    const summary = $('schedule-summary');
    summary.hidden = mode === 'custom';
    if (mode === 'once') summary.textContent = 'Uses your local time zone (' + localZone + ').';
    else if (!summary.hidden) summary.textContent = duplicate ? 'Choose two different times.' :
      times.every(Boolean) ? describeSchedule({mode, times, days:day.value}) + ' · ' + zone.value : 'Choose a run time.';
  }
  function editSchedule(data) {
    const fields = data ? scheduleFields(data) : {mode:'daily'};
    frequency.value = fields.mode;
    if (fields.times) firstRun.value = fields.times[0];
    if (fields.mode === 'twice') secondRun.value = fields.times[1];
    if (fields.mode === 'weekly') day.value = fields.days;
    once.dataset.original = data?.at || '';
    if (data?.at) once.value = localDateTime(data.at);
    updateSchedule();
  }
  function schedulePayload(d) {
    const mode = frequency.value;
    const result = {...d, enabled:schedule.elements.enabled.checked, cron:'', at:null};
    if (mode === 'once') {
      const original = once.dataset.original;
      const t = new Date(once.value);
      if (localDateTime(t).slice(0, 16) !== once.value.slice(0, 16)) throw new Error('Choose a valid local time.');
      result.at = original && localDateTime(original) === localDateTime(t) ? original : t.toISOString();
      result.timezone = localZone;
    } else if (mode === 'custom') result.cron = cron.value;
    else {
      const [hour, minute] = firstRun.value.split(':').map(Number);
      const days = mode === 'weekly' ? day.value : mode === 'weekdays' ? '1-5' : '*';
      result.cron = minute + ' ' + hour + ' * * ' + days;
      if (mode === 'twice') {
        const [otherHour, otherMinute] = secondRun.value.split(':').map(Number);
        if (minute === otherMinute) result.cron = minute + ' ' + hour + ',' + otherHour + ' * * *';
        else {
          result.cron = '';
          result.dailyTimes = [firstRun.value, secondRun.value];
        }
      }
    }
    return result;
  }
  schedule.addEventListener('input', updateSchedule);
  form('schedule-form', '/schedules', schedulePayload, 'Schedule saved.');
  const pages = {
    overview:['A clear view of your agents and their work.', 'New task', 'task'],
    tasks:['Assign work, follow progress, and review the results.', 'New task', 'task'],
    agents:['Reusable roles and guidance for the work you delegate.', 'New agent', 'agent'],
    workflows:['Connect agent tasks into repeatable sequences.', 'New workflow', 'workflow'],
    schedules:['Decide when your workflows run.', 'New schedule', 'schedule'],
    activity:['A record of changes across your workspace.', '', ''],
    approvals:['Review the work waiting for your permission.', '', '']
  };
  function navigate() {
    const key = location.hash.slice(1) || 'overview', valid = pages[key] ? key : 'overview';
    document.querySelectorAll('.ops-section').forEach(n => n.hidden = n.id !== valid);
    $('section-title').textContent = label(valid); $('section-description').textContent = pages[valid][0];
    $('page-action').hidden = !pages[valid][1]; $('page-action').textContent = pages[valid][1]; $('page-action').onclick = () => openForm(pages[valid][2]);
    document.title = label(valid) + ' · Airlock'; window.scrollTo(0, 0);
  }
  document.querySelectorAll('[data-close]').forEach(b => b.addEventListener('click', () => $(b.dataset.close).close()));
  $('close-detail').addEventListener('click', () => { detailID = null; $('task-detail').close(); });
  $('task-detail').addEventListener('close', () => detailID = null);
  $('task-search').addEventListener('input', board); $('task-status-filter').addEventListener('change', board);
  window.addEventListener('hashchange', navigate); navigate(); refresh().catch(error);
  const stream = new EventSource('/operations/api/stream');
  stream.addEventListener('state', e => {
    $('connection').textContent = 'Live updates'; $('connection').classList.add('connected');
    if (snapshot !== e.data) { state = JSON.parse(e.data); snapshot = e.data; render(); }
    if (detailID) detail(detailID, true).catch(error);
  });
  stream.onerror = () => { $('connection').textContent = 'Reconnecting…'; $('connection').classList.remove('connected'); };
})();
