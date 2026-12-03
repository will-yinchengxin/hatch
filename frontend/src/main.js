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

import {
  EventsOff,
  EventsOn,
  GetModuleSettings,
  GetVPNStatus,
} from './api.js';

window.hatchApp = function () {
  const app = {
    // ── State ──────────────────────────────────────────────────────────
    tab: 'ai',
    // Top-level module visibility, from config.json "modules" (GetModuleSettings).
    modules: { workbench: true, ai: true, vpn: true, memo: true, host: true },

    loading: false,
    error: '',
    errorTimer: null,
    success: '',
    successTimer: null,

    confirmDialog: { open: false, title: '', message: '', confirmText: '', danger: true },
    confirmResolve: null,

    async init() {
      this.applyInitialRoute();
      await this.loadModules({ init: true });
      await this.loadConfig();
      await this.loadRecentRuns();
      await this.scanAll();
      // Selection can change via list clicks, ⌘K, ↑/↓ or a restored state.
      this.$watch('wbSelected', () => this.wbCheckHealth(this.wbCurrent));
      // VPN code reports through vpnMsg; show it as a toast like every other
      // module instead of a banner that pushes the page down.
      this.$watch('vpnMsg', (v) => {
        if (!v) return;
        if (/失败|未保存|请输入|错误/.test(v)) this.showError(v); else this.showSuccess(v);
        this.vpnMsg = '';
      });
      this.wbCheckHealth(this.wbCurrent);
      if (this.tab === 'scripts' && this.wbSubTab === 'env') this.envLoad();
      this.loadDataPaths();
      this.loadDocLinks();
      this.loadAIProviders();
      if (this.tab === 'ai') { this.loadAIHeroStats(); this.aiGo(this.aiSubTab); }
      if (this.tab === 'memo') this.loadMemoModule();
      if (this.tab === 'vpn') {
        if (this.vpnSubTab !== 'overview') this.loadVPNOverview();
        this.vpnGo(this.vpnSubTab, { initial: true });
      }
      if (this.tab === 'host') this.openHost();
      this.setupEvents();
      this.setupModuleReload();
      this.setupSearchShortcuts();
      this.setupWorkbenchKeys();
      clearInterval(window.__hatchStatusTimer);
      window.__hatchStatusTimer = setInterval(() => this.refreshStatuses(), 3000);
      if (this.modules.vpn) {
        try { this.vpnStatus = await GetVPNStatus(); } catch (_) {}
      }
    },

    // ── Modules (config.json "modules") ───────────────────────────────────
    // tab ids map to module keys; 'scripts' is the 工作台 (workbench) module.
    moduleOn(tab) {
      const key = tab === 'scripts' ? 'workbench' : tab;
      return this.modules[key] !== false;
    },

    async openTab(tab, sub) {
      if (!this.moduleOn(tab)) return;
      const previous = this.tab;
      if (previous === 'vpn' && tab !== 'vpn') {
        if (this.moduleOn('vpn') && !(await this.vpnCanLeave(null))) return;
        this.stopVPNConnectionPolling();
      }
      if (this.tab === 'host') this.hostStopSampling();
      this.tab = tab;
      if (tab === 'ai') { this.loadAITraces(); this.loadAIHeroStats(); this.aiGo(sub || this.aiSubTab); }
      else if (tab === 'vpn' && previous !== 'vpn') {
        if (this.vpnSubTab !== 'overview') this.loadVPNOverview();
        this.vpnGo(this.vpnSubTab, { initial: true });
      }
      else if (tab === 'memo') this.loadMemoModule();
      else if (tab === 'host') this.openHost(sub || this.hostSubTab);
    },

    // Re-reads module visibility from config.json; if the current tab was
    // hidden, falls back to the first visible module. During init only the
    // tab is switched — init() itself loads the landing page.
    async loadModules({ init = false } = {}) {
      try {
        const m = await GetModuleSettings();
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
      if (this.moduleOn(this.tab)) return;
      const next = ['ai', 'scripts', 'vpn', 'memo', 'host'].find(t => this.moduleOn(t)) || 'scripts';
      if (init) {
        this.tab = next;
      } else {
        this.openTab(next);
      }
    },

    // Apply config.json edits when the window regains focus. The handler is
    // kept on window so HMR re-inits replace it instead of stacking listeners.
    setupModuleReload() {
      if (window.__hatchModuleReload) window.removeEventListener('focus', window.__hatchModuleReload);
      window.__hatchModuleReload = () => this.loadModules();
      window.addEventListener('focus', window.__hatchModuleReload);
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
    setupEvents() {
      EventsOff('executor:log', 'executor:done', 'executor:status', 'ai:trace', 'memo:reminder', 'host:storage:progress', 'host:caffeinate:changed', 'host:alert');
      EventsOn('host:storage:progress', progress => {
        if (this.hostStorageBusy) this.hostStorageProgress = progress;
      });
      EventsOn('host:caffeinate:changed', status => this.hostCaffeinateChanged(status));
      EventsOn('host:alert', alert => {
        if (this.moduleOn('host')) this.showError(alert.message);
      });
      EventsOn('ai:trace', (trace) => {
        this.aiTraces = [trace, ...this.aiTraces].slice(0, 50);
      });

      EventsOn('memo:reminder', (item) => {
        this.showSuccess(`备忘提醒：${item.title || '待办事项'}`);
        this.loadMemoModule();
      });

      EventsOn('executor:log', (ev) => {
        const { id, line, stream } = ev;
        if (!this.scriptLogs[id]) this.scriptLogs[id] = [];
        this.scriptLogs[id].push({ line, stream });
        if (this.scriptLogs[id].length > 500) {
          this.scriptLogs[id] = this.scriptLogs[id].slice(-500);
        }
        this.scrollLog(id);
      });

      EventsOn('executor:done', (ev) => {
        delete this.runningSet[ev.id];
        this.runningSet = { ...this.runningSet };
        this.scriptExitCodes = { ...this.scriptExitCodes, [ev.id]: ev.exitCode };
        this.loadRecentRuns();
        if (this.historyTarget?.path === ev.id && this.wbPane === 'history') this.openHistory(this.historyTarget);
      });

      EventsOn('executor:status', (ev) => {
        this.statuses = { ...this.statuses, [ev.id]: ev.status };
        if (ev.status === 'running') {
          if (!this.runningSet[ev.id] && this.allScripts.some(script => script.path === ev.id && script.type === 'oneshot')) {
            this.runningSet = { ...this.runningSet, [ev.id]: true };
          }
        } else {
          delete this.runningSet[ev.id];
          this.runningSet = { ...this.runningSet };
        }
      });
    },

    // Wails' macOS WebView does not implement the JS confirm panel, so
    // window.confirm() silently returns false. Every destructive action awaits
    // this in-app dialog instead.
    askConfirm(message, { title = '确认删除', confirmText = '删除', danger = true } = {}) {
      if (this.confirmResolve) this.confirmResolve(false);
      this.confirmDialog = { open: true, title, message, confirmText, danger };
      return new Promise(resolve => { this.confirmResolve = resolve; });
    },

    settleConfirm(ok) {
      const resolve = this.confirmResolve;
      this.confirmResolve = null;
      this.confirmDialog = { ...this.confirmDialog, open: false };
      if (resolve) resolve(ok);
    },

    // ── Helpers ────────────────────────────────────────────────────────
    showError(msg) {
      this.error = msg;
      clearTimeout(this.errorTimer);
      if (msg) {
        this.errorTimer = setTimeout(() => { this.error = ''; this.errorTimer = null; }, 6000);
      } else {
        this.errorTimer = null;
      }
    },

    showSuccess(msg) {
      this.success = msg;
      clearTimeout(this.successTimer);
      this.successTimer = setTimeout(() => { this.success = ''; this.successTimer = null; }, 3000);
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

    // ── Header ────────────────────────────────────────────────────────────
    headerRefresh() {
      this.loadModules();
      if (this.tab === 'scripts') {
        this.scanAll();
        this.loadRecentRuns();
      } else if (this.tab === 'vpn') {
        this.refreshVPNStatus();
        if (this.vpnSubTab === 'subs') this.loadVPNSubscriptions();
        else if (this.vpnSubTab === 'rules') this.loadVPNRules();
        else if (this.vpnSubTab === 'nodes') this.loadVPNNodes();
        else if (this.vpnSubTab === 'connections') this.pollVPNConnections();
      } else if (this.tab === 'memo') {
        this.loadMemoModule();
      } else if (this.tab === 'host') {
        this.refreshHostPage();
      } else if (this.tab === 'ai') {
        this.loadAITraces();
        this.loadAIHeroStats();
        this.aiGo(this.aiSubTab);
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
