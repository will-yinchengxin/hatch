import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import { mkdirSync, mkdtempSync, readFileSync, readdirSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import test from 'node:test';
import { effect, reactive, stop } from '@vue/reactivity';
import { diffText, diffWindow } from './src/lib/diff.js';
import { hostState } from './src/modules/host.js';
import { memoState } from './src/modules/memo.js';
import { vpnState } from './src/modules/vpn.js';
import { workbenchState } from './src/modules/workbench.js';

function bind(t, methods) {
  const previous = globalThis.window;
  globalThis.window = { go: { app: { App: methods } } };
  t.after(() => { globalThis.window = previous; });
}

test('5,000 words perform one filter/sort per debounced search across all bindings', t => {
  t.mock.timers.enable({ apis: ['setTimeout'] });
  const raw = memoState();
  const filter = t.mock.method(raw, 'filterVocabRows');
  const state = reactive(raw);
  state.vocabEntries = Array.from({ length: 5000 }, (_, i) => ({
    id: i, word: i === 0 ? 'TEST first' : 'word ' + i, chinese: '含义',
    tags: i % 5 === 0 ? ['TEST'] : [], createdAt: i,
  }));
  const bindings = [
    () => state.vocabView.visible, () => state.vocabView.total, () => state.vocabView.remaining,
    () => state.vocabView.remaining > 0, () => !state.vocabView.total, () => state.vocabFilterOptions,
  ].map(binding => effect(binding));
  t.after(() => { bindings.forEach(stop); state.clearMemoReads(); });
  assert.equal(filter.mock.callCount(), 1);
  filter.mock.resetCalls();
  state.setVocabSearch('te');
  state.setVocabSearch('TEST');
  t.mock.timers.tick(119);
  assert.equal(filter.mock.callCount(), 0);
  t.mock.timers.tick(1);
  assert.equal(filter.mock.callCount(), 1);
  assert.equal(state.vocabView.visible[0].id, 0);
  assert.deepEqual([state.vocabView.visible.length, state.vocabView.total, state.vocabView.remaining], [40, 1000, 960]);
  state.vocabLimit += 40;
  assert.equal(state.vocabView.visible.length, 80);
  assert.equal(filter.mock.callCount(), 1);
  state.vocabSearch = '';
  assert.equal(state.vocabView.total, 5000);
  assert.equal(filter.mock.callCount(), 2);
});

test('vocabulary writes and a due time spanning midnight invalidate the cached view', async t => {
  const midnight = new Date(2026, 0, 2).getTime();
  t.mock.timers.enable({ apis: ['setTimeout', 'Date'], now: midnight - 1000 });
  const now = midnight / 1000;
  const state = memoState();
  state.$nextTick = () => {};
  state.showSuccess = () => {};
  state.showError = assert.fail;
  state.askConfirm = async () => true;
  const future = { id: 'future', word: 'future', nextReviewAt: now };
  bind(t, {
    ListVocabEntries: async () => [future],
    SaveVocabEntry: async draft => ({ ...draft, id: draft.id || 'added' }),
    DeleteVocabEntry: async id => assert.equal(id, 'added'),
    ReviewVocabEntry: async (id, result) => {
      assert.deepEqual([id, result], ['future', 'known']);
      return { ...future, lastReviewedAt: now, nextReviewAt: now + 100 };
    },
  });
  t.after(() => state.clearMemoReads());
  await state.loadMemoVocab();
  state.vocabFilter = 'due';
  assert.equal(state.vocabView.total, 0);
  t.mock.timers.tick(1000);
  assert.deepEqual(state.vocabView.visible, [future]);
  assert.equal(state.vocabFilterOptions[1].count, 1);
  state.startReview(1);
  state.review.revealed = true;
  await state.gradeReview('known');
  assert.equal(state.vocabView.total, 0);
  assert.equal(state.vocabFilterOptions[1].count, 0);
  state.vocabFilter = 'all';
  state.vocabDraft = state.vocabToDraft({ word: 'New word' });
  await state.saveVocabDraft();
  assert.equal(state.vocabView.total, 2);
  state.vocabSearch = 'new';
  assert.equal(state.vocabView.total, 1);
  state.vocabDraft.word = 'Renamed';
  await state.saveVocabDraft();
  assert.equal(state.vocabView.total, 0);
  state.vocabSearch = 'renamed';
  assert.equal(state.vocabView.visible[0].id, 'added');
  await state.deleteVocab(state.vocabView.visible[0]);
  assert.equal(state.vocabView.total, 0);
});

test('1,000 scripts reuse path indexes and 25 other-path log flushes never re-run console bindings', t => {
  t.mock.timers.enable({ apis: ['setTimeout'] });
  const state = reactive(workbenchState());
  state.cfg = { directories: [{ path: '/scripts', isScriptDir: true, exportName: 'SCRIPTS' }] };
  state.allScripts = Array.from({ length: 1000 }, (_, i) => ({ name: String(i), path: '/scripts/' + i }));
  state.wbSelected = '/scripts/999';
  const scriptIndex = state.scriptByPath;
  assert.equal(state.wbCurrent.name, '999');
  assert.equal(state.scriptByPath, scriptIndex);
  state.wbRecentRuns = [{ script: state.wbSelected, id: 'latest' }, { script: state.wbSelected, id: 'older' }];
  assert.equal(state.wbLastRun(state.wbSelected).id, 'latest');
  const groups = state.wbGroups;
  assert.equal(state.wbGroups, groups);
  state.cfg.directories = [{ path: '/scripts', isScriptDir: true, exportName: 'CHANGED' }];
  assert.equal(state.wbGroups[0].label, '$CHANGED');
  state.queueScriptLog({ id: state.wbSelected, line: 'selected', stream: 'stdout' });
  t.mock.timers.tick(40);
  let renders = 0;
  const runner = effect(() => {
    renders++;
    return state.wbLogRows.map(row => row.line);
  });
  t.after(() => { stop(runner); state.destroyWorkbench(); });
  assert.deepEqual(runner(), ['selected']);
  renders = 0;
  for (let i = 0; i < 25; i++) {
    state.queueScriptLog({ id: '/scripts/0', line: String(i), stream: 'stdout' });
    t.mock.timers.tick(40);
  }
  assert.equal(renders, 0);
  state.wbSelected = '/scripts/0';
  assert.equal(renders, 1);
  assert.deepEqual(state.wbLogRows.map(row => row.line), Array.from({ length: 25 }, (_, i) => String(i)));
  const partial = readFileSync(new URL('./partials/workbench.html', import.meta.url), 'utf8');
  assert.match(partial, /x-for="l in wbLogRows"/);
});

test('Host process and port results reuse a single traversal per snapshot and filter', t => {
  const state = hostState();
  state.hostProcesses = [{ pid: 2, name: 'old', cpu: 1 }];
  state.hostAllProcesses = [{ pid: 1, name: 'Search', cpu: 4, rss: 1 }, { pid: 2, name: 'search', cpu: 1, rss: 4 }];
  state.hostPorts = [{ pid: 2, protocol: 'TCP', address: 'localhost:12' }, { pid: 1, protocol: 'UDP', address: 'localhost:13' }];
  const portFilter = state.hostPorts.filter = t.mock.fn(Array.prototype.filter);
  const processFilter = state.hostAllProcesses.filter = t.mock.fn(Array.prototype.filter);
  assert.equal(state.hostFilteredProcesses[0].pid, 2);
  state.hostProcessSearch = 'SEARCH';
  assert.deepEqual(state.hostFilteredProcesses.map(row => row.pid), [1, 2]);
  assert.equal(state.hostFilteredProcesses.length, 2);
  assert.equal(processFilter.mock.callCount(), 1);
  state.hostProcessSort = 'rss';
  assert.deepEqual(state.hostFilteredProcesses.map(row => row.pid), [2, 1]);
  assert.equal(processFilter.mock.callCount(), 2);
  state.hostIncludeUDP = false;
  assert.equal(state.hostFilteredPorts.length, 1);
  assert.equal(state.hostFilteredPorts[0].protocol, 'TCP');
  assert.equal(portFilter.mock.callCount(), 1);
  state.hostIncludeUDP = true;
  state.hostPortSearch = '13';
  assert.equal(state.hostFilteredPorts[0].protocol, 'UDP');
  assert.equal(portFilter.mock.callCount(), 2);
  state.hostPorts = [];
  assert.equal(state.hostFilteredPorts.length, 0);
});

test('Diff skips equal text, isolates three changed lines, reports over-budget regions and pages exact results', () => {
  const lines = Array.from({ length: 5000 }, (_, i) => 'line ' + i);
  for (const source of [lines.slice(0, 2001).join('\n'), 'equal\n'.repeat(49999) + 'last']) {
    assert.deepEqual(diffText(source, source), { changed: false, rows: [], stats: { add: 0, del: 0 }, truncated: false });
  }
  const edited = lines.slice();
  edited.splice(2499, 3, 'first edit', 'second edit', 'third edit');
  const local = diffText(lines.join('\n'), edited.join('\n'));
  assert.deepEqual(local.stats, { add: 3, del: 3 });
  assert.deepEqual(local.rows.filter(row => row.type === 'add').map(row => row.text), edited.slice(2499, 2502));
  assert.deepEqual(local.rows.filter(row => row.type === 'del').map(row => row.text), lines.slice(2499, 2502));
  assert.equal(local.truncated, false);
  const huge = diffText(lines.join('\n'), lines.map(line => 'changed ' + line).join('\n'));
  assert.equal(huge.truncated, true);
  assert.deepEqual(huge.rows, []);
  assert.match(huge.message, /原有 5000 行，修改后 5000 行.*完整原文/);
  const insertion = diffText('header', ['header', ...lines].join('\n'));
  assert.equal(insertion.stats.add, 5000);
  assert.equal(diffWindow(insertion).visible.length, 400);
  assert.equal(diffWindow(insertion, 800).remaining, insertion.rows.length - 800);
});

test('VPN filters 300 connections once, pages by 150, resets filters and disconnects by ID', async t => {
  t.mock.timers.enable({ apis: ['setTimeout'] });
  let rows = Array.from({ length: 300 }, (_, i) => ({
    id: 'id-' + i, start: String(i).padStart(3, '0'),
    metadata: { host: 'host-' + i }, chains: [i % 2 ? 'DIRECT' : 'Proxy'],
  }));
  const closed = [];
  bind(t, {
    GetVPNConnections: async () => rows,
    CloseVPNConnections: async id => { closed.push(id); rows = rows.filter(row => row.id !== id); },
  });
  const state = vpnState();
  Object.assign(state, { tab: 'vpn', vpnSubTab: 'connections', showSuccess() {}, showError: assert.fail });
  let confirm = false;
  state.askConfirm = async () => confirm;
  t.after(() => state.stopVPNConnectionPolling());
  const filter = t.mock.method(state, 'filterVPNConnectionRows');
  await state.pollVPNConnections();
  assert.deepEqual([state.vpnConnectionView().visible.length, state.vpnConnectionView().total], [150, 300]);
  state.loadMoreVPNConnections();
  assert.deepEqual([state.vpnConnectionView().visible.length, state.vpnConnectionView().remaining], [300, 0]);
  assert.equal(filter.mock.callCount(), 1);
  const target = state.vpnConnectionView().visible[200];
  await state.closeVPNConnection(target);
  assert.deepEqual(closed, []);
  confirm = true;
  await state.closeVPNConnection(target);
  assert.deepEqual(closed, [target.id]);
  assert.equal(state.vpnConnectionView().total, 299);
  state.setVPNConnectionRoute('direct');
  assert.equal(state.vpnConnLimit, 150);
  assert.ok(state.vpnConnectionView().visible.every(row => row.chains[0] === 'DIRECT'));
  state.loadMoreVPNConnections();
  state.setVPNConnectionSearch('host-19');
  t.mock.timers.tick(150);
  assert.equal(state.vpnConnLimit, 150);
  assert.ok(state.vpnConnectionView().visible.length > 0);
  assert.ok(state.vpnConnectionView().visible.every(row => row.metadata.host.includes('host-19')));
});

test('explicit VPN refresh waits for backend invalidation before status and health', async t => {
  const calls = [];
  let finish;
  bind(t, {
    GetVPNProxyPorts: () => { calls.push('force'); return new Promise(resolve => { finish = resolve; }); },
    GetVPNStatus: async () => { calls.push('status'); return { mode: 'rule' }; },
    GetVPNHealthReport: async () => { calls.push('health'); return { overall: 'ok' }; },
  });
  const state = vpnState();
  state.refreshVPNAddresses = state.refreshVPNLocalNetwork = () => {};
  state.showError = assert.fail;
  const refreshing = state.refreshVPNStatus();
  await Promise.resolve();
  assert.deepEqual(calls, ['force']);
  finish({});
  await refreshing;
  assert.deepEqual(calls, ['force', 'status', 'health']);
  assert.equal(state.vpnStatus.mode, 'rule');
  assert.equal(state.vpnHealthReport.overall, 'ok');
});

for (const shell of ['/bin/sh', '/bin/zsh']) test(`make install under ${shell} verifies both bundles, preserves the original on failure and cleans staging`, t => {
  const root = mkdtempSync(join(tmpdir(), 'hatch-install-'));
  t.after(() => rmSync(root, { recursive: true, force: true }));
  const bin = join(root, 'bin'), apps = join(root, 'Applications'), src = join(root, 'Built Hatch.app');
  const dst = join(apps, 'Hatch.app'), trace = join(root, 'trace');
  for (const dir of [bin, apps, src, dst]) mkdirSync(dir);
  writeFileSync(join(src, 'version'), 'new');
  writeFileSync(join(dst, 'version'), 'old');
  const stub = (name, body) => writeFileSync(join(bin, name), '#!/bin/sh\nset -eu\n' + body + '\n', { mode: 0o755 });
  stub('codesign', `[ "$1 $2 $3" = "--verify --deep --strict" ]
printf '%s\\n' "$4" >> "$INSTALL_TRACE"
case "$INSTALL_FAIL:$4" in
  source:*"Built Hatch.app"|staged:*.Hatch.app.new.*) exit 1 ;;
esac`);
  stub('cp', `if [ "$INSTALL_FAIL" = copy ]; then mkdir "$3"; exit 1; fi
exec /bin/cp "$@"`);
  stub('xattr', `[ "$1" = "-cr" ] && [ -f "$2/version" ] && [ "$INSTALL_FAIL" != xattr ]`);
  stub('mv', `case "$INSTALL_FAIL:$2" in publish:*.Hatch.app.new.*) exit 1 ;; esac
exec /bin/mv "$@"`);
  const run = failure => spawnSync('make', ['install', 'SHELL=' + shell, 'APP=' + src, 'APPLICATIONS_DIR=' + apps], {
    cwd: new URL('..', import.meta.url), encoding: 'utf8',
    env: { ...process.env, PATH: bin + ':' + process.env.PATH, INSTALL_FAIL: failure, INSTALL_TRACE: trace },
  });
  for (const failure of ['source', 'copy', 'xattr', 'staged', 'publish']) {
    const attempt = run(failure);
    assert.equal(attempt.error, undefined);
    assert.notEqual(attempt.status, 0, failure);
    assert.equal(readFileSync(join(dst, 'version'), 'utf8'), 'old', failure);
    assert.deepEqual(readdirSync(apps), ['Hatch.app'], failure);
    if (failure === 'source') assert.match(attempt.stderr, /make sign/);
  }
  writeFileSync(trace, '');
  const installed = run('');
  assert.equal(installed.status, 0, installed.stderr);
  assert.equal(readFileSync(join(dst, 'version'), 'utf8'), 'new');
  assert.deepEqual(readdirSync(apps), ['Hatch.app']);
  const [sourceSignature, stagedSignature] = readFileSync(trace, 'utf8').trim().split('\n');
  assert.equal(sourceSignature, src);
  assert.match(stagedSignature, /\/Applications\/\.Hatch\.app\.new\.\d+$/);
});
