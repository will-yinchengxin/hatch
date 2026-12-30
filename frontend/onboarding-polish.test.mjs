import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import test from 'node:test';
import { docsState } from './src/modules/docs.js';
import { hostState } from './src/modules/host.js';
import { memoState } from './src/modules/memo.js';
import { settingsState } from './src/modules/settings.js';
import { vpnState } from './src/modules/vpn.js';
import { workbenchState } from './src/modules/workbench.js';

const partial = name => readFileSync(new URL(`./partials/${name}.html`, import.meta.url), 'utf8');
const dir = '/fixtures/scripts';
const script = { path: dir + '/hello-hatch.sh', name: 'Hello Hatch', type: 'oneshot' };

function setup(t, api) {
  globalThis.window = { go: { app: { App: api } }, matchMedia: () => ({ matches: true }) };
  t.after(() => { delete globalThis.window; });
}

function workbench() {
  return Object.assign(workbenchState(), {
    tab: 'scripts', cfg: { directories: [{ path: dir, isScriptDir: true }] },
    loading: false, showSuccess() {}, showWarning: assert.fail, showError: assert.fail,
    syncServicePolling() {}, scrollPageTop() {}, canLeaveCurrentView: async () => true,
    baseName: path => path.split('/').pop(),
  });
}

test('all native path pickers preserve drafts on cancel and only fill their own fields', async t => {
  let choice = '';
  const directory = t.mock.fn(async () => choice);
  const file = t.mock.fn(async () => choice);
  setup(t, { PickDirectory: directory, PickFile: file });
  const wb = workbench();
  wb.newDir.path = dir;
  assert.equal(partial('workbench').match(/@click="wbPickScriptDirectory\(\)"/g).length, 2);
  await wb.wbPickScriptDirectory();
  assert.equal(wb.newDir.path, dir);
  assert.deepEqual(directory.mock.calls[0].arguments, ['选择脚本目录', dir]);
  choice = '/fixtures/new';
  await wb.wbPickScriptDirectory();
  assert.equal(wb.newDir.path, choice);

  wb.allScripts = [script];
  wb.wbSelected = script.path;
  wb.wbLoadForm({ ...script, preScripts: [dir + '/setup.sh'] });
  choice = '';
  await wb.wbPickPreScript();
  assert.equal(wb.wbFormDirty, false);
  assert.deepEqual(file.mock.calls[0].arguments, ['选择前置脚本', dir, '', '']);
  choice = dir + '/prepare.sh';
  await wb.wbPickPreScript();
  await wb.wbPickPreScript();
  assert.equal(wb.editForm.preScriptsRaw, dir + '/setup.sh\n' + choice);

  const docs = Object.assign(docsState(), { showError: assert.fail });
  docs.docLinkForm = { path: '/add.md', label: '添加草稿' };
  docs.docLinks = [{ path: '/edit.md', label: '编辑草稿' }];
  choice = '';
  await docs.pickDocLinkFile();
  assert.deepEqual(docs.docLinkForm, { path: '/add.md', label: '添加草稿' });
  assert.deepEqual(file.mock.calls.at(-1).arguments, ['选择本地文档', '', '', '']);
  choice = '/picked-add.md';
  await docs.pickDocLinkFile();
  docs.startEditDocLink(0);
  choice = '';
  await docs.pickDocLinkFile(true);
  assert.deepEqual(docs.editingDocLinkForm, { path: '/edit.md', label: '编辑草稿' });
  choice = '/picked-edit.md';
  const calls = file.mock.callCount();
  await docs.pickDocLinkFile();
  assert.equal(file.mock.callCount(), calls);
  await docs.pickDocLinkFile(true);
  assert.deepEqual(docs.docLinkForm, { path: '/picked-add.md', label: '添加草稿' });
  assert.deepEqual(docs.editingDocLinkForm, { path: choice, label: '编辑草稿' });
  assert.equal(docs.docLinks[0].path, '/edit.md');

  const memo = Object.assign(memoState(), { showError: assert.fail, memoDraft: { id: 'todo' } });
  memo.memoAttachmentForm.path = 'https://example.test/attachment';
  choice = '';
  await memo.pickMemoAttachment();
  assert.equal(memo.memoAttachmentForm.path, 'https://example.test/attachment');
  assert.deepEqual(file.mock.calls.at(-1).arguments, ['选择附件文件', '', '', '']);
  choice = '/fixtures/attachment.pdf';
  await memo.pickMemoAttachment();
  assert.equal(memo.memoAttachmentForm.path, choice);

  const directoryCalls = directory.mock.callCount();
  await memo.pickMemoFilesDir();
  assert.equal(directory.mock.callCount(), directoryCalls);
  memo.memoSettings.filesDir = '/managed';
  memo.memoSettingsSnapshot = JSON.stringify(memo.memoSettings);
  choice = '';
  await memo.pickMemoFilesDir();
  assert.equal(memo.memoSettingsDirty, false);
  assert.deepEqual(directory.mock.calls.at(-1).arguments, ['选择附件托管目录', '/managed']);
  choice = '/new-managed';
  await memo.pickMemoFilesDir();
  assert.equal(memo.memoSettings.filesDir, choice);
  assert.equal(memo.memoSettingsDirty, true);
});

test('a late inline picker reply cannot write into a new document edit', async t => {
  let complete;
  setup(t, { PickFile: () => new Promise(resolve => { complete = resolve; }) });
  const docs = docsState();
  docs.docLinks = [{ path: '/first.md' }, { path: '/second.md' }];
  docs.startEditDocLink(0);
  const pending = docs.pickDocLinkFile(true);
  docs.cancelEditDocLink();
  docs.startEditDocLink(1);
  complete('/late.md');
  await pending;
  assert.equal(docs.editingDocLinkForm.path, '/second.md');
});

test('sample creation reads config and scans before selecting the new run pane', async t => {
  const calls = [];
  setup(t, {
    CreateSampleScript: async path => { calls.push(['sample', path]); return script.path; },
    ScanAll: async () => { calls.push('scan'); return [script]; },
  });
  const wb = workbench();
  wb.cfg.directories = [];
  wb.wbSubTab = 'dirs';
  wb.wbPane = 'config';
  wb.wbQuery = 'previous';
  wb.wbFilter = 'fav';
  wb.loadConfig = async options => {
    calls.push(['config', options]);
    wb.cfg.directories = [{ path: dir, isScriptDir: true }];
  };
  await wb.wbCreateSample('');
  assert.deepEqual(calls, [['sample', ''], ['config', { basic: true }], 'scan']);
  assert.deepEqual([wb.wbSubTab, wb.wbPane, wb.wbSelected, wb.wbQuery, wb.wbFilter],
    ['scripts', 'run', script.path, '', 'all']);
  await wb.wbCreateSample();
  assert.deepEqual(calls[3], ['sample', dir]);
});

test('zero-script diagnostics cache by directory and permissions refresh both views', async t => {
  let executable = false;
  const candidate = { path: script.path, dev: '1', ino: '9007199254740993', size: '10', modTimeUnixNano: '1734028570123456789' };
  const diagnose = t.mock.fn(async path => ({
    dir: path, exists: true, scriptCount: 1, totalFiles: 1,
    nonExecCandidates: executable ? [] : [candidate],
    nonExecFiles: executable ? [] : [script.path], subdirCount: 1, subdirSample: ['nested'],
  }));
  const change = t.mock.fn(async () => { executable = true; return 1; });
  setup(t, { DiagnoseScriptDir: diagnose, MakeScriptsExecutable: change, ScanAll: async () => executable ? [script] : [] });
  const wb = workbench();
  assert.deepEqual(wb.wbDiagnosisDirs, []);
  await wb.scanAll();
  assert.deepEqual(wb.wbDiagnosisDirs.map(d => d.path), [dir]);
  await wb.wbDiagnoseDir(dir);
  await wb.wbDiagnoseDir(dir);
  assert.equal(diagnose.mock.callCount(), 1);
  assert.deepEqual(wb.wbDirDiag[dir].subdirSample, ['nested']);
  let confirm = false;
  wb.askConfirm = t.mock.fn(async message => {
    assert.ok(message.includes(dir) && message.includes('hello-hatch.sh'));
    assert.match(message, /1 个脚本.*[\s\S]*chmod u\+x/);
    return confirm;
  });
  await wb.wbMakeDirScriptsExecutable(dir);
  assert.equal(change.mock.callCount(), 0);
  assert.equal(diagnose.mock.callCount(), 1);
  confirm = true;
  await Promise.all([wb.wbMakeDirScriptsExecutable(dir), wb.wbMakeDirScriptsExecutable(dir)]);
  assert.deepEqual(change.mock.calls.map(call => call.arguments), [[[candidate]]]);
  assert.equal(diagnose.mock.callCount(), 2);
  assert.deepEqual(wb.wbDirDiag[dir].nonExecFiles, []);
  assert.deepEqual(wb.allScripts, [script]);
  wb.wbSubTab = 'dirs';
  await wb.wbShowDirDiagnosis(dir);
  assert.deepEqual(wb.wbDiagnosisDirs.map(d => d.path), [dir]);
  assert.equal(diagnose.mock.callCount(), 3);
});

test('schedule preview drops stale successes and errors, including after clearing the draft', async t => {
  const inflight = new Map();
  setup(t, { PreviewSchedule: spec => new Promise((resolve, reject) => { inflight.set(spec, { resolve, reject }); }) });
  const wb = workbench();
  const late = wb.wbPreviewSchedule('@every 30m');
  const current = wb.wbPreviewSchedule('invalid');
  const invalid = { valid: false, error: '不支持的表达式' };
  inflight.get('invalid').resolve(invalid);
  await current;
  inflight.get('@every 30m').resolve({ valid: true, nextRun: 1234 });
  await late;
  assert.deepEqual(wb.wbSchedulePreview, invalid);
  const hourly = wb.wbPreviewSchedule('@hourly :00');
  const good = { valid: true, nextRun: 5678 };
  inflight.get('@hourly :00').resolve(good);
  await hourly;
  assert.deepEqual(wb.wbSchedulePreview, good);
  const daily = wb.wbPreviewSchedule('@daily 09:00');
  await wb.wbPreviewSchedule('');
  inflight.get('@daily 09:00').reject(Error('桥接超时'));
  await daily;
  assert.equal(wb.wbSchedulePreview, null);
  assert.equal(inflight.has(''), false);
});

test('missing VPN directory is neutral, uses validation before saving, and hides via module settings', async t => {
  let picked = '';
  let valid = false;
  let savedModules;
  const saves = t.mock.fn();
  const validate = t.mock.fn(async () => ({ errors: valid ? [] : ['没有有效配置'] }));
  setup(t, {
    PickVPNDirectory: async () => picked,
    ValidateVPNSettings: validate,
    SaveVPNSettings: saves,
    SaveModuleSettings: async modules => (savedModules = modules),
  });
  const vpn = Object.defineProperties(vpnState(), Object.getOwnPropertyDescriptors(settingsState()));
  Object.assign(vpn, {
    tab: 'vpn', moduleSettingsReady: true, palette: { open: false }, showSuccess() {}, showError: t.mock.fn(),
    moduleOn(tab) { return this.modules[tab === 'scripts' ? 'workbench' : tab]; },
    syncServicePolling() {}, refreshVPNAddresses() {}, loadVPNOverview: t.mock.fn(),
    openTab(tab) { this.tab = tab; },
  });
  Object.defineProperty(vpn, 'visibleTabs', { get: () => vpn.moduleItems.map(item => item.tab).filter(tab => vpn.moduleOn(tab)) });
  assert.equal(vpn.vpnDirMissing, false);
  vpn.vpnHealthReport = { overall: 'error', checks: [{ id: 'app-dir', status: 'error' }] };
  vpn.vpnStatus = { coreOnline: false, total: 100, download: 95 };
  assert.equal(vpn.vpnHealthPillText(), 'VPN 离线');
  assert.match(partial('shell'), /'vpn-hdr-pill-warn': vpnConnState\(\)\.on && !!vpnSubscriptionAlert\(\)/);
  vpn.vpnStatus.coreOnline = true;
  assert.equal(vpn.vpnDirMissing, false);
  vpn.vpnStatus.coreOnline = false;
  vpn.vpnSettings = vpn.vpnSettingsForm = { appDir: '/old', backupDir: '/backups', backupIsSet: true };
  await vpn.pickVPNDirectoryAndApply();
  assert.equal(validate.mock.callCount(), 0);
  picked = '/clash';
  await vpn.pickVPNDirectoryAndApply();
  assert.equal(saves.mock.callCount(), 0);
  assert.match(vpn.showError.mock.calls[0].arguments[0], /没有有效配置/);
  valid = true;
  await vpn.pickVPNDirectoryAndApply();
  assert.deepEqual(saves.mock.calls[0].arguments, ['/clash', '/backups']);
  assert.equal(vpn.loadVPNOverview.mock.callCount(), 1);
  await vpn.vpnRedetectDirectory();
  assert.equal(vpn.loadVPNOverview.mock.callCount(), 2);
  assert.match(partial('vpn'), /<details id="vpn-directory-settings"[^>]+:open="!vpnDirMissing"[\s\S]*高级目录设置与恢复自动检测[\s\S]*restoreVPNAutoDetection\(\)[\s\S]*<\/details>/);
  vpn.vpnSettings.backupIsSet = false;
  await vpn.pickVPNDirectoryAndApply();
  assert.deepEqual(saves.mock.calls[1].arguments, ['/clash', '']);
  valid = false;
  vpn.askConfirm = async () => false;
  await vpn.restoreVPNAutoDetection();
  assert.equal(saves.mock.callCount(), 2);
  vpn.askConfirm = async () => true;
  await vpn.restoreVPNAutoDetection();
  assert.deepEqual(saves.mock.calls[2].arguments, ['', '']);
  vpn.vpnSettings.backupIsSet = true;
  await vpn.restoreVPNAutoDetection();
  assert.deepEqual(saves.mock.calls[3].arguments, ['', '/backups']);
  await vpn.vpnHideUnconfigured();
  assert.equal(savedModules.vpn, false);
  assert.equal(vpn.tab, 'scripts');
});

test('advanced wake disclosure defaults closed and opens for diagnostics and residual sleep', async t => {
  const idle = { active: false, systemSleepDisabled: false, revision: 1 };
  setup(t, { DiagnoseHostWake: async () => ({ status: { ...idle, revision: 2 }, checks: [] }) });
  const host = hostState();
  const expression = partial('host-overview').match(/<details class="host-wake-advanced" :open="([^"]+)"/)?.[1];
  assert.ok(expression);
  const isOpen = () => Function('host', `with (host) return ${expression};`)(host);
  assert.equal(isOpen(), false);
  await host.hostDiagnoseWake();
  assert.equal(isOpen(), true);
  host.hostToggleWakeAdvanced({ open: false });
  assert.equal(isOpen(), false);
  host.hostApplyCaffeinate({ ...idle, revision: 3, residualSleepDisabled: true, systemSleepDisabled: true });
  assert.equal(isOpen(), true);
  const details = { open: false };
  host.hostToggleWakeAdvanced(details);
  assert.equal(details.open, true);
  host.hostApplyCaffeinate({ ...idle, revision: 4 });
  assert.equal(isOpen(), false);
});

test('VPN redetection reads fresh directory health and core status inside the cache window', async t => {
  let missing = true;
  const health = t.mock.fn(async () => ({ checks: [{ id: 'app-dir', status: missing ? 'error' : 'ok' }] }));
  const status = t.mock.fn(async () => ({ coreOnline: !missing }));
  setup(t, {
    GetVPNHealthReport: health, GetVPNStatus: status, GetVPNProfiles: async () => [],
    GetVPNAppDir: async () => '', GetVPNSettings: async () => null, ListVPNBackups: async () => [],
  });
  const vpn = Object.assign(vpnState(), { refreshVPNAddresses() {}, refreshVPNLocalNetwork() {}, showError: assert.fail });
  await vpn.loadVPNOverview();
  assert.equal(vpn.vpnDirMissing, true);
  missing = false;
  await vpn.vpnRedetectDirectory();
  assert.equal(vpn.vpnDirMissing, false);
  assert.equal(health.mock.callCount(), 2);
  assert.equal(status.mock.callCount(), 2);
});
