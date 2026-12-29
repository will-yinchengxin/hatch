import assert from 'node:assert/strict';
import { readFile } from 'node:fs/promises';
import test from 'node:test';
import { byteLength, createByteLRU, createKeyedLoader } from './src/lib/ipc-guard.js';
import { aiState } from './src/modules/ai.js';
import { hooksState } from './src/modules/hooks.js';
import { hostState } from './src/modules/host.js';
import { mcpState } from './src/modules/mcp.js';
import { memoState } from './src/modules/memo.js';
import { skillsState } from './src/modules/skills.js';
import { vpnState } from './src/modules/vpn.js';
import { workbenchState } from './src/modules/workbench.js';

const turn = () => new Promise(resolve => setImmediate(resolve));

test('signature watermark stays decorative and header stays viewport-fixed across scroll', async () => {
  const [shell, base, layout, tokens, dialogs, confirm] = await Promise.all(
    ['partials/shell.html', 'src/styles/base.css', 'src/styles/layout.css', 'src/styles/tokens.css',
      'src/styles/dialogs.css', 'src/styles/confirm.css']
      .map(path => readFile(new URL(path, import.meta.url), 'utf8')),
  );
  const watermark = shell.match(/<div class="app-signature-watermark"[^>]*>[\s\S]*?<\/div>/)?.[0];
  assert.ok(watermark);
  assert.match(watermark, /aria-hidden="true"/);
  assert.doesNotMatch(watermark, /\sstyle\s*=/i);
  const rules = layout.match(/\.app-signature-watermark\s*\{([^}]*)\}/)?.[1];
  assert.ok(rules);
  assert.match(rules, /pointer-events:\s*none\s*;/);
  assert.match(rules, /contain:\s*layout style paint\s*;/);
  const z = Number(rules.match(/z-index:\s*(\d+)\s*;/)?.[1]);
  assert.ok(Number.isFinite(z) && z > 0);
  for (const name of ['toast', 'modal', 'confirm']) {
    const overlayZ = Number(tokens.match(new RegExp(`--z-${name}:\\s*(\\d+)\\s*;`))?.[1]);
    assert.ok(Number.isFinite(overlayZ) && z < overlayZ);
  }
  const headerRules = layout.match(/\.app-header\s*\{([^}]*)\}/)?.[1];
  assert.ok(headerRules);
  assert.match(headerRules, /position:\s*fixed\s*;/);
  assert.match(headerRules, /top:\s*0\s*;/);
  assert.match(headerRules, /left:\s*0\s*;/);
  assert.match(headerRules, /right:\s*0\s*;/);
  assert.match(tokens, /--header-height:\s*52px\s*;/);
  const htmlRules = base.match(/html\s*\{([^}]*)\}/)?.[1];
  const bodyRules = base.match(/body\s*\{([^}]*)\}/)?.[1];
  assert.ok(htmlRules && bodyRules);
  assert.doesNotMatch(htmlRules, /overflow-x:\s*clip/);
  assert.match(bodyRules, /padding:\s*var\(--header-height\)\s+0\s+0\s*;/);
  assert.match(bodyRules, /overscroll-behavior-y:\s*none\s*;/);
  assert.match(layout, /\.toast-stack\s*\{[^}]*z-index:\s*var\(--z-toast\)/);
  assert.match(dialogs, /\.modal-backdrop\s*\{[^}]*z-index:\s*var\(--z-modal\)/);
  assert.match(confirm, /\.confirm-backdrop\s*\{[^}]*z-index:\s*var\(--z-confirm\)/);
});

function deferred() {
  let resolve;
  let reject;
  const promise = new Promise((ok, fail) => { resolve = ok; reject = fail; });
  return { promise, resolve, reject };
}

function bridge(t, api) {
  const listeners = new Map();
  const trace = [];
  globalThis.window = Object.assign(new EventTarget(), {
    go: { app: { App: api } },
    location: { search: '' },
    scrollTo() {},
    runtime: {
      EventsOnMultiple(name, handler) {
        trace.push(['on', name]);
        listeners.set(name, handler);
      },
      EventsOff(...names) {
        trace.push(['off', ...names]);
        for (const name of names) listeners.delete(name);
      },
    },
  });
  globalThis.document = Object.assign(new EventTarget(), { hidden: false });
  t.after(() => { delete globalThis.window; delete globalThis.document; });
  return { listeners, trace };
}

async function rootState() {
  const url = new URL('./src/main.js', import.meta.url);
  const source = (await readFile(url, 'utf8'))
    .replace(/^import .*\.css';\n/gm, '')
    .replace("import Alpine from 'alpinejs';", '')
    .replace('Alpine.start();', '')
    .replace('window.hatchApp = function () {', 'export default function hatchApp() {')
    .replace(/from '(\.\/[^']+)'/g, (_, path) => `from '${new URL(path, url)}'`);
  const { default: hatchApp } = await import(`data:text/javascript,${encodeURIComponent(source)}`);
  const root = hatchApp();
  root.$watch = () => {};
  root.$nextTick = callback => callback();
  return root;
}

function localDay() {
  const now = new Date();
  const pad = number => String(number).padStart(2, '0');
  return `${now.getFullYear()}-${pad(now.getMonth() + 1)}-${pad(now.getDate())}`;
}

test('IPC shares in-flight reads, honors TTL and discards invalidated values and errors', async () => {
  const loader = createKeyedLoader();
  const pending = deferred();
  const first = loader.load('memo:one', () => pending.promise);
  assert.equal(loader.load('memo:one', assert.fail), first);
  await turn();
  loader.invalidatePrefix('memo:');
  const fresh = loader.load('memo:one', () => 'new', { ttl: 1000 });
  pending.reject(new Error('obsolete'));
  assert.equal(await first, undefined);
  assert.equal(await fresh, 'new');
  assert.equal(await loader.load('memo:one', assert.fail), 'new');
  loader.invalidate('memo:one');
  assert.equal(await loader.load('memo:one', () => 'updated'), 'updated');
});

test('startup subscribes before reading configuration and renders before background reads finish', async t => {
  const slow = deferred();
  const order = [];
  const { listeners, trace } = bridge(t, {
    GetModuleSettings: async () => {
      order.push('modules');
      assert.ok(listeners.has('executor:log'));
      assert.equal(trace[0][0], 'off');
      listeners.get('ai:trace')({ id: 1, op: 'early', at: '12:00:00' });
      return { vpn: false };
    },
    GetConfig: async () => { order.push('config'); return { directories: [], exports: [] }; },
    GetPreferences: async () => { order.push('preferences'); return { onboardingDone: true }; },
    ListRecentRunsSorted: () => slow.promise,
    ScanAll: () => { order.push('scan'); return slow.promise; },
    CheckZshrc: () => slow.promise,
    GetAutoLaunchEnabled: () => slow.promise,
  });
  const root = await rootState();
  root.loadAntigravityUsage = root.loadDataPaths = root.loadAIHeroStats = () => {};
  const wbGo = root.wbGo;
  root.wbGo = (sub, options) => { order.push(sub); return wbGo.call(root, sub, options); };
  await root.init();
  await turn();
  assert.deepEqual(order, ['config', 'modules', 'preferences', 'scripts', 'scan']);
  assert.equal(root.aiTraces[0].op, 'early');
  assert.equal(root.loading, false);
  assert.equal(root.wbInitialScanning, true);
  slow.resolve([]);
  await turn();
  assert.equal(root.wbInitialScanning, false);
  root.destroy();
});

test('service polling is single-flight, prefers newer events, and stops or slows with visibility', async t => {
  t.mock.timers.enable({ apis: ['setTimeout'] });
  const queries = [];
  bridge(t, {
    GetAllServiceStatuses: () => {
      const reply = deferred();
      queries.push(reply);
      return reply.promise;
    },
  });
  const wb = workbenchState();
  wb.tab = 'scripts';
  wb.modules = { workbench: true };
  wb.syncServicePolling(true);
  await turn();
  assert.equal(queries.length, 0);
  wb.allScripts = [{ path: 'service', type: 'service' }];
  const settled = wb.syncServicePolling(true);
  const shared = wb.refreshStatuses();
  assert.equal(shared, settled);
  await turn();
  t.mock.timers.tick(3000);
  assert.equal(queries.length, 1);
  wb.onScriptStatus({ id: 'service', status: 'running' });
  queries[0].resolve({ service: 'stopped' });
  await turn();
  assert.equal(wb.statuses.service, 'running');
  assert.equal(queries.length, 2);
  queries[1].resolve({ service: 'running' });
  await settled;

  wb.tab = 'ai';
  wb.syncServicePolling();
  t.mock.timers.tick(14999);
  await turn();
  assert.equal(queries.length, 2);
  t.mock.timers.tick(1);
  await turn();
  assert.equal(queries.length, 3);
  document.hidden = true;
  wb.syncServicePolling();
  queries[2].resolve({ service: 'stopped' });
  t.mock.timers.tick(60000);
  await turn();
  assert.equal(wb.statuses.service, 'running');
  assert.equal(queries.length, 3);
  document.hidden = false;
  const restored = wb.syncServicePolling(true);
  await turn();
  assert.equal(queries.length, 4);
  queries[3].resolve({ service: 'running' });
  await restored;
  wb.modules.workbench = false;
  wb.syncServicePolling();
  t.mock.timers.tick(60000);
  await turn();
  assert.equal(queries.length, 4);
  wb.destroyWorkbench();
});

test('trace pages merge live rows by identity and details are fetched only on expansion', async t => {
  const first = deferred();
  const detail = deferred();
  const day = localDay();
  const op = 'generate';
  const at = '12:00:00';
  const live = { id: 2, at, op, model: 'model', userPrompt: 'payload', rawResponse: 'response' };
  const persisted = { id: day + ':12:2', at, op, model: 'model' };
  const older = { id: day + ':0:1', at, op, model: 'old' };
  const pages = [];
  const details = [];
  bridge(t, {
    GetAITraceSummaries: (limit, cursor) => {
      pages.push([limit, cursor]);
      return cursor ? { items: [older], hasMore: false } : first.promise;
    },
    GetAITraceDetail: id => { details.push(id); return detail.promise; },
  });
  const state = aiState();
  const initial = state.loadAITraces();
  state.mergeLiveTrace(live);
  assert.equal(state.aiTraces[0].userPrompt, undefined);
  first.resolve({ items: [persisted], hasMore: true, nextCursor: persisted.id });
  await initial;
  assert.deepEqual(state.aiTraces.map(row => row.id), [persisted.id]);
  await state.loadMoreAITraces();
  assert.deepEqual(pages, [[50, ''], [50, persisted.id]]);
  assert.deepEqual(details, []);
  const open = state.toggleAITrace(persisted.id);
  await turn();
  state.closeAITraceDetail();
  const reopen = state.toggleAITrace(persisted.id);
  detail.resolve(live);
  await Promise.all([open, reopen]);
  assert.deepEqual(details, [persisted.id]);
  assert.equal(state.aiTraceDetail.rawResponse, 'response');
  await state.toggleAITrace(persisted.id);
  await state.toggleAITrace(persisted.id, true);
  assert.deepEqual(details, [persisted.id]);
  for (let id = 3; id <= 58; id++) state.mergeLiveTrace({ ...live, id });
  assert.equal(state.aiTraces.length, 58);
  assert.equal(state.aiTraces.at(-1).id, older.id);
});

test('data-page trace cleanup drops cached detail, cursors and pending page and detail reads', async t => {
  const page = deferred();
  const detail = deferred();
  const cached = { id: localDay() + ':10:2' };
  const pending = { id: localDay() + ':0:1' };
  let reads = 0;
  let cleanups = 0;
  const detailReads = [];
  bridge(t, {
    GetAITraceSummaries: () => {
      if (++reads === 1) return { items: [cached, pending], hasMore: true, nextCursor: pending.id };
      if (reads === 2) return page.promise;
      return { items: [] };
    },
    GetAITraceDetail: id => {
      detailReads.push(id);
      return id === cached.id ? { rawResponse: 'cached sensitive detail' } : detail.promise;
    },
    CleanupDataDir: key => {
      assert.equal(key, 'traces');
      cleanups++;
      return '已清理';
    },
    GetAppDataInventory: () => [],
    GetRetentionPolicy: () => ({}),
  });
  const state = await rootState();
  state.askConfirm = async () => true;
  state.showSuccess = () => {};
  state.showError = assert.fail;
  await state.loadAITraces();
  await state.toggleAITrace(cached.id);
  assert.equal(state.aiTraceDetail.rawResponse, 'cached sensitive detail');
  const open = state.toggleAITrace(pending.id, true);
  const load = state.loadMoreAITraces();
  await turn();
  assert.deepEqual(detailReads, [cached.id, pending.id]);
  await state.cleanupDataDir({ key: 'traces', cleanable: true, label: '调用日志', fileCount: 1, totalBytes: 1024 });
  assert.equal(cleanups, 1);
  assert.equal(state.retentionSnapshot, '');
  assert.equal(state.traceRetainBaseline, null);
  page.resolve({ items: [cached], hasMore: true, nextCursor: cached.id });
  detail.resolve({ rawResponse: 'obsolete detail' });
  await Promise.all([load, open]);
  await state.loadMoreAITraces();
  await state.toggleAITrace(cached.id);
  await state.toggleAITrace(pending.id, true);
  assert.deepEqual(state.aiTraces, []);
  assert.equal(state.aiTraceDetail, null);
  assert.equal(state.aiTraceID, null);
  assert.equal(state.quickAITraceID, null);
  assert.equal(state.aiTraceCursor, '');
  assert.equal(state.aiTracePageBusy, false);
  assert.equal(state.aiTraceDetailBusy, false);
  assert.deepEqual(detailReads, [cached.id, pending.id]);
  assert.equal(reads, 2);
  // Reuse the IDs to verify the earlier response and cache were both discarded.
  state.aiTraces = [cached];
  window.go.app.App.GetAITraceDetail = () => null;
  await state.toggleAITrace(cached.id);
  assert.equal(state.aiTraceDetail, null);
});

test('refreshing the trace head replaces previous pages and live rows, even for an empty head', async t => {
  const newest = { id: localDay() + ':10:2', op: 'newest' };
  const oldest = { id: localDay() + ':0:1', op: 'oldest' };
  let head = { items: [newest], hasMore: true, nextCursor: newest.id };
  let older = { items: [oldest], hasMore: false };
  bridge(t, {
    GetAITraceSummaries: (limit, cursor) => cursor ? older : head,
    GetAITraceDetail: () => ({ rawResponse: 'old detail' }),
    CleanupDataDir: key => assert.equal(key, 'traces'),
    GetAITraceStorageInfo: () => ({ files: [] }),
  });
  const state = aiState();
  state.askConfirm = async () => true;
  state.showSuccess = () => {};
  state.showError = assert.fail;
  await state.loadAITraces();
  await state.loadMoreAITraces();
  await state.toggleAITrace(oldest.id);
  state.mergeLiveTrace({ id: 3, at: '12:00:00', op: 'live', rawResponse: 'local detail' });
  assert.equal(state.aiTraces.length, 3);
  await state.loadAITraces();
  assert.deepEqual(state.aiTraces, [newest]);
  assert.equal(state.aiTraceCursor, newest.id);
  assert.equal(state.aiTraceDetail, null);

  const pending = deferred();
  older = pending.promise;
  const stale = state.loadMoreAITraces();
  await turn();
  head = { items: [], hasMore: false };
  await state.loadAITraces();
  pending.resolve({ items: [oldest], hasMore: false });
  await stale;
  assert.deepEqual(state.aiTraces, []);
  assert.equal(state.aiTraceCursor, '');

  state.mergeLiveTrace({ id: 4, op: 'live' });
  await state.clearAITracesLog();
  assert.deepEqual(state.aiTraces, []);
});

test('byte LRU evicts least-recently-used UTF-8 strings and rejects oversized values', () => {
  const cache = createByteLRU(6);
  cache.set('old', '图');
  cache.set('middle', '字');
  assert.equal(cache.get('old'), '图');
  cache.set('new', '像');
  assert.equal(cache.get('middle'), undefined);
  assert.deepEqual(cache.stats(), { size: 2, bytes: 6, maxBytes: 6 });
  cache.set('too-large', '太阳照');
  assert.equal(cache.get('too-large'), undefined);
  cache.delete('old');
  assert.equal(cache.stats().bytes, 3);
  cache.clear();
  assert.equal(cache.stats().bytes, 0);
});

test('Memo fetches mounted thumbnails once and invalidates in-flight and cached images on removal', async t => {
  const reply = deferred();
  const attachment = { id: 'one', kind: 'image' };
  const other = { id: 'two', kind: 'image' };
  const row = { id: 'memo', title: 'todo', attachments: [attachment, other] };
  const calls = [];
  bridge(t, {
    ListMemos: async () => [row],
    ListVocabEntries: async () => [],
    GetMemoSettings: assert.fail,
    GetMemoAttachmentThumbnail: (att, size) => {
      calls.push([att.id, size]);
      return att === attachment ? reply.promise : 'cached-url';
    },
    DeleteMemoAttachment: async () => ({ ...row, attachments: [other] }),
    DeleteMemo: async () => {},
  });
  const state = memoState();
  state.askConfirm = async () => true;
  state.showError = assert.fail;
  state.showSuccess = () => {};
  await state.loadMemoModule();
  state.memoDraft = { ...row };
  assert.deepEqual(calls, []);
  const first = state.loadMemoThumbnail(attachment);
  const same = state.loadMemoThumbnail(attachment);
  await state.loadMemoThumbnail(other);
  assert.deepEqual(calls, [['one', 320], ['two', 320]]);
  assert.equal(state.memoThumbnail(other), 'cached-url');
  await state.removeMemoAttachment(attachment);
  reply.resolve('obsolete-url');
  await Promise.all([first, same]);
  assert.equal(state.memoThumbnail(attachment), undefined);
  await state.deleteMemoItem(state.memos[0]);
  assert.equal(state.memoThumbnail(other), undefined);
});

test('Memo reminder refresh only reads todos and a stale list cannot undo the newest write', async t => {
  const older = deferred();
  let reads = 0;
  bridge(t, {
    ListMemos: () => ++reads === 1 ? older.promise : [{ id: 'memo', status: 'todo' }],
    ListVocabEntries: assert.fail,
    GetMemoSettings: assert.fail,
    MarkMemoDone: async () => ({ id: 'memo', status: 'done' }),
  });
  const state = memoState();
  state.tab = 'memo';
  state.showError = assert.fail;
  const stale = state.loadMemoTodos();
  await turn();
  await state.onMemoReminder();
  await state.toggleMemoDone({ id: 'memo', status: 'todo' });
  older.resolve([{ id: 'memo', status: 'todo' }]);
  await stale;
  assert.deepEqual(state.memos, [{ id: 'memo', status: 'done' }]);
  assert.equal(reads, 2);
});

test('hot logs batch, cap per-script and global bytes, and follow only the visible tail', async t => {
  t.mock.timers.enable({ apis: ['setTimeout'] });
  bridge(t, {});
  const wb = workbenchState();
  wb.tab = 'scripts';
  wb.wbSelected = 'active';
  const panel = { scrollHeight: 100, scrollTop: 40, clientHeight: 50 };
  document.getElementById = () => panel;
  let follows = 0;
  wb.$nextTick = fn => { follows++; fn(); };
  for (let i = 0; i < 520; i++) wb.queueScriptLog({ id: 'active', line: String(i), stream: 'stdout' });
  assert.deepEqual(wb.logLines('active'), []);
  t.mock.timers.tick(40);
  assert.equal(wb.logLines('active').length, 500);
  assert.equal(wb.logLines('active')[0].line, '20');
  assert.equal(follows, 1);
  panel.scrollTop = 0;
  wb.queueScriptLog({ id: 'active', line: 'no follow', stream: 'stderr' });
  t.mock.timers.tick(40);
  assert.equal(follows, 1);
  const long = '图'.repeat(80000);
  for (let i = 0; i < 16; i++) {
    wb.queueScriptLog({ id: 'path-' + i, line: long, stream: 'stdout' });
    wb.queueScriptLog({ id: 'path-' + i, line: long, stream: 'stderr' });
  }
  t.mock.timers.tick(40);
  const sizes = Object.values(wb.scriptLogs).map(rows => rows.reduce((sum, row) => sum + byteLength(row.line) + 1, 0));
  assert.ok(sizes.every(bytes => bytes <= 256 * 1024));
  assert.ok(sizes.reduce((sum, bytes) => sum + bytes, 0) <= 2 * 1024 * 1024);
  assert.deepEqual(wb.logLines('path-0'), []);
  wb.destroyWorkbench();
});

test('history chunks append by offset and a late response cannot cross runs or script paths', async t => {
  const replies = [];
  bridge(t, {
    ListRuns: async () => [{ id: 'same' }, { id: 'other' }],
    GetRunLogChunk: (...args) => {
      const reply = deferred();
      replies.push({ args, ...reply });
      return reply.promise;
    },
  });
  const wb = workbenchState();
  await wb.openHistory({ path: '/a' });
  const a = wb.viewHistoryLog({ id: 'same' });
  const b = wb.viewHistoryLog({ id: 'other' });
  await wb.openHistory({ path: '/b' });
  const c = wb.viewHistoryLog({ id: 'same' });
  replies[2].resolve({ content: '正', nextOffset: 3, eof: false });
  await c;
  const more = wb.loadHistoryLogChunk();
  replies[0].resolve({ content: 'obsolete a', nextOffset: 10, eof: true });
  replies[1].resolve({ content: 'obsolete b', nextOffset: 10, eof: true });
  replies[3].resolve({ content: '确', nextOffset: 6, eof: true });
  await Promise.all([a, b, more]);
  assert.deepEqual(replies.map(reply => reply.args), [
    ['/a', 'same', 0, 65536], ['/a', 'other', 0, 65536],
    ['/b', 'same', 0, 65536], ['/b', 'same', 3, 65536],
  ]);
  assert.equal(wb.historyLogText, '正确');
  assert.equal(wb.historyLogMore, false);
});

test('VPN visibility, refresh and auto-polling share one connection read', async t => {
  t.mock.timers.enable({ apis: ['setTimeout'] });
  const replies = [];
  bridge(t, {
    GetVPNConnections: () => {
      const reply = deferred();
      replies.push(reply);
      return reply.promise;
    },
  });
  const vpn = vpnState();
  vpn.tab = 'vpn';
  vpn.vpnSubTab = 'connections';
  const initial = vpn.pollVPNConnections();
  await turn();
  assert.equal(vpn.pollVPNConnections(), initial);
  document.hidden = true;
  vpn.stopVPNConnectionPolling();
  assert.equal(vpn.pollVPNConnections(), undefined);
  document.hidden = false;
  const resumed = vpn.pollVPNConnections();
  assert.equal(resumed, initial);
  replies[0].resolve([{ id: 'stale' }]);
  await turn();
  assert.equal(replies.length, 2);
  assert.deepEqual(vpn.vpnConnections.rows, []);
  replies[1].resolve([{ id: 'new', metadata: { host: 'example.test' }, chains: ['Proxy'] }]);
  await resumed;
  assert.deepEqual(vpn.vpnConnections.rows.map(row => row.id), ['new']);
  vpn.setVPNConnectionSearch('no match');
  assert.equal(vpn.vpnConnectionRows().length, 1);
  t.mock.timers.tick(150);
  assert.equal(vpn.vpnConnectionRows().length, 0);
  vpn.vpnSubTab = 'overview';
  vpn.stopVPNConnectionPolling();
  t.mock.timers.tick(6000);
  await turn();
  assert.equal(replies.length, 2);
});

test('Host uses Top-N by default and searches the full process list when filtering', async t => {
  const calls = [];
  const match = { name: 'wanted', pid: 311, cpu: 0, rss: 300 };
  bridge(t, {
    GetHostProcessesTop: limit => { calls.push(limit); return [{ name: 'top', pid: 1, cpu: 10, rss: 10 }]; },
    GetHostProcesses: () => { calls.push('full'); return [match]; },
  });
  const host = hostState();
  await host.hostLoadProcesses();
  assert.deepEqual(calls, [30]);
  assert.equal(host.hostFilteredProcesses[0].name, 'top');
  host.hostProcessSearch = 'wanted';
  await host.hostProcessFiltersChanged();
  assert.deepEqual(calls, [30, 'full']);
  assert.deepEqual(host.hostFilteredProcesses, [match]);
});

test('MCP bulk test calls the batch API once and patches each eligible location', async t => {
  const keys = [];
  bridge(t, {
    ProbeMCPBatch: values => {
      keys.push(values);
      return {
        'server|claude:user': { status: 'ok' },
        'server|codex:user': { status: 'failed' },
      };
    },
    ProbeMCP: assert.fail,
  });
  const mcp = mcpState();
  mcp.skillClients = skillsState().skillClients;
  mcp.mcpInventory = {
    rows: [{
      name: 'server',
      entries: [
        { locationKey: 'claude:user', location: { client: 'claude' }, enabled: true },
        { locationKey: 'codex:user', location: { client: 'codex' }, enabled: true },
        { locationKey: 'claude:read-only', location: { client: 'claude' }, enabled: true, readOnly: true },
      ],
    }],
  };
  let message;
  mcp.showError = value => { message = value; };
  await mcp.probeAllMCP();
  assert.deepEqual(keys, [['server|claude:user', 'server|codex:user']]);
  assert.deepEqual(mcp.mcpInventory.rows[0].entries.map(row => row.probe?.status), ['ok', 'failed', undefined]);
  assert.match(message, /1 项未通过/);
});

test('navigation and header reads share Skills, Hooks and VPN snapshots', async t => {
  const calls = [];
  const get = (name, result) => () => { calls.push(name); return result; };
  bridge(t, {
    GetSkills: get('skills', [{ inClaude: true, inCodex: true }]),
    GetHooksStats: get('hook-stats', { total: 7 }),
    ListHooks: get('hooks', []),
    GetHookEventSupport: get('support', []),
    GetHookTemplates: get('templates', []),
    GetVPNStatus: get('status', { mode: 'rule' }),
    GetVPNHealthReport: get('health', { checks: [] }),
  });
  const s = skillsState();
  await Promise.all([s.loadSkills(), s.loadSkills()]);
  assert.equal(s.skillsStats.both, 1);
  const h = hooksState();
  await Promise.all([h.loadHooksStats(), h.loadHooks(), h.loadHooks()]);
  assert.equal(h.hooksStats.total, 7);
  const vpn = vpnState();
  await Promise.all([vpn.loadVPNStatus(), vpn.loadVPNStatus(), vpn.loadVPNHealth(), vpn.loadVPNHealth()]);
  assert.equal(vpn.vpnStatus.mode, 'rule');
  for (const name of new Set(calls)) assert.equal(calls.filter(call => call === name).length, 1, name);
});

test('single Skill sync refreshes the list and reports write and refresh failures separately', async t => {
  let synced = false;
  let failWrite = false;
  let failRead = false;
  const writes = [];
  let reads = 0;
  bridge(t, {
    GetSkills: () => {
      reads++;
      if (failRead) throw new Error('list unavailable');
      return [{ name: 'fixture', inCodex: synced }];
    },
    SetSkillSync: (name, target, enabled) => {
      writes.push([name, target, enabled]);
      if (failWrite) throw new Error('write denied');
      synced = enabled;
    },
  });
  const state = skillsState();
  const messages = [];
  state.showSuccess = message => messages.push(['success', message]);
  state.showError = message => messages.push(['error', message]);
  state.askConfirm = async () => true;
  const codex = state.skillClients.find(client => client.id === 'codex');
  await state.loadSkills();
  await state.toggleSkillSync('fixture', codex, { checked: true });
  assert.deepEqual(writes, [['fixture', 'codex', true]]);
  assert.equal(reads, 2);
  assert.equal(state.skillsStats.codex, 1);
  assert.deepEqual(messages.map(([type]) => type), ['success']);

  failRead = true;
  await state.toggleSkillSync('fixture', codex, { checked: false });
  assert.equal(state.skills[0].inCodex, false);
  assert.match(messages.at(-2)[1], /已从/);
  assert.match(messages.at(-1)[1], /^加载 Skills 失败.*list unavailable/);
  failWrite = true;
  await state.toggleSkillSync('fixture', codex, { checked: true });
  assert.match(messages.at(-1)[1], /^同步失败.*write denied/);
  assert.equal(reads, 3);
  assert.deepEqual(state.skillSyncBusy, {});
});

test('VPN backup export invalidates a pending health read and reports refresh errors after success', async t => {
  const staleHealth = deferred();
  let healthReads = 0;
  let exports = 0;
  const path = '/fixture/backup.zip';
  bridge(t, {
    ExportVPNBackup: () => ({ path, numFiles: ++exports }),
    ListVPNBackups: () => [{ path }],
    GetVPNHealthReport: () => {
      healthReads++;
      if (healthReads === 1) return staleHealth.promise;
      if (healthReads === 2) return { summary: 'new' };
      throw new Error('health unavailable');
    },
  });
  const vpn = vpnState();
  const success = [];
  const errors = [];
  vpn.showSuccess = message => success.push(message);
  vpn.showError = message => errors.push(message);
  const previous = vpn.loadVPNHealth();
  await turn();
  await vpn.exportVPNBackup();
  staleHealth.resolve({ summary: 'old' });
  await previous;
  assert.deepEqual(vpn.vpnBackups, [{ path }]);
  assert.equal(vpn.vpnHealthReport.summary, 'new');
  assert.equal(healthReads, 2);
  assert.deepEqual(errors, []);
  await vpn.exportVPNBackup();
  assert.equal(success.length, 2);
  assert.match(errors[0], /^刷新 VPN 体检失败.*health unavailable/);
  assert.equal(vpn.vpnBackupBusy, false);
});

test('VPN cross-tab backup entry loads the overview once and stale child replies cannot overwrite it', async t => {
  const calls = {};
  const read = key => () => {
    const reply = deferred();
    (calls[key] ||= []).push(reply);
    return reply.promise;
  };
  bridge(t, {
    GetVPNProfiles: read('profiles'),
    GetVPNSettings: read('settings'),
    GetVPNAppDir: read('dir'),
    ListVPNBackups: read('backups'),
    GetVPNHealthReport: () => ({}),
    GetVPNStatus: () => ({}),
    GetVPNCurrentIP: () => ({}),
    GetVPNBroadbandAddress: () => ({}),
    GetVPNLocalNetwork: () => ({}),
  });
  const root = await rootState();
  root.showError = assert.fail;
  const overviews = t.mock.method(root, 'loadVPNOverview');
  assert.equal(await root.openTab('vpn', 'backup'), true);
  await turn();
  assert.equal(overviews.mock.callCount(), 1);
  for (const key of Object.keys(calls)) assert.equal(calls[key].length, 1, key);
  const latest = root.loadVPNOverview();
  await turn();
  function resolve(index, name) {
    calls.profiles[index].resolve([{ name, isCurrent: true }]);
    calls.settings[index].resolve({ appDir: '/' + name, backupDir: '/' + name + '/backups' });
    calls.dir[index].resolve('/' + name);
    calls.backups[index].resolve([{ path: '/' + name + '.zip' }]);
  }
  resolve(1, 'fresh');
  await latest;
  resolve(0, 'stale');
  await turn();
  assert.equal(root.vpnCurrentProfile.name, 'fresh');
  assert.equal(root.vpnAppDir, '/fresh');
  assert.equal(root.vpnBackupDir, '/fresh/backups');
  assert.equal(root.vpnSettingsForm.appDir, '/fresh');
  assert.deepEqual(root.vpnBackups, [{ path: '/fresh.zip' }]);
  assert.equal(root.vpnHealthLoading, false);
});

test('Workbench scan warnings survive event re-registration and valid scripts render before teardown', async t => {
  const event = 'workbench:scan-warning';
  const row = { path: '/ok/fixture.sh', type: 'oneshot' };
  const { listeners, trace } = bridge(t, {
    GetConfig: () => ({}),
    GetPreferences: () => ({ onboardingDone: true }),
    GetModuleSettings: () => ({}),
    ScanAll() {
      listeners.get(event)([{ directory: '/missing', error: '目录不可读' }, { error: '磁盘已满' }]);
      return [row];
    },
  });
  const root = await rootState();
  for (const name of ['aiGo', 'loadAIHeroStats', 'startWorkbench', 'loadConfigExtras',
    'loadAntigravityUsage', 'loadDataPaths', 'loadVPNStatus']) root[name] = () => {};
  await root.init();
  root.setupEvents();
  assert.deepEqual(trace.filter(entry => entry.includes(event)).map(([action]) => action),
    ['off', 'on', 'off', 'on']);
  await root.scanAll();
  assert.deepEqual(root.allScripts, [row]);
  assert.equal(root.toasts.length, 1);
  assert.equal(root.toasts[0].type, 'warning');
  assert.match(root.toasts[0].message, /\/missing：目录不可读.*脚本缓存：磁盘已满/);
  root.destroy();
  assert.equal(listeners.has(event), false);
  assert.equal(trace.at(-1)[0], 'off');
  assert.ok(trace.at(-1).includes(event));
});

test('Hook enable, disable, save and delete invalidate list and stats before reading again', async t => {
  t.mock.timers.enable({ apis: ['Date'] });
  const saveLookup = deferred();
  let rows = [{ id: 'fixture', name: 'fixture', event: 'Stop', command: 'before' }];
  let holdSaveLookup = false;
  let listReads = 0;
  let statsReads = 0;
  bridge(t, {
    ListHooks: () => {
      listReads++;
      if (holdSaveLookup) {
        holdSaveLookup = false;
        return saveLookup.promise;
      }
      return rows;
    },
    GetHookEventSupport: () => [{ event: 'Stop', claude: true }],
    GetHookTemplates: () => [],
    GetHooksStats: () => {
      statsReads++;
      return { total: rows.length, claude: rows.filter(row => row.enabledInClaude).length };
    },
    SetHookEnabled: (id, target, enabled) => {
      assert.deepEqual([id, target], ['fixture', 'claude']);
      rows = [{ ...rows[0], enabledInClaude: enabled }];
    },
    SaveHook: hook => {
      rows = [{ ...hook, enabledInClaude: rows[0].enabledInClaude }];
      holdSaveLookup = true;
    },
    DeleteHook: () => { rows = []; },
  });
  const state = hooksState();
  state.askConfirm = async () => true;
  state.showError = assert.fail;
  state.showSuccess = () => {};
  await state.loadHooks();
  await state.loadHooks();
  assert.deepEqual([listReads, statsReads], [1, 1]);
  for (const enabled of [true, false, true]) {
    await state.toggleHookSync('fixture', 'claude', enabled);
    await state.loadHooks();
    assert.equal(state.hooks[0].enabledInClaude, enabled);
    assert.equal(state.hooksStats.claude, Number(enabled));
  }
  assert.deepEqual([listReads, statsReads], [4, 4]);
  await state.openHookEditor(state.hooks[0]);
  state.hookForm.command = 'after';
  const save = state.saveHook();
  await turn();
  await state.loadHooks();
  assert.equal(state.hooks[0].command, 'after');
  assert.deepEqual([listReads, statsReads], [6, 5]);
  saveLookup.resolve(rows);
  await save;
  assert.equal(state.hooksStats.claude, 1);
  await state.deleteHook('fixture');
  assert.deepEqual(state.hooks, []);
  assert.equal(state.hooksStats.total, 0);
  assert.deepEqual([listReads, statsReads], [8, 7]);
});

test('Host termination invalidates pending Top and Full reads and refreshes both process views', async t => {
  t.mock.timers.enable({ apis: ['setTimeout'] });
  const target = { pid: 42, name: 'fixture', startToken: 'start', cpu: 1 };
  const survivor = { pid: 43, name: 'survivor', cpu: 2 };
  const oldTop = deferred();
  const oldFull = deferred();
  let topReads = 0;
  let fullReads = 0;
  bridge(t, {
    GetHostProcessesTop: () => [[], [target], oldTop.promise, [survivor]][++topReads],
    GetHostProcesses: () => [[], [target], oldFull.promise, [survivor]][++fullReads],
    KillHostProcess: (...args) => assert.deepEqual(args, [42, 'start']),
  });
  const host = hostState();
  host.askConfirm = async () => true;
  host.showSuccess = () => {};
  host.showError = assert.fail;
  await host.hostLoadProcesses();
  await host.hostLoadProcesses({ full: true });
  const pending = [host.hostLoadProcesses(), host.hostLoadProcesses({ full: true })];
  await turn();
  const ending = host.hostTerminate(target);
  await turn();
  assert.deepEqual(host.hostFilteredProcesses, []);
  host.hostProcessSort = 'rss';
  assert.deepEqual(host.hostFilteredProcesses, []);
  await host.hostLoadProcesses();
  assert.deepEqual([topReads, fullReads], [2, 2]);
  t.mock.timers.tick(500);
  await ending;
  oldTop.resolve([target]);
  oldFull.resolve([target]);
  await Promise.all(pending);
  assert.deepEqual([topReads, fullReads], [3, 3]);
  assert.deepEqual(host.hostFilteredProcesses, [survivor]);
  host.hostProcessSort = 'cpu';
  assert.deepEqual(host.hostFilteredProcesses, [survivor]);
});

test('root destroy removes bridge and native listeners and cancels polling, logs and toasts', async t => {
  t.mock.timers.enable({ apis: ['setTimeout', 'setInterval'] });
  let moduleReads = 0;
  let statusReads = 0;
  let vpnReads = 0;
  const { listeners, trace } = bridge(t, {
    GetConfig: async () => ({}),
    GetPreferences: async () => ({ onboardingDone: true }),
    GetModuleSettings: async () => { moduleReads++; return {}; },
    GetAllServiceStatuses: async () => { statusReads++; return { service: 'running' }; },
    GetVPNConnections: async () => { vpnReads++; return []; },
  });
  const addWindow = t.mock.method(window, 'addEventListener');
  const removeWindow = t.mock.method(window, 'removeEventListener');
  const addDocument = t.mock.method(document, 'addEventListener');
  const removeDocument = t.mock.method(document, 'removeEventListener');
  const root = await rootState();
  for (const name of ['aiGo', 'loadAIHeroStats', 'startWorkbench', 'loadConfigExtras',
    'loadAntigravityUsage', 'loadDataPaths', 'loadVPNStatus']) root[name] = () => {};
  await root.init();
  await root.init();
  assert.equal(addWindow.mock.callCount(), 5);
  assert.deepEqual(addDocument.mock.calls.map(call => call.arguments[0]).sort(), ['focusin', 'visibilitychange']);
  assert.equal(trace.filter(entry => entry[0] === 'on').length, listeners.size);
  root.tab = 'scripts';
  root.allScripts = [{ type: 'service', path: 'service' }];
  await root.syncServicePolling(true);
  root.tab = 'vpn';
  root.vpnSubTab = 'connections';
  await root.pollVPNConnections();
  root.showSuccess('toast');
  listeners.get('executor:log')({ id: 'service', line: 'pending', stream: 'stdout' });
  root.hostTimer = setTimeout(assert.fail, 100);
  root.hostCaffeinateTimer = setInterval(assert.fail, 100);
  root.destroy();
  for (const call of addWindow.mock.calls) {
    assert.ok(removeWindow.mock.calls.some(removed =>
      call.arguments.every((arg, index) => arg === removed.arguments[index])));
  }
  for (const call of addDocument.mock.calls) {
    assert.ok(removeDocument.mock.calls.some(removed =>
      call.arguments.every((arg, index) => arg === removed.arguments[index])));
  }
  assert.equal(listeners.size, 0);
  window.dispatchEvent(new Event('focus'));
  document.dispatchEvent(new Event('visibilitychange'));
  t.mock.timers.tick(60000);
  await turn();
  assert.deepEqual([moduleReads, statusReads, vpnReads], [1, 1, 1]);
  assert.deepEqual(root.toasts, []);
  assert.deepEqual(root.scriptLogs, {});
  await root.init();
  assert.equal(moduleReads, 2);
  root.destroy();
  assert.equal(listeners.size, 0);
});

test('native close checks the active draft once, respects cancellation and tears down the handshake', async t => {
  const event = 'app:before-close-quit';
  const ready = [];
  let quits = 0;
  const { listeners, trace } = bridge(t, {
    GetConfig: () => ({}), GetPreferences: () => ({ onboardingDone: true }),
    GetModuleSettings: () => ({}), QuitApp: () => { quits++; },
    GetBackgroundActivity: () => assert.fail('native close already resolved background activity'),
  });
  const replies = [];
  window.runtime.EventsEmit = (...args) => {
    if (args[0] === 'app:close-guard-ready') return ready.push(args);
    assert.equal(args[0], 'app:close-guard-reply');
    replies.push(args.slice(1));
    if (args[2] === 'approve') window.go.app.App.QuitApp();
  };
  const root = await rootState();
  for (const name of ['startWorkbench', 'loadConfigExtras', 'loadAntigravityUsage', 'loadVPNStatus']) root[name] = () => {};
  root.showError = assert.fail;
  await root.init();
  root.setupEvents();
  assert.deepEqual(trace.filter(row => row.includes(event)).map(([action]) => action), ['off', 'on', 'off', 'on']);
  assert.deepEqual(ready.map(([name, enabled]) => [name, enabled]),
    [['app:close-guard-ready', true], ['app:close-guard-ready', true]]);
  root.tab = 'ai';
  root.aiSubTab = 'docs';
  root.docLinkForm.path = '/draft';
  const answer = deferred();
  const prompts = [];
  root.askConfirm = message => { prompts.push(message); return answer.promise; };
  const close = listeners.get(event);
  const first = close(1);
  await close(1);
  assert.deepEqual(replies, [[1, 'ack']]);
  assert.equal(prompts.length, 1);
  assert.match(prompts[0], /新增文档快链/);
  answer.resolve(false);
  await first;
  assert.equal(quits, 0);
  assert.equal(root.docLinkForm.path, '/draft');
  assert.equal(root.quitBusy, false);
  assert.deepEqual(replies, [[1, 'ack'], [1, 'cancel']]);
  root.askConfirm = () => true;
  await close(2);
  assert.deepEqual(replies.slice(-2), [[2, 'ack'], [2, 'approve']]);
  assert.equal(quits, 1);
  assert.equal(root.docLinkDirty, false);
  root.askConfirm = assert.fail;
  await close(3);
  assert.deepEqual(replies.slice(-2), [[3, 'ack'], [3, 'approve']]);
  assert.equal(quits, 2);
  root.confirmDialog.open = true;
  await close(4);
  assert.deepEqual(replies.slice(-2), [[4, 'ack'], [4, 'cancel']]);
  assert.equal(quits, 2);
  root.destroy();
  assert.equal(listeners.has(event), false);
  assert.equal(ready.at(-1)[1], false);
  assert.ok(ready[2][2] > ready[1][2] && ready[1][2] > ready[0][2]);
});

test('Docs add and edit drafts cancel independently and share the AI navigation confirmation', async t => {
  bridge(t, {});
  const root = await rootState();
  root.tab = 'ai';
  root.aiSubTab = 'docs';
  root.docLinks = [{ path: '/old', label: 'saved' }];
  root.askConfirm = assert.fail;
  root.startEditDocLink(0);
  await root.cancelDocLinkDraft(true);
  assert.equal(root.editingDocLinkIdx, -1);
  root.docLinkForm.label = 'new';
  root.startEditDocLink(0);
  root.editingDocLinkForm.path = '/edited';
  const prompts = [];
  root.askConfirm = msg => { prompts.push(msg); return false; };
  await root.cancelDocLinkDraft(true);
  await root.cancelDocLinkDraft(false);
  assert.equal(await root.aiCanLeave(), false);
  assert.match(prompts.at(-1), /新增文档快链、编辑文档快链/);
  assert.equal(root.docLinkForm.label, 'new');
  assert.equal(root.editingDocLinkForm.path, '/edited');
  root.askConfirm = () => true;
  await root.cancelDocLinkDraft(true);
  assert.equal(root.editingDocLinkDirty, false);
  assert.equal(root.docLinkDirty, true);
  assert.equal(await root.aiCanLeave(), true);
  assert.equal(root.docLinkDirty, false);
  assert.equal(root.docLinks[0].path, '/old');
  const html = await readFile(new URL('partials/ai-docs.html', import.meta.url), 'utf8');
  for (const editing of [true, false]) assert.ok(html.includes(`@keyup.escape="cancelDocLinkDraft(${editing})"`));
});

test('VPN save commits V1 independently of V2 edits and a subsequent clean save clears dirty state', async t => {
  const save = deferred();
  const writes = [];
  const messages = [];
  bridge(t, {
    GetVPNRules: () => ({ draft: writes.at(-1) || { prepend: [{ raw: 'original' }] } }),
    SaveVPNRules: draft => { writes.push(draft); return save.promise; },
  });
  const state = Object.assign(vpnState(), { showSuccess: msg => messages.push(msg), showError: assert.fail });
  await state.loadVPNRules();
  const draft = state.vpnRulesDraft;
  draft.prepend[0].raw = 'V1';
  state.vpnRulesEdited();
  const saving = state.saveVPNRules();
  const version = state.vpnRulesDraftVersion;
  await state.saveVPNRules();
  await state.loadVPNRules(true);
  draft.prepend[0].raw = 'V2';
  state.vpnRulesEdited();
  assert.ok(state.vpnRulesDraftVersion > version);
  save.resolve({ saved: true });
  await saving;
  assert.deepEqual(writes.map(d => d.prepend[0].raw), ['V1']);
  assert.equal(state.vpnRulesDraft, draft);
  assert.equal(state.vpnRulesDraft.prepend[0].raw, 'V2');
  assert.equal(state.vpnRules.draft.prepend[0].raw, 'V1');
  assert.equal(JSON.parse(state.vpnRulesSnapshot).prepend[0].raw, 'V1');
  assert.equal(state.vpnRulesDirty(), true);
  assert.match(messages[0], /新的编辑未保存/);
  await state.saveVPNRules();
  assert.equal(state.vpnRulesDirty(), false);
  assert.equal(JSON.parse(state.vpnRulesSnapshot).prepend[0].raw, 'V2');
});

test('VPN confirmed reload locks the form, ignores stale errors and successes and preserves edits on failure', async t => {
  const reads = Array.from({ length: 5 }, deferred);
  let calls = 0;
  bridge(t, { GetVPNRules: () => reads[calls++].promise });
  const state = vpnState();
  state.vpnRules = { profileName: 'old' };
  state.vpnRulesDraft = state.vpnDraftShape({ hosts: [{ domain: 'edited' }] });
  state.vpnRulesSnapshot = JSON.stringify(state.vpnDraftShape({}));
  state.askConfirm = async () => false;
  await state.loadVPNRules(true);
  assert.equal(calls, 0);
  state.askConfirm = async () => true;
  const first = state.loadVPNRules(true);
  await turn();
  assert.equal(state.vpnRulesLoading, true);
  const second = state.fetchVPNRules();
  const third = state.fetchVPNRules();
  reads[1].reject(Error('stale'));
  await second;
  assert.equal(state.vpnRulesError, '');
  assert.equal(state.vpnRulesLoading, true);
  reads[2].reject(Error('offline'));
  await third;
  assert.match(state.vpnRulesError, /offline/);
  assert.equal(state.vpnRulesDraft.hosts[0].domain, 'edited');
  const retry = state.loadVPNRules(true);
  reads[3].resolve({ profileName: 'new', draft: { prepend: [{ raw: 'current' }] } });
  await retry;
  reads[0].resolve({ profileName: 'old', draft: {} });
  await first;
  assert.equal(state.vpnRules.profileName, 'new');
  assert.equal(state.vpnRulesDirty(), false);
  const refresh = state.fetchVPNRules();
  state.vpnRulesDraft.prepend[0].raw = 'concurrent';
  state.vpnRulesEdited();
  reads[4].resolve({ draft: {} });
  await refresh;
  assert.equal(state.vpnRulesDraft.prepend[0].raw, 'concurrent');
  assert.equal(state.vpnRulesLoading, false);
  const html = await readFile(new URL('partials/vpn.html', import.meta.url), 'utf8');
  assert.match(html, /:inert="vpnRulesLoading"/);
});

test('Hook registry baseline commits before synchronization, failed clients retry alone in either order', async t => {
  for (const broken of ['codex', 'claude']) {
    const saved = deferred();
    const errors = [];
    const calls = [];
    let hook = { id: 'demo', command: 'before', event: 'Stop', enabledInClaude: true, enabledInCodex: true };
    let fail = true;
    bridge(t, {
      SaveHook: next => { hook = { ...hook, ...next }; },
      ListHooks: () => saved.promise,
      SetHookEnabled(id, target, enabled) {
        calls.push([id, target, enabled]);
        if (target === broken && fail) throw Error('disk full');
      },
      GetHookEventSupport: () => [{ event: 'Stop', claude: true, codex: true }],
      GetHookTemplates: () => [], GetHooksStats: () => ({}),
    });
    const state = Object.assign(hooksState(), { hooks: [hook], showError: msg => errors.push(msg), showSuccess() {} });
    await state.openHookEditor(hook);
    state.hookForm.command = 'after';
    const saving = state.saveHook();
    await turn();
    assert.equal(state.hookEditDirty, false);
    assert.equal(JSON.parse(state.hookSnapshot).command, 'after');
    saved.resolve([hook]);
    await saving;
    assert.equal(state.hooks[0].command, 'after');
    assert.equal(state.hookEditDirty, false);
    assert.deepEqual(calls, [['demo', 'claude', true], ['demo', 'codex', true]]);
    assert.deepEqual(state.hookSyncFailures, [{ id: 'demo', target: broken, error: 'Error: disk full' }]);
    assert.equal(errors.length, 1);
    assert.ok(errors[0].startsWith('钩子已保存，但以下客户端同步失败：' + state.hookTargetLabel(broken)));
    assert.match(errors[0], /disk full/);
    assert.doesNotMatch(errors[0], /保存.*失败: /);
    fail = false;
    await state.toggleHookSync('demo', broken, true);
    assert.deepEqual(calls.slice(2), [['demo', broken, true]]);
    assert.deepEqual(state.hookSyncFailures, []);
  }
});

test('Hooks list renders while templates are pending and retries independent capability failures', async t => {
  const templates = deferred();
  let retry = false;
  bridge(t, {
    ListHooks: () => [{ id: 'one' }], GetHooksStats: () => ({ total: 1 }),
    GetHookEventSupport: () => { if (!retry) throw Error('support unavailable'); return [{ event: 'Stop', codex: true }]; },
    GetHookTemplates: () => retry ? [{ name: 'new' }] : templates.promise,
  });
  const state = hooksState();
  const loading = state.loadHooks();
  await turn();
  assert.equal(state.hooksLoading, false);
  assert.deepEqual(state.filteredHooks, [{ id: 'one' }]);
  templates.reject(Error('templates offline'));
  await loading;
  assert.equal(state.hooksLoadError, '');
  assert.match(state.hooksAuxError, /support unavailable.*templates offline/);
  retry = true;
  await state.loadHooks();
  assert.equal(state.hooksAuxError, '');
  assert.equal(state.hookEventSupports('Stop', 'codex'), true);
  assert.equal(state.hookTemplates[0].name, 'new');
});

for (const [name, factory, method, api, rows, busy, error, page] of [
  ['ports', hostState, 'hostLoadPorts', 'GetHostPortsByProtocol', 'hostPorts', 'hostPortsBusy', 'hostPortsError', 'host-network'],
  ['Skills', skillsState, 'loadSkills', 'GetSkills', 'skills', 'skillsLoading', 'skillsLoadError', 'ai-skills'],
  ['Hooks', hooksState, 'loadHooks', 'ListHooks', 'hooks', 'hooksLoading', 'hooksLoadError', 'ai-hooks'],
]) {
  test(`${name} distinguish loading, first failure, stale snapshot and confirmed empty retry`, async t => {
    t.mock.timers.enable({ apis: ['Date'] });
    const first = deferred();
    let read = () => first.promise;
    bridge(t, {
      [api]: () => read(), GetHookEventSupport: () => [], GetHookTemplates: () => [], GetHooksStats: () => ({}),
    });
    const state = Object.assign(factory(), { showError() {} });
    const loading = state[method]();
    assert.equal(state[busy], true);
    first.reject(Error('denied'));
    await loading;
    assert.equal(state[busy], false);
    assert.match(state[error], /denied/);
    read = () => [{ id: 'existing' }];
    await state[method]();
    assert.equal(state[error], '');
    assert.equal(state[rows].length, 1);
    t.mock.timers.tick(300);
    read = () => { throw Error('offline'); };
    await state[method]();
    assert.match(state[error], /offline/);
    assert.deepEqual(state[rows], [{ id: 'existing' }]);
    read = () => [];
    await state[method]();
    assert.equal(state[error], '');
    assert.deepEqual(state[rows], []);
    const html = await readFile(new URL(`partials/${page}.html`, import.meta.url), 'utf8');
    assert.ok(html.includes('!' + error));
    assert.match(html, /下方为上次快照/);
    assert.ok(html.includes(`@click="${method}()">重试`));
  });
}

test('VPN read-back accepts normalized rules only while the submitted draft is current', async t => {
  const first = deferred();
  let read = first.promise;
  bridge(t, { SaveVPNRules: () => ({ saved: true }), GetVPNRules: () => read });
  const state = Object.assign(vpnState(), { vpnRules: {}, showSuccess() {}, showError: assert.fail });
  state.vpnRulesDraft = state.vpnDraftShape({ prepend: [{ raw: 'submitted' }] });
  const saving = state.saveVPNRules();
  await turn();
  assert.equal(state.vpnRulesSaving, true);
  assert.equal(state.vpnRulesLoading, false);
  state.vpnRulesDraft.prepend[0].raw = 'new edit';
  state.vpnRulesEdited();
  first.resolve({ draft: { prepend: [{ raw: 'normalized' }] } });
  await saving;
  assert.equal(state.vpnRulesDraft.prepend[0].raw, 'new edit');
  assert.equal(JSON.parse(state.vpnRulesSnapshot).prepend[0].raw, 'submitted');
  assert.equal(state.vpnRulesDirty(), true);
  read = { draft: { prepend: [{ raw: 'normalized new edit' }] } };
  await state.saveVPNRules();
  assert.equal(state.vpnRulesDraft.prepend[0].raw, 'normalized new edit');
  assert.equal(state.vpnRulesDirty(), false);
  state.vpnRulesDraft.prepend[0].raw = 'final';
  state.vpnRulesEdited();
  read = Promise.reject(Error('offline'));
  await state.saveVPNRules();
  assert.match(state.vpnRulesError, /已保存.*offline/);
  assert.equal(JSON.parse(state.vpnRulesSnapshot).prepend[0].raw, 'final');
  assert.equal(state.vpnRulesDirty(), false);
});

test('a post-write Skills or Hooks snapshot cannot remain hidden behind outdated in-flight reads', async t => {
  const old = deferred();
  const templates = deferred();
  let stale = true;
  const get = () => stale ? old.promise : [{ name: 'updated' }];
  bridge(t, {
    GetSkills: get, ListHooks: get, GetHookEventSupport: () => [], GetHooksStats: () => ({}),
    GetHookTemplates: () => stale ? templates.promise : Promise.reject(Error('latest template error')),
  });
  const skills = skillsState();
  const hooks = hooksState();
  const previous = Promise.all([skills.loadSkills(), hooks.loadHooks()]);
  await turn();
  stale = false;
  await Promise.all([skills.loadSkills({ afterWrite: true }), hooks.loadHooks({ afterWrite: true })]);
  assert.equal(skills.skillsLoading || hooks.hooksLoading, false);
  templates.resolve([{ name: 'stale' }]);
  old.reject(Error('stale failure'));
  await previous;
  assert.match(hooks.hooksAuxError, /latest template error/);
  assert.deepEqual(hooks.hookTemplates, []);
  assert.equal(hooks.hooksLoadError || skills.skillsLoadError, '');
  assert.deepEqual([skills.skills[0].name, hooks.hooks[0].name], ['updated', 'updated']);
});

test('Memo queues twenty edits per ID, keeps the newest revision and serializes completion', async t => {
  const first = deferred();
  const last = deferred();
  const mark = deferred();
  const calls = [];
  const original = { id: 'A', title: 'initial', status: 'todo' };
  bridge(t, {
    SaveMemo: snapshot => {
      calls.push(snapshot);
      return calls.length === 1 ? first.promise : last.promise;
    },
    MarkMemoDone: (id, done) => {
      assert.equal(id, 'A');
      assert.equal(done, true);
      calls.push('mark');
      return mark.promise;
    },
  });
  const state = memoState();
  state.showError = assert.fail;
  state.memos = [original];
  state.selectMemo(original);
  const pending = [];
  for (let i = 1; i <= 20; i++) {
    state.memoDraft.title = 'edit ' + i;
    pending.push(state.saveMemoDraft());
    if (i === 10) pending.push(state.toggleMemoDone(original));
  }
  assert.equal(calls.length, 1);
  assert.equal(calls[0].title, 'edit 1');
  assert.equal(state.memoDraftSaving, true);
  first.resolve({ ...calls[0], updatedAt: 1 });
  await turn();
  assert.equal(calls[1], 'mark');
  assert.equal(state.memos[0].title, 'edit 1');
  assert.equal(state.memos[0].updatedAt, 1);
  assert.equal(state.memoDraft.title, 'edit 20');
  assert.equal(state.memoDraft.updatedAt, undefined);
  assert.equal(state.memoDraftSaving, true);
  mark.resolve({ ...calls[0], status: 'done' });
  await turn();
  assert.equal(calls.length, 3);
  assert.equal(calls[2].title, 'edit 20');
  assert.equal(calls[2].status, 'done');
  assert.equal(state.memoDraftSaving, true);
  last.resolve({ ...calls[2], updatedAt: 20 });
  await Promise.all(pending);
  assert.equal(state.memoDraftSaving, false);
  assert.equal(state.memoDraft.updatedAt, 20);
  assert.equal(state.memoDraft.status, 'done');
  assert.equal(state.memos[0].title, 'edit 20');
});

test('Memo handles reversed replies across IDs and preserves a reselected draft', async t => {
  const saves = { A: deferred(), B: deferred() };
  bridge(t, { SaveMemo: row => saves[row.id].promise });
  const state = memoState();
  state.showError = assert.fail;
  state.memos = [{ id: 'A', title: 'a' }, { id: 'B', title: 'b' }];
  state.selectMemo(state.memos[0]);
  state.memoDraft.title = 'new A';
  const first = state.saveMemoDraft();
  state.selectMemo(state.memos[1]);
  state.memoDraft.title = 'new B';
  const second = state.saveMemoDraft();
  saves.B.resolve({ id: 'B', title: 'new B', updatedAt: 2 });
  await second;
  assert.equal(state.memoDraftSaving, false);
  state.selectMemo(state.memos[0]);
  assert.equal(state.memoDraftSaving, true);
  assert.equal(state.memoDraft.title, 'new A');
  state.memoDraft.title = 'typing';
  saves.A.resolve({ id: 'A', title: 'new A', updatedAt: 1 });
  await first;
  assert.equal(state.memoDraft.title, 'typing');
  assert.equal(state.memoDraft.updatedAt, undefined);
  assert.deepEqual(state.memos.map(m => m.title), ['new A', 'new B']);
  assert.equal(state.memoDraftSaving, false);
});

test('Memo atomic import targets the original item after switch, close and subsequent edits', async t => {
  const imports = [];
  const writes = [];
  bridge(t, {
    ImportAndAttachMemoFile: (id, path, title, kind) => {
      const wait = deferred();
      imports.push({ id, path, title, kind, wait });
      return wait.promise;
    },
    SaveMemo: row => { writes.push(row); return row; },
  });
  const state = memoState();
  state.showError = assert.fail;
  const a = { id: 'A', title: 'one' };
  const b = { id: 'B', title: 'two' };
  state.memos = [a, b];
  state.selectMemo(a);
  state.memoAttachmentForm.path = '/A.png';
  const pendingA = state.addMemoAttachment();
  state.memoDraft.title = 'preserved';
  const edit = state.saveMemoDraft();
  state.selectMemo(b);
  state.memoAttachmentForm.path = 'https://example.test';
  const pendingB = state.addMemoAttachment();
  assert.deepEqual(imports.map(i => [i.id, i.path, i.kind]), [['A', '/A.png', 'image'], ['B', 'https://example.test', 'link']]);
  imports[0].wait.resolve({ ...a, attachments: [{ id: 'attA' }] });
  await Promise.all([pendingA, edit]);
  assert.equal(state.memoDraft.id, 'B');
  assert.deepEqual(state.memoDraft.attachments, []);
  assert.equal(state.memoAttachmentForm.path, 'https://example.test');
  assert.equal(writes.length, 1);
  assert.equal(writes[0].title, 'preserved');
  assert.equal(writes[0].attachments[0].id, 'attA');
  state.closeMemoDetail();
  imports[1].wait.resolve({ ...b, attachments: [{ id: 'attB' }] });
  await pendingB;
  assert.equal(state.memoDraft, null);
  assert.deepEqual(state.memos.map(row => row.attachments[0].id), ['attA', 'attB']);
});

test('batched executor logs arrive before done and overlapping scheduled/manual IDs clear independently', async t => {
  let manual;
  const { listeners, trace } = bridge(t, {
    GetConfig: () => ({}),
    GetPreferences: () => ({ onboardingDone: true }),
    GetModuleSettings: () => ({ vpn: false, ai: false }),
    RunScript: id => { manual = id; },
    ListRecentRunsSorted: () => [],
  });
  const state = await rootState();
  state.startWorkbench = state.loadConfigExtras = () => {};
  await state.init();
  state.setupEvents();
  assert.ok(trace.some(([action, ...names]) => action === 'off' && names.includes('executor:logs')));
  const path = '/work:a.sh';
  const scheduled = 'sched:123-1:' + path;
  const script = { path, type: 'oneshot' };
  state.allScripts = [script];
  await state.wbRun(script, []);
  const status = listeners.get('executor:status');
  const done = listeners.get('executor:done');
  status({ id: manual, scriptPath: path, status: 'running' });
  status({ id: scheduled, status: 'running' });
  listeners.get('executor:logs')([
    { id: scheduled, line: 'one', stream: 'stdout' },
    { id: manual, line: 'two', stream: 'stderr', scriptPath: path },
  ]);
  done({ id: scheduled, exitCode: 0 });
  assert.deepEqual(state.scriptLogs[path].map(row => row.line), ['one', 'two']);
  status({ id: scheduled, status: 'stopped' });
  assert.deepEqual(state.runningSet, { [path]: true });
  done({ id: manual, exitCode: 1 });
  assert.deepEqual(state.runningSet, {});
  status({ id: scheduled, status: 'running' });
  done({ id: manual, exitCode: 0 });
  assert.deepEqual(state.runningSet, { [path]: true });
  done({ id: scheduled, exitCode: 0 });
  assert.deepEqual(state.runningSet, {});
  state.destroy();
  assert.equal(listeners.has('executor:logs'), false);
});

test('AI live summaries load detail only on expansion and reuse byte LRU', async t => {
  const calls = [];
  bridge(t, {
    GetAITraceDetail: id => { calls.push(id); return { rawResponse: 'detail' }; },
    GetAITraceSummaries: assert.fail,
  });
  const state = aiState();
  const live = { id: 'live:123', failed: true, at: '12:00', op: 'test', model: 'm' };
  state.mergeLiveTrace(live);
  assert.equal(state.aiTraces[0].failed, true);
  assert.deepEqual(calls, []);
  await state.toggleAITrace(live.id);
  assert.equal(state.aiTraceDetail.rawResponse, 'detail');
  state.closeAITraceDetail();
  await state.toggleAITrace(live.id, true);
  assert.equal(state.aiTraceDetail.rawResponse, 'detail');
  assert.deepEqual(calls, [live.id]);
});

async function nativeCloseFixture(t, api = {}) {
  const { listeners } = bridge(t, api);
  const replies = [];
  window.runtime.EventsEmit = (name, ...args) => {
    if (name === 'app:close-guard-reply') replies.push(args);
  };
  const root = await rootState();
  root.showError = assert.fail;
  root.scrollStackedDetail = () => {};
  root.setupEvents();
  return { root, replies, close: listeners.get('app:before-close-quit'),
    expire: listeners.get('app:close-guard-expired') };
}

test('native close supersedes a timed-out memo flush without letting the stale request finish the new one', async t => {
  const { root, replies, close } = await nativeCloseFixture(t);
  const oldFlush = deferred(), newFlush = deferred(), answer = deferred();
  let flushes = 0, prompts = 0;
  root.tab = 'memo';
  root.flushMemoWrites = () => ++flushes === 1 ? oldFlush.promise : newFlush.promise;
  root.memoQuick = 'unfinished';
  root.askConfirm = () => { prompts++; return answer.promise; };
  const expired = close(1);
  await turn();
  assert.equal(root.quitBusy, true);
  // Recovery was cancelled natively. The next ID supersedes the stalled call.
  const current = close(2);
  await turn();
  assert.equal(flushes, 2);
  assert.deepEqual(replies, [[1, 'ack'], [2, 'ack']]);
  newFlush.resolve();
  await turn();
  assert.equal(prompts, 1);
  oldFlush.resolve();
  await expired;
  assert.equal(root.quitBusy, true);
  assert.equal(prompts, 1);
  assert.deepEqual(replies, [[1, 'ack'], [2, 'ack']]);
  answer.resolve(true);
  await current;
  assert.deepEqual(replies, [[1, 'ack'], [2, 'ack'], [2, 'approve']]);
  assert.equal(root.quitBusy, false);
});

test('hidden AI Docs and other off-screen module drafts participate in native quit', async t => {
  const { root, replies, close } = await nativeCloseFixture(t);
  root.tab = 'ai';
  root.aiSubTab = 'docs';
  root.docLinkForm.path = '/unsaved';
  root.syncServicePolling = () => {};
  await root.applyModuleSettings({ ai: false }, { init: true });
  assert.equal(root.moduleOn('ai'), false);
  assert.notEqual(root.tab, 'ai');
  const prompts = [];
  root.askConfirm = msg => { prompts.push(msg); return false; };
  await close(1);
  assert.deepEqual(replies, [[1, 'ack'], [1, 'cancel']]);
  assert.match(prompts[0], /新增文档快链/);
  assert.equal(root.docLinkForm.path, '/unsaved');
  root.tab = 'settings';
  root.modules.workbench = root.modules.vpn = root.modules.host = false;
  root.wbCode = { path: '/s', original: 'old', content: 'new' };
  root.providerForm = { name: 'draft' };
  root.setSkillEditor('demo', 'old', false);
  root.skillEditContent = 'new';
  root.setHookEditor({ name: 'dirty' }, true, { name: '' });
  root.promptSnapshot = '{}';
  root.promptTemplates = { op: 'draft' };
  root.vpnConfigContent = 'dirty';
  root.retentionSnapshot = JSON.stringify(root.retention);
  root.retention.runsKeepPerName++;
  root.dataPathsSnapshot = JSON.stringify(root.dataPathsForm);
  root.dataPathsForm.skillsDir = '/skills';
  root.hostAlertSettings = { enabled: false };
  root.hostAlertDraft = { enabled: true };
  await close(2);
  for (const label of ['工作台', 'Skill', 'Hook', '提示词', '模型服务', '高级配置', '保留策略', '存储位置', '异常通知']) {
    assert.ok(prompts[1].includes(label), label);
  }
  assert.equal(root.wbCode.content, 'new');
  assert.equal(root.skillEditContent, 'new');
  assert.equal(root.docLinkForm.path, '/unsaved');
  assert.deepEqual(replies.at(-1), [2, 'cancel']);
});

test('native quit refuses writes in hidden modules before discarding any drafts', async t => {
  const { root, replies, close } = await nativeCloseFixture(t);
  root.tab = 'memo';
  root.modules.ai = root.modules.vpn = root.modules.workbench = false;
  root.showError = () => {};
  root.docLinkForm.path = '/unsaved';
  root.askConfirm = assert.fail;
  let id = 0;
  for (const flag of ['providerSaving', 'docLinksSaving', 'hookSaving', 'skillEditSaving', 'promptSaving',
    'aiSaving', 'vpnRulesSaving', 'editSaving', 'retentionSaving', 'dataPathsSaving', 'hostAlertSaving']) {
    root[flag] = true;
    await close(++id);
    assert.deepEqual(replies.at(-1), [id, 'cancel'], flag);
    assert.equal(root.docLinkForm.path, '/unsaved');
    root[flag] = false;
  }
});

test('Escape during v1 queues unblurred v2 before native quit and waits until it is durable', async t => {
  const first = deferred(), second = deferred();
  const saves = [];
  const { root, replies, close } = await nativeCloseFixture(t, {
    SaveMemo(row) { return saves.push(row) === 1 ? first.promise : second.promise; },
  });
  document.querySelectorAll = () => [];
  root.setupOverlayKeys();
  root.tab = 'memo';
  root.askConfirm = assert.fail;
  root.memos = [{ id: 'a', title: 'v0' }];
  root.selectMemo(root.memos[0]);
  root.memoDraft.title = 'v1';
  const saving = root.saveMemoDraft();
  root.memoDraft.title = 'v2';
  root.memoDraft.body = 'latest notes';
  const escape = new Event('keydown', { cancelable: true });
  Object.defineProperty(escape, 'key', { value: 'Escape' });
  window.dispatchEvent(escape);
  assert.ok(escape.defaultPrevented);
  assert.equal(root.memoDraft, null);
  const closing = close(1);
  first.resolve(saves[0]);
  await turn();
  assert.deepEqual(saves.map(row => row.title), ['v1', 'v2']);
  assert.equal(saves[1].body, 'latest notes');
  assert.deepEqual(replies, [[1, 'ack']]);
  second.resolve(saves[1]);
  await Promise.all([saving, closing]);
  assert.equal(root.memos[0].title, 'v2');
  assert.deepEqual(replies.at(-1), [1, 'approve']);
});

test('native expiry dismisses only its own prompt and cannot cancel a newer ID', async t => {
  const { root, replies, close, expire } = await nativeCloseFixture(t);
  root.docLinkForm.path = '/draft';
  const first = close(10);
  await turn();
  assert.equal(root.confirmDialog.open, true);
  expire(10);
  await first;
  assert.equal(root.confirmDialog.open, false);
  assert.equal(root.quitBusy, false);
  assert.equal(root.docLinkForm.path, '/draft');
  assert.deepEqual(replies, [[10, 'ack']]);
  const current = close(11);
  await turn();
  expire(10);
  assert.equal(root.confirmDialog.open, true);
  assert.equal(root.quitBusy, true);
  root.settleConfirm(false);
  await current;
  assert.deepEqual(replies, [[10, 'ack'], [11, 'ack'], [11, 'cancel']]);
  assert.equal(root.docLinkForm.path, '/draft');
  expire(12);
  await close(12);
  assert.equal(replies.length, 3);
});
