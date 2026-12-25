import assert from 'node:assert/strict';
import test from 'node:test';
import { readFile } from 'node:fs/promises';
import { aiState } from './src/modules/ai.js';
import { assistantsState } from './src/modules/assistants.js';
import { mcpState } from './src/modules/mcp.js';
import { settingsState } from './src/modules/settings.js';
import { memoState } from './src/modules/memo.js';
import { workbenchState } from './src/modules/workbench.js';

test('opening a script from another pane waits for selection before changing subpage', async () => {
  const wb = workbenchState();
  wb.wbSubTab = 'runs';
  wb.wbSelected = '/scripts/old.sh';
  wb.wbCode = { path: wb.wbSelected, original: 'old', content: 'draft' };
  wb.canLeaveCurrentView = async () => true;
  wb.confirmDiscard = async () => false;
  const entered = await wb.wbOpenScript({ path: '/scripts/new.sh' }, 'history');
  assert.equal(entered, false);
  assert.equal(wb.wbSubTab, 'runs');
  assert.equal(wb.wbSelected, '/scripts/old.sh');
  assert.equal(wb.wbCode.content, 'draft');
});

test('provider presets keep endpoint, name and model together and clear the old endpoint key', async () => {
  const ai = aiState();
  ai.confirmDiscard = async () => true;
  await ai.openProviderEditor({ id: 'p', name: 'Custom', baseUrl: 'https://fixture.invalid', model: 'custom', apiKey: 'fixture' });
  ai.askConfirm = async () => false;
  await ai.fillProviderPreset('openai');
  assert.equal(ai.providerForm.name, 'Custom');
  ai.askConfirm = async () => true;
  await ai.fillProviderPreset('openai');
  assert.equal(ai.providerForm.id, 'p');
  assert.equal(ai.providerForm.name, 'OpenAI');
  assert.equal(ai.providerForm.model, 'gpt-4o-mini');
  assert.equal(ai.providerForm.apiKey, '');
  assert.equal(ai.providerDirty, true);
});

test('MCP preview keeps the draft open until discard is confirmed', async () => {
  const mcp = mcpState();
  mcp.mcpInventory = { rows: [] };
  mcp.openMCPAdd();
  mcp.mcpAdd.plan = { canApply: true };
  mcp.confirmDiscard = async () => false;
  assert.equal(await mcp.closeMCPAdd(), false);
  assert.equal(mcp.mcpAdd.plan.canApply, true);
  mcp.confirmDiscard = async () => true;
  mcp.mcpAdd.previewing = true;
  assert.equal(await mcp.closeMCPAdd(), false);
  mcp.mcpAdd.previewing = false;
  assert.equal(await mcp.closeMCPAdd(), true);
  assert.equal(mcp.mcpAdd, null);
});

test('Codex model save keeps a manual TOML draft intact', async t => {
  let writes = 0;
  globalThis.window = { go: { app: { App: { SetCodexModelConfig: async () => { writes++; } } } } };
  t.after(() => { delete globalThis.window; });
  const assistants = assistantsState();
  assistants.codexModelSnapshot = JSON.stringify(assistants.codexModelConfig);
  assistants.codexConfigOpen = true;
  assistants.codexConfigOriginal = 'model = "old"';
  assistants.codexConfigContent = 'model = "hand-edited"';
  assistants.showError = () => {};
  await assistants.saveCodexModelConfig();
  assert.equal(writes, 0);
  assert.equal(assistants.codexConfigContent, 'model = "hand-edited"');
});

test('undated quick todos in Plan default to tomorrow while explicit dates still win', () => {
  const memo = memoState();
  memo.memoSubTab = 'upcoming';
  const now = new Date(2026, 11, 31, 12);
  assert.equal(memo.parseQuickTodo('交周报 #工作', now).date, '2027-01-01');
  assert.equal(memo.parseQuickTodo('今天交周报', now).date, '2026-12-31');
  assert.equal(memo.parseQuickTodo('交周报 #工作', now).title, '交周报');
});

function bindings(t, App) {
  const previous = globalThis.window;
  globalThis.window = { go: { app: { App } }, scrollTo() {} };
  t.after(() => { globalThis.window = previous; });
}

function pending() {
  let resolve, reject;
  const promise = new Promise((done, fail) => { resolve = done; reject = fail; });
  return { promise, resolve, reject };
}

test('script list refresh discovers new files without switching a draft to another script', async t => {
  const scan = pending();
  let scans = 0;
  const added = { path: '/scripts/new.sh', name: 'New script', type: 'oneshot' };
  bindings(t, {
    ScanAll: () => {
      scans++;
      return scans === 1 ? scan.promise : Promise.reject('fixture scan failure');
    },
  });
  const wb = workbenchState();
  const removed = { path: '/scripts/old.sh', name: 'Old script', type: 'oneshot' };
  wb.allScripts = [removed];
  wb.wbSelected = removed.path;
  wb.wbCode = { path: removed.path, original: 'old', content: 'draft' };
  wb.editForm = { name: 'Edited script' };
  wb.wbFormSnapshot = JSON.stringify({ name: removed.name });
  wb.headerRefreshing = true;
  wb.loading = true;
  wb.wbPane = 'config';
  wb.wbQuery = 'new';
  wb.wbFilter = 'all';
  wb.baseName = path => path.split('/').at(-1);
  const messages = [];
  wb.showError = message => messages.push(message);
  wb.showSuccess = message => messages.push(message);

  const refreshing = wb.wbRefreshScripts();
  assert.equal(wb.wbScriptsRefreshing, true);
  await wb.wbRefreshScripts();
  scan.resolve([added]);
  await refreshing;
  assert.equal(scans, 1);
  assert.deepEqual(wb.wbVisibleScripts, [added]);
  assert.equal(wb.wbCurrent, null);
  assert.equal(wb.wbSelected, removed.path);
  assert.equal(wb.wbCode.content, 'draft');
  assert.equal(wb.wbFormDirty, true);
  assert.equal(wb.wbPane, 'config');
  assert.equal(wb.wbQuery, 'new');
  assert.deepEqual(messages, ['脚本列表已刷新，共 1 个脚本']);

  await wb.wbRefreshScripts();
  assert.equal(wb.wbScriptsRefreshing, false);
  assert.equal(wb.headerRefreshing, true);
  assert.equal(wb.loading, true);
  assert.deepEqual(wb.allScripts, [added]);
  assert.match(messages.at(-1), /刷新脚本列表失败/);
});

test('script list sorts groups and filtered search matches by name or file modification time', () => {
  const wb = workbenchState();
  const alpha = { path: '/scripts/a.sh', name: 'Alpha tool', updatedAt: 10, type: 'service' };
  const beta = { path: '/scripts/b.sh', name: 'Beta tool', updatedAt: 20, type: 'oneshot', favorite: true };
  const gamma = { path: '/scripts/g.sh', name: 'Gamma tool', updatedAt: 20, type: 'service', favorite: true };
  const legacy = { path: '/legacy/x.sh', name: 'Legacy tool' };
  wb.cfg = { directories: ['/scripts', '/legacy'].map(path => ({ path, isScriptDir: true })) };
  wb.baseName = path => path.split('/').at(-1);
  wb.allScripts = [gamma, alpha, legacy, beta];
  wb.wbSelected = alpha.path;

  assert.deepEqual(wb.wbGroups.map(group => group.items), [[beta, gamma], [beta, gamma, alpha], [legacy]]);
  wb.wbSort = 'modified-asc';
  assert.deepEqual(wb.wbVisibleScripts, [alpha, beta, gamma, legacy]);
  wb.wbSort = 'name-desc';
  assert.deepEqual(wb.wbGroups[1].items, [gamma, beta, alpha]);

  wb.wbFilter = 'service';
  wb.wbQuery = 'tool';
  wb.wbSort = 'name-asc';
  assert.deepEqual(wb.wbGroups[0].items, [alpha, gamma]);
  wb.wbSort = 'modified-desc';
  assert.deepEqual(wb.wbGroups[0].items, [gamma, alpha]);
  assert.equal(wb.wbSelected, alpha.path);
  assert.deepEqual(wb.allScripts, [gamma, alpha, legacy, beta]);
});

async function rootState() {
  const url = new URL('./src/main.js', import.meta.url);
  const source = (await readFile(url, 'utf8'))
    .replace(/^import .*\.css';\n/gm, '')
    .replace("import Alpine from 'alpinejs';", '')
    .replace('Alpine.start();', '')
    .replace('window.hatchApp = function () {', 'export default function hatchApp() {')
    .replace(/from '(\.\/[^']+)'/g, (_, path) => `from '${new URL(path, url)}'`);
  const { default: hatchApp } = await import(`data:text/javascript,${encodeURIComponent(source)}`);
  return hatchApp();
}

test('retention cannot save until the persisted policy has loaded, even after a failed read', async t => {
  const first = pending();
  const saved = { traceRetainDays: 20, runsRetainDays: 40, runsKeepPerName: 100 };
  const writes = [];
  let reads = 0;
  bindings(t, {
    GetAppDataInventory: async () => [],
    GetRetentionPolicy: () => ++reads === 1 ? first.promise : Promise.resolve(saved),
    SaveRetentionPolicy: async (...values) => writes.push(values),
  });
  const state = Object.assign(settingsState(), { showError() {}, showSuccess() {} });
  const load = state.loadDataInventory();
  await state.saveRetention();
  first.reject(new Error('read failed'));
  await load;
  await state.saveRetention();
  assert.deepEqual(writes, []);

  await state.loadDataInventory();
  state.retention.traceRetainDays = 21;
  await state.saveRetention();
  assert.deepEqual(writes, [[21, 40, 100]]);
});

test('memo cannot enable placeholder cleanup while attachment settings are loading', async t => {
  const read = pending();
  const writes = [];
  bindings(t, {
    GetMemoDashboard: async () => assert.fail('redundant dashboard read'),
    ListMemos: async () => [],
    ListVocabEntries: async () => [],
    GetMemoSettings: () => read.promise,
    SaveMemoSettings: async (...values) => writes.push(values),
  });
  const state = Object.assign(memoState(), { showError: assert.fail, showSuccess() {} });
  state.memoSubTab = 'storage';
  const load = state.loadMemoModule();
  state.memoSettings.retainDays = 8;
  const earlySave = state.saveMemoSettingsForm();
  read.resolve({ filesDir: '/fixture', retainDays: 60, autoCleanup: false });
  await Promise.all([load, earlySave]);
  assert.deepEqual(writes, []);

  state.memoSettings.retainDays = 61;
  await state.saveMemoSettingsForm();
  assert.deepEqual(writes, [['/fixture', 61, false]]);
});

test('prompt shortcuts cannot save placeholder overrides before the first read', async t => {
  const read = pending();
  const writes = [];
  const state = Object.assign(aiState(), { showError: assert.fail, showSuccess() {} });
  const [first, second] = state.promptOps.map(op => op.key);
  bindings(t, {
    GetDefaultPrompts: async () => ({ [first]: 'default' }),
    GetPromptTemplates: () => read.promise,
    SavePromptTemplates: async payload => writes.push(payload),
  });
  const load = state.loadPromptTemplates();
  await Promise.resolve();
  state.useDefaultAsTemplate(first);
  assert.equal(state.promptTemplates[first] || '', '');
  read.resolve({ [first]: 'old', [second]: 'keep' });
  await load;

  state.useDefaultAsTemplate(first);
  await state.savePromptTemplates();
  assert.deepEqual(writes, [{ [first]: 'default', [second]: 'keep' }]);
});

test('Claude and Codex model writes wait for their own saved settings', async t => {
  const claude = pending();
  const codex = pending();
  const claudeWrites = [];
  const codexWrites = [];
  bindings(t, {
    GetClaudeCodeConfig: () => claude.promise,
    GetCodexModelConfig: () => codex.promise,
    SetClaudeCodeConfig: async (...values) => claudeWrites.push(values),
    SetCodexModelConfig: async (...values) => codexWrites.push(values),
  });
  const state = Object.assign(assistantsState(), { showError: assert.fail, showSuccess() {} });
  const claudeLoad = state.loadClaudeCodeConfig();
  const codexLoad = state.loadCodexModelConfig();
  const earlyClaude = state.applyClaudeCodePreset({ model: 'sonnet', effortLevel: 'low' });
  const earlyCodex = state.saveCodexModelConfig();
  assert.deepEqual(claudeWrites, []);
  assert.deepEqual(codexWrites, []);
  claude.resolve({ model: 'opus', effortLevel: 'high' });
  await claudeLoad;
  await earlyClaude;
  await earlyCodex;
  assert.equal(state.claudeCodeConfig.model, 'opus');
  codex.resolve({ model: 'gpt-6.2-sol', effortLevel: 'high', goalsEnabled: false });
  await codexLoad;
  state.codexModelConfig.goalsEnabled = true;
  await state.saveCodexModelConfig();
  assert.deepEqual(codexWrites, [['gpt-6.2-sol', 'high', true]]);
});

test('palette Enter runs the highlight only from the search input', () => {
  const state = workbenchState();
  const items = [{ key: 'focused' }, { key: 'hovered' }];
  Object.defineProperty(state, 'paletteItems', { value: items });
  state.palette.index = 1;
  state.confirmDialog = { open: false };
  const executed = [];
  state.paletteExec = (...args) => executed.push(args);
  for (const className of ['search-clear', 'wb-palette-item', 'wb-palette-input']) {
    let prevented = false;
    state.paletteKey({
      key: 'Enter', metaKey: true,
      target: { matches: selector => selector === `.${className}` },
      preventDefault() { prevented = true; },
    });
    assert.equal(prevented, className === 'wb-palette-input');
  }
  assert.deepEqual(executed, [[items[1], true]]);
});

test('MCP apply rescans and probes the new entry after an in-flight CLI scan', async t => {
  const cli = pending();
  const applied = pending();
  const reads = [];
  const probes = [];
  let written = false;
  const entry = { locationKey: 'codex:user', enabled: true };
  const row = { name: 'fixture', entries: [entry] };
  bindings(t, {
    GetMCPInventory: async includeCLI => {
      reads.push(includeCLI);
      return includeCLI ? cli.promise : { rows: written ? [row] : [] };
    },
    ApplyMCP: async () => { written = true; applied.resolve(); },
  });
  const state = Object.assign(mcpState(), {
    mcpInventory: { rows: [] }, mcpCatalog: [{}],
    showError: assert.fail, showSuccess() {},
    probeMCPEntry: (...args) => probes.push(args),
  });
  state.openMCPAdd('form');
  state.mcpAdd.form.name = 'fixture';
  state.mcpAdd.targets['codex:user'] = true;
  state.mcpAdd.plan = { canApply: true, items: [{ label: 'Codex' }] };
  const scan = state.loadMCP(true);
  const apply = state.applyMCPForm();
  await applied.promise;
  cli.resolve({ rows: [] });
  await Promise.all([scan, apply]);
  assert.deepEqual(reads, [true, false]);
  assert.deepEqual(probes, [[row, entry, true]]);
});

test('disabled module switches without asking to discard its draft', async t => {
  let vpnEnabled = false;
  bindings(t, { GetModuleSettings: async () => ({ vpn: vpnEnabled }) });
  const state = await rootState();
  state.tab = 'vpn';
  state.vpnSubTab = 'config';
  state.vpnConfigContent = 'draft';
  state.vpnConfigSnapshot = 'saved';
  state.confirmDiscard = async () => assert.fail('A configuration-driven switch must preserve drafts without prompting');
  state.loadAITraces = state.loadAIHeroStats = state.aiGo = () => {};
  await state.headerRefresh();
  assert.equal(state.tab, 'scripts');
  vpnEnabled = true;
  await state.loadModules();
  state.loadVPNOverview = state.loadVPNSubscriptions = () => {};
  state.loadVPNConfig = () => assert.fail('Returning to the editor must keep the draft');
  assert.equal(await state.openTab('vpn'), true);
  assert.equal(state.vpnConfigContent, 'draft');
  assert.equal(state.vpnConfigSnapshot, 'saved');
});

test('vocab shortcut and direct save both wait for lookup and AI completion', async t => {
  const writes = [];
  bindings(t, { SaveVocabEntry: async payload => {
    writes.push(payload.word);
    return { ...payload, id: 'new' };
  } });
  const state = await rootState();
  state.tab = 'memo';
  state.vocabDraft = state.vocabToDraft({ word: 'fixture' });
  state.showSuccess = () => {};
  state.showError = assert.fail;
  Object.defineProperty(state, 'topModal', { value: null });
  const shortcut = { metaKey: true, key: 's', preventDefault() {} };
  for (const flag of ['vocabLookupBusy', 'vocabAIBusy']) {
    state[flag] = true;
    state.handleViewShortcut(shortcut);
    await state.saveVocabDraft();
    state[flag] = false;
    assert.deepEqual(writes, []);
  }
  await state.currentDraftSave()();
  assert.deepEqual(writes, ['fixture']);
});

test('Antigravity preset applies one revision-bound patch with an explicit false sandbox', async t => {
  const calls = [];
  const initial = { content: '{}', revision: 'r1', valid: true, model: '', enableTerminalSandbox: true };
  const saved = { ...initial, content: '{"model":"Gemini 4 Neon (XHigh)"}', revision: 'r2', model: 'Gemini 4 Neon (XHigh)', enableTerminalSandbox: false };
  globalThis.window = { go: { app: { App: {
    UpdateAntigravitySettings: async (patch, revision) => { calls.push({ patch, revision }); return saved; },
  } } } };
  t.after(() => { delete globalThis.window; });
  const assistants = assistantsState();
  assistants.showSuccess = () => {};
  assistants.applyAntigravityConfig(initial);
  const preset = { model: saved.model, agentMode: '', toolPermission: 'strict', enableTerminalSandbox: false };
  assistants.antigravitySettingsText = '{"draft":true}';
  await assistants.applyAntigravityPreset(preset);
  assert.equal(calls.length, 0);
  assert.equal(assistants.antigravitySettingsText, '{"draft":true}');
  assistants.assistantDrafts[0].discard();
  await assistants.applyAntigravityPreset(preset);
  assert.deepEqual(calls, [{ patch: { model: saved.model, toolPermission: 'strict', enableTerminalSandbox: false }, revision: 'r1' }]);
  assert.equal(assistants.antigravitySettingsText, saved.content);
  assert.equal(assistants.assistantDrafts.length, 0);
});

test('Antigravity form sends changed fields only and failed saves retain the draft', async t => {
  const calls = [];
  const initial = { content: '{}', revision: 'r1', valid: true, model: '', verbosity: '', notifications: false };
  globalThis.window = { go: { app: { App: {
    UpdateAntigravitySettings: async (patch, revision) => { calls.push({ patch, revision }); throw new Error('stale'); },
    SaveAntigravityConfig: async () => { throw new Error('unexpected write'); },
  } } } };
  t.after(() => { delete globalThis.window; });
  const assistants = assistantsState();
  assistants.applyAntigravityConfig(initial);
  assistants.antigravityForm.notifications = true;
  assert.equal(assistants.assistantDrafts[0].label, 'Antigravity 运行配置');
  await assistants.saveAntigravityConfig(true);
  assert.deepEqual(calls, [{ patch: { notifications: true }, revision: 'r1' }]);
  assert.equal(assistants.antigravityForm.notifications, true);
  assert.match(assistants.antigravityConfigError, /stale/);
  assistants.assistantDrafts[0].discard();
  assert.equal(assistants.antigravityForm.notifications, false);
  assert.equal(assistants.assistantDrafts.length, 0);
});

test('Antigravity trust removal waits for confirmation and uses the displayed revision', async t => {
  const calls = [];
  const initial = { content: '{}', revision: 'r1', valid: true, model: '', trustedWorkspaces: ['/work'] };
  globalThis.window = { go: { app: { App: {
    RemoveAntigravityTrustedWorkspace: async (path, revision) => {
      calls.push([path, revision]);
      return { ...initial, revision: 'r2', trustedWorkspaces: [] };
    },
  } } } };
  t.after(() => { delete globalThis.window; });
  const assistants = assistantsState();
  assistants.showSuccess = () => {};
  assistants.applyAntigravityConfig(initial);
  assistants.askConfirm = async () => false;
  await assistants.removeAntigravityTrust('/work');
  assert.deepEqual(calls, []);
  assistants.askConfirm = async () => true;
  await assistants.removeAntigravityTrust('/work');
  assert.deepEqual(calls, [['/work', 'r1']]);
  assert.deepEqual(assistants.antigravityConfig.trustedWorkspaces, []);
});

test('Antigravity raw save requires confirmation before replacing the structured draft', async t => {
  const calls = [];
  const initial = { content: '{}', revision: 'r1', valid: true, model: '', notifications: false };
  globalThis.window = { go: { app: { App: {
    SaveAntigravityConfig: async (content, revision) => {
      calls.push([content, revision]);
      return { ...initial, content, revision: 'r2' };
    },
  } } } };
  t.after(() => { delete globalThis.window; });
  const assistants = assistantsState();
  assistants.showSuccess = () => {};
  assistants.applyAntigravityConfig(initial);
  assistants.antigravityForm.notifications = true;
  assistants.antigravitySettingsText = '{"unknown":true}';
  assistants.confirmDiscard = async () => false;
  await assistants.saveAntigravityConfig(false);
  assert.equal(assistants.assistantDrafts.length, 2);
  assert.deepEqual(calls, []);
  assistants.confirmDiscard = async () => true;
  await assistants.saveAntigravityConfig(false);
  assert.deepEqual(calls, [['{"unknown":true}', 'r1']]);
  assert.equal(assistants.assistantDrafts.length, 0);
});

test('prompt generator sends only the description, deduplicates and keeps the edited result on failure', async t => {
  const state = aiState();
  const request = pending();
  const calls = [];
  bindings(t, { GeneratePrompt: text => {
    calls.push(text);
    return calls.length === 1 ? request.promise : Promise.reject('offline');
  } });
  state.promptDescription = '  ';
  await state.generatePrompt();
  state.promptDescription = '  多选筛选  ';
  const first = state.generatePrompt();
  await state.generatePrompt();
  assert.deepEqual(calls, ['多选筛选']);
  request.resolve('实现标签多选');
  await first;
  assert.equal(state.generatedPrompt, '实现标签多选');
  state.generatedPrompt += '，并保留筛选状态';
  state.promptDescription = '新需求';
  await state.generatePrompt();
  assert.equal(state.generatedPrompt, '实现标签多选，并保留筛选状态');
  assert.equal(state.promptSource, '多选筛选');
  assert.equal(state.promptGenerationError, 'offline');
  assert.equal(state.promptGenerating, false);
  assert.equal(state.promptsDirty, false);
});

test('script grouping follows configured precedence and keeps unmatched favorites', () => {
  const wb = workbenchState();
  const parent = { path: '/tools', isScriptDir: true };
  const child = { path: '/tools/sub', isScriptDir: true, exportName: 'SUB' };
  wb.cfg = { directories: [{ path: '/tools/sub', isScriptDir: false }, parent, child] };
  wb.baseName = path => path.split('/').at(-1);
  const nested = { path: '/tools/sub/run.sh', favorite: true, updatedAt: 2 };
  const other = { path: '/tools-extra/task.sh', favorite: true, updatedAt: 1 };
  wb.allScripts = [nested, other];
  assert.deepEqual(wb.wbGroups.map(g => [g.label, g.items]), [
    ['★ 收藏', [nested, other]], ['tools', [nested]],
  ]);
  wb.cfg.directories = [child, parent];
  wb.wbFilter = 'fav';
  assert.deepEqual(wb.wbGroups, [{ key: child.path, label: '$SUB', items: [nested] }]);
  assert.equal(wb.wbDirOf(nested.path), child.path);
});

test('unchanged service polls preserve reactive identity while replacements and removals propagate', async t => {
  const wb = workbenchState();
  const initial = { a: 'running', b: 'stopped' };
  wb.statuses = initial;
  let response = { b: 'stopped', a: 'running' };
  bindings(t, { GetAllServiceStatuses: async () => response });
  await wb.refreshStatuses();
  assert.equal(wb.statuses, initial);
  response = { a: 'stopped', b: 'stopped' };
  await wb.refreshStatuses();
  assert.deepEqual(wb.statuses, response);
  response = { c: 'running', b: 'stopped' };
  await wb.refreshStatuses();
  assert.deepEqual(wb.statuses, response);
  response = null;
  await wb.refreshStatuses();
  assert.deepEqual(wb.statuses, {});
});
