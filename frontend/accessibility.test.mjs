import assert from 'node:assert/strict';
import { readFile, readdir } from 'node:fs/promises';
import test from 'node:test';
import { manageModalFocus } from './src/lib/modal-focus.js';

const read = path => readFile(new URL(path, import.meta.url), 'utf8');

function modalFixture(t) {
  const modals = [];
  const classes = new Set();
  let observer;
  const document = Object.assign(new EventTarget(), {
    body: {},
    querySelectorAll: () => modals,
    documentElement: {
      classList: {
        toggle: (name, on) => on ? classes.add(name) : classes.delete(name),
        remove: name => classes.delete(name),
      },
    },
    defaultView: {
      getComputedStyle: element => ({ visibility: element.visibility ?? 'visible' }),
      MutationObserver: class {
        constructor(callback) { observer = this; this.callback = callback; }
        observe() { this.connected = true; }
        disconnect() { this.connected = false; }
      },
    },
  });
  function element(overrides = {}) {
    return {
      tabIndex: 0,
      isConnected: true,
      getClientRects() { return this.hidden ? [] : [{}]; },
      matches(selector) { return this.disabled && selector.includes(':disabled'); },
      closest() { return null; },
      focus() {
        assert.ok(this.isConnected && !this.disabled, 'focus target must remain connected and enabled');
        document.activeElement = this;
      },
      ...overrides,
    };
  }
  const trigger = element();
  trigger.focus();
  const focus = manageModalFocus(document);
  t.after(() => focus.destroy());
  const render = () => { if (observer.connected) observer.callback(); };
  function open(name, controls, initial = []) {
    const panel = element({
      tabIndex: -1,
      contains: target => target === panel || controls.includes(target),
      querySelectorAll: selector => selector.startsWith('[data-modal-focus]') ? initial : controls,
    });
    const modal = element({ dataset: { escapeModal: name }, querySelector: () => panel });
    modals.push(modal);
    render();
    return {
      panel, modal,
      close() {
        modals.splice(modals.indexOf(modal), 1);
        render();
      },
    };
  }
  function tab(shiftKey = false) {
    const event = { shiftKey, preventDefault: t.mock.fn(), stopImmediatePropagation: t.mock.fn() };
    focus.trapTab(event);
    assert.equal(event.preventDefault.mock.callCount(), 1);
    assert.equal(event.stopImmediatePropagation.mock.callCount(), 1);
  }
  function focusFromOutside() {
    trigger.focus();
    const event = new Event('focusin');
    Object.defineProperty(event, 'target', { value: trigger });
    document.dispatchEvent(event);
  }
  return { document, observer, trigger, element, open, tab, render, focus, classes, focusFromOutside };
}

test('modals focus the initial target, cycle visible controls and restore the opener', t => {
  const f = modalFixture(t);
  const first = f.element();
  const initial = f.element();
  const last = f.element();
  const dialog = f.open('closeNewScriptDialog', [
    first, f.element({ hidden: true }), initial, f.element({ disabled: true }),
    f.element({ tabIndex: -1 }), f.element({ visibility: 'hidden' }), last,
  ], [initial]);
  assert.equal(f.document.activeElement, initial);
  assert.ok(f.classes.has('modal-scroll-locked'));
  f.tab();
  assert.equal(f.document.activeElement, last);
  f.tab();
  assert.equal(f.document.activeElement, first);
  f.tab(true);
  assert.equal(f.document.activeElement, last);
  f.focusFromOutside();
  assert.equal(f.document.activeElement, initial);
  dialog.close();
  assert.equal(f.document.activeElement, f.trigger);
  assert.equal(f.classes.size, 0);
});

test('a nested confirmation takes priority over other overlays and restores focus without unlocking', t => {
  const f = modalFixture(t);
  const submit = f.element();
  const business = f.open('closeMCPAdd', [f.element(), submit]);
  submit.focus();
  const cancel = f.element();
  const accept = f.element();
  const confirm = f.open('cancelConfirm', [cancel, accept], [cancel]);
  const hidden = f.open('closeHookTemplateGallery', [f.element()]);
  hidden.modal.hidden = true;
  f.render();
  assert.equal(f.focus.topModal(), confirm.modal);
  assert.equal(f.document.activeElement, cancel);
  f.tab(true);
  assert.equal(f.document.activeElement, accept);
  f.tab();
  assert.equal(f.document.activeElement, cancel);
  confirm.close();
  assert.equal(f.focus.topModal(), business.modal);
  assert.equal(f.document.activeElement, submit);
  assert.ok(f.classes.has('modal-scroll-locked'));
  business.close();
  assert.equal(f.document.activeElement, f.trigger);
  assert.equal(f.classes.size, 0);
});

test('empty dialogs use the panel and detached or disabled triggers are ignored', t => {
  const f = modalFixture(t);
  const empty = f.open('closeVPNEnhanceAI', []);
  f.tab();
  assert.equal(f.document.activeElement, empty.panel);
  f.trigger.isConnected = false;
  empty.close();
  assert.equal(f.classes.size, 0);

  const disabled = f.element();
  disabled.focus();
  const dialog = f.open('skipOnboarding', [f.element()]);
  disabled.disabled = true;
  dialog.close();
  assert.equal(f.classes.size, 0);
});

test('destroy disconnects the observer, removes the focus listener and unlocks the page', t => {
  const f = modalFixture(t);
  f.open('closePalette', [f.element()]);
  f.focus.destroy();
  assert.equal(f.observer.connected, false);
  assert.equal(f.classes.size, 0);
  f.focusFromOutside();
  f.render();
  assert.equal(f.document.activeElement, f.trigger);
  assert.equal(f.classes.size, 0);
});

test('toast keeps the remaining time paused until both keyboard focus and hover leave', async t => {
  t.mock.timers.enable({ apis: ['setTimeout'] });
  let now = 0;
  t.mock.method(performance, 'now', () => now);
  const main = new URL('./src/main.js', import.meta.url);
  const source = (await read('src/main.js'))
    .replace(/^import .*\.css';\n/gm, '')
    .replace("import Alpine from 'alpinejs';", '')
    .replace('Alpine.start();', '')
    .replace('window.hatchApp = function () {', 'export default function hatchApp() {')
    .replace(/from '(\.\/[^']+)'/g, (_, path) => `from '${new URL(path, main)}'`);
  const { default: createRoot } = await import(`data:text/javascript,${encodeURIComponent(source)}`);
  const app = createRoot();
  app.showSuccess('notice');
  const [toast] = app.toasts;
  now += 400;
  t.mock.timers.tick(400);
  app.setToastInteraction(toast, 'focused', true);
  app.setToastInteraction(toast, 'hovered', true);
  app.setToastInteraction(toast, 'focused', false);
  assert.equal(toast.timer, null);
  app.setToastInteraction(toast, 'focused', true);
  app.setToastInteraction(toast, 'hovered', false);
  assert.equal(toast.timer, null);
  assert.equal(toast.remaining, 2600);
  now += 4000;
  t.mock.timers.tick(4000);
  assert.equal(app.toasts.length, 1);
  app.setToastInteraction(toast, 'focused', false);
  t.mock.timers.tick(2599);
  assert.equal(app.toasts.length, 1);
  t.mock.timers.tick(1);
  assert.equal(app.toasts.length, 0);
  const shell = await read('partials/shell.html');
  assert.match(shell, /@focusin="setToastInteraction\(toast, 'focused', true\)"/);
  assert.match(shell, /@focusout="if \(!\$el\.contains\(\$event\.relatedTarget\)\) setToastInteraction\(toast, 'focused', false\)"/);
});

test('every Escape modal exposes a named, programmatically focusable dialog', async () => {
  const partials = await readdir(new URL('./partials/', import.meta.url));
  const markup = (await Promise.all(partials.map(name => read('partials/' + name)))).join('\n');
  const backdrops = [...markup.matchAll(/data-escape-modal="([^"]+)"[^>]*>\s*(<div[^>]+>)/g)];
  assert.deepEqual(backdrops.map(([, action]) => action).sort(), [
    'cancelConfirm', 'closeHookTemplateGallery', 'closeMCPAdd', 'closeNewScriptDialog',
    'closePalette', 'closeVPNEnhanceAI', 'skipOnboarding',
  ]);
  for (const [, action, panel] of backdrops) {
    assert.match(panel, /role="(?:alert)?dialog"/, action);
    assert.match(panel, /aria-label(?:ledby)?="[^"]+"[^>]*tabindex="-1"/, action);
  }
});

test('AI overview log and detail controls are independent native buttons, and quick traces expose expanded state', async () => {
  const overview = await read('partials/ai-overview.html');
  const card = overview.split('<!-- 最近报错 -->')[1].split('</section>')[0];
  assert.match(card, /^\s*<div class="ai-dash-card ai-dash-card-wide">/);
  assert.doesNotMatch(card, /role="button"|tabindex=|@keydown|@click\./);
  assert.deepEqual([...card.matchAll(/<button type="button" class="[^"]+" @click="([^"]+)"/g)]
    .map(([, handler]) => handler), ['openAITraceLog()', 'openRecentTraceError(t)']);
  const shell = await read('partials/shell.html');
  assert.match(shell, /<button type="button" class="quick-ai-trace-row" :aria-expanded="quickAITraceID === t.id"\s+@click="toggleAITrace\(t.id, true\)">/);
  assert.match(shell, /<\/button>\s+<template x-if="quickAIOpen && quickAITraceID === t.id">/);
});

test('assistant columns, long provider labels and narrow search have shrinkable layouts', async () => {
  const [status, providers, connect, search] = await Promise.all([
    read('src/styles/ai-status.css'), read('src/styles/ai-providers.css'),
    read('partials/ai-connect.html'), read('src/styles/search.css'),
  ]);
  assert.match(status, /\.ai-usage-row\s*\{[^}]*grid-template-columns: minmax\(0, 1fr\);[^}]*align-items: start;/);
  for (const [width, columns] of [[900, 2], [1240, 3]]) {
    assert.ok(status.includes(`@media (min-width: ${width}px) {\n  .ai-usage-row { grid-template-columns: repeat(${columns}, minmax(0, 1fr)); }`));
  }
  assert.match(providers, /\.provider-name,\s+\.provider-model \{[^}]*min-width: 0;[^}]*text-overflow: ellipsis;/);
  assert.match(providers, /\.provider-actions \{[^}]*flex-wrap: wrap;/);
  assert.match(connect, /class="provider-name" :title="p.name"/);
  assert.match(connect, /class="provider-model[^"]*" :title="p.model"/);
  assert.match(search, /\.search-bar-overlay \{[^}]*right: 16px;[^}]*width: min\(340px, calc\(100% - 32px\)\)/);
  assert.match(search, /\.search-bar-row \{[^}]*flex-wrap: wrap;/);
});

test('VPN progress is determinate at zero, and both popovers and skeletons honor reduced motion', async () => {
  const [vpn, leaderboards, layout, shell, search] = await Promise.all([
    read('partials/vpn.html'), read('src/styles/leaderboards.css'), read('src/styles/layout.css'),
    read('partials/shell.html'), read('partials/search.html'),
  ]);
  const progress = vpn.match(/<progress class="vpn-usage-bar"[^>]+>/g);
  assert.equal(progress.length, 2);
  for (const tag of progress) assert.match(tag, / value="0" aria-label="[^"]+"/);
  assert.match(leaderboards, /@media \(prefers-reduced-motion: reduce\)\s*\{\s*\.lb-skeleton span \{ animation: none;/);
  assert.match(layout, /@media \(prefers-reduced-motion: reduce\)\s*\{\s*\.popover-transition \{ transition: none;/);
  for (const [markup, name, state] of [[shell, 'quick-ai-popover', 'quickAIOpen'], [search, 'search-bar-overlay', 'searchOpen']]) {
    assert.match(markup, new RegExp(`class="${name}"\\s+x-show="${state}"\\s+x-transition:enter="popover-transition"`));
  }
});

function contrast(first, second) {
  const luminance = hex => hex.match(/../g).map(channel => {
    const value = parseInt(channel, 16) / 255;
    return value <= 0.04045 ? value / 12.92 : ((value + 0.055) / 1.055) ** 2.4;
  }).reduce((sum, value, index) => sum + value * [0.2126, 0.7152, 0.0722][index], 0);
  const [light, dark] = [luminance(first), luminance(second)].sort((a, b) => b - a);
  return (light + 0.05) / (dark + 0.05);
}

test('clay buttons, small text and keyboard outlines meet the contrast thresholds', async () => {
  const [tokens, base, layout, workbench] = await Promise.all([
    read('src/styles/tokens.css'), read('src/styles/base.css'), read('src/styles/layout.css'), read('src/styles/workbench.css'),
  ]);
  const color = token => tokens.match(new RegExp(`--${token}:\\s*#([a-f0-9]{6});`))[1];
  for (const fill of ['primary', 'primary-hover']) assert.ok(contrast(color(fill), color('primary-text')) >= 4.5);
  for (const surface of ['surface-0', 'surface', 'surface-2', 'surface-3', 'surface-4']) {
    assert.ok(contrast(color('text-muted'), color(surface)) >= 4.5, surface);
    assert.ok(contrast(color('focus-ring'), color(surface)) >= 3, surface);
  }
  assert.match(base, /:focus-visible\s*\{\s*outline: 2px solid var\(--focus-ring\)/);
  assert.match(layout, /button\.active \{ background: var\(--primary\);[^}]*color: var\(--primary-text\)/);
  assert.match(workbench, /\.wb-palette-hint \{[^}]*color: var\(--text-muted\)/);
});
