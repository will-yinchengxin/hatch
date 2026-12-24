import '@picocss/pico/css/pico.min.css';
import './style.css';
import Alpine from 'alpinejs';
import { createKeyedLoader } from './lib/ipc-guard.js';
import { leaderboardState } from './leaderboards.js';
import { workbenchState } from './modules/workbench.js';
import { aiState } from './modules/ai.js';
import { assistantsState } from './modules/assistants.js';
import { skillsState } from './modules/skills.js';
import { mcpState } from './modules/mcp.js';
import { hooksState } from './modules/hooks.js';
import { memoState } from './modules/memo.js';
import { vpnState } from './modules/vpn.js';
import { hostState } from './modules/host.js';
import { settingsState } from './modules/settings.js';
import { docsState } from './modules/docs.js';
import { searchState } from './modules/search.js';

import {
  EventsOff,
  EventsOn,
  GetModuleSettings,
} from './api.js';

window.hatchApp = function () {
  const reads = createKeyedLoader();
  let cleanup;
  let lifecycle = 0;
  let watchingSelection = false;
  const app = {
    // ── State ──────────────────────────────────────────────────────────
    tab: 'ai',
    // Top-level module visibility, from config.json "modules" (GetModuleSettings).
    modules: { workbench: true, ai: true, vpn: true, memo: true, host: true },

    loading: false,
    headerRefreshing: false,
    toasts: [],
    nextToastID: 0,

    confirmDialog: { open: false, title: '', message: '', confirmText: '', danger: true },
    confirmResolve: null,
    confirmReturnFocus: null,

    rootDestroyed: false,

    async init() {
      if (cleanup) return;
      window.__hatchRootCleanup?.();
      const version = ++lifecycle;
      this.rootDestroyed = false;
      cleanup = () => this.destroy();
      window.__hatchRootCleanup = cleanup;
      this.setupEvents();
      this.applyInitialRoute();
      this.setupOverlayKeys();
      this.setupModuleReload();
      this.setupSearchShortcuts();
      this.setupWorkbenchKeys();
      // Selection can change via list clicks, ⌘K, ↑/↓ or a restored state.
      if (!watchingSelection) {
        this.$watch('wbSelected', () => {
          if (!this.rootDestroyed) this.wbCheckHealth(this.wbCurrent);
        });
        watchingSelection = true;
      }
      await Promise.all([this.loadModules({ init: true }), this.loadConfig({ basic: true })]);
      if (version !== lifecycle) return;

      if (this.moduleOn('ai')) {
        this.loadAntigravityUsage();
        this.loadDataPaths();
        if (this.tab !== 'ai') this.loadAIProviders();
      }
      if (this.moduleOn('vpn') && this.tab !== 'vpn') this.loadVPNStatus();
      if (this.tab === 'ai') {
        this.aiGo(this.aiSubTab, { checked: true });
        this.loadAIHeroStats();
        if (!['overview', 'docs'].includes(this.aiSubTab)) this.loadDocLinks();
        if (!['overview', 'connect'].includes(this.aiSubTab)) this.loadAIProviders();
      } else if (this.tab === 'memo') {
        this.loadMemoModule();
      } else if (this.tab === 'vpn') {
        this.vpnGo(this.vpnSubTab, { entering: true, checked: true });
      } else if (this.tab === 'host') {
        this.openHost(this.hostSubTab, { checked: true });
      } else {
        this.wbGo(this.wbSubTab, { checked: true });
      }
      this.startWorkbench();
      this.loadConfigExtras();
    },

    destroy() {
      if (!cleanup) return;
      this.rootDestroyed = true;
      lifecycle++;
      this.setupEvents(false);
      reads.clear();
      const listeners = [
        ['focus', '__hatchModuleReload'],
        ['keydown', '__hatchOverlayKeys', true],
        ['keyup', '__hatchOverlayKeys', true],
        ['keydown', '__hatchSearchKeys', true],
        ['keydown', '__hatchWbKeys'],
      ];
      for (const [type, key, capture] of listeners) window.removeEventListener(type, window[key], capture);
      for (const [, key] of listeners) delete window[key];
      document.removeEventListener('visibilitychange', window.__hatchVisibility);
      delete window.__hatchVisibility;
      if (window.__hatchRootCleanup === cleanup) delete window.__hatchRootCleanup;
      cleanup = undefined;
      this.destroyWorkbench();
      this.stopVPNConnectionPolling();
      this.clearVPNReads();
      this.hostStopSampling();
      this.clearHostProcessReads();
      this.clearAITraceState();
      this.clearSkillReads();
      this.clearHookReads();
      this.clearMemoReads();
      for (const toast of this.toasts) clearTimeout(toast.timer);
      this.toasts = [];
      this.confirmResolve?.(false);
      this.confirmResolve = null;
      this.confirmReturnFocus = null;
      this.confirmDialog.open = false;
    },

    // ── Modules (config.json "modules") ───────────────────────────────────
    // tab ids map to module keys; 'scripts' is the 工作台 (workbench) module.
    moduleOn(tab) {
      const key = tab === 'scripts' ? 'workbench' : tab;
      return this.modules[key] !== false;
    },

    get visibleTabs() {
      return ['scripts', 'ai', 'vpn', 'host', 'memo'].filter(tab => this.moduleOn(tab));
    },

    get currentSubTab() {
      return this[{ scripts: 'wbSubTab', ai: 'aiSubTab', vpn: 'vpnSubTab', memo: 'memoSubTab', host: 'hostSubTab' }[this.tab]];
    },

    confirmDiscard(label) {
      if (this.confirmDialog.open) return Promise.resolve(false);
      return this.askConfirm(`放弃未保存的${label}？`, {
        title: '放弃修改？', confirmText: '放弃修改',
      });
    },

    async canLeaveCurrentView({ targetTab = this.tab, targetSub = this.currentSubTab, reason } = {}) {
      if (this.confirmDialog.open) return false;
      if (targetTab === this.tab && targetSub === this.currentSubTab && reason !== 'refresh') return true;
      const pages = {
        scripts: () => this.wbCanLeave(),
        ai: () => this.aiCanLeave(),
        vpn: () => this.vpnCanLeave(reason === 'refresh' || targetTab !== 'vpn' ? null : targetSub),
        memo: () => this.memoCanLeave(),
        host: async () => {
          if (this.hostAlertSaving) { this.showError('正在保存中，请稍候'); return false; }
          if (!this.hostAlertsDirty) return true;
          if (!(await this.confirmDiscard('异常通知设置'))) return false;
          this.hostRestoreAlerts();
          return true;
        },
      };
      return pages[this.tab]();
    },

    scrollPageTop() {
      window.scrollTo(0, 0);
    },

    async openTab(tab, sub, { force = false } = {}) {
      if (!this.moduleOn(tab)) return false;
      const previous = this.tab;
      if (!force) {
        if (!(await this.canLeaveCurrentView({ targetTab: tab, targetSub: sub }))) return false;
        if (!this.moduleOn(tab) || this.tab !== previous) return false;
      }
      if (previous === tab && (!sub || sub === this.currentSubTab)) return true;
      if (previous === 'vpn' && tab !== 'vpn') this.stopVPNConnectionPolling();
      if (previous === 'host' && tab !== 'host') this.hostStopSampling();
      this.tab = tab;
      if (previous === 'scripts' && tab !== 'scripts') this.closeHistory();
      if (previous === 'ai' && tab !== 'ai') this.closeAITraceDetail();
      this.syncServicePolling(tab === 'scripts');
      this.scrollPageTop();
      if (tab === 'ai') {
        await this.aiGo(sub || this.aiSubTab, { checked: true });
        this.loadAIHeroStats();
      } else if (tab === 'vpn') {
        await this.vpnGo(sub || this.vpnSubTab, { entering: previous !== 'vpn', checked: true });
      } else if (tab === 'memo') {
        await this.memoGo(sub || this.memoSubTab, { checked: true });
      } else if (tab === 'host') {
        await this.openHost(sub || this.hostSubTab, { checked: true });
      } else {
        await this.wbGo(sub || this.wbSubTab, { checked: true });
        if (this.wbSubTab === 'scripts' && this.wbCurrent) this.wbOpenPane(this.wbPane);
      }
      return true;
    },

    // Re-reads module visibility from config.json; if the current tab was
    // hidden, falls back to the first visible module. During init only the
    // tab is switched — init() itself loads the landing page.
    async loadModules({ init = false } = {}) {
      try {
        const m = await reads.load('modules', GetModuleSettings);
        if (this.rootDestroyed) return;
        if (m) {
          this.modules = {
            workbench: m.workbench !== false,
            ai: m.ai !== false,
            vpn: m.vpn !== false,
            memo: m.memo !== false,
            host: m.host !== false,
          };
        }
      } catch (_) {}
      if (this.rootDestroyed) return;
      this.syncServicePolling();
      if (this.moduleOn(this.tab)) return;
      const next = ['ai', 'scripts', 'vpn', 'memo', 'host'].find(t => this.moduleOn(t)) || 'scripts';
      if (init) {
        this.tab = next;
      } else {
        await this.openTab(next, undefined, { force: true });
      }
    },

    // Apply config.json edits when the window regains focus. The handler is
    // kept on window so HMR re-inits replace it instead of stacking listeners.
    setupModuleReload() {
      if (window.__hatchModuleReload) window.removeEventListener('focus', window.__hatchModuleReload);
      window.__hatchModuleReload = () => this.loadModules();
      window.addEventListener('focus', window.__hatchModuleReload);
      window.__hatchVisibility = () => {
        this.syncServicePolling(!document.hidden);
        if (document.hidden) this.stopVPNConnectionPolling();
        else if (this.vpnConnections.polling) this.pollVPNConnections();
        this.hostSamplingChanged();
      };
      document.addEventListener('visibilitychange', window.__hatchVisibility);
    },

    applyInitialRoute() {
      const params = new URLSearchParams(window.location.search || '');
      const ai = params.get('aiSubTab') || params.get('ai');
      const memo = params.get('memoSubTab') || params.get('memo');
      const vpn = params.get('vpnSubTab') || params.get('vpn');
      const host = params.get('hostSubTab') || params.get('host');
      if (this.hostTabs.some(tab => tab.id === host)) {
        this.tab = 'host';
        this.hostSubTab = host;
      }
      const allowedAI = ['leaderboards', 'overview', 'connect', 'tools', 'skills', 'mcp', 'hooks', 'docs', 'prompts', 'data'];
      const allowedMemo = ['today', 'upcoming', 'done', 'words', 'review', 'storage'];
      if (allowedAI.includes(ai)) {
        this.tab = 'ai';
        this.aiSubTab = ai;
      }
      if (['overview', 'subs', 'rules', 'backup', 'config', 'nodes', 'connections'].includes(vpn)) {
        this.tab = 'vpn';
        this.vpnSubTab = vpn;
      }
      if (allowedMemo.includes(memo)) {
        this.tab = 'memo';
        this.memoSubTab = memo;
      }
      const wb = params.get('wbSubTab') || params.get('wb');
      if (['scripts', 'env', 'dirs', 'runs'].includes(wb)) {
        this.tab = 'scripts';
        this.wbSubTab = wb;
      }
      if (this.aiSubTab === 'mcp' && params.get('mcpAdd') === '1') {
        this.openMCPAdd(params.get('mcpAddTab') || 'paste');
      }
    },

    // ── Events ─────────────────────────────────────────────────────────
    setupEvents(enable = true) {
      EventsOff('executor:log', 'executor:done', 'executor:status', 'workbench:scan-warning',
        'ai:trace', 'memo:reminder', 'host:storage:progress', 'host:caffeinate:changed', 'host:alert');
      if (!enable) return;
      EventsOn('host:storage:progress', progress => {
        if (this.hostStorageBusy) this.hostStorageProgress = progress;
      });
      EventsOn('host:caffeinate:changed', status => this.hostApplyCaffeinate(status));
      EventsOn('host:alert', alert => {
        if (this.moduleOn('host')) this.showError(alert.message);
      });
      EventsOn('ai:trace', trace => this.mergeLiveTrace(trace));

      EventsOn('memo:reminder', item => {
        this.showSuccess(`备忘提醒：${item.title || '待办事项'}`);
        this.onMemoReminder(item);
      });

      EventsOn('executor:log', ev => this.queueScriptLog(ev));

      EventsOn('executor:done', ev => {
        delete this.runningSet[ev.id];
        this.runningSet = { ...this.runningSet };
        this.scriptExitCodes = { ...this.scriptExitCodes, [ev.id]: ev.exitCode };
        this.loadRecentRuns({ afterWrite: true });
        if (this.historyTarget?.path === ev.id && this.wbPane === 'history') {
          this.openHistory(this.historyTarget, { refresh: true });
        }
      });

      EventsOn('executor:status', ev => this.onScriptStatus(ev));
      EventsOn('workbench:scan-warning', warnings => this.onWorkbenchScanWarning(warnings));
    },

    get topModal() {
      // Equal-z-index backdrops paint in DOM order.
      const modals = Array.from(document.querySelectorAll('[data-escape-modal]'))
        .filter(el => el.getClientRects().length > 0);
      return modals[modals.length - 1];
    },

    setupOverlayKeys() {
      const previous = window.__hatchOverlayKeys;
      if (previous) {
        window.removeEventListener('keydown', previous, true);
        window.removeEventListener('keyup', previous, true);
      }
      let escapeConsumed = false;
      window.__hatchOverlayKeys = (e) => {
        if (e.type === 'keyup') {
          // Inline editors can also handle Esc on keyup.
          if (e.key === 'Escape' && escapeConsumed) {
            escapeConsumed = false;
            e.preventDefault();
            e.stopImmediatePropagation();
          }
          return;
        }
        if (e.isComposing || e.keyCode === 229) return;
        if (e.key === 'Tab' && this.confirmDialog.open) {
          this.trapConfirmFocus(e);
          return;
        }
        if (e.key !== 'Escape') {
          this.handleViewShortcut(e);
          if (!e.defaultPrevented) this.reviewKey(e);
          return;
        }
        if (e.repeat && escapeConsumed) {
          e.preventDefault();
          e.stopImmediatePropagation();
          return;
        }
        const modal = this.topModal;
        let close;
        const search = e.target?.closest?.('.clearable-search')?.querySelector('[data-clear-search]');
        const scopedSearch = search && !this.confirmDialog.open && (!modal || modal.contains(search));
        if (this.confirmDialog.open) close = () => this.settleConfirm(false);
        else if (scopedSearch && search.value) close = () => this.clearSearchInput(search, e.target !== search);
        else if (scopedSearch && search.dataset.clearSearch !== 'overlay') close = () => {};
        else if (modal) close = () => this[modal.dataset.escapeModal]();
        else if (this.searchOpen) close = () => this.closeSearchBar();
        else if (this.quickAIOpen) close = () => this.toggleQuickAI();
        else if (this.tab === 'memo' && this.vocabDraft) close = () => this.closeVocabDetail();
        else if (this.tab === 'memo' && this.memoDraft) close = () => this.closeMemoDetail();
        if (!close) return;
        escapeConsumed = true;
        e.preventDefault();
        e.stopImmediatePropagation();
        if (!e.repeat) close();
      };
      window.addEventListener('keydown', window.__hatchOverlayKeys, true);
      window.addEventListener('keyup', window.__hatchOverlayKeys, true);
    },

    clearSearchInput(input, focus = false) {
      input.value = '';
      input.dispatchEvent(new Event('input', { bubbles: true }));
      if (focus) input.focus({ preventScroll: true });
    },

    handleViewShortcut(e) {
      if (e.defaultPrevented || !e.metaKey || e.ctrlKey || e.altKey || e.shiftKey || this.confirmDialog.open) return;
      const modal = this.topModal;
      if (e.key.toLowerCase() === 's') {
        if (modal || this.searchOpen) return;
        const save = this.currentDraftSave();
        if (!save) return;
        e.preventDefault();
        if (!e.repeat) save();
      } else if (/^[1-5]$/.test(e.key) && !modal && !this.searchOpen) {
        const tab = this.visibleTabs[Number(e.key) - 1];
        if (!tab) return;
        e.preventDefault();
        if (!e.repeat) this.openTab(tab);
      }
    },

    currentDraftSave() {
      if (this.tab === 'scripts') {
        if (this.wbSubTab === 'env' && this.envDirty) return () => this.envSave();
        if (this.wbSubTab !== 'scripts') return;
        if (this.wbPane === 'code' && this.wbCodeDirty) return () => this.wbSaveCode();
        if (this.wbPane === 'config' && this.wbFormDirty) return () => this.wbSaveConfig();
      }
      if (this.tab === 'ai') {
        const saves = {
          prompts: [this.promptsDirty, () => this.savePromptTemplates()],
          skills: [this.skillEditDirty, () => this.saveSkillContent()],
          hooks: [this.hookEditDirty, () => this.saveHook()],
          connect: [this.providerDirty, () => this.saveProviderForm()],
          tools: [true, () => this.saveAssistantDraft()],
        };
        const entry = saves[this.aiSubTab];
        if (entry?.[0] && (this.aiSubTab !== 'tools' || this.assistantDrafts.length)) return entry[1];
      }
      if (this.tab === 'memo' && this.vocabDraftDirty) return () => this.saveVocabDraft();
      if (this.tab === 'host' && this.hostAlertsDirty) return () => this.hostSaveAlerts();
    },

    askConfirm(message, { title = '确认删除', confirmText = '删除', danger = true } = {}) {
      if (this.confirmResolve) this.confirmResolve(false);
      else this.confirmReturnFocus = document.activeElement;
      this.confirmDialog = { open: true, title, message, confirmText, danger };
      this.$nextTick(() => this.$refs.confirmCancel?.focus({ preventScroll: true }));
      return new Promise(resolve => { this.confirmResolve = resolve; });
    },

    trapConfirmFocus(e) {
      const panel = this.$refs.confirmPanel;
      if (!panel) return;
      const focusable = Array.from(panel.querySelectorAll('button:not(:disabled), [tabindex="0"]'));
      const index = focusable.indexOf(document.activeElement);
      const next = index === -1 ? (e.shiftKey ? focusable.length - 1 : 0)
        : (index + (e.shiftKey ? -1 : 1) + focusable.length) % focusable.length;
      e.preventDefault();
      e.stopImmediatePropagation();
      focusable[next]?.focus();
    },

    settleConfirm(ok) {
      const resolve = this.confirmResolve;
      const opener = this.confirmReturnFocus;
      this.confirmResolve = null;
      this.confirmReturnFocus = null;
      this.confirmDialog.open = false;
      this.$nextTick(() => {
        if (!this.confirmDialog.open && opener?.isConnected) opener.focus({ preventScroll: true });
      });
      resolve?.(ok);
    },

    showError(msg) { this.pushToast('error', msg, 6000); },
    showSuccess(msg) { this.pushToast('success', msg, 3000); },
    showWarning(msg) { this.pushToast('warning', msg, 6000); },

    pushToast(type, message, duration) {
      if (!message || this.rootDestroyed) return;
      const id = ++this.nextToastID;
      this.toasts.push({ id, type, message, remaining: duration, timer: null, deadline: 0 });
      this.resumeToast(this.toasts[this.toasts.length - 1]);
    },

    pauseToast(toast) {
      if (toast.timer === null) return;
      clearTimeout(toast.timer);
      toast.timer = null;
      toast.remaining = Math.max(0, toast.deadline - performance.now());
    },

    resumeToast(toast) {
      if (toast.timer !== null) return;
      toast.deadline = performance.now() + toast.remaining;
      toast.timer = setTimeout(() => this.dismissToast(toast.id), toast.remaining);
    },

    dismissToast(id) {
      const index = this.toasts.findIndex(toast => toast.id === id);
      if (index < 0) return;
      clearTimeout(this.toasts[index].timer);
      this.toasts.splice(index, 1);
    },

    // ── Shared helpers: clipboard + AI overview + bulk actions ──────────
    async copyToClipboard(text, label) {
      try {
        await navigator.clipboard.writeText(text || '');
        this.showSuccess(`已复制${label ? '：' + label : ''}`);
      } catch (_) {
        this.showError('复制失败');
      }
    },

    baseName(path) {
      if (!path) return '';
      return path.split('/').filter(Boolean).pop() || path;
    },

    scrollStackedDetail(selector) {
      if (!window.matchMedia('(max-width: 900px)').matches) return;
      this.$nextTick(() => {
        this.$root.querySelector(selector)?.scrollIntoView({ behavior: 'smooth', block: 'nearest' });
      });
    },

    // ── Header ────────────────────────────────────────────────────────────
    get headerRefreshBusy() {
      if (this.headerRefreshing || this.loading) return true;
      switch (this.tab) {
        case 'host':
          return this.hostLoading || this.hostHardwareBusy ||
            (this.hostSubTab === 'network' && (this.hostNetworkSummaryBusy || this.hostPortsBusy));
        case 'vpn':
          return this.vpnStatusRefreshing || this.vpnHealthLoading || this.vpnSubsLoading ||
            this.vpnRulesLoading || this.vpnConfigLoading || this.vpnNodes.busy;
        case 'memo': return this.memoLoadCount > 0;
        case 'ai':
          return this.aiProvidersLoading || this.claudeStatusLoading || this.codexStatusLoading ||
            this.antigravityStatusLoading || this.antigravityUsageLoading || this.skillsLoading ||
            this.mcpLoading || this.mcpCLILoading || this.hooksLoading ||
            this.promptLoading || this.dataInventoryLoading || this.lbLoading || this.lbRefreshing;
        default: return false;
      }
    },

    async headerRefresh() {
      if (this.headerRefreshing) return;
      const tab = this.tab;
      const sub = this.currentSubTab;
      this.headerRefreshing = true;
      try {
        await this.loadModules();
        if (tab !== this.tab || sub !== this.currentSubTab) return;
        if (!(await this.canLeaveCurrentView({ reason: 'refresh' }))) return;
        if (tab !== this.tab || sub !== this.currentSubTab) return;
        if (tab === 'scripts') {
          if (sub === 'env' || sub === 'dirs') {
            await this.loadConfig();
            if (tab !== this.tab || sub !== this.currentSubTab) return;
            if (!this.envDirty) this.envLoad();
          }
          await this.scanAll();
          await this.loadRecentRuns();
          if (this.tab === tab && sub === 'scripts' && this.wbSubTab === sub && this.wbCurrent) {
            this.wbOpenPane(this.wbPane);
          }
        } else if (tab === 'vpn') {
          this.refreshVPNStatus();
          await this.vpnGo(sub, { refresh: true, checked: true });
        } else if (tab === 'memo') {
          await this.loadMemoModule();
        } else if (tab === 'host') {
          this.refreshHostPage();
        } else if (tab === 'ai') {
          await this.aiGo(sub, { checked: true });
          this.loadAIHeroStats();
        }
      } finally {
        this.headerRefreshing = false;
      }
    },
  };

  // Preserve the getters because Alpine evaluates them in the root scope.
  const states = [
    leaderboardState(),
    workbenchState(),
    aiState(),
    assistantsState(),
    skillsState(),
    mcpState(),
    hooksState(),
    memoState(),
    vpnState(),
    hostState(),
    settingsState(),
    docsState(),
    searchState(),
  ];
  for (const state of states) {
    Object.defineProperties(app, Object.getOwnPropertyDescriptors(state));
  }
  return app;
};

Alpine.start();
