import '@picocss/pico/css/pico.min.css';
import './style.css';
import Alpine from 'alpinejs';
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
import { eggFxState } from './modules/egg-fx.js';
import { manageModalFocus } from './lib/modal-focus.js';

import {
  EventsEmit,
  EventsOff,
  EventsOn,
  GetStartupStatus,
} from './api.js';

window.hatchApp = function () {
  let cleanup;
  let modalFocus;
  let lifecycle = 0;
  let watchingState = false;
  let lastCloseRequest = 0;
  const app = {
    // ── State ──────────────────────────────────────────────────────────
    tab: 'scripts',

    loading: false,
    headerRefreshing: false,
    toasts: [],
    nextToastID: 0,

    confirmDialog: { open: false, title: '', message: '', confirmText: '', danger: true },
    confirmResolve: null,

    rootDestroyed: false,

    async init() {
      if (cleanup) return;
      window.__hatchRootCleanup?.();
      const version = ++lifecycle;
      this.rootDestroyed = false;
      cleanup = () => this.destroy();
      window.__hatchRootCleanup = cleanup;
      this.setupEvents();
      const hasRoute = this.applyInitialRoute();
      this.setupOverlayKeys();
      this.setupModuleReload();
      this.setupSearchShortcuts();
      this.setupWorkbenchKeys();
      // Selection can change via list clicks, ⌘K, ↑/↓ or a restored state.
      if (!watchingState) {
        this.$watch('wbSelected', () => {
          if (!this.rootDestroyed) this.wbCheckHealth(this.wbCurrent);
        });
        this.$watch('promptGenerating', generating => this.syncPromptEggFx(generating));
        watchingState = true;
      }
      // A slow or unavailable status read must only delay automatic onboarding.
      const status = Promise.resolve().then(GetStartupStatus).catch(() => null);
      const [, preferencesLoaded, configLoaded] = await Promise.all([
        this.loadModules({ init: true }), this.loadPreferences(), this.loadConfig({ basic: true, startup: true }),
      ]);
      if (version !== lifecycle) return;
      if (!hasRoute) this.tab = this.defaultTabChoice;

      if (this.moduleOn('ai')) {
        this.loadAntigravityUsage();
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
      } else if (this.tab === 'settings') {
        this.settingsGo(this.settingsSubTab);
      } else {
        this.wbGo(this.wbSubTab, { checked: true });
      }
      this.startWorkbench();
      this.loadConfigExtras();
      status.then(startupStatus => {
        if (version !== lifecycle) return;
        this.startupStatus = startupStatus;
        if (preferencesLoaded && configLoaded) this.maybeOpenOnboarding();
      });
    },

    destroy() {
      if (!cleanup) return;
      this.rootDestroyed = true;
      lifecycle++;
      this.clearModuleEggFx();
      this.setupEvents(false);
      this.destroySettings();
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
      modalFocus?.destroy();
      modalFocus = undefined;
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
      this.confirmDialog.open = false;
    },

    // ── Modules (config.json "modules") ───────────────────────────────────
    // tab ids map to module keys; 'scripts' is the 工作台 (workbench) module.
    moduleOn(tab) {
      if (tab === 'settings') return true;
      const key = tab === 'scripts' ? 'workbench' : tab;
      return this.modules[key] !== false;
    },

    get visibleTabs() {
      return this.moduleItems.map(item => item.tab).filter(tab => this.moduleOn(tab));
    },

    get currentSubTab() {
      return this[{
        scripts: 'wbSubTab', ai: 'aiSubTab', vpn: 'vpnSubTab', memo: 'memoSubTab', host: 'hostSubTab', settings: 'settingsSubTab',
      }[this.tab]];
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
        settings: () => this.settingsCanLeave(),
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
      if (tab === 'ai' && sub === 'data') return this.openTab('settings', 'data', { force });
      if (tab === 'settings' && sub) sub = this.settingsPage(sub);
      if (!this.moduleOn(tab)) return false;
      const previous = this.tab;
      if (!force) {
        if (!(await this.canLeaveCurrentView({ targetTab: tab, targetSub: sub }))) return false;
        if (!this.moduleOn(tab) || this.tab !== previous) return false;
      }
      if (previous === tab && (!sub || sub === this.currentSubTab)) return true;
      if (previous === 'vpn' && tab !== 'vpn') this.stopVPNConnectionPolling();
      if (previous === 'host' && tab !== 'host') this.hostStopSampling();
      if (previous !== tab) this.clearModuleEggFx();
      this.tab = tab;
      if (previous !== tab) this.triggerModuleHeroEnter(tab);
      if (previous === 'settings' && tab !== 'settings') this.syncBackgroundActivity();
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
      } else if (tab === 'settings') {
        await this.settingsGo(sub || this.settingsSubTab);
      } else {
        await this.wbGo(sub || this.wbSubTab, { checked: true });
        if (this.wbSubTab === 'scripts' && this.wbCurrent) this.wbOpenPane(this.wbPane);
      }
      return true;
    },

    // Apply config.json edits when the window regains focus. The handler is
    // kept on window so HMR re-inits replace it instead of stacking listeners.
    setupModuleReload() {
      if (window.__hatchModuleReload) window.removeEventListener('focus', window.__hatchModuleReload);
      window.__hatchModuleReload = async () => {
        await this.loadModules();
        await this.refreshVPNOnFocus();
      };
      window.addEventListener('focus', window.__hatchModuleReload);
      window.__hatchVisibility = () => {
        this.syncServicePolling(!document.hidden);
        if (document.hidden) {
          this.clearModuleEggFx();
          this.stopVPNConnectionPolling();
        } else if (this.vpnConnections.polling) this.pollVPNConnections();
        this.hostSamplingChanged();
        this.syncBackgroundActivity();
      };
      document.addEventListener('visibilitychange', window.__hatchVisibility);
    },

    applyInitialRoute() {
      const params = new URLSearchParams(window.location.search || '');
      const explicitTab = params.get('tab');
      const ai = params.get('aiSubTab') || params.get('ai');
      const memo = params.get('memoSubTab') || params.get('memo');
      const vpn = params.get('vpnSubTab') || params.get('vpn');
      const host = params.get('hostSubTab') || params.get('host');
      const settings = params.get('settingsSubTab');
      let inferredTab;
      if (this.hostTabs.some(tab => tab.id === host)) {
        inferredTab = 'host';
        this.hostSubTab = host;
      }
      const allowedAI = Object.keys(this.aiPageTitles);
      const allowedMemo = ['today', 'upcoming', 'done', 'words', 'review', 'storage'];
      if (allowedAI.includes(ai)) {
        inferredTab = 'ai';
        this.aiSubTab = ai;
      }
      if (['overview', 'subs', 'rules', 'backup', 'config', 'nodes', 'connections'].includes(vpn)) {
        inferredTab = 'vpn';
        this.vpnSubTab = vpn;
      }
      if (allowedMemo.includes(memo)) {
        inferredTab = 'memo';
        this.memoSubTab = memo;
      }
      const wb = params.get('wbSubTab') || params.get('wb');
      if (['scripts', 'env', 'dirs', 'runs'].includes(wb)) {
        inferredTab = 'scripts';
        this.wbSubTab = wb;
      }
      if (settings !== null) {
        inferredTab = 'settings';
        this.settingsSubTab = this.settingsPage(settings);
      }
      const route = explicitTab === 'settings' || this.moduleItems.some(item => item.tab === explicitTab)
        ? explicitTab : inferredTab;
      if (ai === 'data' && (!explicitTab || explicitTab === 'ai')) {
        this.tab = 'settings';
        this.settingsSubTab = 'data';
        return true;
      }
      this.tab = route || 'scripts';
      if (this.tab === 'ai' && this.aiSubTab === 'mcp' && params.get('mcpAdd') === '1') {
        this.openMCPAdd(params.get('mcpAddTab') || 'paste');
      }
      return !!route;
    },

    // ── Events ─────────────────────────────────────────────────────────
    setupEvents(enable = true) {
      EventsOff('executor:log', 'executor:logs', 'executor:done', 'executor:status', 'workbench:scan-warning',
        'ai:trace', 'memo:reminder', 'host:storage:progress', 'host:caffeinate:changed', 'host:alert',
        'app:before-close-quit', 'app:close-guard-expired');
      if (enable) EventsOn('app:close-guard-expired', requestID => {
        if (!Number.isSafeInteger(requestID) || requestID < lastCloseRequest) return;
        lastCloseRequest = requestID;
        this.expireQuitRequest(requestID);
      });
      if (enable) EventsOn('app:before-close-quit', async requestID => {
        if (!Number.isSafeInteger(requestID) || requestID <= lastCloseRequest) return;
        lastCloseRequest = requestID;
        const reply = state => EventsEmit('app:close-guard-reply', requestID, state);
        reply('ack');
        const approved = await this.quitHatch({ native: true, requestID });
        if (requestID !== lastCloseRequest || approved === undefined) return;
        reply(approved && !this.rootDestroyed ? 'approve' : 'cancel');
      });
      if (globalThis.window?.runtime?.EventsEmit) {
        const revision = Math.max(Date.now(), (window.__hatchCloseRevision || 0) + 1);
        window.__hatchCloseRevision = revision;
        EventsEmit('app:close-guard-ready', enable, revision);
      }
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
      EventsOn('executor:logs', rows => {
        for (const row of rows) this.queueScriptLog(row);
      });

      EventsOn('executor:done', ev => this.onScriptDone(ev));

      EventsOn('executor:status', ev => this.onScriptStatus(ev));
      EventsOn('workbench:scan-warning', warnings => this.onWorkbenchScanWarning(warnings));
    },

    get topModal() {
      return modalFocus?.topModal();
    },

    setupOverlayKeys() {
      const previous = window.__hatchOverlayKeys;
      if (previous) {
        window.removeEventListener('keydown', previous, true);
        window.removeEventListener('keyup', previous, true);
      }
      modalFocus?.destroy();
      modalFocus = manageModalFocus(document);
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
        if (e.key === 'Tab') {
          if (!(e.altKey && e.target?.matches?.('.wb-new-code'))) modalFocus.trapTab(e);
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
        const scopedSearch = search && (!modal || modal.contains(search));
        if (scopedSearch && search.value) close = () => this.clearSearchInput(search, e.target !== search);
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
        if (this.wbPane === 'code' && this.wbCode.status === 'loaded' && this.wbCodeDirty) return () => this.wbSaveCode();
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
      this.confirmDialog = { open: true, title, message, confirmText, danger };
      return new Promise(resolve => { this.confirmResolve = resolve; });
    },

    settleConfirm(ok) {
      const resolve = this.confirmResolve;
      this.confirmResolve = null;
      this.confirmDialog.open = false;
      resolve?.(ok);
    },

    cancelConfirm() { this.settleConfirm(false); },

    showError(msg) { this.pushToast('error', msg, 6000); },
    showSuccess(msg) { this.pushToast('success', msg, 3000); },
    showWarning(msg) { this.pushToast('warning', msg, 6000); },

    pushToast(type, message, duration) {
      if (!message || this.rootDestroyed) return;
      const id = ++this.nextToastID;
      this.toasts.push({ id, type, message, remaining: duration, timer: null, deadline: 0, hovered: false, focused: false });
      this.resumeToast(this.toasts[this.toasts.length - 1]);
    },

    setToastInteraction(toast, interaction, active) {
      toast[interaction] = active;
      if (toast.hovered || toast.focused) this.pauseToast(toast);
      else this.resumeToast(toast);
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
            this.promptLoading || this.lbLoading || this.lbRefreshing;
        case 'settings': return this.dataInventoryLoading || this.dataPathsLoading;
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
        } else if (tab === 'settings') {
          await this.refreshSettings();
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
    eggFxState(),
  ];
  for (const state of states) {
    Object.defineProperties(app, Object.getOwnPropertyDescriptors(state));
  }
  return app;
};

Alpine.start();
