import assert from 'node:assert/strict';
import { readFile } from 'node:fs/promises';
import test from 'node:test';
import { aiState } from './src/modules/ai.js';

const defaults = { workbench: true, ai: true, vpn: true, host: true, memo: true };
const policy = { traceRetainDays: 3, runsRetainDays: 14, runsKeepPerName: 50 };
const idle = { schedules: 0, pendingReminders: 0, caffeinateActive: false, runningScripts: 0, hasActive: false };
const sample = { path: '/examples/hello-hatch.sh', name: 'Hello Hatch', type: 'oneshot', presets: [{ name: '你好', args: 'Hatch' }] };

function deferredRead() {
  let resolve;
  const promise = new Promise(done => { resolve = done; });
  return { promise, resolve };
}

function setup(t, api = {}, search = '') {
  globalThis.window = Object.assign(new EventTarget(), {
    go: { app: { App: {
      GetConfig: () => ({}),
      GetAIProviders: () => ({ providers: [], activeProviderId: '', aiEnabled: false }),
      GetStartupStatus: () => ({ configReadOnly: false, recoveryRequired: false }),
      GetModuleSettings: () => defaults,
      GetPreferences: () => ({}),
      SavePreferences: prefs => prefs,
      GetBackgroundActivity: () => idle,
      GetAutoLaunchEnabled: () => false,
      GetAppDataPaths: () => ({}),
      GetAppDataInventory: () => [],
      GetRetentionPolicy: () => policy,
      ...api,
    } } },
    location: { search },
    scrollTo() {},
    runtime: { EventsOff() {}, EventsOnMultiple() {} },
  });
  globalThis.document = Object.assign(new EventTarget(), {
    hidden: false, querySelector: () => null, querySelectorAll: () => [],
  });
  t.after(() => {
    window.__hatchRootCleanup?.();
    delete globalThis.window;
    delete globalThis.document;
  });
}

async function rootState(t) {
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
  root.showSuccess = () => {};
  root.showError = assert.fail;
  for (const name of ['loadAntigravityUsage', 'loadVPNStatus', 'loadAIHeroStats', 'loadConfigExtras',
    'startWorkbench', 'loadRecentRuns', 'loadMemoModule', 'loadDocLinks']) root[name] = () => {};
  t.after(() => root.destroySettings());
  return root;
}

test('About opens the same Discord invitation as Help, README and release notes only on click', async t => {
  setup(t);
  const urls = [];
  window.runtime.BrowserOpenURL = url => urls.push(url);
  const root = await rootState(t);
  const html = await readFile(new URL('./partials/settings.html', import.meta.url), 'utf8');
  assert.match(html, /关于 Hatch[\s\S]*?@click="openDiscordCommunity\(\)"[\s\S]*?加入 Discord 社区/);
  assert.deepEqual(urls, []);
  root.openDiscordCommunity();
  assert.equal(urls.length, 1);
  assert.match(urls[0], /^https:\/\/discord\.gg\/[a-zA-Z0-9]+$/);
  for (const file of ['../src/app/run.go', '../README.md', '../.github/workflows/release-community.yml']) {
    const source = await readFile(new URL(file, import.meta.url), 'utf8');
    assert.ok(source.includes(urls[0]), file);
  }
});

test('settings refresh works with AI hidden and protects both data drafts', async t => {
  const calls = [];
  let activity = idle;
  setup(t, {
    GetModuleSettings: () => ({ ...defaults, ai: false }),
    GetPreferences: () => { calls.push('prefs'); return { onboardingDone: true }; },
    GetBackgroundActivity: () => { calls.push('activity'); return activity; },
    GetAppDataInventory: () => { calls.push('inventory'); return [{ key: 'traces' }]; },
    GetAppDataPaths: () => ({ defaultTraceDir: '/default/traces', traceLogDir: '/default/traces', traceLogDirIsSet: false }),
    SetAutoLaunchEnabled: value => calls.push(['autolaunch', value]),
  });
  const root = await rootState(t);
  await root.loadModules();
  assert.equal(root.moduleOn('ai'), false);
  assert.equal(root.moduleOn('settings'), true);
  assert.equal(await root.openTab('settings', 'general'), true);
  assert.deepEqual(root.backgroundActivity, idle);
  await root.toggleAutoLaunch();
  assert.equal(root.autoLaunchEnabled, true);
  assert.ok(calls.some(call => JSON.stringify(call) === '["autolaunch",true]'));

  assert.equal(await root.aiGo('data'), true);
  assert.equal(root.settingsSubTab, 'data');
  assert.equal(root.dataPathsForm.traceLogDir, '');
  assert.deepEqual(root.dataInventory, [{ key: 'traces' }]);
  assert.ok(root.retentionSnapshot);
  calls.length = 0;
  activity = { ...idle, schedules: 1, hasActive: true };
  await root.headerRefresh();
  assert.deepEqual(calls.sort(), ['activity', 'inventory', 'prefs']);
  assert.equal(root.backgroundActivity.schedules, 1);

  root.dataPathsForm.traceLogDir = '/draft/traces';
  root.retention.traceRetainDays = 18;
  root.confirmDiscard = label => { assert.equal(label, '保留策略、存储位置'); return false; };
  assert.equal(await root.openTab('settings', 'about'), false);
  assert.equal(root.settingsSubTab, 'data');
  assert.equal(root.dataPathsForm.traceLogDir, '/draft/traces');
  assert.equal(root.retention.traceRetainDays, 18);
  root.confirmDiscard = () => true;
  assert.equal(await root.openTab('settings', 'about'), true);
  assert.equal(root.dataPathsForm.traceLogDir, '');
  assert.equal(root.retention.traceRetainDays, 3);
});

test('settings native selectors preserve cancel and restore receives only a confirmed ZIP path', async t => {
  const calls = [];
  setup(t, {
    GetModuleSettings: () => ({ ...defaults, ai: false }),
    GetAppDataPaths: () => ({ defaultTraceDir: '/default', traceLogDir: '/default' }),
    PickDirectory: (title, dir) => { calls.push(['directory', title, dir]); return dir === '/default' ? '/chosen' : ''; },
    PickFile: (...args) => { calls.push(['file', ...args]); return '/backups/hatch.zip'; },
    ImportBackup: path => calls.push(['restore', path]),
  });
  const root = await rootState(t);
  for (const name of ['scanAll', 'clearAITraceState', 'clearSkillReads', 'clearHookReads', 'clearVPNReads', 'clearMemoReads']) {
    root[name] = () => {};
  }
  await root.openTab('settings', 'data');
  await root.pickSettingsPath('traceLogDir');
  assert.equal(root.dataPathsForm.traceLogDir, '/chosen');
  await root.pickSettingsPath('traceLogDir');
  assert.equal(root.dataPathsForm.traceLogDir, '/chosen');
  await root.pickSettingsPath('backup');
  assert.deepEqual(calls.at(-1), ['file', '选择 Hatch 备份', '', 'ZIP 备份', '*.zip']);
  root.askConfirm = () => false;
  await root.importHatchBackup();
  assert.equal(calls.some(([name]) => name === 'restore'), false);
  root.askConfirm = () => true;
  await root.importHatchBackup();
  assert.deepEqual(calls.at(-1), ['restore', '/backups/hatch.zip']);
  assert.equal(root.backupImportPath, '');
});

test('visual module switches publish successful writes and block closing the last module', async t => {
  let result;
  const writes = [];
  setup(t, {
    GetModuleSettings: () => ({ ...defaults, vpn: false, host: false, memo: false }),
    SaveModuleSettings: modules => {
      writes.push(modules);
      return new Promise((resolve, reject) => { result = { resolve, reject }; });
    },
  });
  const root = await rootState(t);
  const errors = [];
  root.showError = msg => errors.push(msg);
  await root.loadModules();
  await root.openTab('settings', 'modules');
  const saving = root.toggleModule('ai');
  assert.equal(root.moduleOn('ai'), true);
  assert.equal(await root.toggleModule('scripts'), false);
  result.resolve(writes[0]);
  assert.equal(await saving, true);
  assert.deepEqual(root.visibleTabs, ['scripts']);
  assert.equal(root.moduleSwitchLocked('scripts'), true);
  assert.equal(await root.toggleModule('scripts'), false);
  assert.equal(writes.length, 1);

  const failed = root.toggleModule('ai');
  result.reject(Error('write failed'));
  assert.equal(await failed, false);
  assert.equal(root.moduleOn('ai'), false);
  assert.match(errors[0], /write failed/);
  assert.equal(root.tab, 'settings');
});

test('background activity requires confirmation before explicit quit', async t => {
  let quits = 0;
  setup(t, {
    GetBackgroundActivity: () => ({ ...idle, pendingReminders: 2, hasActive: true }),
    QuitApp: () => { quits++; },
  });
  const root = await rootState(t);
  assert.equal(await root.openTab('settings', 'general'), true);
  assert.equal(root.backgroundActivity.pendingReminders, 2);
  root.askConfirm = (msg, options) => {
    assert.match(msg, /待提醒 2 条/);
    assert.equal(options.confirmText, '退出 Hatch');
    return false;
  };
  await root.quitHatch();
  assert.equal(quits, 0);
  root.askConfirm = () => true;
  await root.quitHatch();
  assert.equal(quits, 1);
});

test('general settings updates background activity and stops polling when hidden or destroyed', async t => {
  t.mock.timers.enable({ apis: ['setTimeout'] });
  let reads = 0;
  const turn = () => new Promise(resolve => setImmediate(resolve));
  setup(t, {
    GetPreferences: () => ({ onboardingDone: true }),
    GetBackgroundActivity: () => ({ ...idle, runningScripts: ++reads, hasActive: true }),
  });
  const root = await rootState(t);
  await root.init();
  await root.openTab('settings', 'general');
  assert.equal(root.backgroundActivity.runningScripts, 1);
  t.mock.timers.tick(5000);
  await turn();
  assert.equal(root.backgroundActivity.runningScripts, 2);
  document.hidden = true;
  document.dispatchEvent(new Event('visibilitychange'));
  t.mock.timers.tick(10000);
  await turn();
  assert.equal(reads, 2);
  document.hidden = false;
  document.dispatchEvent(new Event('visibilitychange'));
  await turn();
  assert.equal(root.backgroundActivity.runningScripts, 3);
  root.destroy();
  t.mock.timers.tick(10000);
  await turn();
  assert.equal(reads, 3);
});

test('preferences control the watermark and disabled landing pages fall back to workbench', async t => {
  const writes = [];
  setup(t, {
    GetModuleSettings: () => ({ ...defaults, host: false }),
    GetPreferences: () => ({ defaultTab: 'host', closeBehavior: 'smart', onboardingDone: true }),
    SavePreferences: prefs => {
      writes.push(prefs);
      if (!prefs.showWatermark) {
        const { showWatermark, ...rest } = prefs;
        return rest;
      }
      return prefs;
    },
  });
  const root = await rootState(t);
  await root.init();
  assert.equal(root.tab, 'scripts');
  assert.equal(root.prefs.showWatermark, false);
  await root.savePreferences({ showWatermark: true, closeBehavior: 'hide' });
  assert.equal(root.prefs.showWatermark, true);
  assert.equal(root.prefs.closeBehavior, 'hide');
  await root.savePreferences({ showWatermark: false });
  assert.equal(root.prefs.showWatermark, false);
  assert.equal(writes[1].onboardingDone, true);
  assert.equal(writes[1].defaultTab, 'host');
});

for (const [label, search, expectedTab, expectedSub] of [
  ['saved landing page', '', 'memo', 'today'],
  ['explicit module and deep link', '?tab=scripts&wbSubTab=env', 'scripts', 'env'],
  ['settings deep link', '?tab=settings&settingsSubTab=about', 'settings', 'about'],
  ['legacy aiSubTab data deep link', '?tab=ai&aiSubTab=data', 'settings', 'data'],
  ['legacy ai data deep link', '?ai=data', 'settings', 'data'],
]) {
  test(`startup honors ${label}`, async t => {
    setup(t, {
      GetModuleSettings: () => ({ ...defaults, ai: false }),
      GetPreferences: () => ({ defaultTab: 'memo', onboardingDone: true }),
    }, search);
    const root = await rootState(t);
    root.memoGo = () => {};
    await root.init();
    assert.equal(root.tab, expectedTab);
    assert.equal(root.currentSubTab, expectedSub);
  });
}

test('first launch creates and selects the example, and retrying a failed preference write reuses it', async t => {
  let created = 0;
  let saves = 0;
  setup(t, {
    GetModuleSettings: () => ({ ...defaults, workbench: false }),
    SaveModuleSettings: modules => modules,
    GetConfig: () => ({ directories: created ? [{ path: '/examples', isScriptDir: true }] : [] }),
    CreateSampleScript: dir => { assert.equal(dir, ''); created++; return sample.path; },
    ScanAll: () => [sample],
    SavePreferences: prefs => {
      if (++saves === 1) throw Error('write failed');
      return prefs;
    },
  });
  const root = await rootState(t);
  const errors = [];
  root.showError = error => errors.push(error);
  root.aiGo = () => {};
  await root.init();
  assert.equal(root.onboarding.open, true);
  await root.finishOnboarding('sample');
  assert.equal(root.onboarding.open, true);
  assert.equal(root.wbSelected, sample.path);
  assert.match(errors[0], /write failed/);
  await root.finishOnboarding('sample');
  assert.equal(created, 1);
  assert.equal(root.tab, 'scripts');
  assert.equal(root.wbSelected, sample.path);
  assert.equal(root.prefs.onboardingDone, true);
  assert.equal(root.onboarding.open, false);
});

test('canceling directory selection leaves onboarding open and a selected directory is added and scanned', async t => {
  let selection = '';
  const dirs = [];
  setup(t, {
    GetConfig: () => ({ directories: dirs }),
    PickDirectory: () => selection,
    AddDirectory: (path, exportName, isScriptDir) => dirs.push({ path, exportName, isScriptDir }),
    ScanAll: () => [],
  });
  const root = await rootState(t);
  await root.init();
  await root.finishOnboarding('directory');
  assert.equal(root.onboarding.open, true);
  assert.deepEqual(dirs, []);
  selection = '/my-scripts';
  await root.finishOnboarding('directory');
  assert.deepEqual(root.scriptDirs, [{ path: '/my-scripts', exportName: '', isScriptDir: true }]);
  assert.equal(root.prefs.onboardingDone, true);
  assert.equal(root.tab, 'scripts');
});

test('skipping onboarding saves completion without creating files, and existing setups can reopen it', async t => {
  setup(t, { CreateSampleScript: assert.fail, AddDirectory: assert.fail });
  const root = await rootState(t);
  await root.init();
  assert.equal(root.tab, 'scripts');
  assert.equal(root.onboarding.open, true);
  await root.skipOnboarding();
  assert.equal(root.onboarding.open, false);
  assert.equal(root.prefs.onboardingDone, true);
  root.openOnboarding();
  assert.equal(root.onboarding.open, true);
});

for (const config of [
  { directories: [{ path: '/old', isScriptDir: true }] },
  { aiProviders: [{ id: 'previous-model' }] },
]) {
  test(`onboarding stays closed for existing ${Object.keys(config)[0]}`, async t => {
    setup(t, { GetConfig: () => config });
    const root = await rootState(t);
    await root.init();
    assert.equal(root.onboarding.open, false);
  });
}

test('global ⌘K navigates available modules and keeps settings/actions available with workbench hidden', async t => {
  setup(t, { GetModuleSettings: () => ({ ...defaults, workbench: false, ai: false }) });
  const root = await rootState(t);
  root.tab = 'memo';
  root.memoGo = () => {};
  root.allScripts = [sample];
  await root.loadModules();
  root.setupWorkbenchKeys();
  const key = new Event('keydown', { cancelable: true });
  Object.assign(key, { metaKey: true, key: 'k' });
  window.dispatchEvent(key);
  assert.equal(key.defaultPrevented, true);
  assert.equal(root.palette.open, true);
  assert.equal(root.paletteItems.some(item => item.tab === 'ai' || item.tab === 'scripts' || item.script), false);
  assert.ok(root.paletteItems.some(item => item.action === 'autolaunch'));
  assert.ok(root.paletteItems.some(item => item.action === 'wake'));
  assert.ok(root.paletteItems.some(item => item.action === 'quit'));
  root.palette.query = '数据与备份';
  await root.paletteExec(root.paletteItems[0]);
  assert.equal(root.tab, 'settings');
  assert.equal(root.settingsSubTab, 'data');
  assert.equal(root.palette.open, false);

  root.openPalette();
  root.palette.query = '单词本';
  await root.paletteExec(root.paletteItems[0]);
  assert.equal(root.tab, 'memo');
  root.modules.workbench = true;
  root.openPalette();
  root.palette.query = '你好';
  assert.equal(root.paletteItems[0].kind, 'preset');
  assert.equal(root.paletteItems[0].script.path, sample.path);
  window.removeEventListener('keydown', window.__hatchWbKeys);
});

test('first successful model service save enables AI, and later edits preserve an explicit off state', async t => {
  const writes = [];
  const successes = [];
  let result = { providers: [], activeProviderId: '', aiEnabled: false };
  let explicitOff = false;
  setup(t, {
    SetAIEnabled: enabled => { explicitOff = !enabled; result.aiEnabled = enabled; },
    SaveAIProviders: (providers, id) => {
      writes.push([providers, id]);
      result = { providers, activeProviderId: id, aiEnabled: !explicitOff && providers.length > 0 };
    },
    GetAIProviders: () => result,
  });
  const ai = Object.assign(aiState(), { askConfirm: () => true, loadConfig() {}, showSuccess: msg => successes.push(msg), showError: assert.fail });
  ai.providerForm = { name: 'Dev model', apiKey: 'fixture-key', baseUrl: 'https://model.example/v1', model: 'demo' };
  await ai.saveProviderForm();
  assert.equal(ai.aiForm.enabled, true);
  assert.equal(ai.aiReady, true);
  assert.equal(ai.aiForm.model, 'demo');
  assert.match(successes[0], /已保存并启用/);
  ai.aiForm.enabled = false;
  await ai.saveAIConfig();
  assert.equal(explicitOff, true);
  ai.providerForm = { ...ai.activeProvider, model: 'demo-next' };
  await ai.saveProviderForm();
  assert.equal(ai.aiForm.enabled, false);
  assert.equal(ai.aiForm.model, 'demo-next');
  assert.equal(writes.length, 2);
  const deleted = ai.activeProviderID;
  await ai.deleteProvider(deleted);
  assert.deepEqual(ai.aiProviders, []);
  assert.equal(ai.aiForm.apiKey, '');
  assert.equal(ai.aiForm.baseUrl, '');
  assert.equal(ai.aiForm.model, '');
  assert.equal(ai.aiForm.enabled, false);
  ai.providerForm = { id: 'new', name: 'New model', apiKey: 'fixture', baseUrl: 'https://model.example/v1', model: 'next' };
  await ai.saveProviderForm();
  assert.equal(ai.aiForm.enabled, false);
  assert.doesNotMatch(successes.at(-1), /并启用/);
  const restarted = aiState();
  await restarted.loadAIProviders();
  assert.equal(restarted.aiForm.enabled, false);
  assert.deepEqual(restarted.aiProviders.map(p => p.id), ['new']);
  assert.equal(ai.aiOpLabel('SuggestScriptMeta'), '脚本元信息分析');
  assert.equal(ai.aiOpLabel('UnknownOperation'), 'UnknownOperation');
});

test('all three log views retain the raw op and new shell surfaces use named styles', async () => {
  const files = await Promise.all(['shell', 'settings', 'ai', 'ai-connect', 'ai-overview', 'workbench-dialogs']
    .map(file => readFile(new URL(`./partials/${file}.html`, import.meta.url), 'utf8')));
  const [shell, , , connect, overview] = files;
  for (const view of [shell, connect, overview]) assert.match(view, /:title="t.op" x-text="aiOpLabel\(t.op\)"/);
  assert.match(shell, /'is-hidden': !prefs.showWatermark/);
  for (const view of files) assert.doesNotMatch(view, /\sstyle\s*=/i);
});

for (const status of [{ configReadOnly: true }, { recoveryRequired: true }, null]) {
  test('no automatic onboarding for ' + JSON.stringify(status), async t => {
    setup(t, { GetStartupStatus: () => {
      if (!status) throw Error('status unavailable');
      return status;
    } });
    const root = await rootState(t);
    await root.init();
    assert.equal(root.onboarding.open, false);
    await root.openTab('settings', 'data');
    assert.equal(root.settingsSubTab, 'data');
  });
}

test('slow startup status does not delay main page or reopen dismissed onboarding', async t => {
  const read = deferredRead();
  setup(t, { GetStartupStatus: () => read.promise });
  const root = await rootState(t);
  await root.init();
  assert.equal(root.prefsReady, true);
  assert.equal(root.onboarding.open, false);
  root.openOnboarding();
  await root.skipOnboarding();
  read.resolve({ configReadOnly: false, recoveryRequired: false });
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(root.onboarding.open, false);
});

test('skip, close and Escape dismiss onboarding for this session on persistent write failure', async t => {
  const save = t.mock.fn(async () => { throw Error('read only'); });
  setup(t, { SavePreferences: save });
  const root = await rootState(t);
  root.showWarning = t.mock.fn();
  await root.init();
  await root.skipOnboarding();
  assert.equal(root.onboarding.open, false);
  assert.equal(root.prefs.onboardingDone, false);
  root.maybeOpenOnboarding();
  assert.equal(root.onboarding.open, false);
  root.openOnboarding();
  document.querySelectorAll = () => [{ dataset: { escapeModal: 'skipOnboarding' }, getClientRects: () => [{}] }];
  window.dispatchEvent(Object.assign(new Event('keydown'), { key: 'Escape' }));
  assert.equal(root.onboarding.open, false);
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(save.mock.callCount(), 2);
  assert.equal(root.showWarning.mock.callCount(), 2);
  assert.match(root.showWarning.mock.calls[0].arguments[0], /本次会话.*数据与备份/);
  const template = await readFile(new URL('./partials/settings.html', import.meta.url), 'utf8');
  assert.match(template, /aria-label="关闭新手引导" @click="skipOnboarding\(\)"/);
  assert.match(template, /隐藏到后台.*设置.*⌘K.*退出 Hatch/);
  await root.openTab('settings', 'data');
  assert.equal(root.settingsSubTab, 'data');
});

test('restore invalidates inventory, policy and path reads before refreshing all three', async t => {
  const old = [deferredRead(), deferredRead(), deferredRead()];
  let restored = false;
  const paths = { traceLogDirIsSet: true, traceLogDir: '/new' };
  setup(t, {
    GetAppDataInventory: () => restored ? ['new'] : old[0].promise,
    GetRetentionPolicy: () => restored ? { ...policy, traceRetainDays: 21 } : old[1].promise,
    GetAppDataPaths: () => restored ? paths : old[2].promise,
    ImportBackup: () => { restored = true; },
  });
  const root = await rootState(t);
  root.askConfirm = () => true;
  root.scanAll = () => {};
  root.backupImportPath = '/restore.zip';
  const late = Promise.all([root.loadDataInventory(), root.loadDataPaths()]);
  await root.importHatchBackup();
  assert.deepEqual(root.dataInventory, ['new']);
  assert.equal(root.retention.traceRetainDays, 21);
  assert.equal(root.dataPathsForm.traceLogDir, '/new');
  old[0].resolve(['old']);
  old[1].resolve(policy);
  old[2].resolve({ ...paths, traceLogDir: '/old' });
  await late;
  assert.deepEqual(root.dataInventory, ['new']);
  assert.equal(root.retention.traceRetainDays, 21);
  assert.equal(root.dataPathsForm.traceLogDir, '/new');
  assert.equal(root.retentionDirty || root.dataPathsDirty, false);
});

test('restore waits for fresh providers and a late pre-restore list cannot be written back through quick switch', async t => {
  const old = deferredRead();
  const importing = deferredRead();
  const fresh = deferredRead();
  const before = [{ id: 'old-1' }, { id: 'old-2' }];
  const after = [{ id: 'new-1' }, { id: 'new-2' }];
  const writes = [];
  let restored = false;
  let active = 'new-1';
  setup(t, {
    ImportBackup: async () => { await importing.promise; restored = true; },
    GetAIProviders: () => restored
      ? fresh.promise.then(() => ({ providers: after, activeProviderId: active, aiEnabled: false }))
      : old.promise,
    SaveAIProviders: (providers, id) => { writes.push([providers, id]); active = id; },
    SetAIEnabled: assert.fail,
  });
  const root = await rootState(t);
  root.askConfirm = () => true;
  root.scanAll = () => {};
  root.backupImportPath = '/restore.zip';
  root.aiProviders = before;
  root.activeProviderID = 'old-1';
  root.quickAIActiveID = 'old-2';
  const late = root.loadAIProviders();
  const restore = root.importHatchBackup();
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(root.backupBusy, true);
  await root.switchQuickAIProvider();
  await root.setActiveProvider('old-2');
  await root.deleteProvider('old-1');
  await root.saveAIConfig();
  assert.deepEqual(writes, []);
  importing.resolve();
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(root.backupBusy, true);
  assert.equal(root.aiProvidersLoading, true);
  assert.deepEqual([root.aiProviders, root.activeProviderID, root.quickAIActiveID], [[], '', '']);
  fresh.resolve();
  await restore;
  assert.equal(root.backupBusy, false);
  assert.deepEqual(root.aiProviders, after);
  old.resolve({ providers: before, activeProviderId: 'old-1', aiEnabled: true });
  await late;
  assert.deepEqual(root.aiProviders, after);
  assert.equal(root.activeProviderID, 'new-1');
  assert.equal(root.quickAIActiveID, 'new-1');
  assert.equal(root.aiForm.enabled, false);
  root.quickAIActiveID = 'old-2';
  await root.switchQuickAIProvider();
  assert.deepEqual(writes, []);
  root.quickAIActiveID = 'new-2';
  await root.switchQuickAIProvider();
  assert.deepEqual(writes, [[after, 'new-2']]);
});

test('restoring different credentials for the same provider closes an unchanged editor', async t => {
  const before = { id: 'shared', name: 'Example', baseUrl: 'https://old.example/v1', apiKey: 'old-test-key', model: 'example' };
  const after = { ...before, baseUrl: 'https://restored.example/v1', apiKey: 'restored-test-key' };
  const fresh = deferredRead();
  let restored = false;
  const save = t.mock.fn();
  setup(t, {
    ImportBackup: () => { restored = true; },
    GetAIProviders: async () => ({
      providers: [restored ? await fresh.promise : before], activeProviderId: before.id, aiEnabled: true,
    }),
    TestAIConfig: () => 'Connected',
    SaveAIProviders: save,
  });
  const root = await rootState(t);
  root.askConfirm = () => true;
  root.scanAll = () => {};
  root.backupImportPath = '/restore.zip';
  await root.loadAIProviders();
  assert.equal(await root.openProviderEditor(root.activeProvider), true);
  await root.testProviderForm();
  assert.equal(root.providerDirty, false);
  assert.equal(root.providerForm.apiKey, before.apiKey);
  assert.equal(root.providerSnapshot, JSON.stringify(root.providerForm));
  assert.equal(root.providerTestResult, '✓ Connected');

  const restore = root.importHatchBackup();
  await new Promise(resolve => setImmediate(resolve));
  const editorWhileRefreshing = [root.providerForm, root.providerSnapshot, root.providerTestResult];
  assert.equal(root.aiProvidersLoading, true);
  fresh.resolve(after);
  await restore;

  assert.equal(root.backupBusy, false);
  await root.saveProviderForm();
  assert.equal(save.mock.callCount(), 0);
  assert.deepEqual(editorWhileRefreshing, [null, '', '']);
  assert.deepEqual([root.providerForm, root.providerSnapshot, root.providerTestResult], [null, '', '']);
  assert.deepEqual(root.activeProvider, after);
  assert.equal(await root.openProviderEditor(root.activeProvider), true);
  assert.deepEqual(root.providerForm, { ...after, _isNew: false });
});

test('a delayed enabled snapshot cannot turn AI back on after a switch write', async t => {
  const old = deferredRead();
  const config = deferredRead();
  const save = t.mock.fn();
  setup(t, { GetAIProviders: () => old.promise, GetConfig: () => config.promise, SetAIEnabled: save });
  const ai = await rootState(t);
  ai.aiForm.enabled = true;
  const late = ai.loadAIProviders();
  const lateConfig = ai.loadConfig({ basic: true });
  ai.aiForm.enabled = false;
  await ai.saveAIConfig();
  assert.deepEqual(save.mock.calls[0].arguments, [false]);
  assert.equal(ai.aiProvidersLoading, false);
  old.resolve({ providers: [{ id: 'old' }], activeProviderId: 'old', aiEnabled: true });
  await late;
  assert.equal(ai.aiForm.enabled, false);
  config.resolve({ ai: { enabled: true } });
  await lateConfig;
  assert.equal(ai.aiForm.enabled, false);
  assert.deepEqual(ai.aiProviders, []);
  assert.equal(ai.aiSaving, false);
});

test('failed switch save reloads the backend switch and provider selection', async t => {
  setup(t, {
    SetAIEnabled: () => { throw Error('write denied'); },
    GetAIProviders: () => ({ providers: [{ id: 'current' }], activeProviderId: 'current', aiEnabled: true }),
  });
  const root = await rootState(t);
  root.showError = t.mock.fn();
  root.aiForm.enabled = false;
  await root.saveAIConfig();
  assert.equal(root.aiForm.enabled, true);
  assert.equal(root.activeProviderID, 'current');
  assert.match(root.showError.mock.calls[0].arguments[0], /write denied/);
});

test('AI switch writes only a boolean after the settings page changes retention', async t => {
  let saved = { ...policy };
  let enabled = true;
  setup(t, {
    GetRetentionPolicy: () => saved,
    SaveRetentionPolicy: (traceRetainDays, runsRetainDays, runsKeepPerName) => {
      saved = { traceRetainDays, runsRetainDays, runsKeepPerName };
    },
    SetAIEnabled: value => { enabled = value; },
    SaveAIConfig: assert.fail,
  });
  const root = await rootState(t);
  root.aiForm.traceRetainDays = 3;
  await root.loadDataInventory();
  root.retention.traceRetainDays = 27;
  await root.saveRetention();
  assert.equal(saved.traceRetainDays, 27);
  assert.equal(root.aiForm.traceRetainDays, 27);
  root.aiForm.traceRetainDays = 3; // A stale form must still be harmless.
  root.aiForm.enabled = false;
  await root.saveAIConfig();
  assert.equal(enabled, false);
  assert.equal(saved.traceRetainDays, 27);
});
