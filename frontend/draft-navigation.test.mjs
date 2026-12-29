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
    PreviewMCPApply: async () => ({ canApply: true, items: [{ label: 'Codex' }] }),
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
  await state.previewMCPApply();
  assert.equal(state.mcpAdd.plan.canApply, true);
  assert.deepEqual(JSON.parse(state.mcpAdd.previewSnapshot), state.mcpApplyRequest());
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

test('provider write lock survives failed and malformed reads and releases only after an authoritative list', async t => {
  const read = pending();
  const writes = [];
  const original = { id: 'old', name: 'original', baseUrl: 'https://example.invalid', apiKey: 'fixture', model: 'model' };
  const next = { ...original, id: 'new', name: 'new' };
  let result = read.promise;
  bindings(t, {
    GetAIProviders: () => result,
    SaveAIProviders: (providers, activeProviderId) => {
      writes.push(providers);
      result = { providers, activeProviderId, aiEnabled: true };
    },
  });
  const state = Object.assign(aiState(), { showError: assert.fail, showSuccess() {}, askConfirm: assert.fail });
  state.aiProviders = [original];
  const loading = state.loadAIProviders();
  assert.equal(state.providersStatus, 'loading');
  assert.equal(await state.openProviderEditor(null), false);
  state.providerForm = next;
  await state.saveProviderForm();
  read.reject(Error('read denied'));
  await loading;
  assert.equal(state.providersStatus, 'error');
  assert.match(state.providersLoadError, /read denied/);
  assert.equal(await state.openProviderEditor(null), false);
  state.quickAIActiveID = 'old';
  await state.switchQuickAIProvider();
  await state.setActiveProvider('old');
  await state.deleteProvider('old');
  await state.saveProviderForm();
  await assert.rejects(state.persistProviders([], ''), /重新读取/);
  result = {};
  await state.loadAIProviders();
  assert.equal(state.providersStatus, 'error');
  assert.deepEqual(writes, []);
  result = { providers: [original], activeProviderId: 'old', aiEnabled: true };
  await state.loadAIProviders();
  assert.equal(state.providersStatus, 'loaded');
  assert.equal(state.providersLoadError, '');
  await state.saveProviderForm();
  assert.deepEqual(writes, [[original, next]]);
  result = { providers: [] };
  await state.loadAIProviders();
  assert.equal(state.providerWriteBlocked, false);
  assert.equal(state.aiProviders.length, 0);
  const html = await readFile(new URL('partials/ai-connect.html', import.meta.url), 'utf8');
  assert.match(html, /providersStatus === 'loaded' && !aiProviders.length/);
  assert.match(html, /providersLoadError[\s\S]*?loadAIProviders\(\)">重试/);
});

test('MCP discards late previews, including stale errors, and applies the exact second request', async t => {
  const pendingPlans = [pending(), pending(), pending()];
  const previews = [];
  const writes = [];
  bindings(t, {
    PreviewMCPApply: req => pendingPlans[previews.push(req) - 1].promise,
    ApplyMCP: req => writes.push(req),
  });
  const state = Object.assign(mcpState(), { mcpInventory: {}, loadMCP: async () => false, showSuccess() {}, showError: assert.fail });
  state.openMCPAdd('form');
  const a = state.mcpAdd;
  a.form.name = ' old ';
  a.form.extra = { nested: { value: 1 } };
  const first = state.previewMCPApply();
  a.form.name = ' second ';
  a.form.extra.nested.value = 2;
  state.invalidateMCPPreview();
  assert.equal(a.previewing, false);
  const rejected = state.previewMCPApply();
  a.targets['codex:user'] = true;
  state.invalidateMCPPreview();
  const current = state.previewMCPApply();
  pendingPlans[1].reject(Error('old failure'));
  await rejected;
  assert.equal(a.previewing, true);
  const plan = { canApply: true, items: [{ label: 'second' }] };
  pendingPlans[2].resolve(plan);
  await current;
  pendingPlans[0].resolve({ canApply: false });
  await first;
  assert.equal(a.plan, plan);
  assert.equal(previews[0].spec.extra.nested.value, 1);
  assert.equal(previews[2].name, 'second');
  assert.equal(previews[2].targets.length, 2);
  await state.applyMCPForm();
  assert.deepEqual(writes, [previews[2]]);
});

test('MCP confirmation detects even an unannounced nested field or target change', async t => {
  const errors = [];
  bindings(t, { PreviewMCPApply: () => ({ canApply: true, items: [] }), ApplyMCP: assert.fail });
  const state = Object.assign(mcpState(), { mcpInventory: {}, showError: msg => errors.push(msg) });
  state.openMCPAdd('form');
  const a = state.mcpAdd;
  a.form.envRows = [{ key: 'FLAG', value: 'before' }];
  for (const change of [() => { a.form.envRows[0].value = 'after'; }, () => { a.targets['codex:user'] = true; }]) {
    await state.previewMCPApply();
    change();
    await state.applyMCPForm();
    assert.equal(a.plan, null);
    assert.equal(a.previewSnapshot, '');
  }
  assert.equal(errors.length, 2);
  assert.ok(errors.every(msg => msg.includes('重新预览')));
  await state.previewMCPApply();
  state.addMCPFormRow('envRows');
  assert.equal(a.plan, null);
});

test('retention confirms only tighter fields, cancels without writing and keeps the original confirmation snapshot', async t => {
  let policy = { traceRetainDays: 20, runsRetainDays: 40, runsKeepPerName: 80 };
  const writes = [];
  bindings(t, {
    GetAppDataInventory: () => [], GetRetentionPolicy: () => policy,
    SaveRetentionPolicy(traceRetainDays, runsRetainDays, runsKeepPerName) {
      policy = { traceRetainDays, runsRetainDays, runsKeepPerName };
      writes.push(policy);
    },
  });
  const state = Object.assign(settingsState(), { aiForm: {}, showError: assert.fail, showSuccess() {}, askConfirm: assert.fail });
  await state.loadDataInventory();
  await state.saveRetention();
  state.retention.runsRetainDays = 42;
  await state.saveRetention();
  assert.equal(writes.length, 2);
  state.retention = { traceRetainDays: 5, runsRetainDays: 41, runsKeepPerName: 60 };
  const prompts = [];
  state.askConfirm = (msg, opts) => { prompts.push([msg, opts]); return false; };
  await state.saveRetention();
  assert.equal(writes.length, 2);
  assert.equal(state.retentionDirty, true);
  assert.match(prompts[0][0], /AI 调用日志 20 天 → 5 天[\s\S]*脚本运行历史 42 天 → 41 天[\s\S]*80 条 → 60 条[\s\S]*立即永久清理/);
  assert.equal(prompts[0][1].confirmText, '保存并清理');
  const answer = pending();
  state.askConfirm = () => answer.promise;
  const saving = state.saveRetention();
  state.retention.runsKeepPerName = 2;
  await state.saveRetention();
  answer.resolve(true);
  await saving;
  assert.equal(writes.length, 3);
  assert.equal(writes.at(-1).runsKeepPerName, 60);
  assert.equal(state.retention.runsKeepPerName, 2);
  assert.equal(state.retentionDirty, true);
});

test('enabling attachment cleanup and reducing its active duration require permanent deletion confirmation', async t => {
  const prompts = [];
  bindings(t, { SaveMemoSettings: assert.fail });
  const state = Object.assign(memoState(), { showError: assert.fail, askConfirm: msg => { prompts.push(msg); return false; } });
  for (const autoCleanup of [false, true]) {
    state.memoSettingsSnapshot = JSON.stringify({ filesDir: '/', retainDays: 90, autoCleanup });
    state.memoSettings = { filesDir: '/', retainDays: 30, autoCleanup: true };
    await state.saveMemoSettingsForm();
  }
  assert.match(prompts[0], /备忘录附件 未启用自动清理 → 30 天.*立即永久清理/);
  assert.match(prompts[1], /90 天 → 30 天/);
});

test('quick memo ignores composition and repeats, serializes clicks and preserves the next line', async t => {
  const save = pending();
  const submitted = [];
  bindings(t, { SaveMemo: item => { submitted.push(item.title); return save.promise; } });
  const state = Object.assign(memoState(), { showSuccess() {}, showError: assert.fail, memoQuick: 'first' });
  for (const e of [{ isComposing: true }, { keyCode: 229 }, { repeat: true }]) {
    await state.addQuickMemo({ ...e, preventDefault: assert.fail });
  }
  assert.deepEqual(submitted, []);
  const first = state.addQuickMemo({ preventDefault() {} });
  await state.addQuickMemo();
  assert.equal(state.memoQuickSubmitting, true);
  state.memoQuick = 'next';
  save.resolve({ id: '1', title: 'first' });
  await first;
  assert.deepEqual(submitted, ['first']);
  assert.equal(state.memoQuick, 'next');
  await state.addQuickMemo();
  assert.equal(state.memoQuick, '');
  assert.equal(state.memoQuickSubmitting, false);
  assert.deepEqual(submitted, ['first', 'next']);
});

test('dictionary capture discards the old word and skips chained AI when the query changes', async t => {
  const read = pending();
  const started = pending();
  const queries = [];
  bindings(t, {
    LookupVocabWord: word => { started.resolve(word); return read.promise; },
    SuggestVocabEntry: req => { queries.push(req.word); return {}; },
  });
  const state = Object.assign(memoState(), { vocabQuick: 'alpha', aiReady: true, showError: assert.fail });
  const capture = state.startVocabCapture();
  assert.equal(await started.promise, 'alpha');
  state.vocabDraft.word = 'beta';
  read.resolve({ word: 'alpha', phonetic: 'wrong', definitions: ['old'] });
  await capture;
  assert.equal(state.vocabDraft.word, 'beta');
  assert.equal(state.vocabDraft.phonetic, '');
  assert.equal(state.vocabDraft.definitions, undefined);
  assert.deepEqual(queries, []);
});

test('word edits invalidate alpha → beta → alpha, and late failures cannot clear the current request', async t => {
  const old = pending();
  const current = pending();
  bindings(t, { LookupVocabWord: () => old.promise, SuggestVocabEntry: () => current.promise });
  const state = Object.assign(memoState(), { aiReady: true, showSuccess() {}, showError: assert.fail });
  state.vocabDraft = state.vocabToDraft({ word: 'alpha' });
  const first = state.lookupVocab();
  for (const word of ['beta', 'alpha']) {
    state.vocabDraft.word = word;
    state.vocabEdited('word');
  }
  const next = state.suggestVocab();
  old.reject(Error('old failure'));
  await first;
  assert.equal(state.vocabAIBusy, true);
  state.vocabDraft.word = 'beta';
  current.resolve({ chinese: 'wrong' });
  await next;
  assert.equal(state.vocabDraft.chinese, '');
  assert.equal(state.vocabAIBusy, false);
});

for (const ai of [false, true]) {
  test(`${ai ? 'AI' : 'dictionary'} fills only untouched fields, including edits reverted to blank`, async t => {
    const read = pending();
    bindings(t, { LookupVocabWord: () => read.promise, SuggestVocabEntry: () => read.promise });
    const state = Object.assign(memoState(), { aiReady: true, showSuccess() {}, showError: assert.fail });
    state.vocabDraft = state.vocabToDraft({ word: 'alpha' });
    const d = state.vocabDraft;
    const loading = ai ? state.suggestVocab() : state.lookupVocab();
    d.chinese = '手写';
    state.vocabEdited('chinese');
    d.phonetic = 'typed';
    state.vocabEdited('phonetic');
    d.phonetic = '';
    state.vocabEdited('phonetic');
    d.collocations.push({ pattern: 'manual' });
    state.vocabEdited('collocations');
    read.resolve({ word: 'ALPHA', chinese: '自动', phonetic: 'auto', partOfSpeech: 'noun', example: 'sample',
      definitions: ['definition'], collocations: [{ pattern: 'auto' }] });
    await loading;
    assert.equal(d.chinese, '手写');
    assert.equal(d.phonetic, '');
    assert.equal(d.partOfSpeech, 'noun');
    assert.deepEqual(d.collocations, [{ pattern: 'manual' }]);
    if (ai) assert.equal(d.example, 'sample');
    else assert.deepEqual(d.definitions, ['definition']);
  });
}

test('workbench moves across both visible occurrences of favorites and keeps one active row', async t => {
  bindings(t, { SetScriptFavorite: async () => {} });
  const previous = globalThis.document;
  const effects = [];
  globalThis.document = {
    activeElement: { matches: selector => selector === '.wb-item' },
    querySelector: selector => {
      assert.equal(selector, '.wb-item.active');
      return { scrollIntoView: () => effects.push('scroll'), focus: () => effects.push('focus') };
    },
  };
  t.after(() => { globalThis.document = previous; });
  const state = Object.assign(workbenchState(), {
    cfg: { directories: [{ path: '/dir', isScriptDir: true, exportName: 'DIR' }] },
    allScripts: ['a', 'b', 'c'].map(name => ({ name, path: '/dir/' + name, favorite: name === 'b' })),
    wbSelected: '/dir/b', wbSort: 'name-asc', $nextTick: fn => fn(),
  });
  assert.equal(state.wbActiveGroup, 'fav');
  for (const [step, group, name] of [[1, '/dir', 'a'], [1, '/dir', 'b'], [1, '/dir', 'c'], [-1, '/dir', 'b'], [-1, '/dir', 'a'], [-1, 'fav', 'b']]) {
    await state.wbMoveSelection(step);
    assert.deepEqual([state.wbActiveGroup, state.wbSelected], [group, '/dir/' + name]);
  }
  assert.deepEqual(effects, Array(6).fill(['scroll', 'focus']).flat());
  await state.toggleFavorite(state.wbCurrent);
  assert.equal(state.wbActiveGroup, '/dir');
});

for (const code of [false, true]) {
  test(`workbench ${code ? 'source' : 'health'} ignores stale errors, results and finally during A → B → A`, async t => {
    const calls = [];
    const reads = Array.from({ length: 4 }, pending);
    const errors = [];
    bindings(t, { [code ? 'ReadScriptFile' : 'CheckScriptHealth']: path => reads[calls.push(path) - 1].promise });
    const state = Object.assign(workbenchState(), { showError: msg => errors.push(msg) });
    const run = path => code ? state.wbLoadCode({ path }) : state.wbCheckHealth({ path, requires: ['tool'] }, true);
    const value = () => code ? state.wbCode.content : state.wbHealth.result?.content;
    const busy = () => (code ? state.wbCode : state.wbHealth).loading;
    const a = run('A'), b = run('B'), stale = run('A'), latest = run('A');
    assert.deepEqual(calls, ['A', 'B', 'A', 'A']);
    reads[0].reject(Error('stale failure'));
    reads[1].reject(Error('stale B'));
    await Promise.all([a, b]);
    assert.equal(busy(), true);
    assert.deepEqual(errors, []);
    reads[3].resolve({ content: 'latest' });
    await latest;
    assert.equal(busy(), false);
    reads[2].resolve({ content: 'stale' });
    await stale;
    assert.equal(value(), 'latest');
    assert.equal(busy(), false);
  });
}

test('direct trace retention confirms a reduction and updates the shared policy baseline on success', async t => {
  const writes = [];
  bindings(t, { SaveAITraceRetainDays: days => writes.push(days) });
  const state = await rootState();
  state.aiForm.traceRetainDays = state.retention.traceRetainDays = 14;
  state.retentionSnapshot = JSON.stringify(state.retention);
  state.showError = assert.fail;
  state.showSuccess = state.loadTraceStorage = () => {};
  state.askConfirm = msg => {
    assert.match(msg, /14 天 → 7 天.*下次清理.*永久删除/);
    return false;
  };
  await state.saveRetainDays('7');
  assert.deepEqual(writes, []);
  assert.equal(state.aiForm.traceRetainDays, 14);
  state.askConfirm = assert.fail;
  await state.saveRetainDays('21');
  assert.deepEqual(writes, [21]);
  assert.equal(state.retention.traceRetainDays, 21);
  assert.equal(state.retentionDirty, false);
});

test('a late MCP paste cannot replace a form edited and previewed in the meantime', async t => {
  const parse = pending();
  const plan = { canApply: true, items: [] };
  bindings(t, { ParseMCPInput: () => parse.promise, PreviewMCPApply: () => plan });
  const state = Object.assign(mcpState(), { mcpInventory: {}, showError: assert.fail });
  state.openMCPAdd();
  state.mcpAdd.pasteText = 'old';
  const parsing = state.parseMCPPaste();
  state.mcpAdd.form.name = 'current';
  state.invalidateMCPPreview();
  await state.previewMCPApply();
  parse.resolve({ drafts: [{ name: 'old' }] });
  await parsing;
  assert.equal(state.mcpAdd.form.name, 'current');
  assert.equal(state.mcpAdd.plan, plan);
});

test('switching drafts invalidates AI even when both entries have the same word', async t => {
  const request = pending();
  bindings(t, { SuggestVocabEntry: () => request.promise });
  const state = Object.assign(memoState(), { aiReady: true, showError: assert.fail, showSuccess: assert.fail });
  await state.selectVocab({ id: '1', word: 'same' });
  const first = state.suggestVocab();
  await state.selectVocab({ id: '2', word: 'same' });
  request.resolve({ chinese: 'stale' });
  await first;
  assert.equal(state.vocabDraft.id, '2');
  assert.equal(state.vocabDraft.chinese, '');
  assert.equal(state.vocabAIBusy, false);
});

test('quit waits for both memo revisions, including an edit queued behind the first save', async t => {
  const saves = [pending(), pending()];
  const order = [];
  bindings(t, {
    SaveMemo(row) { return saves[order.push(row.title) - 1].promise; },
    GetBackgroundActivity: () => ({}),
    QuitApp() { order.push('quit:' + state.memos[0].title); },
  });
  const state = await rootState();
  state.scrollStackedDetail = () => {};
  Object.assign(state, { tab: 'memo', askConfirm: assert.fail, showError: assert.fail });
  const row = { id: 'A', title: 'v0' };
  state.memos = [row];
  state.selectMemo(row);
  state.memoDraft.title = 'v1';
  const first = state.saveMemoDraft();
  state.memoDraft.title = 'v2';
  const last = state.saveMemoDraft();
  const closing = state.quitHatch();
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(state.quitBusy, true);
  assert.deepEqual(order, ['v1']);
  saves[0].resolve({ ...row, title: 'v1' });
  await new Promise(resolve => setImmediate(resolve));
  assert.deepEqual(order, ['v1', 'v2']);
  assert.equal(state.quitBusy, true);
  assert.equal(state.memos[0].title, 'v1');
  saves[1].resolve({ ...row, title: 'v2' });
  await Promise.all([first, last]);
  await closing;
  assert.deepEqual(order, ['v1', 'v2', 'quit:v2']);
  assert.equal(state.memos[0].title, 'v2');
  assert.equal(state.memoDraftDirty, false);
});

test('memo v1 survives a failed v2, which stays dirty across cancellation, reselect and retry', async t => {
  const first = pending(), last = pending();
  const calls = [], prompts = [], errors = [];
  bindings(t, {
    SaveMemo(row) { return [first.promise, last.promise, row][calls.push(row.title) - 1]; },
  });
  const state = Object.assign(memoState(), {
    askConfirm(msg) { prompts.push(msg); return false; },
    showError(msg) { errors.push(msg); },
  });
  const row = { id: 'A', title: 'v0' };
  state.memos = [row];
  state.selectMemo(row);
  state.memoDraft.title = 'v1';
  const one = state.saveMemoDraft();
  state.memoDraft.title = 'v2';
  const two = state.saveMemoDraft();
  const leaving = state.memoCanLeave();
  first.resolve({ ...row, title: 'v1' });
  await new Promise(resolve => setImmediate(resolve));
  last.reject(Error('disk full'));
  await Promise.all([one, two]);
  assert.equal(await leaving, false);
  assert.equal(prompts.length, 1);
  assert.equal(state.memos[0].title, 'v1');
  assert.equal(state.memoDraft.title, 'v2');
  assert.equal(state.memoDraftSaving, false);
  assert.equal(state.memoDraftDirty, true);
  assert.match(state.memoDraftError, /disk full/);
  assert.equal(errors.length, 1);
  state.closeMemoDetail();
  assert.equal(await state.memoCanLeave(), false);
  state.selectMemo(state.memos[0]);
  assert.equal(state.memoDraft.title, 'v2');
  assert.equal(state.memoDraftDirty, true);
  await state.saveMemoDraft();
  assert.deepEqual(calls, ['v1', 'v2', 'v2']);
  assert.equal(state.memoDraftDirty, false);
  assert.equal(state.memoDraftError, '');
  assert.equal(await state.memoCanLeave(), true);
  state.memoDraft.body = 'still typing';
  assert.equal(await state.memoCanLeave(), false);
  state.askConfirm = () => true;
  assert.equal(await state.memoCanLeave(), true);
  assert.equal(state.memoDraftDirty, false);
});

test('quit from another tab waits for quick add and attachment import, then guards new input', async t => {
  const quick = pending(), attachment = pending();
  let quits = 0, prompts = 0;
  bindings(t, {
    SaveMemo: () => quick.promise, ImportAndAttachMemoFile: () => attachment.promise,
    GetBackgroundActivity: () => ({}), QuitApp() { quits++; },
  });
  const state = await rootState();
  state.scrollStackedDetail = () => {};
  Object.assign(state, { tab: 'scripts', memoQuick: 'first', showSuccess() {}, showError: assert.fail,
    askConfirm() { prompts++; return false; } });
  const row = { id: 'A', title: 'original' };
  state.memos = [row];
  state.selectMemo(row);
  state.memoAttachmentForm.path = '/photo.png';
  const add = state.addQuickMemo(), attach = state.addMemoAttachment();
  const closing = state.quitHatch();
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(state.quitBusy, true);
  state.memoQuick = 'next';
  quick.resolve({ id: 'B', title: 'first' });
  await add;
  assert.equal(quits, 0);
  assert.equal(prompts, 0);
  attachment.resolve({ ...row, attachments: [{ id: 'file' }] });
  await Promise.all([closing, attach]);
  assert.equal(prompts, 1);
  assert.equal(state.memoQuick, 'next');
  assert.equal(quits, 0);
  state.memoQuick = '';
  await state.quitHatch();
  assert.equal(quits, 1);
});

test('reopening the same memo during import or removal refreshes only its attachments', async t => {
  const add = pending(), remove = pending();
  bindings(t, { ImportAndAttachMemoFile: () => add.promise, DeleteMemoAttachment: () => remove.promise,
    SaveMemo(row) { assert.equal(row.title, 'typing'); return row; } });
  const state = Object.assign(memoState(), { showError: assert.fail, askConfirm: () => true });
  const row = { id: 'A', title: 'original' }, file = { id: 'file' };
  state.memos = [row];
  state.selectMemo(row);
  state.memoAttachmentForm.path = '/photo.png';
  const adding = state.addMemoAttachment();
  state.closeMemoDetail();
  state.selectMemo(row);
  state.memoDraft.title = 'typing';
  state.memoAttachmentForm.path = '/next.png';
  add.resolve({ ...row, attachments: [file] });
  await adding;
  assert.deepEqual(state.memoDraft.attachments, [file]);
  assert.equal(state.memoDraft.title, 'typing');
  assert.equal(state.memoAttachmentForm.path, '/next.png');
  const removing = state.removeMemoAttachment(file);
  await Promise.resolve();
  state.closeMemoDetail();
  state.selectMemo(state.memos[0]);
  state.memoDraft.body = 'notes';
  remove.resolve({ ...row, attachments: [] });
  await removing;
  await state.flushMemoWrites();
  assert.equal(state.memos[0].title, 'typing');
  assert.deepEqual(state.memoDraft.attachments, []);
  assert.equal(state.memoDraft.body, 'notes');
});

test('source editor stays locked through slow and failed reads, then retries before writing', async t => {
  const first = pending(), retry = pending();
  const writes = [], errors = [], requests = [];
  const script = { path: '/demo.sh' };
  let reads = 0;
  bindings(t, {
    ReadScriptFile: () => [first.promise, retry.promise, { binary: true }, { truncated: true }][reads++],
    WriteScriptFile: (...args) => writes.push(args),
    SuggestScriptContent: (...args) => requests.push(args),
  });
  const state = await rootState();
  Object.assign(state, {
    allScripts: [script], wbSelected: script.path, wbPane: 'code',
    showError: msg => errors.push(msg), showSuccess() {}, scanAll() {}, wbLoadForm() {},
    aiForm: { enabled: true, baseUrl: 'fixture', apiKey: 'fixture', model: 'fixture' },
  });
  state.wbAI.instruction = 'modify';
  const html = await readFile(new URL('partials/workbench.html', import.meta.url), 'utf8');
  assert.match(html, /<textarea class="wb-code"[^>]*:disabled="wbCode.status !== 'loaded'"/);
  assert.match(html, /@click="wbSaveCode\(\)"[^>]*:disabled="wbCode.status !== 'loaded'/);
  assert.match(html, /x-text="wbCode.error"[\s\S]*@click="wbLoadCode\(wbCurrent\)">重新读取/);
  const assertLocked = async status => {
    assert.equal(state.wbCode.status, status);
    state.wbCode.content = 'unexpected input';
    assert.equal(state.currentDraftSave(), undefined);
    await state.wbSaveCode();
    await state.wbAIGenerate();
    assert.deepEqual(writes, []);
    assert.deepEqual(requests, []);
  };
  assert.equal(state.wbCode.status, 'idle');
  const reading = state.wbLoadCode(script);
  assert.equal(state.wbCode.loading, true);
  await assertLocked('loading');
  first.reject(Error('permission denied'));
  await reading;
  assert.equal(state.wbCode.loading, false);
  assert.match(state.wbCode.error, /permission denied/);
  assert.deepEqual(errors, [state.wbCode.error]);
  await assertLocked('error');
  const reloading = state.wbLoadCode(script);
  await assertLocked('loading');
  retry.resolve({ content: 'disk' });
  await reloading;
  assert.equal(state.wbCode.status, 'loaded');
  assert.equal(state.wbCode.error, '');
  assert.equal(state.wbCode.original, 'disk');
  assert.equal(state.wbCode.content, 'unexpected input');
  state.wbCode.content = 'edited';
  await state.currentDraftSave()();
  assert.deepEqual(writes.splice(0), [[script.path, 'edited']]);
  for (const kind of ['binary', 'large']) {
    await state.wbLoadCode(script);
    assert.equal(state.wbCode.blocked, kind);
    await assertLocked('blocked');
  }
});

test('trace retention requires a trusted duration after GetConfig fails and confirms 30 to 7', async t => {
  const writes = [], prompts = [], errors = [];
  let reachable = false;
  bindings(t, {
    GetConfig() { throw Error('unavailable'); },
    GetAITraceStorageInfo() { if (!reachable) throw Error('offline'); return { retainDays: 30 }; },
    SaveAITraceRetainDays: days => writes.push(days),
  });
  const state = await rootState();
  state.showError = msg => errors.push(msg);
  state.askConfirm = msg => { prompts.push(msg); return false; };
  assert.equal(await state.loadConfig({ basic: true }), false);
  await state.loadTraceStorage();
  assert.equal(state.traceRetainBaseline, null);
  await state.saveRetainDays('7');
  assert.match(errors.at(-1), /尚未取得/);
  assert.deepEqual(writes, []);
  assert.deepEqual(prompts, []);
  reachable = true;
  await state.loadTraceStorage();
  assert.equal(state.traceRetainBaseline, 30);
  assert.equal(state.aiForm.traceRetainDays, 30);
  await state.saveRetainDays('7');
  assert.equal(prompts.length, 1);
  assert.match(prompts[0], /30 天 → 7 天/);
  assert.deepEqual(writes, []);
  assert.equal(state.traceRetainBaseline, 30);
  const html = await readFile(new URL('partials/ai-connect.html', import.meta.url), 'utf8');
  assert.match(html, /saveRetainDays\([^>]*:disabled="!traceRetainBaseline/);
});

test('a late config read cannot undo trace retention or replace a dirty settings form', async t => {
  const config = pending();
  bindings(t, {
    GetConfig: () => config.promise, GetAppDataInventory: () => [],
    GetRetentionPolicy: () => ({ traceRetainDays: 10, runsRetainDays: 14, runsKeepPerName: 50 }),
    SaveAITraceRetainDays: () => {}, GetAITraceStorageInfo: () => ({ retainDays: 20 }),
  });
  const state = await rootState();
  Object.assign(state, { showSuccess() {}, showError: assert.fail });
  const reading = state.loadConfig({ basic: true });
  await state.loadDataInventory();
  assert.equal(state.traceRetainBaseline, 10);
  state.retention.runsKeepPerName = 70;
  await state.saveRetainDays('20');
  config.resolve({ ai: { traceRetainDays: 10 } });
  await reading;
  assert.equal(state.aiForm.traceRetainDays, 20);
  assert.equal(state.retention.traceRetainDays, 20);
  assert.equal(JSON.parse(state.retentionSnapshot).traceRetainDays, 20);
  assert.equal(state.retention.runsKeepPerName, 70);
  assert.equal(state.retentionDirty, true);
});

test('deleting A and automatically selecting B invalidates the AI diff even for equal source text', async t => {
  const a = { path: '/a.sh' }, b = { path: '/b.sh' };
  const writes = [];
  bindings(t, {
    ReadScriptFile: () => ({ content: 'same' }), SuggestScriptContent: () => 'from A',
    TrashScriptFile: path => assert.equal(path, a.path), ScanAll: () => [b],
    WriteScriptFile: (...args) => writes.push(args),
  });
  const wb = Object.assign(workbenchState(), {
    cfg: { directories: [] }, allScripts: [a, b], wbSelected: a.path, wbRecentRuns: [{ script: b.path }],
    aiReady: true, baseName: path => path, syncServicePolling() {},
    showError: assert.fail, showSuccess() {}, askConfirm: () => true,
  });
  await wb.wbLoadCode(a);
  wb.wbAI.instruction = 'modify';
  await wb.wbAIGenerate();
  assert.equal(wb.wbAI.result, 'from A');
  const stale = { ...wb.wbAI };
  await wb.trashScript(a);
  assert.equal(wb.wbSelected, b.path);
  assert.equal(wb.wbAI.result, null);
  await wb.wbLoadCode(b);
  assert.equal(wb.wbCode.status, 'loaded');
  wb.wbAIAccept();
  assert.equal(wb.wbCode.content, 'same');
  for (const invalid of [stale, { ...stale, codeSeq: wb.wbCodeSeq }, { ...stale, targetPath: b.path }]) {
    wb.wbAI = invalid;
    wb.wbAIAccept();
    assert.equal(wb.wbAI.result, null);
    assert.equal(wb.wbCode.content, 'same');
  }
  await wb.wbSaveCode();
  assert.deepEqual(writes, []);
});

test('refresh invalidates a code suggestion before another script appears at the same path', async t => {
  const a = { path: '/scripts/a.sh', name: 'Original', updatedAt: 10 };
  const b = { ...a, name: 'Replacement', updatedAt: 20 };
  let scripts = [a];
  const writes = [];
  bindings(t, {
    ScanAll: () => scripts.map(script => ({ ...script })),
    ReadScriptFile: () => ({ content: 'same' }),
    SuggestScriptContent: () => 'suggestion for A',
    WriteScriptFile: (...args) => writes.push(args),
  });
  const wb = Object.assign(workbenchState(), {
    cfg: { directories: [] }, allScripts: [a], wbSelected: a.path, aiReady: true,
    syncServicePolling() {}, showSuccess() {}, showError: assert.fail,
  });
  await wb.wbLoadCode(a);
  wb.wbAI.instruction = 'modify';
  await wb.wbAIGenerate();
  const seq = wb.wbCodeSeq;
  assert.equal(wb.wbAI.result, 'suggestion for A');
  await wb.wbRefreshScripts();
  assert.equal(wb.wbCodeSeq, seq);
  assert.equal(wb.wbAI.result, 'suggestion for A');

  scripts = [];
  await wb.wbRefreshScripts();
  assert.equal(wb.wbCurrent, null);
  const deletedSeq = wb.wbCodeSeq;
  const deletedResult = wb.wbAI.result;
  scripts = [b];
  await wb.wbRefreshScripts();
  assert.deepEqual(wb.wbCurrent, b);
  wb.wbAIAccept();
  await wb.wbSaveCode();
  assert.deepEqual(writes, []);
  assert.equal(wb.wbCode.content, 'same');
  assert.equal(deletedSeq, seq + 1);
  assert.equal(deletedResult, null);
  assert.equal(wb.wbAI.result, null);

  await wb.wbLoadCode(b);
  await wb.wbAIGenerate();
  const replacementSeq = wb.wbCodeSeq;
  assert.equal(wb.wbAI.result, 'suggestion for A');
  scripts = [{ ...b, updatedAt: 30 }];
  await wb.scanAll();
  assert.equal(wb.wbCodeSeq, replacementSeq + 1);
  assert.equal(wb.wbAI.result, null);
});

test('deleting A drops its pending AI config fill before B is edited and saved', async t => {
  const a = { path: '/a.sh', name: 'A' }, b = { path: '/b.sh', name: 'B', desc: 'B description' };
  const old = pending(), fresh = pending();
  const writes = [];
  bindings(t, {
    SuggestScriptMeta: script => script.path === a.path ? old.promise : fresh.promise,
    TrashScriptFile: path => assert.equal(path, a.path),
    ScanAll: () => [b],
    SaveScriptMeta: meta => writes.push(meta),
  });
  const wb = Object.assign(workbenchState(), {
    cfg: { directories: [] }, allScripts: [a, b], wbSelected: a.path, wbRecentRuns: [{ script: b.path }],
    aiReady: true, baseName: path => path, syncServicePolling() {},
    showError: assert.fail, showSuccess() {}, askConfirm: () => true,
  });
  wb.wbOpenPane('config');
  const fillingA = wb.wbAIFillConfig();
  assert.equal(wb.aiBusyScript, a.path);
  await wb.trashScript(a);
  assert.equal(wb.wbSelected, b.path);
  wb.wbOpenPane('config');
  wb.editForm.name = 'Edited B';
  const form = wb.editForm;
  const before = structuredClone(form);
  const fillingB = wb.wbAIFillConfig();
  old.resolve({ name: 'From A', desc: 'A description', tags: ['from-a'] });
  await fillingA;
  assert.equal(wb.editForm, form);
  assert.deepEqual(wb.editForm, before);
  assert.equal(wb.aiBusyScript, b.path);
  assert.deepEqual(writes, []);
  await wb.wbSaveConfig();
  assert.deepEqual(writes.map(({ path, name, desc, tags }) => ({ path, name, desc, tags })), [
    { path: b.path, name: 'Edited B', desc: 'B description', tags: [] },
  ]);
  fresh.resolve({ name: 'Late B' });
  await fillingB;
  assert.equal(wb.aiBusyScript, null);
  assert.equal(wb.editForm.name, 'B');
});

test('AI generation ignores a stale completion and rejects same-length edits after preview', async t => {
  const a = { path: '/a' }, b = { path: '/b' };
  const old = pending(), fresh = pending();
  bindings(t, {
    ReadScriptFile: () => ({ content: 'base' }),
    SuggestScriptContent: path => path === a.path ? old.promise : fresh.promise,
  });
  const wb = Object.assign(workbenchState(), { cfg: { directories: [] }, allScripts: [a], wbSelected: a.path, aiReady: true,
    showSuccess() {}, showError: assert.fail });
  await wb.wbLoadCode(a);
  wb.wbAI.instruction = 'first';
  const first = wb.wbAIGenerate();
  wb.allScripts = [b];
  wb.wbRecentRuns = [{ script: b.path }];
  wb.wbEnsureSelection();
  await wb.wbLoadCode(b);
  wb.wbAI.instruction = 'second';
  const second = wb.wbAIGenerate();
  old.resolve('obsolete');
  await first;
  assert.equal(wb.wbAI.result, null);
  assert.equal(wb.wbAI.busy, true);
  fresh.resolve('valid');
  await second;
  assert.equal(wb.wbAI.targetPath, b.path);
  assert.equal(wb.wbAI.codeSeq, wb.wbCodeSeq);
  wb.wbCode.content = 'edit';
  wb.wbAIAccept();
  assert.equal(wb.wbCode.content, 'edit');
  assert.equal(wb.wbAI.result, null);
  await wb.wbAIGenerate();
  wb.wbAIAccept();
  assert.equal(wb.wbCode.content, 'valid');
});

test('policy save detaches a pending storage read before a new AI read and confirms 30 to 14', async t => {
  const old = pending(), fresh = pending();
  let reads = 0, days = 7;
  const prompts = [], writes = [];
  bindings(t, {
    GetAppDataInventory: () => [],
    GetRetentionPolicy: () => ({ traceRetainDays: days, runsRetainDays: 14, runsKeepPerName: 50 }),
    GetAITraceStorageInfo: () => ++reads === 1 ? old.promise : fresh.promise,
    SaveRetentionPolicy: value => { days = value; },
    SaveAITraceRetainDays: value => writes.push(value),
  });
  const state = await rootState();
  Object.assign(state, { showSuccess() {}, showError: assert.fail, askConfirm: msg => { prompts.push(msg); return false; } });
  await state.loadDataInventory();
  const before = state.loadTraceStorage();
  await Promise.resolve();
  state.retention.traceRetainDays = 30;
  await state.saveRetention();
  const after = state.loadTraceStorage();
  await Promise.resolve();
  old.resolve({ retainDays: 7 });
  await before;
  assert.equal(reads, 2);
  assert.equal(state.traceRetainBaseline, 30);
  fresh.resolve({ retainDays: 30 });
  await after;
  await state.saveRetainDays(14);
  assert.match(prompts[0], /30 天 → 14 天/);
  assert.deepEqual(writes, []);
});

test('inventory started during save cannot roll back 30 days or suppress the post-save refresh', async t => {
  const saving = pending(), old = pending(), fresh = pending();
  const writes = [];
  let reading = 'initial';
  const initial = { traceRetainDays: 7, runsRetainDays: 14, runsKeepPerName: 50 };
  const calls = [];
  bindings(t, {
    GetAppDataInventory: () => [reading],
    GetRetentionPolicy() {
      calls.push(reading);
      if (reading === 'old') return old.promise;
      if (reading === 'fresh') return fresh.promise;
      return initial;
    },
    SaveRetentionPolicy(...values) { writes.push(values); return saving.promise; },
  });
  const state = await rootState();
  Object.assign(state, { showSuccess() {}, showError: assert.fail, askConfirm: assert.fail });
  await state.loadDataInventory();
  state.retention.traceRetainDays = 30;
  const save = state.saveRetention();
  reading = 'old';
  const stale = state.loadDataInventory();
  reading = 'fresh';
  saving.resolve();
  await new Promise(resolve => setImmediate(resolve));
  assert.ok(calls.includes('fresh'), 'post-save refresh must start immediately');
  old.resolve(initial);
  await stale;
  assert.equal(state.dataInventoryLoading, true);
  assert.equal(state.retention.traceRetainDays, 30);
  assert.equal(state.traceRetainBaseline, 30);
  fresh.resolve({ ...initial, traceRetainDays: 30 });
  await save;
  assert.deepEqual(state.dataInventory, ['fresh']);
  assert.equal(state.dataInventoryLoading, false);
  state.retention.runsRetainDays = 21;
  await state.saveRetention();
  assert.deepEqual(writes, [[30, 14, 50], [30, 21, 50]]);
});

test('switching memo enqueues unblurred text and preserves unsubmitted attachment inputs by ID', async t => {
  const saved = [];
  bindings(t, { SaveMemo(row) { saved.push(row); return row; } });
  const state = Object.assign(memoState(), { showError: assert.fail, askConfirm: () => false });
  const a = { id: 'a', title: 'a' }, b = { id: 'b', title: 'b' };
  state.memos = [a, b];
  state.selectMemo(a);
  state.memoDraft.body = 'unblurred';
  state.memoDraft.tagsRaw = 'first, second';
  state.memoAttachmentForm.path = '/a.png';
  state.selectMemo(b);
  assert.equal(state.memoDraft.id, 'b');
  assert.equal(state.memoAttachmentForm.path, '');
  state.memoAttachmentForm.path = '/b.png';
  state.closeMemoDetail();
  await state.flushMemoWrites();
  assert.equal(saved.length, 1);
  assert.equal(saved[0].body, 'unblurred');
  assert.deepEqual(saved[0].tags, ['first', 'second']);
  assert.equal(await state.memoCanLeave(), false);
  state.selectMemo(state.memos[0]);
  assert.equal(state.memoAttachmentForm.path, '/a.png');
  state.selectMemo(b);
  assert.equal(state.memoAttachmentForm.path, '/b.png');
  state.askConfirm = () => true;
  assert.equal(await state.memoCanLeave(), true);
  state.selectMemo(state.memos[0]);
  assert.equal(state.memoAttachmentForm.path, '');
  assert.equal(saved.length, 1);
});

test('AI retention commit invalidates concurrent inventory and late storage without touching newer reads', async t => {
  const write = pending(), inventory = pending(), storage = pending();
  let reads = 0, inventories = 0;
  bindings(t, {
    GetConfig: () => ({ ai: { traceRetainDays: 7 } }),
    GetAITraceStorageInfo: () => ++reads === 1 ? storage.promise : { retainDays: 30 },
    GetAppDataInventory: () => [],
    GetRetentionPolicy: () => ++inventories === 1 ? inventory.promise : { traceRetainDays: 30 },
    SaveAITraceRetainDays: () => write.promise,
  });
  const state = await rootState();
  Object.assign(state, { showError: assert.fail, showSuccess() {}, askConfirm: assert.fail });
  await state.loadConfig({ basic: true });
  const oldStorage = state.loadTraceStorage();
  await Promise.resolve();
  const saving = state.saveRetainDays(30);
  const oldInventory = state.loadDataInventory();
  write.resolve();
  await saving;
  assert.equal(state.dataInventoryLoading, false);
  assert.equal(state.retentionRevision, 1);
  await state.loadDataInventory();
  assert.equal(inventories, 2);
  assert.equal(reads, 2);
  state.retention.runsRetainDays = 31;
  storage.resolve({ retainDays: 7 });
  inventory.resolve({ traceRetainDays: 7 });
  await Promise.all([oldStorage, oldInventory]);
  assert.equal(state.traceRetainBaseline, 30);
  assert.equal(state.aiTraceStorage.retainDays, 30);
  assert.equal(state.retention.traceRetainDays, 30);
  assert.equal(state.retention.runsRetainDays, 31);
  assert.equal(state.retentionDirty, true);
});
