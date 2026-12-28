import assert from 'node:assert/strict';
import { execFileSync } from 'node:child_process';
import { readdirSync, readFileSync } from 'node:fs';
import test from 'node:test';
import { fileURLToPath } from 'node:url';

const modules = [
  ['scripts', 'workbench', '工作台', '鸡蛋', '从一行命令开始。'],
  ['ai', 'ai', 'AI', '恐龙蛋', '让未知破壳而出。'],
  ['vpn', 'vpn', 'VPN', '海龟蛋', '穿越山海，自在连接。'],
  ['host', 'host', '主机', '鸸鹋蛋', '听见机器的脉搏。'],
  ['memo', 'memo', '备忘录', '鹌鹑蛋', '小小记录，慢慢生长。'],
];

const read = path => readFileSync(new URL(path, import.meta.url), 'utf8');
const partial = key => read(`./partials/${key}.html`);
const eggTag = (html, size, key) => html.match(new RegExp(`<img [^>]*src="\\./module-eggs/${size}/${key}\\.svg"[^>]*>`))?.[0];
const decorative = tag => assert.match(tag ?? '', / alt="" aria-hidden="true"/);

test('all ten eggs are valid standalone SVGs with local, globally unique IDs', () => {
  const allIds = new Set();
  for (const [size, viewBox] of [['master', '0 0 220 220'], ['small', '0 0 24 24']]) {
    const dir = new URL(`./public/module-eggs/${size}/`, import.meta.url);
    assert.deepEqual(readdirSync(dir).sort(), modules.map(([, key]) => key + '.svg').sort());
    for (const [, key] of modules) {
      const file = new URL(key + '.svg', dir);
      execFileSync('xmllint', ['--nonet', '--noout', fileURLToPath(file)]);
      const svg = readFileSync(file, 'utf8');
      assert.ok(svg.startsWith(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="${viewBox}">`), file.pathname);
      assert.doesNotMatch(svg, /<(?:script|foreignObject|image)\b|\son\w+=/i);
      const prefix = `egg-${key === 'workbench' ? 'wb' : key}-${size === 'small' ? 'small-' : ''}`;
      const ids = Array.from(svg.matchAll(/\sid="([^"]+)"/g), match => match[1]);
      assert.ok(ids.length, file.pathname);
      for (const id of ids) {
        assert.ok(id.startsWith(prefix), id);
        assert.ok(!allIds.has(id), `duplicate ID ${id}`);
        allIds.add(id);
      }
      for (const [, target] of svg.matchAll(/(?:url\(#|href="#)([\w-]+)/g)) {
        assert.ok(ids.includes(target), `missing SVG reference ${target}`);
      }
    }
  }
});

test('header tabs keep their labels, active states, visibility and navigation contracts', () => {
  const shell = partial('shell');
  const nav = shell.match(/<nav class="tab-nav"[\s\S]*?<\/nav>/)[0];
  assert.equal(Array.from(nav.matchAll(/class="nav-egg-icon"/g)).length, 5);
  for (const [tab, key, label] of modules) {
    const button = Array.from(nav.matchAll(/<button\b[\s\S]*?<\/button>/g))
      .find(([html]) => html.includes(`@click="openTab('${tab}')"`))?.[0];
    assert.ok(button, tab);
    assert.match(button, /type="button" class="tab"/);
    assert.ok(button.includes(`x-show="moduleOn('${tab}')"`));
    assert.ok(button.includes(`:aria-current="tab === '${tab}' ? 'page' : null"`));
    assert.match(button, new RegExp(`tab==='${tab}'\\s*\\? 'active' : ''`));
    decorative(eggTag(button, 'small', key));
    assert.match(button, new RegExp(`>\\s*${label}\\s*</button>`));
  }
  for (const part of ['logo.png', 'headerRefresh()', 'toggleQuickAI()', 'vpnHealthPillText()',
    'vpn-hdr-dots', 'openPalette()', 'openTab(\'settings\')']) assert.ok(shell.includes(part), part);
});

test('module heroes use the correct artwork and keep the stat and control order', () => {
  const hero = {};
  for (const [tab, key] of modules) {
    const html = partial(key);
    assert.match(html, new RegExp(`<main x-show="tab==='${tab}'"[^>]*data-module="${key}"`));
    hero[key] = html.match(/<section class="page-hero\b[\s\S]*?<\/section>/)[0];
    const master = eggTag(hero[key], 'master', key);
    decorative(master);
    assert.match(master, / class="module-hero-egg(?: module-hero-egg--ai)?"/);
    assert.ok(hero[key].includes(`'module-hero-enter': moduleHeroEntering === '${key}'`));
    assert.ok(hero[key].includes('hero-title-with-egg'));
  }
  for (const key of ['ai', 'vpn', 'host']) {
    const html = partial(key);
    decorative(eggTag(html, 'small', key));
    assert.match(eggTag(html, 'small', key), /class="module-compact-egg"/);
    assert.ok(html.includes('hero-compact-title-with-egg'));
  }
  for (const [key, labels] of [
    ['workbench', ['脚本', '运行中', '环境变量']],
    ['memo', ['今天待办', '已过期', '待复习', '单词']],
  ]) {
    assert.deepEqual(Array.from(hero[key].matchAll(/class="hero-stat-label">([^<]+)/g), m => m[1]), labels);
  }
  assert.deepEqual(Array.from(hero.ai.matchAll(/class="hero-stat-card ai-hero-link" @click="aiGo\('([^']+)'\)"/g), m => m[1]),
    ['connect', 'connect', 'skills', 'mcp', 'hooks']);
  assert.match(hero.vpn, /vpn-hero-refresh-btn[\s\S]*vpn-hero-left[\s\S]*class="vpn-dash"/);
  assert.match(hero.host, /host-hero-header[\s\S]*host-sampling-controls[\s\S]*host-wake-quick[\s\S]*host-stat-grid/);
  assert.equal(Array.from(hero.host.matchAll(/class="host-card[ "]/g)).length, 4);
  for (const [key, effect] of [['workbench', 'launch'], ['host', 'sample'], ['memo', 'complete']]) {
    assert.ok(hero[key].includes(`'egg-fx-${effect}': moduleEggFx.${key}`));
  }
  assert.equal(Array.from(partial('ai').matchAll(/'egg-fx-generating': promptGenerating && moduleEggFxAI/g)).length, 2);
});

test('empty illustrations use the real empty conditions and leave Memo review available', () => {
  const wb = partial('workbench').match(/<div class="empty-state wb-empty"[^>]+>\s*<img[^>]+>/)[0];
  assert.ok(wb.includes('wbInitialScanFinished && !loading && !wbInitialScanning && scriptDirs.length===0'));
  decorative(eggTag(wb, 'master', 'workbench'));
  const memo = partial('memo');
  const today = memo.match(/<div class="memo-empty" x-show="!memoSearch\.trim\(\) && !memoGroups\.length">\s*<template x-if="memoSubTab==='today' && memoTodosReady">[\s\S]*?<\/template>/)[0];
  decorative(eggTag(today, 'master', 'memo'));
  assert.match(memo, /@click="memoGo\('review'\)"[\s\S]*?x-text="reviewDueEntries.length"/);
});

test('About renders one enabled button or one noninteractive card for each module', () => {
  const html = partial('settings');
  assert.match(html, /关于 Hatch[\s\S]*?logo\.png" alt="" width="44" height="44"[\s\S]*?Will Yin 的签名[\s\S]*?模块蛋壳图鉴/);
  const gallery = html.slice(html.indexOf('<div class="about-egg-gallery"'));
  const list = gallery.match(/x-for="egg in (\[[^"]+\])" :key="egg\.tab"/)[1];
  const entries = Function(`return (${list})`)();
  assert.deepEqual(entries.map(({ tab, key, label, species, tagline }) => [tab, key, label, species, tagline]), modules);
  const enabled = gallery.match(/<template x-if="moduleOn\(egg\.tab\)">([\s\S]*?)<\/template>/)[1];
  const hidden = gallery.match(/<template x-if="!moduleOn\(egg\.tab\)">([\s\S]*?)<\/template>/)[1];
  assert.match(enabled, /^\s*<button type="button" class="about-egg-card is-clickable" @click="openTab\(egg\.tab\)">/);
  assert.match(hidden, /^\s*<div class="about-egg-card is-hidden-module" aria-disabled="true">/);
  assert.match(hidden, /已隐藏/);
  assert.doesNotMatch(hidden, /<button\b|<a\b|tabindex|@click|openTab\(/);
  for (const card of [enabled, hidden]) {
    const img = card.match(/<img class="about-egg-img"[^>]*>/)[0];
    decorative(img);
    assert.ok(img.includes(`:src="'./module-eggs/master/' + egg.key + '.svg'"`));
  }
});

test('module styles keep responsive sizes, the two-cycle AI glow and reduced-motion coverage', () => {
  const css = read('./src/styles/module-themes.css');
  assert.match(read('./src/style.css'), /@import '\.\/styles\/module-themes\.css';\s*$/);
  assert.match(css, /\.nav-egg-icon \{[^}]*width: 16px;[^}]*height: 16px;/);
  assert.match(css, /\.empty-egg-illustration \{[^}]*width: 88px;[^}]*height: 88px;/);
  for (const width of [1100, 1080, 960, 920, 600, 380]) {
    assert.ok(css.includes(`@media (max-width: ${width}px)`));
  }
  const media = width => css.split(`@media (max-width: ${width}px) {`)[1].split('\n}')[0];
  assert.match(media(1080), /button\.tab\[type="button"\]\s*\{[^}]*padding-inline:\s*12px;/);
  assert.match(media(1080), /\.quick-ai-label\s*\{[^}]*max-width:\s*120px;/);
  assert.match(media(960), /\.nav-egg-icon\s*\{[^}]*display:\s*none;/);
  const base = css.split('@media')[0];
  const label = base.match(/\.quick-ai-label\s*\{([^}]*)\}/)?.[1] ?? '';
  assert.match(label, /max-width:\s*168px;/);
  assert.match(label, /overflow:\s*hidden;/);
  assert.match(label, /text-overflow:\s*ellipsis;/);
  assert.match(label, /white-space:\s*nowrap;/);
  assert.match(base, /\.app-header \.header-right\s*\{[^}]*flex-shrink:\s*1;/);
  assert.match(base, /\.header-right > button\s*\{[^}]*flex-shrink:\s*0;/);
  assert.match(base, /\.quick-ai-wrap\s*\{[^}]*min-width:\s*0;/);
  assert.match(base, /\.quick-ai-wrap > \.btn-refresh\s*\{[^}]*max-width:\s*100%;/);
  assert.match(css, /\.egg-fx-generating::before \{\s*animation: module-egg-glow 2s ease-in-out 2;/);
  const reduced = css.slice(css.indexOf('@media (prefers-reduced-motion: reduce)'));
  for (const name of ['module-hero-enter', 'egg-fx-launch', 'egg-fx-generating', 'egg-fx-sample', 'egg-fx-complete']) {
    assert.ok(reduced.includes('.' + name));
  }
  assert.match(reduced, /animation: none !important;/);
});

const mainURL = new URL('./src/main.js', import.meta.url);
const main = readFileSync(mainURL, 'utf8')
  .replace(/^import .*\.css';\n/gm, '')
  .replace("import Alpine from 'alpinejs';", '')
  .replace('Alpine.start();', '')
  .replace('window.hatchApp = function () {', 'export default function hatchApp() {')
  .replace(/from '(\.\/[^']+)'/g, (_, path) => `from '${new URL(path, mainURL)}'`);
const { default: hatchApp } = await import(`data:text/javascript,${encodeURIComponent(main)}`);

function setup(t, api = {}) {
  const app = hatchApp();
  const browser = { reduced: false };
  const listeners = new Map();
  globalThis.window = Object.assign(new EventTarget(), {
    location: { search: '' },
    scrollTo() {},
    matchMedia: query => ({ matches: query === '(prefers-reduced-motion: reduce)' && browser.reduced }),
    go: { app: { App: { GetStartupStatus: () => null, ...api } } },
    runtime: {
      EventsOff(...names) { for (const name of names) listeners.delete(name); },
      EventsOnMultiple(name, handler) { listeners.set(name, handler); },
    },
  });
  globalThis.document = Object.assign(new EventTarget(), { hidden: false });
  const watchers = new Map();
  app.$watch = (key, callback) => watchers.set(key, callback);
  app.$nextTick = handler => handler();
  app.showError = t.mock.fn();
  for (const method of ['loadModules', 'loadPreferences', 'loadConfig', 'loadConfigExtras',
    'loadAntigravityUsage', 'loadVPNStatus', 'loadAIHeroStats', 'loadAIProviders', 'loadDocLinks',
    'startWorkbench', 'wbGo', 'loadOverview', 'loadPromptTemplates', 'vpnGo', 'memoGo', 'openHost', 'settingsGo',
    'hostLoadCaffeinate', 'hostLoadHardware', 'hostLoadAlerts', 'hostLoadProcesses']) {
    app[method] = () => {};
  }
  t.after(() => {
    app.destroy();
    app.hostStopSampling();
    delete globalThis.window;
    delete globalThis.document;
  });
  t.mock.timers.enable({ apis: ['setTimeout'] });
  return { app, browser, watchers, emit: (name, payload) => listeners.get(name)(payload) };
}

function deferred() {
  let resolve;
  let reject;
  const promise = new Promise((done, fail) => { resolve = done; reject = fail; });
  return { promise, resolve, reject };
}

test('hero fades use the route mapping and rapid switches replace the previous expiry', async t => {
  const { app } = setup(t);
  await app.openTab('ai');
  assert.equal(app.moduleHeroEntering, 'ai');
  t.mock.timers.tick(100);
  await app.openTab('vpn');
  await app.openTab('host');
  t.mock.timers.tick(60);
  assert.equal(app.moduleHeroEntering, 'host');
  t.mock.timers.tick(100);
  assert.equal(app.moduleHeroEntering, '');
  await app.openTab('memo');
  assert.equal(app.moduleHeroEntering, 'memo');
  await app.openTab('scripts');
  assert.equal(app.moduleHeroEntering, 'workbench');
});

test('reduced motion, hiding, leaving and root destruction suppress or clear feedback', async t => {
  const { app, browser } = setup(t);
  await app.init();
  browser.reduced = true;
  await app.openTab('host');
  app.triggerModuleEggFx('host', 240);
  assert.equal(app.moduleHeroEntering, '');
  assert.equal(app.moduleEggFx.host, false);

  browser.reduced = false;
  await app.openTab('memo');
  app.triggerModuleEggFx('memo', 240);
  assert.equal(app.moduleEggFx.memo, true);
  document.hidden = true;
  document.dispatchEvent(new Event('visibilitychange'));
  assert.equal(app.moduleHeroEntering, '');
  assert.deepEqual(app.moduleEggFx, { workbench: false, host: false, memo: false });
  app.triggerModuleEggFx('memo', 240);
  await app.openTab('scripts');
  assert.equal(app.moduleEggFx.memo, false);
  assert.equal(app.moduleHeroEntering, '');

  document.hidden = false;
  document.dispatchEvent(new Event('visibilitychange'));
  app.triggerModuleEggFx('workbench', 280);
  await app.openTab('host');
  assert.equal(app.moduleEggFx.workbench, false);
  app.triggerModuleEggFx('host', 240);
  app.destroy();
  assert.equal(app.moduleHeroEntering, '');
  assert.deepEqual(app.moduleEggFx, { workbench: false, host: false, memo: false });
  t.mock.timers.tick(300);
  app.triggerModuleEggFx('host', 240);
  assert.equal(app.moduleEggFx.host, false);
});

test('Workbench waits for a matching manual zero exit and consumes it only once', async t => {
  const launch = deferred();
  const run = t.mock.fn((id, path) => path === '/bad.sh' ? Promise.reject(Error('launch failed')) : launch.promise);
  const { app, emit } = setup(t, { RunScript: run });
  await app.init();
  const script = { path: '/ok.sh', type: 'oneshot' };
  app.allScripts = [script];
  emit('executor:status', { id: script.path, status: 'running' });
  assert.equal(app.moduleEggFx.workbench, false);
  emit('executor:status', { id: script.path, status: 'exited' });
  await app.wbRun({ path: '/bad.sh' }, []);
  assert.equal(app.moduleEggFx.workbench, false);
  assert.equal(app.showError.mock.callCount(), 1);
  emit('executor:done', { id: run.mock.calls[0].arguments[0], exitCode: 0 });
  assert.equal(app.moduleEggFx.workbench, false);
  const pending = app.wbRun(script, []);
  assert.equal(app.moduleEggFx.workbench, false);
  launch.resolve();
  await pending;
  assert.equal(app.moduleEggFx.workbench, false);
  const [id, path] = run.mock.calls[1].arguments;
  assert.equal(path, script.path);
  emit('executor:status', { id, status: 'running' });
  assert.deepEqual(app.runningSet, { [path]: true });
  assert.equal(app.moduleEggFx.workbench, false);
  emit('executor:log', { id, line: 'output', stream: 'stdout' });
  app.flushScriptLogs();
  assert.equal(app.scriptLogs[path][0].line, 'output');
  const feedback = t.mock.method(app, 'triggerModuleEggFx');
  emit('executor:done', { id, exitCode: 0 });
  assert.equal(app.scriptExitCodes[path], 0);
  assert.deepEqual(app.runningSet, {});
  assert.equal(app.moduleEggFx.workbench, true);
  t.mock.timers.tick(279);
  assert.equal(app.moduleEggFx.workbench, true);
  emit('executor:done', { id, exitCode: 0 });
  assert.equal(feedback.mock.callCount(), 1);
  t.mock.timers.tick(1);
  assert.equal(app.moduleEggFx.workbench, false);
});

test('pre-script, startup and target failures after RunScript resolves never glow', async t => {
  const run = t.mock.fn(async () => {});
  const { app, emit } = setup(t, { RunScript: run });
  await app.init();
  const script = { path: '/test:job.sh', type: 'oneshot' };
  app.allScripts = [script];
  for (const exitCode of [99, -1, 1]) {
    await app.wbRun(script, []);
    const [id] = run.mock.calls.at(-1).arguments;
    emit('executor:status', { id, status: 'running' });
    assert.equal(app.moduleEggFx.workbench, false);
    emit('executor:done', { id, exitCode });
    emit('executor:status', { id, status: 'error' });
    assert.equal(app.scriptExitCodes[script.path], exitCode);
    assert.equal(app.moduleEggFx.workbench, false);
    emit('executor:done', { id, exitCode: 0 });
    assert.equal(app.moduleEggFx.workbench, false);
  }
  assert.equal(run.mock.callCount(), 3);
});

test('a scheduled success cannot consume a pending manual run of the same script', async t => {
  const run = t.mock.fn(async () => {});
  const { app, emit } = setup(t, { RunScript: run });
  await app.init();
  const path = '/shared.sh';
  emit('executor:done', { id: path, exitCode: 0 });
  assert.equal(app.moduleEggFx.workbench, false);
  await app.wbRun({ path }, []);
  const [id] = run.mock.calls[0].arguments;
  emit('executor:done', { id: path, exitCode: 0 });
  assert.equal(app.moduleEggFx.workbench, false);
  emit('executor:done', { id, exitCode: 0 });
  assert.equal(app.moduleEggFx.workbench, true);
});

test('a fast completion before the launch reply refreshes history and glows only once', async t => {
  const launch = deferred();
  const run = t.mock.fn(() => launch.promise);
  const { app, emit } = setup(t, { RunScript: run });
  await app.init();
  const script = { path: '/fast.sh', type: 'oneshot' };
  app.historyTarget = script;
  app.wbPane = 'history';
  app.openHistory = t.mock.fn();
  app.loadRecentRuns = t.mock.fn();
  const pending = app.wbRun(script, []);
  const [id] = run.mock.calls[0].arguments;
  emit('executor:done', { id, exitCode: 0 });
  assert.equal(app.moduleEggFx.workbench, true);
  assert.deepEqual(app.openHistory.mock.calls[0].arguments, [script, { refresh: true }]);
  assert.deepEqual(app.loadRecentRuns.mock.calls[0].arguments, [{ afterWrite: true }]);
  t.mock.timers.tick(280);
  launch.resolve();
  await pending;
  assert.equal(app.moduleEggFx.workbench, false);
});

test('a late manual completion after leaving and reentering the module does not replay feedback', async t => {
  const launch = deferred();
  const run = t.mock.fn(() => launch.promise);
  const { app, emit } = setup(t, { RunScript: run });
  await app.init();
  const pending = app.wbRun({ path: '/slow.sh' }, []);
  await app.openTab('memo');
  await app.openTab('scripts');
  launch.resolve();
  await pending;
  assert.equal(app.moduleEggFx.workbench, false);
  emit('executor:done', { id: run.mock.calls[0].arguments[0], exitCode: 0 });
  assert.equal(app.scriptExitCodes['/slow.sh'], 0);
  assert.equal(app.moduleEggFx.workbench, false);
  await app.wbRun({ path: '/slow.sh' }, []);
  document.hidden = true;
  document.dispatchEvent(new Event('visibilitychange'));
  document.hidden = false;
  document.dispatchEvent(new Event('visibilitychange'));
  emit('executor:done', { id: run.mock.calls[1].arguments[0], exitCode: 0 });
  assert.equal(app.moduleEggFx.workbench, false);
});

test('Host feedback waits for an error-free manual sample and ignores polling and busy refreshes', async t => {
  const automatic = deferred();
  const snapshot = { timestamp: 1234, errors: [] };
  let sample = () => automatic.promise;
  const { app } = setup(t, { GetHostSnapshot: () => sample() });
  app.tab = 'host';
  const pending = app.refreshHost();
  await app.refreshHostPage(); // An automatic sample is already running.
  assert.equal(app.moduleEggFx.host, false);
  automatic.resolve(snapshot);
  await pending;
  assert.equal(app.moduleEggFx.host, false);
  app.hostPaused = true;
  sample = () => { throw Error('read failed'); };
  await app.refreshHostPage();
  assert.match(app.hostError, /read failed/);
  assert.equal(app.moduleEggFx.host, false);
  sample = () => ({ ...snapshot, errors: ['partial snapshot'] });
  await app.refreshHostPage();
  assert.equal(app.moduleEggFx.host, false);
  const manual = deferred();
  sample = () => manual.promise;
  const refresh = app.refreshHostPage();
  assert.equal(app.moduleEggFx.host, false);
  manual.resolve(snapshot);
  await refresh;
  assert.equal(app.moduleEggFx.host, true);
  t.mock.timers.tick(240);
  assert.equal(app.moduleEggFx.host, false);
});

test('Memo feedback needs a saved completion that clears Today, including overdue and undated todos', async t => {
  const overdue = { id: 'overdue', date: '2000-01-01', status: 'open' };
  const undated = { id: 'undated', date: '', status: 'open' };
  const future = { id: 'future', date: '2099-01-01', status: 'open' };
  const saved = deferred();
  const { app } = setup(t, {
    MarkMemoDone: (id, done) => {
      if (id === future.id) throw Error('save failed');
      if (id === undated.id && done) return saved.promise;
      return { ...overdue, status: done ? 'done' : 'open' };
    },
  });
  app.tab = 'memo';
  app.memos = [overdue, undated, future];
  assert.equal(app.memoTodayCount, 2);
  await app.toggleMemoDone(future);
  assert.equal(app.showError.mock.callCount(), 1);
  await app.toggleMemoDone(overdue);
  assert.equal(app.memoTodayCount, 1);
  assert.equal(app.moduleEggFx.memo, false);
  const complete = app.toggleMemoDone(undated);
  const repeat = app.toggleMemoDone(undated);
  assert.equal(app.moduleEggFx.memo, false);
  const feedback = t.mock.method(app, 'triggerModuleEggFx');
  saved.resolve({ ...undated, status: 'done' });
  await Promise.all([complete, repeat]);
  assert.equal(app.memoTodayCount, 0);
  assert.equal(feedback.mock.callCount(), 1);
  assert.equal(app.moduleEggFx.memo, true);
  t.mock.timers.tick(240);
  assert.equal(app.moduleEggFx.memo, false);
});

test('AI overview and compact heroes share a single 4000ms window per generation', async t => {
  let response = deferred();
  const { app, watchers } = setup(t, { GeneratePrompt: () => response.promise });
  await app.init();
  await app.openTab('ai', 'prompts');
  app.promptDescription = 'long request';
  const observe = () => watchers.get('promptGenerating')(app.promptGenerating);
  const first = app.generatePrompt();
  observe();
  t.mock.timers.tick(2000);
  await app.aiGo('overview');
  assert.equal(app.aiSubTab, 'overview');
  t.mock.timers.tick(1999);
  assert.equal(app.moduleEggFxAI, true);
  t.mock.timers.tick(1);
  assert.equal(app.promptGenerating, true);
  assert.equal(app.moduleEggFxAI, false);
  await app.aiGo('prompts');
  assert.equal(app.aiSubTab, 'prompts');
  assert.equal(app.moduleEggFxAI, false);
  await app.aiGo('overview');
  assert.equal(app.moduleEggFxAI, false);
  response.resolve('first');
  await first;
  observe();

  response = deferred();
  const second = app.generatePrompt();
  observe();
  assert.equal(app.moduleEggFxAI, true);
  await app.openTab('scripts');
  await app.openTab('ai');
  assert.equal(app.moduleEggFxAI, false);
  response.resolve('second');
  await second;
  observe();
});

test('AI glow follows generation and stops on finish, failure or a visibility interruption', async t => {
  let response = deferred();
  const { app, watchers, browser } = setup(t, { GeneratePrompt: () => response.promise });
  await app.init();
  await app.openTab('ai');
  app.promptDescription = 'draft';
  // Deliver Alpine's observed changes at the same boundaries as the request.
  const observe = () => watchers.get('promptGenerating')(app.promptGenerating);
  const first = app.generatePrompt();
  observe();
  assert.equal(app.moduleEggFxAI, true);
  t.mock.timers.tick(3000);
  response.resolve('generated');
  await first;
  observe();
  assert.equal(app.moduleEggFxAI, false);
  response = deferred();
  const second = app.generatePrompt();
  observe();
  t.mock.timers.tick(1000);
  assert.equal(app.moduleEggFxAI, true);
  document.hidden = true;
  document.dispatchEvent(new Event('visibilitychange'));
  document.hidden = false;
  document.dispatchEvent(new Event('visibilitychange'));
  assert.equal(app.promptGenerating, true);
  assert.equal(app.moduleEggFxAI, false);
  response.reject(Error('generation failed'));
  await second;
  observe();
  assert.equal(app.moduleEggFxAI, false);

  browser.reduced = true;
  response = deferred();
  const third = app.generatePrompt();
  observe();
  assert.equal(app.moduleEggFxAI, false);
  response.resolve('generated');
  await third;
  observe();
});
