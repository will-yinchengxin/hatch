import {
  AddDirectory,
  CheckScriptHealth,
  CreateSampleScript,
  CreateScriptFile,
  DeleteRun,
  DeleteScriptMeta,
  DiagnoseScriptDir,
  GetAllServiceStatuses,
  GetRunLogChunk,
  ListRecentRunsSorted,
  ListRuns,
  MakeScriptsExecutable,
  PickDirectory,
  PickFile,
  PreviewSchedule,
  ReadScriptFile,
  RemoveDirectory,
  RevealFile,
  RunScript,
  SaveExports,
  SaveScriptMeta,
  ScanAll,
  ServiceAction,
  SetScriptFavorite,
  SuggestScriptContent,
  SuggestScriptMeta,
  TrashScriptFile,
  UpdateDirectoryExport,
  WriteScriptFile,
} from '../api.js';
import { diffText, diffWindow, DIFF_PAGE_SIZE } from '../lib/diff.js';
import { byteLength, createKeyedLoader, createPoller } from '../lib/ipc-guard.js';

// Nested paths belong to the first configured matching directory.
function scriptDirectory(dirs, path) {
  return dirs.find(d => path.startsWith(d.path + '/'));
}

// Legacy events only carry an ID, which may itself be an absolute path.
function scriptEventPath(id) {
  return id.replace(/^(?:manual|sched):\d+-\d+:/, '');
}

const LOG_SCRIPT_LINES = 500;
const LOG_SCRIPT_BYTES = 256 * 1024;
const LOG_TOTAL_BYTES = 2 * 1024 * 1024;

function codeBuffer(path = '') {
  return { path, status: path ? 'loading' : 'idle', error: '', content: '', original: '',
    loading: !!path, saving: false, blocked: '', size: 0 };
}

export function workbenchState() {
  const reads = createKeyedLoader();
  const earlyStatuses = new Map();
  const manualRunEggFx = new Map();
  const activeRuns = new Map();
  let manualRunSequence = 0;
  let aiCodeRequest = 0;
  let scriptListKnown = false;
  const logScripts = new Map();
  const logOrder = new Set();
  let activeLogDirty = false;
  let scriptIndex, runIndex, visibleScripts, groupsCache;
  const emptyLogs = [];
  const bufferedLogs = path => logScripts.has(path) ? [...logScripts.get(path).rows] : emptyLogs;
  let logBytes = 0;
  let logSequence = 0;
  let logTimer;
  let historyVersion = 0;
  let historyLogVersion = 0;
  let statusPoll;
  let schedulePreviewRequest = 0;

  function removeLog(entry) {
    const bucket = logScripts.get(entry.path);
    bucket.rows.delete(entry);
    bucket.bytes -= entry.bytes;
    logOrder.delete(entry);
    logBytes -= entry.bytes;
    if (!bucket.rows.size) logScripts.delete(entry.path);
  }

  return {
    allScripts: [],
    wbScriptScan: Promise.resolve(),
    wbScriptsRefreshing: false,
    wbInitialScanning: false,
    wbInitialScanFinished: false,
    wbScriptListReady: false,

    // Workbench (工作台): sidebar sub-page, master list filter, selected script + detail pane
    wbSubTab: 'scripts',   // scripts | env | dirs | runs
    wbQuery: '',
    wbFilter: 'all',       // all | fav | service | scheduled
    wbSort: 'modified-desc',
    wbSelectedGroup: '',
    wbHealthSeq: 0,
    wbCodeSeq: 0,
    wbConfigAISeq: 0,
    wbSelectedPath: null,
    get wbSelected() { return this.wbSelectedPath; },
    set wbSelected(path) {
      if (path === this.wbSelectedPath) return;
      this.wbInvalidateConfigAI();
      this.wbFormSnapshot = '';
      this.wbSelectedPath = path;
      this.wbLogRows = bufferedLogs(path);
      activeLogDirty = false;
    },
    wbPane: 'run',         // run | code | config | history
    wbArgValues: {},       // path → { argIndex: value } for declared @hatch.arg fields
    wbCode: codeBuffer(),
    wbHealth: { path: '', result: null, loading: false },   // @hatch.requires / health URL check for the selected script   // blocked: '' | 'binary' | 'large'
    wbAI: { instruction: '', busy: false, result: null, diff: null, limit: DIFF_PAGE_SIZE },
    diffPageSize: DIFF_PAGE_SIZE,
    wbFormSnapshot: '',
    wbRecentRuns: [],
    wbRunsFailedOnly: false,
    // Global env editor (rows mirror cfg.exports plus UI-only fields)
    envRows: [],
    envDirty: false,
    envQuery: '',
    envReveal: {},
    envImportOpen: false,
    envImportText: '',
    // New script dialog + ⌘K palette
    newScript: { open: false, dir: '', filename: '', mode: 'template', template: 'zsh', instruction: '', content: '', busy: false, saving: false },
    newScriptInitialDir: '',
    palette: { open: false, query: '', index: 0 },

    statuses: {},
    runningSet: {},
    scriptArgs: {},
    wbLogRows: emptyLogs,
    // Read-only snapshot for callers that inspect all buffered paths.
    get scriptLogs() {
      return Object.fromEntries([...logScripts.keys()].map(path => [path, bufferedLogs(path)]));
    },
    scriptExitCodes: {},   // path → exit code (number)

    aiBusyScript: null,
    zshrcInfo: null,
    newDir: { path: '' },
    sampleCreating: false,
    wbDirDiag: {},
    wbDirDiagBusy: {},
    wbDirDiagError: {},
    wbChmodBusy: {},
    wbDirDiagPath: '',
    savingExports: false,

    inlineExportDir: null,
    inlineExportName: '',
    inlineExportSaving: false,

    // Script config form (workbench 配置 pane)
    editForm: {},
    editSaving: false,
    wbSchedulePreview: null,

    // v1.1: run history
    historyTarget: null,
    historyRecords: [],
    historyLoading: false,
    historyOpenId: null,
    historyLogText: '',
    historyLogOffset: 0,
    historyLogMore: false,
    historyLogBusy: false,
    historyLogError: '',

    // ── Computed ───────────────────────────────────────────────────────
    get scriptDirs() {
      return (this.cfg.directories || []).filter(d => d.isScriptDir);
    },

    get wbShowEmptyScriptDirs() {
      return this.wbScriptListReady && !this.loading && !this.wbInitialScanning &&
        this.scriptDirs.length > 0 && this.allScripts.length === 0;
    },

    get wbDiagnosisDirs() {
      if (this.tab !== 'scripts') return [];
      if (this.wbSubTab === 'scripts' && this.wbShowEmptyScriptDirs) return this.scriptDirs;
      if (this.wbSubTab === 'dirs') return this.scriptDirs.filter(d => d.path === this.wbDirDiagPath);
      return [];
    },

    get dirScriptCount() {
      const counts = {};
      for (const s of this.allScripts) {
        const dir = this.cfg.directories?.find(d =>
          s.path.startsWith(d.path + '/') || s.path.startsWith(d.path + '\\')
        );
        if (dir) counts[dir.path] = (counts[dir.path] || 0) + 1;
      }
      return counts;
    },

    // ── Workbench (工作台) ─────────────────────────────────────────────
    get wbFilterOptions() {
      const all = this.allScripts;
      return [
        { id: 'all', label: '全部', count: 0 },
        { id: 'fav', label: '★ 收藏', count: all.filter(s => s.favorite).length },
        { id: 'service', label: '服务', count: all.filter(s => s.type === 'service').length },
        { id: 'scheduled', label: '定时', count: all.filter(s => s.schedule).length },
      ].filter(f => f.id === 'all' || f.count > 0);
    },

    // Apply the list's sort order to both filtered groups and search results.
    get wbVisibleScripts() {
      const query = this.wbQuery.trim();
      const { allScripts: scripts, wbFilter: filter, wbSort: sort } = this;
      if (visibleScripts?.scripts !== scripts || visibleScripts.query !== query ||
          visibleScripts.filter !== filter || visibleScripts.sort !== sort) {
        visibleScripts = { scripts, query, filter, sort, rows: this.wbSortScripts(scripts, query, filter, sort) };
      }
      return visibleScripts.rows;
    },

    wbSortScripts(scripts, q, filter, sort) {
      const list = scripts.filter(s =>
        filter === 'fav' ? s.favorite :
        filter === 'service' ? s.type === 'service' :
        filter === 'scheduled' ? !!s.schedule : true);
      const matches = q ? list.filter(s => this.fuzzyScore(q, this.wbSearchText(s)) > 0) : list;
      const byName = (a, b) => (a.name || '').localeCompare(b.name || '', 'zh') || a.path.localeCompare(b.path);
      switch (sort) {
        case 'name-asc':
          return matches.sort(byName);
        case 'name-desc':
          return matches.sort((a, b) => byName(b, a));
        case 'modified-asc':
          return matches.sort((a, b) => (a.updatedAt ?? Infinity) - (b.updatedAt ?? Infinity) || byName(a, b));
        default:
          return matches.sort((a, b) => (b.updatedAt ?? -Infinity) - (a.updatedAt ?? -Infinity) || byName(a, b));
      }
    },

    // List groups: 收藏 first, then one group per script directory.
    // While searching, matches appear together in a single results group.
    get wbGroups() {
      const list = this.wbVisibleScripts;
      const directories = this.cfg.directories;
      if (groupsCache?.list !== list || groupsCache.directories !== directories) {
        groupsCache = { list, directories, groups: this.wbGroupScripts(list) };
      }
      return groupsCache.groups;
    },

    wbGroupScripts(list) {
      if (this.wbQuery.trim()) return list.length ? [{ key: 'q', label: '搜索结果', items: list }] : [];
      const groups = [];
      const favs = this.wbFilter === 'fav' ? [] : list.filter(s => s.favorite);
      if (favs.length) groups.push({ key: 'fav', label: '★ 收藏', items: favs });
      const dirs = this.scriptDirs;
      const byPath = new Map(dirs.map(d => [d.path, []]));
      for (const script of list) {
        const dir = scriptDirectory(dirs, script.path);
        if (dir) byPath.get(dir.path).push(script);
      }
      for (const d of dirs) {
        const items = byPath.get(d.path);
        if (items.length) groups.push({ key: d.path, label: d.exportName ? '$' + d.exportName : this.baseName(d.path), items });
      }
      return groups;
    },

    get scriptByPath() {
      const scripts = this.allScripts;
      if (scriptIndex?.scripts !== scripts) {
        const byPath = new Map();
        for (const script of scripts) if (!byPath.has(script.path)) byPath.set(script.path, script);
        scriptIndex = { scripts, byPath };
      }
      return scriptIndex.byPath;
    },

    get latestRunByPath() {
      const runs = this.wbRecentRuns;
      if (runIndex?.runs !== runs) {
        const byPath = new Map();
        for (const run of runs) if (!byPath.has(run.script)) byPath.set(run.script, run);
        runIndex = { runs, byPath };
      }
      return runIndex.byPath;
    },

    get wbCurrent() {
      return this.wbSelected ? this.scriptByPath.get(this.wbSelected) || null : null;
    },

    get wbRunningCount() {
      const svc = this.allScripts.filter(s => s.type === 'service' && this.statuses[s.path] === 'running').length;
      return svc + Object.keys(this.runningSet).length;
    },

    get wbCodeDirty() {
      return !!this.wbCode.path && this.wbCode.content !== this.wbCode.original;
    },

    get wbFormDirty() {
      return !!this.wbFormSnapshot && JSON.stringify(this.editForm) !== this.wbFormSnapshot;
    },

    get wbScriptEnvList() {
      return this.allScripts.filter(s => Object.keys(s.env || {}).length > 0);
    },

    get envHasIssues() {
      return this.envRows.some(e => this.envIssue(e));
    },

    get envImportPreview() {
      return this.parseDotenv(this.envImportText);
    },

    // ⌘K searches visible destinations, global actions, scripts and presets.
    get paletteItems() {
      const q = this.palette.query.trim();
      const scripts = [];
      for (const s of this.moduleOn('scripts') ? this.allScripts : []) {
        scripts.push({ key: 's:' + s.path, kind: 'script', script: s, icon: s.favorite ? '★' : this.langIcon(s.language),
          title: s.name, sub: s.desc || this.wbDisplayPath(s), hint: s.type === 'service' ? '服务' : '运行',
          text: this.wbSearchText(s), boost: s.favorite ? 2 : 0 });
        for (const p of this.normalizedPresets(s)) {
          scripts.push({ key: 'p:' + s.path + ':' + p.name, kind: 'preset', script: s, preset: p, icon: '🔖',
            title: s.name + ' › ' + p.name, sub: p.args, hint: '运行预设', text: s.name + ' ' + p.name + ' ' + p.args, boost: 0 });
        }
      }
      const actions = [];
      if (this.moduleOn('scripts')) actions.push(
        ['new', '＋', '新建脚本', '从模板或 AI 草稿创建', 'new script create', 'scripts'],
        ['sample', '✨', '创建示例脚本', '生成可直接运行的脚本', 'sample example script', 'scripts'],
      );
      actions.push(['autolaunch', '⏻', '切换开机自启', this.autoLaunchEnabled ? '当前已开启' : '当前已关闭', '开机启动 autostart launch login']);
      if (this.moduleOn('host')) actions.push(['wake', '◉', '切换主机防休眠', '启动或结束防休眠', 'keep awake caffeinate', 'host']);
      actions.push(['quit', '⏻', '退出 Hatch', '结束应用及后台活动', 'quit exit']);
      const commands = actions.map(([action, icon, title, sub, aliases, tab]) => ({
        key: `a:${action}`, kind: 'action', action, tab, icon, title, sub, text: `${title} ${aliases}`,
      }));
      const pages = {
        scripts: [['scripts', '脚本'], ['env', '环境变量', 'env export PATH zshrc'], ['dirs', '目录'], ['runs', '运行记录']],
        ai: Object.entries(this.aiPageTitles),
        vpn: [['overview', '体检'], ['nodes', '策略组与节点'], ['rules', '自定义规则'], ['subs', '订阅'], ['connections', '实时连接'], ['backup', '备份恢复']],
        host: [['overview', '主机状况'], ['storage', '存储与清理'], ['network', '网络与端口'], ['hardware', '设备详情']],
        memo: [['today', '今天'], ['upcoming', '计划'], ['done', '已完成'], ['words', '单词本'], ['review', '复习'], ['storage', '附件存储']],
        settings: this.settingsTabs.map(({ id, label }) => [id, label]),
      };
      const destinations = [...this.moduleItems, { tab: 'settings', label: '设置', icon: '⚙' }]
        .filter(({ tab }) => this.moduleOn(tab))
        .flatMap(({ tab, label, icon }) => pages[tab].map(([page, title, aliases = '']) => ({
          key: `n:${tab}:${page}`, kind: 'page', tab, page, icon, title, sub: label, hint: '前往',
          text: `${title} ${label} ${tab} ${page} ${aliases}`,
        })));
      if (!q) {
        const recent = new Map(this.wbRecentRuns.map((r, i) => [r.script, i]));
        const suggested = scripts.filter(it => it.kind === 'script')
          .sort((a, b) => (b.boost - a.boost) || ((recent.get(a.script?.path) ?? 999) - (recent.get(b.script?.path) ?? 999)))
          .slice(0, 12);
        return [...suggested, ...commands, ...destinations];
      }
      return [...scripts, ...commands, ...destinations]
        .map(it => { const m = this.fuzzyScore(q, it.text); return { it, score: m && m + (it.boost > 0 ? 1 : 0) }; })  // boost ranks matches, never adds non-matches
        .filter(x => x.score > 0)
        .sort((a, b) => b.score - a.score)
        .slice(0, 50)
        .map(x => x.it);
    },

    scriptTemplates: [
      { id: 'zsh', label: 'zsh 脚本', hint: '日常自动化，带参数与错误处理', ext: '.sh', body:
`#!/bin/zsh
# @hatch.name: {{name}}
# @hatch.desc: 一句话说明这个脚本做什么
# @hatch.arg: 目标 | | | required
set -euo pipefail

target="\${1:?用法: {{file}} <目标>}"
echo "处理: $target"
` },
      { id: 'python', label: 'Python 脚本', hint: 'argparse 参数，适合数据处理', ext: '.py', body:
`#!/usr/bin/env python3
# @hatch.name: {{name}}
# @hatch.desc: 一句话说明这个脚本做什么
# @hatch.arg: 输入文件 | | | required
# @hatch.arg: 输出目录 | --out | . | optional
import argparse


def main() -> None:
    parser = argparse.ArgumentParser()
    parser.add_argument("input")
    parser.add_argument("--out", default=".")
    args = parser.parse_args()
    print(f"input={args.input} out={args.out}")


if __name__ == "__main__":
    main()
` },
      { id: 'node', label: 'Node 脚本', hint: '调用 HTTP API、处理 JSON', ext: '.js', body:
`#!/usr/bin/env node
// @hatch.name: {{name}}
// @hatch.desc: 一句话说明这个脚本做什么
// @hatch.arg: URL | | https://example.com | optional
const url = process.argv[2] || 'https://example.com';

const res = await fetch(url);
console.log(res.status, (await res.text()).slice(0, 200));
` },
      { id: 'service', label: '常驻服务', hint: 'start / stop / status，Hatch 管理进程', ext: '.sh', body:
`#!/bin/zsh
# @hatch.name: {{name}}
# @hatch.desc: 启停一个后台进程
# @hatch.type: service
# @hatch.commands: start, stop, restart, status
case "\${1:-}" in
  start)   exec python3 -m http.server 8000 ;;
  stop)    echo "Hatch 会向进程组发送 SIGTERM" ;;
  restart) "$0" stop; exec "$0" start ;;
  status)  echo "running" ;;
  *)       echo "用法: $0 {start|stop|restart|status}"; exit 2 ;;
esac
` },
    ],

    get totalScriptCount() {
      return this.allScripts.length;
    },

    get serviceScriptCount() {
      return this.allScripts.filter(s => s.type === 'service').length;
    },

    get oneshotScriptCount() {
      return this.allScripts.filter(s => s.type === 'oneshot').length;
    },

    get exportCount() {
      return (this.cfg.exports || []).filter(e => e.name).length;
    },

    get directoryCount() {
      return (this.cfg.directories || []).length;
    },

    readScriptList() {
      // Scans triggered by writes must run after earlier reads so their results stay current.
      this.wbScriptScan = this.wbScriptScan.catch(() => {}).then(async () => {
        if (this.rootDestroyed) return;
        const scripts = await ScanAll() || [];
        if (this.rootDestroyed) return;
        // Keep unchanged rows and the selected path while reconciling the scan.
        const previous = new Map(this.allScripts.map(script => [script.path, script]));
        const reconciled = scripts.map(script => {
          const existing = previous.get(script.path);
          return existing && JSON.stringify(existing) === JSON.stringify(script) ? existing : script;
        });
        const selected = this.wbSelected;
        const current = reconciled.find(script => script.path === selected);
        if (selected && current !== previous.get(selected)) {
          this.wbCodeSeq++;
          this.wbAIDiscard();
          this.wbInvalidateConfigAI();
          if (this.wbCode.path === selected) {
            this.wbCode.invalidated = true;
            if (this.wbCode.loading) {
              this.wbCode.loading = false;
              this.wbCode.status = 'error';
              this.wbCode.error = '脚本已更改，请重新读取';
            }
          }
        }
        if (reconciled.length !== this.allScripts.length || reconciled.some((script, i) => script !== this.allScripts[i])) {
          this.allScripts = reconciled;
        }
        scriptListKnown = true;
        this.wbScriptListReady = true;
        for (const [id, status] of earlyStatuses) this.onScriptStatus({ id, status });
        earlyStatuses.clear();
        this.syncServicePolling(true);
      });
      return this.wbScriptScan;
    },

    onWorkbenchScanWarning(warnings) {
      const details = (warnings || []).map(({ directory, error }) =>
        `${directory || '脚本缓存'}：${error}`);
      if (details.length) this.showWarning(`扫描已返回可用脚本，但有部分问题：${details.join('；')}`);
    },

    async startWorkbench() {
      this.loadRecentRuns();
      // ScanAll also reconciles backend schedules and tracks services.
      this.wbInitialScanning = true;
      try { await this.scanAll({ background: true }); }
      finally {
        this.wbInitialScanning = false;
        this.wbInitialScanFinished = true;
      }
    },

    async scanAll({ background = false } = {}) {
      if (!background) this.loading = true;
      try {
        await this.readScriptList();
        if (!this.rootDestroyed) this.wbEnsureSelection();
      } catch (e) { this.showError(`扫描失败: ${e}`); }
      finally { if (!background) this.loading = false; }
    },

    async wbRefreshScripts() {
      if (this.wbScriptsRefreshing) return;
      this.wbScriptsRefreshing = true;
      try {
        await this.readScriptList();
        if (!this.wbSelected) this.wbEnsureSelection();
        await Promise.all(this.wbDiagnosisDirs.map(d => this.wbDiagnoseDir(d.path, { force: true })));
        this.showSuccess(`脚本列表已刷新，共 ${this.totalScriptCount} 个脚本`);
      } catch (e) {
        this.showError(`刷新脚本列表失败: ${e}`);
      } finally {
        this.wbScriptsRefreshing = false;
      }
    },

    // ── Workbench: navigation + selection ─────────────────────────────
    async wbGo(sub, { checked = false } = {}) {
      if (!checked && !(await this.canLeaveCurrentView({ targetTab: 'scripts', targetSub: sub }))) return false;
      if (this.wbSubTab !== sub) this.scrollPageTop();
      this.wbSubTab = sub;
      if (sub !== 'scripts') this.closeHistory();
      if (sub === 'env' && !this.envDirty) this.envLoad();
      else if (sub === 'runs') this.loadRecentRuns();
      else if (sub === 'scripts' && this.wbCurrent && !checked) this.wbOpenPane(this.wbPane);
      return true;
    },

    get wbWriting() {
      return this.wbCode.saving || this.editSaving || this.savingExports || this.inlineExportSaving ||
        this.newScript.saving || this.wbAI.busy || this.aiBusyScript;
    },

    get wbDraftDirty() {
      return this.wbCodeDirty || this.wbFormDirty || this.envDirty || this.wbAI.result !== null ||
        (this.newScript.open && this.newScriptDirty);
    },

    async wbCanLeave() {
      if (this.wbWriting) {
        this.showError('正在保存中，请稍候');
        return false;
      }
      if (this.newScript.busy) return false;
      if (this.wbDraftDirty && !(await this.confirmDiscard('工作台草稿'))) return false;
      this.newScript.open = false;
      this.wbResetDrafts();
      return true;
    },

    wbResetDrafts() {
      this.wbResetCode();
      this.wbInvalidateConfigAI();
      this.wbFormSnapshot = '';
      if (this.envDirty) this.envLoad();
    },

    async wbOpenScript(script, pane) {
      if (!script) return false;
      if (!(await this.canLeaveCurrentView({ targetTab: 'scripts', targetSub: 'scripts' }))) return false;
      if (!(await this.wbSelect(script, pane))) return false;
      return this.wbGo('scripts', { checked: true });
    },

    wbDirOf(path) {
      return scriptDirectory(this.scriptDirs, path)?.path || '';
    },

    wbSearchText(s) {
      return [s.name, this.baseName(s.path), s.desc, (s.tags || []).join(' '), s.language].filter(Boolean).join(' ');
    },

    // Subsequence match; contiguous runs and word starts score higher. 0 = no match.
    fuzzyScore(query, text) {
      const q = query.toLowerCase().replace(/\s+/g, '');
      const t = String(text || '').toLowerCase();
      if (!q) return 1;
      const direct = t.indexOf(q);
      if (direct >= 0) return 100 - Math.min(direct, 50) + q.length;
      let score = 0, ti = 0, run = 0;
      for (const ch of q) {
        const found = t.indexOf(ch, ti);
        if (found < 0) return 0;
        run = found === ti ? run + 1 : 1;
        score += run + (found === 0 || /[\s\-_./]/.test(t[found - 1]) ? 2 : 0);
        ti = found + 1;
      }
      return score;
    },

    get wbActiveGroup() {
      const groups = this.wbGroups.filter(g => g.items.some(s => s.path === this.wbSelected));
      return groups.find(g => g.key === this.wbSelectedGroup)?.key ?? groups[0]?.key;
    },

    async wbSelect(script, pane, groupKey = '') {
      if (!script) return false;
      if (this.wbSelected !== script.path) {
        if (this.wbCode.saving || this.editSaving || this.wbAI.busy) return false;
        if ((this.wbCodeDirty || this.wbFormDirty || this.wbAI.result !== null) &&
            !(await this.confirmDiscard('脚本修改'))) return false;
        this.wbHealthSeq++;
        this.wbSelected = script.path;
        this.wbResetCode();
      }
      this.wbSelectedGroup = groupKey;
      if (!window.matchMedia?.('(max-width: 900px)').matches) {
        this.$nextTick(() => document.querySelector('.wb-item.active')?.scrollIntoView({ block: 'nearest' }));
      }
      this.wbOpenPane(pane || this.wbPane);
      return true;
    },

    // Only scripts that declare dependencies or a health URL are checked.
    async wbCheckHealth(s, force = false) {
      const seq = ++this.wbHealthSeq;
      if (!s || !((s.requires || []).length || s.healthUrl)) { this.wbHealth = { path: s?.path || '', result: null, loading: false }; return; }
      if (!force && this.wbHealth.path === s.path && this.wbHealth.result) return;
      this.wbHealth = { path: s.path, result: null, loading: true };
      try {
        const result = await CheckScriptHealth(s.path);
        if (seq === this.wbHealthSeq) this.wbHealth.result = result;
      } catch {
        if (seq === this.wbHealthSeq) this.wbHealth.result = null;
      } finally {
        if (seq === this.wbHealthSeq) this.wbHealth.loading = false;
      }
    },

    async wbMoveSelection(delta) {
      const flat = this.wbGroups.flatMap(g => g.items.map(script => ({ key: g.key, script })));
      if (!flat.length) return;
      const group = this.wbActiveGroup;
      const i = flat.findIndex(row => row.key === group && row.script.path === this.wbSelected);
      const next = flat[Math.max(0, Math.min(flat.length - 1, i + delta))] || flat[0];
      const focusRow = document.activeElement?.matches('.wb-item');
      if (!(await this.wbSelect(next.script, undefined, next.key))) return;
      if (focusRow) this.$nextTick(() => document.querySelector('.wb-item.active')?.focus({ preventScroll: true }));
    },

    wbOpenPane(pane) {
      if (this.wbPane === 'config' && pane !== 'config') this.wbInvalidateConfigAI();
      this.wbPane = pane;
      const s = this.wbCurrent;
      if (!s) return;
      if (pane === 'code' && this.wbCode.path !== s.path) this.wbLoadCode(s);
      if (pane === 'config' && !this.wbFormSnapshot) this.wbLoadForm(s);
      if (pane === 'history') this.openHistory(s);
      else this.closeHistory();
    },

    wbEnsureSelection() {
      if (this.wbCurrent) return;
      if (!this.allScripts.length) {
        this.wbAIDiscard();
        return;
      }
      const recent = this.wbRecentRuns.find(r => this.scriptByPath.has(r.script));
      const first = this.wbGroups[0]?.items[0];
      const next = recent ? recent.script : first?.path || null;
      if (this.wbSelected !== next) {
        this.wbResetCode();
        this.wbSelected = next;
        if (this.wbPane === 'config' && this.wbCurrent) this.wbLoadForm(this.wbCurrent);
      }
    },

    wbStatusClass(s) {
      if (this.runningSet[s.path] || this.statuses[s.path] === 'running') return 'is-running';
      const code = this.scriptExitCodes[s.path] ?? this.wbLastRun(s.path)?.exitCode;
      if (code === undefined) return '';
      return code === 0 ? 'is-ok' : 'is-err';
    },

    wbLastRun(path) {
      return this.latestRunByPath.get(path);
    },

    wbScriptName(path) {
      return this.scriptByPath.get(path)?.name || this.baseName(path);
    },

    wbOpenRun(r) {
      const s = this.scriptByPath.get(r.script);
      if (!s) { this.showError('脚本已不在扫描目录中'); return; }
      return this.wbOpenScript(s, 'history');
    },

    async loadRecentRuns({ afterWrite = false } = {}) {
      if (afterWrite) reads.invalidate('recent');
      try {
        const runs = await reads.load('recent', () => ListRecentRunsSorted(80));
        if (runs !== undefined) this.wbRecentRuns = runs || [];
      } catch (_) {}
    },

    wbDisplayPath(s) {
      const dir = scriptDirectory(this.scriptDirs, s.path);
      return dir?.exportName ? '$' + dir.exportName + s.path.slice(dir.path.length) : s.path.replace(/^\/Users\/[^/]+/, '~');
    },

    // Command the user can paste into a terminal. Uses the directory's PATH
    // variable when it has one so the line keeps working if the folder moves.
    wbShellCommand(s, withArgs = false) {
      const dir = scriptDirectory(this.scriptDirs, s.path);
      const cmd = dir?.exportName ? `"$${dir.exportName}/${this.baseName(s.path)}"` : this.shellArg(s.path);
      if (!withArgs && !this.wbHasArgs(s)) return cmd;
      const args = this.wbArgs(s, { lenient: true }).args.map(a => this.shellArg(a));
      return [cmd, ...args].join(' ');
    },

    wbHasArgs(s) {
      return (s.args || []).length > 0 || !!(this.scriptArgs[s.path] || '').trim();
    },

    shellArg(v) {
      return /^[A-Za-z0-9_\-+=.,/:@%]+$/.test(v) ? v : this.shellSingleQuote(v);
    },

    revealFile(path) {
      RevealFile(path).catch(e => this.showError(`打开 Finder 失败: ${e}`));
    },

    async toggleFavorite(s) {
      const next = !s.favorite;
      try {
        await SetScriptFavorite(s.path, next);
        s.favorite = next;
        this.allScripts = [...this.allScripts];
      } catch (e) { this.showError(`收藏失败: ${e}`); }
    },

    async trashScript(s) {
      if (!(await this.askConfirm(`把「${this.baseName(s.path)}」移到废纸篓？\n可以在 Finder 的废纸篓中恢复，Hatch 中的配置会一并清除。`, { title: '删除脚本', confirmText: '移到废纸篓' }))) return;
      try {
        if (this.wbSelected === s.path) this.wbInvalidateConfigAI();
        await TrashScriptFile(s.path);
        if (this.wbSelected === s.path) {
          this.wbSelected = null;
          this.wbResetCode();
        }
        await this.scanAll();
        this.showSuccess('已移到废纸篓');
      } catch (e) { this.showError(`删除失败: ${e}`); }
    },

    // ── Workbench: run ────────────────────────────────────────────────
    wbArgValue(path, i) {
      const v = this.wbArgValues[path]?.[i];
      return v === undefined ? '' : v;
    },

    wbSetArgValue(path, i, value) {
      this.wbArgValues = { ...this.wbArgValues, [path]: { ...(this.wbArgValues[path] || {}), [i]: value } };
    },

    // Build argv from declared fields (flag + value, or positional) or the free-text box.
    // An empty field is omitted so the script applies its own default (the
    // declared default is only a placeholder; argv is not shell-expanded).
    // Positional args stop at the first empty one to keep later ones in place.
    wbArgs(s, { lenient = false } = {}) {
      const defs = s.args || [];
      if (!defs.length) return { args: this.splitArgs(this.scriptArgs[s.path] || ''), missing: [] };
      const args = [], missing = [];
      let positionalGap = false;
      defs.forEach((d, i) => {
        const v = this.wbArgValue(s.path, i).trim() ? this.wbArgValue(s.path, i) : '';
        if (!v) {
          if (d.required) { missing.push(d.name); if (lenient) args.push(`<${d.name}>`); }
          if (!d.flag) positionalGap = true;
          return;
        }
        if (d.flag) args.push(d.flag, v);
        else if (!positionalGap) args.push(v);
      });
      return { args, missing };
    },

    wbRunOnInputEnter(event) {
      if (event.metaKey || event.isComposing || event.keyCode === 229 || this.topModal ||
          this.confirmDialog.open || this.searchOpen || this.wbCurrent?.type !== 'oneshot') return;
      event.preventDefault();
      this.wbRun(this.wbCurrent);
    },

    async wbRun(s, argsOverride = null) {
      if (!s || this.runningSet[s.path]) return;
      let args = argsOverride;
      if (!args) {
        const built = this.wbArgs(s);
        if (built.missing.length) { this.showError(`请填写必填参数：${built.missing.join('、')}`); return; }
        args = built.args;
      }
      const path = s.path;
      const id = `manual:${Date.now()}-${++manualRunSequence}:${path}`;
      this.trackScriptRun(path, id, true);
      this.clearLog(path);
      manualRunEggFx.set(id, this.moduleEggFxGeneration);
      try {
        await RunScript(id, path, args);
      } catch (e) {
        manualRunEggFx.delete(id);
        this.showError(`运行失败: ${e}`);
        this.trackScriptRun(path, id, false);
      }
    },

    wbRunPreset(s, p) {
      const action = this.presetAction(p);
      if (s.type === 'service' && action) {
        this.serviceAction(s, action, this.splitArgs(p.args).slice(1));
        return;
      }
      this.wbPane = 'run';
      this.wbRun(s, this.splitArgs(p.args));
    },

    wbServiceCommands(s) {
      const cmds = (s.commands || []).length ? s.commands : ['start', 'stop', 'restart'];
      return cmds;
    },

    wbRelTime(t) {
      const ms = typeof t === 'number' ? t : Date.parse(t);
      if (!ms) return '';
      const diff = (Date.now() - ms) / 1000;
      if (diff < 60) return '刚刚';
      if (diff < 3600) return Math.floor(diff / 60) + ' 分钟前';
      if (diff < 86400) return Math.floor(diff / 3600) + ' 小时前';
      if (diff < 86400 * 7) return Math.floor(diff / 86400) + ' 天前';
      return new Date(ms).toLocaleDateString();
    },

    wbDuration(ms) {
      if (ms == null) return '';
      if (ms < 1000) return ms + 'ms';
      if (ms < 60000) return (ms / 1000).toFixed(1) + 's';
      return Math.floor(ms / 60000) + 'm' + Math.round((ms % 60000) / 1000) + 's';
    },

    // ── Workbench: code editor + AI diff ──────────────────────────────
    wbResetCode(path = '') {
      this.wbCodeSeq++;
      this.wbAIDiscard();
      if (!path || path !== this.wbCode.path) this.wbAI.instruction = '';
      this.wbCode = codeBuffer(path);
    },

    async wbLoadCode(s) {
      this.wbResetCode(s.path);
      const seq = this.wbCodeSeq;
      const current = () => seq === this.wbCodeSeq && this.wbCode.path === s.path;
      try {
        const f = await ReadScriptFile(s.path);
        const blocked = f.binary ? 'binary' : f.truncated ? 'large' : '';
        if (!blocked && typeof f.content !== 'string') throw new Error('未收到脚本内容');
        if (!current()) return;
        const text = f.content || '';
        Object.assign(this.wbCode, {
          status: blocked ? 'blocked' : 'loaded', blocked, size: f.size, original: text,
          content: this.wbCodeDirty ? this.wbCode.content : text,
        });
      } catch (e) {
        if (!current()) return;
        this.wbCode.status = 'error';
        this.wbCode.error = `读取文件失败: ${e}`;
        this.showError(this.wbCode.error);
      } finally {
        if (current()) this.wbCode.loading = false;
      }
    },

    async wbSaveCode() {
      if (this.wbCode.status !== 'loaded' || !this.wbCodeDirty || this.wbCode.saving) return;
      const code = this.wbCode;
      code.saving = true;
      try {
        const content = code.content;
        await WriteScriptFile(code.path, content);
        code.original = content;
        await this.scanAll();
        if (this.wbCode !== code) return;
        if (!this.wbFormDirty && this.wbCurrent) this.wbLoadForm(this.wbCurrent);
        this.showSuccess('脚本已保存');
      } catch (e) {
        this.showError(`保存失败: ${e}`);
      } finally {
        code.saving = false;
      }
    },

    async wbRevertCode() {
      if (this.wbCode.status !== 'loaded') return;
      if (!(await this.askConfirm('撤销编辑器中所有未保存的修改？', { title: '还原', confirmText: '还原' }))) return;
      this.wbCode.content = this.wbCode.original;
    },

    wbInsertTab(e) {
      if (this.wbCode.status !== 'loaded') return;
      const el = e.target;
      const { selectionStart: a, selectionEnd: b, value } = el;
      el.value = value.slice(0, a) + '  ' + value.slice(b);
      el.selectionStart = el.selectionEnd = a + 2;
      el.dispatchEvent(new Event('input'));
    },

    async wbAIGenerate() {
      if (this.wbCode.status !== 'loaded') return;
      const s = this.wbCurrent;
      if (!s || !this.wbAI.instruction.trim()) return;
      if (!this.aiReady) { this.showError('请先在 ✦ AI → 连接 中配置并启用 AI'); return; }
      if (this.wbCode.path !== s.path || this.wbAI.busy) return;
      if (this.wbCode.invalidated) {
        if (this.wbCodeDirty) {
          this.showWarning?.('脚本已更改，请先处理未保存的代码再重新生成');
          return;
        }
        const seq = this.wbCodeSeq + 1;
        await this.wbLoadCode(s);
        if (seq !== this.wbCodeSeq || this.wbCurrent?.path !== s.path ||
            this.wbCode.status !== 'loaded' || !this.wbAI.instruction.trim()) return;
      }
      this.wbAIDiscard();
      const request = aiCodeRequest;
      // Source strings are immutable. Compare the exact baseline, even for equal-length edits.
      const target = { targetPath: s.path, codeSeq: this.wbCodeSeq, baseContent: this.wbCode.content };
      this.wbAI.busy = true;
      try {
        const result = await SuggestScriptContent(target.targetPath, target.baseContent, this.wbAI.instruction);
        if (request !== aiCodeRequest || !this.wbAIStillApplies(target)) return;
        this.wbAI = { ...this.wbAI, ...target, result, diff: diffText(target.baseContent, result) };
      } catch (e) {
        if (request === aiCodeRequest) this.showError(`AI 生成失败: ${e}`);
      } finally {
        if (request === aiCodeRequest) this.wbAI.busy = false;
      }
    },

    wbAIStillApplies({ targetPath, codeSeq, baseContent }) {
      return !!targetPath && this.wbCode.status === 'loaded' && !this.wbCode.invalidated &&
        this.wbCurrent?.path === targetPath &&
        this.wbCode.path === targetPath && this.wbCodeSeq === codeSeq && this.wbCode.content === baseContent;
    },

    wbAIAccept() {
      if (this.wbAI.result === null) return;
      if (!this.wbAIStillApplies(this.wbAI)) {
        this.wbAIDiscard();
        this.showWarning?.('脚本或内容已更改，请重新生成修改');
        return;
      }
      this.wbCode.content = this.wbAI.result;
      this.wbAIDiscard();
      this.wbAI.instruction = '';
      this.showSuccess('已放入编辑器，确认后点「保存」写入文件');
    },

    wbAIDiscard() {
      aiCodeRequest++;
      this.wbAI = { instruction: this.wbAI.instruction, busy: false, result: null, diff: null, limit: DIFF_PAGE_SIZE };
    },

    get wbDiffWindow() {
      return diffWindow(this.wbAI.diff, this.wbAI.limit);
    },

    async wbPickPreScript() {
      if (this.editSaving) return;
      const form = this.editForm;
      const script = this.wbCurrent;
      try {
        const path = await PickFile('选择前置脚本', this.wbDirOf(script?.path || ''), '', '');
        if (!path || this.editForm !== form || this.editSaving || this.wbCurrent?.path !== script?.path) return;
        const lines = (form.preScriptsRaw || '').trimEnd();
        if (!lines.split('\n').some(line => line.trim() === path)) {
          form.preScriptsRaw = lines ? lines + '\n' + path : path;
        }
      } catch (e) { this.showError(`选择前置脚本失败：${e}`); }
    },

    async wbPreviewSchedule(spec = '') {
      const request = ++schedulePreviewRequest;
      this.wbSchedulePreview = null;
      if (!spec.trim()) return;
      try {
        const preview = await PreviewSchedule(spec);
        if (request === schedulePreviewRequest) this.wbSchedulePreview = preview;
      } catch (e) {
        if (request === schedulePreviewRequest) this.wbSchedulePreview = { valid: false, error: `预览失败：${e}` };
      }
    },

    wbInvalidateConfigAI() {
      this.wbConfigAISeq++;
      this.aiBusyScript = null;
    },

    wbLoadForm(s) {
      this.wbInvalidateConfigAI();
      const defs = (s.args || []).map(a => ({ name: a.name || '', flag: a.flag || '', default: a.default || '', required: !!a.required }));
      this.editForm = {
        name: s.name || '',
        desc: s.desc || '',
        type: s.type || 'oneshot',
        commandsRaw: (s.commands || []).join(', '),
        pidFile: s.pidFile || '',
        tagsRaw: (s.tags || []).join(', '),
        argMode: defs.length ? 'fields' : (Array.isArray(s.args) ? 'none' : 'free'),
        argDefs: defs,
        presets: this.normalizedPresets(s),
        envPairs: Object.entries(s.env || {}).map(([key, value]) => ({ key, value })),
        notifyOnDone: !!s.notifyOnDone,
        schedule: s.schedule || '',
        requiresRaw: (s.requires || []).join(', '),
        healthUrl: s.healthUrl || '',
        preScriptsRaw: (s.preScripts || []).join('\n'),
      };
      this.wbFormSnapshot = JSON.stringify(this.editForm);
    },

    async wbSaveConfig() {
      const s = this.wbCurrent;
      if (!s || !this.wbFormSnapshot || this.editSaving) return;
      this.wbInvalidateConfigAI();
      const f = this.editForm;
      const list = raw => (raw || '').split(',').map(x => x.trim()).filter(Boolean);
      const defs = f.argDefs.filter(a => a.name.trim()).map(a => ({ ...a, name: a.name.trim(), flag: a.flag.trim() }));
      this.editSaving = true;
      try {
        await SaveScriptMeta({
          ...s,
          name: f.name.trim(),
          desc: f.desc.trim(),
          type: f.type,
          commands: f.type === 'service' ? list(f.commandsRaw) : [],
          pidFile: f.type === 'service' ? f.pidFile : '',
          tags: list(f.tagsRaw),
          // nil = free-text box, [] = no args, [...] = generated fields
          args: f.type !== 'oneshot' ? null : f.argMode === 'none' ? [] : f.argMode === 'fields' && defs.length ? defs : null,
          presets: this.normalizePresetList(f.presets),
          env: f.envPairs.reduce((acc, p) => { const k = (p.key || '').trim(); if (k) acc[k] = p.value || ''; return acc; }, {}),
          notifyOnDone: !!f.notifyOnDone,
          schedule: f.schedule.trim(),
          requires: list(f.requiresRaw),
          healthUrl: f.healthUrl.trim(),
          preScripts: f.preScriptsRaw.split('\n').map(x => x.trim()).filter(Boolean),
        });
        await this.scanAll();
        const fresh = this.scriptByPath.get(s.path);
        if (fresh && this.wbSelected === s.path) { this.wbLoadForm(fresh); this.wbCheckHealth(fresh, true); }
        this.showSuccess('配置已保存');
      } catch (e) {
        this.showError(`保存失败: ${e}`);
      } finally {
        this.editSaving = false;
      }
    },

    async wbResetConfig() {
      const s = this.wbCurrent;
      if (!s) return;
      if (!(await this.askConfirm(`清除「${s.name}」在 Hatch 中的手动配置（参数、预设、变量、定时等），恢复为脚本头部注释与自动检测的结果？`, { title: '恢复自动检测', confirmText: '恢复' }))) return;
      if (this.wbSelected === s.path) this.wbInvalidateConfigAI();
      try {
        await DeleteScriptMeta(s.path);
        await this.scanAll();
        const fresh = this.scriptByPath.get(s.path);
        if (fresh && this.wbSelected === s.path) this.wbLoadForm(fresh);
        this.showSuccess('已恢复自动检测');
      } catch (e) { this.showError(`重置失败: ${e}`); }
    },

    async wbAIFillConfig() {
      const s = this.wbCurrent;
      if (!s || this.editSaving) return;
      if (!this.aiReady) { this.showError('请先在 ✦ AI → 连接 中配置并启用 AI'); return; }
      if (!this.wbFormSnapshot) this.wbLoadForm(s);
      const seq = ++this.wbConfigAISeq;
      const path = s.path;
      const f = this.editForm;
      const current = () => !this.rootDestroyed && seq === this.wbConfigAISeq &&
        this.wbCurrent?.path === path && this.editForm === f;
      this.aiBusyScript = path;
      try {
        const sug = await SuggestScriptMeta(s);
        if (!current()) return;
        f.name = sug.name || f.name;
        f.desc = sug.desc || f.desc;
        f.type = sug.type || f.type;
        if ((sug.commands || []).length) f.commandsRaw = sug.commands.join(', ');
        if (sug.pidFile) f.pidFile = sug.pidFile;
        if ((sug.tags || []).length) f.tagsRaw = sug.tags.join(', ');
        if ((sug.args || []).length) {
          f.argMode = 'fields';
          f.argDefs = sug.args.map(a => ({ name: a.name || '', flag: a.flag || '', default: a.default || '', required: !!a.required }));
        } else if (f.type === 'oneshot' && !f.argDefs.length) {
          f.argMode = sug.needsArgs ? 'free' : 'none';
        }
        const presets = this.normalizePresetList(sug.presets || []);
        if (presets.length) f.presets = presets;
        this.showSuccess('AI 已填写，检查后点「保存配置」');
      } catch (e) {
        if (current()) this.showError(`AI 分析失败: ${e}`);
      } finally {
        if (seq === this.wbConfigAISeq) this.aiBusyScript = null;
      }
    },

    // ── Workbench: global env editor ──────────────────────────────────
    envLoad() {
      const dirVars = new Map(this.scriptDirs.filter(d => d.exportName).map(d => [d.exportName, d.path]));
      this.envRows = (this.cfg.exports || []).map((e, i) => {
        const inPath = e.kind ? e.kind === 'path' : /^(\/|~\/|\$)/.test((e.value || '').trim());
        return { _id: 'e' + i + Date.now(), _dir: dirVars.get(e.name) || '', name: e.name || '', value: e.value || '',
          kind: inPath ? 'path' : 'var', secret: !!e.secret, note: e.note || '' };
      });
      this.envDirty = false;
      this.envReveal = {};
    },

    envAdd(row = {}) {
      this.envRows = [...this.envRows, { _id: 'n' + Date.now() + Math.random(), _dir: '', name: '', value: '', kind: 'var', secret: false, note: '', ...row }];
      this.envDirty = true;
      if (!row.name) this.$nextTick(() => {
        const inputs = document.querySelectorAll('.wb-env-name input');
        inputs[inputs.length - 1]?.focus();
      });
    },

    async envDiscard() {
      if (this.envDirty && !(await this.confirmDiscard('环境变量修改'))) return;
      this.envLoad();
    },

    envRemove(i) {
      this.envRows = this.envRows.filter((_, idx) => idx !== i);
      this.envDirty = true;
    },

    envMatches(e) {
      const q = this.envQuery.trim().toLowerCase();
      return !q || (e.name + ' ' + e.note + ' ' + (e.secret ? '' : e.value)).toLowerCase().includes(q);
    },

    envIssue(e, rows = this.envRows) {
      if (!e.name.trim()) return e.value ? '缺少名称' : '';
      if (!/^[A-Za-z_][A-Za-z0-9_]*$/.test(e.name.trim())) return '只能用字母、数字、下划线，且不以数字开头';
      if (['PATH', 'HOME', 'SHELL', 'USER'].includes(e.name.trim())) return '系统变量，不建议在这里覆盖';
      if (rows.filter(x => x.name.trim() === e.name.trim()).length > 1) return '名称重复';
      return '';
    },

    async envSave() {
      if (this.envHasIssues || this.savingExports) return;
      this.savingExports = true;
      try {
        const exports = this.envRows.filter(e => e.name.trim()).map(e => ({
          name: e.name.trim(), value: e.value, kind: e.kind, secret: !!e.secret, note: e.note.trim(),
        }));
        await SaveExports(exports);
        await this.loadConfig();
        this.envLoad();
        this.showSuccess('已写入 ~/.zshrc，新开的终端生效');
      } catch (e) { this.showError(`保存失败: ${e}`); }
      finally { this.savingExports = false; }
    },

    // KEY=value lines; tolerates `export`, quotes and comments.
    parseDotenv(text) {
      const out = [];
      for (const raw of String(text || '').split('\n')) {
        const line = raw.trim();
        if (!line || line.startsWith('#')) continue;
        const m = line.match(/^(?:export\s+)?([A-Za-z_][A-Za-z0-9_]*)\s*=\s*(.*)$/);
        if (!m) continue;
        let v = m[2].trim();
        if ((v.startsWith('"') && v.endsWith('"')) || (v.startsWith("'") && v.endsWith("'"))) v = v.slice(1, -1);
        else v = v.replace(/\s+#.*$/, '');
        out.push({ name: m[1], value: v });
      }
      return out;
    },

    envImport() {
      const rows = this.envImportPreview;
      for (const r of rows) {
        const existing = this.envRows.find(e => e.name === r.name && !e._dir);
        const secret = /KEY|TOKEN|SECRET|PASSWORD|PASS/i.test(r.name);
        // Only executable dirs join $PATH; a FOO_DIR=/some/dir is an ordinary variable.
        const binDir = /^(\/|~\/|\$)/.test(r.value) && (/\/s?bin\/?$/.test(r.value) || /BIN$/i.test(r.name));
        if (existing) existing.value = r.value;
        else this.envAdd({ name: r.name, value: r.value, secret, kind: binDir ? 'path' : 'var' });
      }
      this.envDirty = true;
      this.envImportOpen = false;
      this.envImportText = '';
      this.showSuccess(`已导入 ${rows.length} 个变量，确认后保存`);
    },

    envPreview() {
      const rows = this.envRows.filter(e => e.name.trim()).sort((a, b) => a.name.localeCompare(b.name));
      const lines = ['# >>> Hatch managed block >>>'];
      const home = (this.zshrcInfo?.zshrcPath || '').replace(/\/\.zshrc$/, '');
      const expand = v => (home && /^~(\/|$)/.test(v) ? home + v.slice(1) : v);
      for (const e of rows) lines.push(`export ${e.name.trim()}=${this.shellValue(expand(e.value))}`);
      const paths = rows.filter(e => e.kind === 'path').map(e => '$' + e.name.trim());
      if (paths.length) lines.push(`export PATH=${paths.join(':')}:$PATH`);
      lines.push('# <<< Hatch managed block <<<');
      return lines.join('\n');
    },

    // ── Workbench: new script dialog ──────────────────────────────────
    async wbCreateSample(dir = this.scriptDirs[0]?.path || '') {
      if (this.sampleCreating) return;
      this.sampleCreating = true;
      let path;
      try {
        path = await CreateSampleScript(dir);
        delete this.wbDirDiag[dir];
        await this.loadConfig({ basic: true });
        await this.readScriptList();
        const script = this.scriptByPath.get(path);
        if (!script) {
          this.showWarning('已创建示例脚本，请刷新脚本列表后查看');
          return;
        }
        if (this.tab === 'scripts' && await this.wbOpenScript(script, 'run')) {
          this.wbQuery = '';
          this.wbFilter = 'all';
          this.scrollStackedDetail?.('.wb-detail');
        }
        this.showSuccess('已创建示例脚本');
      } catch (e) {
        this.showError(path ? `示例脚本已创建，刷新失败：${e}` : `创建示例脚本失败：${e}`);
      } finally { this.sampleCreating = false; }
    },

    openNewScriptDialog(dir = this.wbCurrent ? this.wbDirOf(this.wbCurrent.path) : this.scriptDirs[0]?.path || '') {
      if (!dir) { this.wbGo('dirs'); this.showError('先添加一个脚本目录'); return; }
      this.newScript = { open: true, dir, filename: '', mode: 'template', template: '', instruction: '', content: '', rendered: '', busy: false, saving: false };
      this.applyScriptTemplate(this.scriptTemplates[0]);
      this.newScriptInitialDir = dir;
    },

    scriptTemplateExt() {
      return this.scriptTemplates.find(t => t.id === this.newScript.template)?.ext || '.sh';
    },

    renderScriptTemplate(t, file) {
      return t.body.replaceAll('{{name}}', file.replace(/\.[^.]+$/, '')).replaceAll('{{file}}', file);
    },

    get newScriptDirty() {
      const ns = this.newScript;
      return !!(ns.filename || ns.dir !== this.newScriptInitialDir || ns.instruction || ns.content !== ns.rendered);
    },

    async closeNewScriptDialog() {
      const ns = this.newScript;
      if (ns.busy || ns.saving) return false;
      if (ns.open && this.newScriptDirty && !(await this.confirmDiscard('新脚本草稿'))) return false;
      ns.open = false;
      return true;
    },

    async applyScriptTemplate(t) {
      const ns = this.newScript;
      if (ns.busy || ns.saving) return;
      if (ns.content && ns.content !== ns.rendered) {
        const confirmed = await this.askConfirm('要用新模板替换当前脚本草稿吗？', { title: '切换脚本模板', confirmText: '替换草稿' });
        if (!confirmed || this.newScript !== ns || !ns.open) return;
      }
      const name = ns.filename.trim();
      if (name && this.scriptTemplates.some(x => name.endsWith(x.ext))) ns.filename = name.replace(/\.[^.]+$/, '') + t.ext;
      ns.template = t.id;
      ns.content = ns.rendered = this.renderScriptTemplate(t, this.newScriptFileName());
    },

    // Final file name: typed name, plus the template extension when it has none.
    newScriptFileName() {
      const name = this.newScript.filename.trim() || 'my-script';
      return /\.[A-Za-z0-9]+$/.test(name) ? name : name + this.scriptTemplateExt();
    },

    async newScriptAIGenerateDraft() {
      const ns = this.newScript;
      if (!this.aiReady || !ns.instruction.trim()) return;
      ns.busy = true;
      try {
        ns.content = await SuggestScriptContent(this.newScriptFileName(), '', ns.instruction);
        ns.rendered = '';
        const py = /^#!.*python/.test(ns.content), js = /^#!.*node/.test(ns.content);
        ns.template = py ? 'python' : js ? 'node' : 'zsh';
      } catch (e) {
        this.showError(`AI 生成失败: ${e}`);
      } finally {
        ns.busy = false;
      }
    },

    async createNewScript() {
      const ns = this.newScript;
      if (ns.saving || ns.busy || !ns.filename.trim() || !ns.dir) return;
      const name = this.newScriptFileName();
      const t = this.scriptTemplates.find(x => x.id === ns.template);
      if (t && ns.mode === 'template' && ns.content === ns.rendered) ns.content = this.renderScriptTemplate(t, name);
      if (name.includes('/') || name.startsWith('.')) { this.showError('文件名不能包含 / 或以 . 开头'); return; }
      ns.saving = true;
      try {
        const path = await CreateScriptFile(ns.dir, name, ns.content);
        await this.scanAll();
        ns.open = false;
        ns.saving = false;
        const s = this.scriptByPath.get(path);
        if (s && await this.wbOpenScript(s, 'run')) this.wbQuery = '';
        this.showSuccess(`已创建 ${name}`);
      } catch (e) {
        this.showError(`创建失败: ${e}`);
      } finally {
        ns.saving = false;
      }
    },

    // ── Global ⌘K command palette ──────────────────────────────────────
    openPalette() {
      if (this.searchOpen) this.closeSearchBar();
      this.palette = { open: true, query: '', index: 0 };
      if (this.moduleOn('scripts') && !this.wbRecentRuns.length) this.loadRecentRuns();
    },

    closePalette() {
      this.palette = { ...this.palette, open: false };
    },

    paletteKey(e) {
      if (e.isComposing || e.keyCode === 229 || this.confirmDialog.open) return;
      if (e.key === 'Enter' && e.target.matches('.wb-palette-input')) {
        e.preventDefault();
        if (!e.repeat) this.paletteExec(this.paletteItems[this.palette.index], e.metaKey);
      } else if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
        e.preventDefault();
        this.paletteMove(e.key === 'ArrowDown' ? 1 : -1);
        if (e.target.closest('.wb-palette-item')) {
          this.$nextTick(() => document.querySelector('.wb-palette-item.active')?.focus({ preventScroll: true }));
        }
      }
    },

    paletteMove(delta) {
      const n = this.paletteItems.length;
      if (!n) return;
      this.palette.index = (this.palette.index + delta + n) % n;
      this.$nextTick(() => document.querySelector('.wb-palette-item.active')?.scrollIntoView({ block: 'nearest' }));
    },

    // Enter runs (when no required input is missing); ⌘Enter / missing args opens the detail page.
    async paletteExec(it, openOnly = false) {
      if (!it || (it.tab && !this.moduleOn(it.tab))) return;
      this.closePalette();
      if (it.kind === 'page') return this.openTab(it.tab, it.page);
      if (it.kind === 'action') {
        switch (it.action) {
          case 'autolaunch': return this.toggleAutoLaunch();
          case 'quit': return this.quitHatch();
          case 'wake':
            await this.hostLoadCaffeinate();
            return this.hostToggleCaffeinate();
          case 'new':
            if (await this.openTab('scripts', 'scripts')) return this.openNewScriptDialog();
            return;
          case 'sample':
            if (await this.openTab('scripts', 'scripts')) return this.wbCreateSample();
            return;
        }
      }
      if (!this.moduleOn('scripts') || !(await this.openTab('scripts', 'scripts'))) return;
      if (!(await this.wbOpenScript(it.script, 'run'))) return;
      this.wbQuery = '';
      if (openOnly) return;
      if (it.kind === 'preset') {
        if (it.script.type !== 'service' || this.presetAction(it.preset)) this.wbRunPreset(it.script, it.preset);
        return;
      }
      if (it.script.type === 'service') return;
      const { missing } = this.wbArgs(it.script);
      if (missing.length) {
        this.$nextTick(() => document.querySelector('.wb-arg input')?.focus());
        return;
      }
      this.wbRun(it.script);
    },

    setupWorkbenchKeys() {
      if (window.__hatchWbKeys) window.removeEventListener('keydown', window.__hatchWbKeys);
      window.__hatchWbKeys = (e) => {
        if (e.defaultPrevented || e.isComposing || e.keyCode === 229 || this.confirmDialog.open) return;
        if (e.metaKey && e.key.toLowerCase() === 'k') {
          if (this.topModal && !this.palette.open) return;
          e.preventDefault();
          if (!e.repeat) this.palette.open ? this.closePalette() : this.openPalette();
          return;
        }
        if (this.topModal || this.searchOpen || this.tab !== 'scripts' || this.wbSubTab !== 'scripts') return;
        if (e.metaKey && e.key === 'Enter' && this.wbPane === 'run' && this.wbCurrent?.type === 'oneshot') {
          e.preventDefault();
          if (!e.repeat) this.wbRun(this.wbCurrent);
        } else if (!e.metaKey && !e.ctrlKey && !e.altKey && !e.shiftKey &&
                   ['ArrowUp', 'ArrowDown'].includes(e.key) &&
                   (e.target.matches?.('.wb-search') || !e.target.closest?.('input, textarea, select, [contenteditable]'))) {
          e.preventDefault();
          if (!e.repeat || (!this.wbCodeDirty && !this.wbFormDirty)) this.wbMoveSelection(e.key === 'ArrowDown' ? 1 : -1);
        }
      };
      window.addEventListener('keydown', window.__hatchWbKeys);
    },

    canReadServiceStatus() {
      return !this.rootDestroyed && !globalThis.document?.hidden && this.modules?.workbench !== false;
    },

    get hasTrackedServices() {
      return this.allScripts.some(script => script.type === 'service') || Object.keys(this.statuses).length > 0;
    },

    servicePollDelay() {
      if (!this.canReadServiceStatus()) return 0;
      if (this.tab === 'scripts' && this.hasTrackedServices) return 3000;
      return Object.values(this.statuses).includes('running') ? 15000 : 0;
    },

    syncServicePolling(immediate = false) {
      if (immediate && this.canReadServiceStatus() && this.hasTrackedServices) {
        return this.refreshStatuses({ invalidate: true });
      }
      if (this.servicePollDelay()) statusPoll?.reschedule();
      else statusPoll?.stop();
    },

    refreshStatuses({ invalidate = false } = {}) {
      if (!this.canReadServiceStatus()) return;
      statusPoll ??= createPoller({
        read: GetAllServiceStatuses,
        apply: next => {
          const statuses = next || {};
          const current = this.statuses;
          const paths = Object.keys(statuses);
          if (paths.length !== Object.keys(current).length || paths.some(path => statuses[path] !== current[path])) {
            this.statuses = statuses;
          }
        },
        delay: () => this.servicePollDelay(),
      });
      return statusPoll.refresh({ invalidate });
    },

    clearManualRunEggFx() {
      manualRunEggFx.clear();
    },

    trackScriptRun(path, id, active) {
      const runs = activeRuns.get(path) || new Set();
      if (active) runs.add(id);
      else runs.delete(id);
      if (runs.size) activeRuns.set(path, runs);
      else activeRuns.delete(path);
      const next = { ...this.runningSet };
      if (runs.size) next[path] = true;
      else delete next[path];
      this.runningSet = next;
    },

    onScriptDone({ id, exitCode, scriptPath }) {
      this.flushScriptLogs();
      const path = scriptPath || scriptEventPath(id);
      const generation = manualRunEggFx.get(id);
      const manual = manualRunEggFx.delete(id);
      if (manual && exitCode === 0 && generation === this.moduleEggFxGeneration) {
        this.triggerModuleEggFx?.('workbench', 280);
      }
      this.trackScriptRun(path, id, false);
      this.scriptExitCodes = { ...this.scriptExitCodes, [path]: exitCode };
      this.loadRecentRuns({ afterWrite: true });
      if (this.historyTarget?.path === path && this.wbPane === 'history') {
        this.openHistory(this.historyTarget, { refresh: true });
      }
    },

    onScriptStatus({ id: eventID, status, scriptPath }) {
      const id = scriptPath || scriptEventPath(eventID);
      if (id !== eventID) {
        this.trackScriptRun(id, eventID, status === 'running');
        return;
      }
      const type = this.scriptByPath.get(id)?.type;
      if (!type && !scriptListKnown) {
        earlyStatuses.set(id, status);
        return;
      }
      if (type === 'oneshot' || this.runningSet[id]) {
        this.trackScriptRun(id, eventID, status === 'running');
        return;
      }
      this.statuses = { ...this.statuses, [id]: status };
      this.syncServicePolling(true);
    },

    queueScriptLog({ id, line, stream, scriptPath }) {
      if (this.rootDestroyed) return;
      const path = scriptPath || scriptEventPath(id);
      let bytes = byteLength(line) + 1;
      if (bytes > LOG_SCRIPT_BYTES) {
        line = line.slice(-Math.floor(LOG_SCRIPT_BYTES / 4) + 1);
        bytes = byteLength(line) + 1;
      }
      const entry = { key: ++logSequence, path, line, stream, bytes };
      let bucket = logScripts.get(path);
      if (!bucket) logScripts.set(path, bucket = { rows: new Set(), bytes: 0 });
      bucket.rows.add(entry);
      bucket.bytes += bytes;
      logOrder.add(entry);
      logBytes += bytes;
      const selected = this.wbSelected;
      if (path === selected) activeLogDirty = true;
      while (bucket.bytes > LOG_SCRIPT_BYTES || bucket.rows.size > LOG_SCRIPT_LINES) {
        removeLog(bucket.rows.values().next().value);
      }
      while (logBytes > LOG_TOTAL_BYTES) {
        const oldest = logOrder.values().next().value;
        if (oldest.path === selected) activeLogDirty = true;
        removeLog(oldest);
      }
      logTimer ??= setTimeout(() => this.flushScriptLogs(), 40);
    },

    activeLogPanel(path) {
      if (this.rootDestroyed || globalThis.document?.hidden || this.tab !== 'scripts' ||
          this.wbSubTab !== 'scripts' || this.wbPane !== 'run' || this.wbSelected !== path) return;
      return document.getElementById('log-' + this.safeId(path));
    },

    flushScriptLogs() {
      clearTimeout(logTimer);
      logTimer = undefined;
      if (!activeLogDirty) return;
      activeLogDirty = false;
      const path = this.wbSelected;
      const panel = this.activeLogPanel(path);
      const follow = panel && panel.scrollHeight - panel.scrollTop - panel.clientHeight <= 48;
      this.wbLogRows = bufferedLogs(path);
      if (follow) this.$nextTick(() => {
        if (this.activeLogPanel(path) === panel) panel.scrollTop = panel.scrollHeight;
      });
    },

    destroyWorkbench() {
      statusPoll?.stop();
      reads.clear();
      earlyStatuses.clear();
      activeRuns.clear();
      this.closeHistory();
      clearTimeout(logTimer);
      logTimer = undefined;
      logOrder.clear();
      logScripts.clear();
      activeLogDirty = false;
      logBytes = 0;
      this.wbLogRows = emptyLogs;
    },

    async serviceAction(script, action, args = []) {
      const id = script.path;
      this.queueScriptLog({ id, line: `[hatch] ${action}…`, stream: 'stdout' });
      statusPoll?.stop();
      try {
        await ServiceAction(id, action, args);
        this.queueScriptLog({ id, line: `[hatch] ${action} OK`, stream: 'stdout' });
      } catch (e) {
        this.queueScriptLog({ id, line: `[hatch] ${action} error: ${e}`, stream: 'stderr' });
        this.showError(`${action} 失败: ${e}`);
      } finally {
        await this.refreshStatuses({ invalidate: true });
      }
    },

    logLines(path) { return path === this.wbSelected ? this.wbLogRows : bufferedLogs(path); },

    presetAction(preset) {
      const action = this.splitArgs(preset?.args || '')[0] || '';
      return ['start', 'stop', 'restart'].includes(action) ? action : '';
    },

    presetButtonLabel(preset) {
      const action = this.presetAction(preset);
      const prefix = action === 'start' ? '▶ ' : action === 'stop' ? '■ ' : action === 'restart' ? '↺ ' : '🔖 ';
      return prefix + (preset?.name || preset?.args || '预设');
    },

    presetClass(preset) {
      const action = this.presetAction(preset);
      return {
        'preset-action-btn': !!action,
        'preset-start': action === 'start',
        'preset-stop': action === 'stop',
        'preset-restart': action === 'restart',
      };
    },

    isPresetDisabled(script, preset) {
      const action = this.presetAction(preset);
      if (action) return false;
      return !!this.runningSet[script.path];
    },

    clearLog(path) {
      for (const entry of logScripts.get(path)?.rows || []) removeLog(entry);
      if (path === this.wbSelected) {
        activeLogDirty = false;
        this.wbLogRows = emptyLogs;
      }
      delete this.scriptExitCodes[path];
      this.scriptExitCodes = { ...this.scriptExitCodes };
    },

    // ── Settings ───────────────────────────────────────────────────────
    async wbPickScriptDirectory() {
      const form = this.newDir;
      try {
        const path = await PickDirectory('选择脚本目录', form.path);
        if (path && this.newDir === form) form.path = path;
      } catch (e) { this.showError(`选择脚本目录失败：${e}`); }
    },

    wbShowDirDiagnosis(path) {
      this.wbDirDiagPath = path;
      return this.wbDiagnoseDir(path, { force: true });
    },

    async wbDiagnoseDir(path, { force = false } = {}) {
      if (this.wbDirDiagBusy[path] || (!force && (this.wbDirDiag[path] || this.wbDirDiagError[path]))) return;
      this.wbDirDiagBusy[path] = true;
      delete this.wbDirDiagError[path];
      try {
        this.wbDirDiag[path] = await DiagnoseScriptDir(path);
      } catch (e) {
        delete this.wbDirDiag[path];
        this.wbDirDiagError[path] = `无法检查目录：${e}`;
      } finally { this.wbDirDiagBusy[path] = false; }
    },

    async wbMakeDirScriptsExecutable(path) {
      const candidates = this.wbDirDiag[path]?.nonExecCandidates;
      if (this.wbChmodBusy[path] || this.wbDirDiagBusy[path] || !candidates?.length) return;
      const batch = candidates.map(candidate => ({ ...candidate }));
      const names = batch.slice(0, 5).map(c => this.baseName(c.path)).join('、');
      this.wbChmodBusy[path] = true;
      try {
        if (!(await this.askConfirm(
          `为「${path}」中的 ${batch.length} 个脚本添加执行权限？\n${names}${batch.length > 5 ? '…' : ''}\n仅添加当前用户执行位（chmod u+x）。`,
          { title: '确认添加执行权限', confirmText: '添加权限' },
        ))) return;
        try {
          const count = await MakeScriptsExecutable(batch);
          this.showSuccess(`已为 ${count} 个脚本添加执行权限`);
        } catch (e) { this.showError(`添加执行权限失败：${e}`); }
        // A write can partially succeed. Re-read both views even when it reports an error.
        await Promise.all([this.scanAll(), this.wbDiagnoseDir(path, { force: true })]);
      } finally {
        this.wbChmodBusy[path] = false;
      }
    },

    async addDirectory() {
      if (!this.newDir.path) return;
      try {
        await AddDirectory(this.newDir.path, '', true);
        await this.loadConfig();
        await this.scanAll();
        this.newDir = { path: '' };
        this.showSuccess('目录已添加');
      } catch (e) { this.showError(`添加目录失败: ${e}`);   }
    },

    async removeDirectory(path) {
      if (!(await this.askConfirm(`移除目录「${path}」？\n脚本文件不会被删除，但该目录的导出与 Hatch 中的配置会被移除。`, { title: '确认移除', confirmText: '移除' }))) return;
      try {
        await RemoveDirectory(path);
        if (this.wbDirDiagPath === path) this.wbDirDiagPath = '';
        delete this.wbDirDiag[path];
        delete this.wbDirDiagError[path];
        await this.loadConfig();
        await this.scanAll();
        this.showSuccess('目录已移除');
      } catch (e) { this.showError(`移除目录失败: ${e}`);   }
    },

    startInlineExport(dir) {
      const seg = dir.path.split('/').filter(Boolean).pop() || '';
      this.inlineExportName = dir.exportName || seg.replace(/[^a-zA-Z0-9_]/g, '_').toUpperCase();
      this.inlineExportDir = dir.path;
      this.$nextTick(() => {
        const el = document.querySelector('.inline-export-input');
        if (el) { el.focus(); el.select(); }
      });
    },

    cancelInlineExport() {
      this.inlineExportDir = null;
      this.inlineExportName = '';
    },

    get inlineExportIssue() {
      if (!this.inlineExportDir) return '';
      const dir = this.scriptDirs.find(d => d.path === this.inlineExportDir);
      const row = { name: this.inlineExportName, value: this.inlineExportDir };
      const rows = (this.cfg.exports || []).filter(e => e.name !== dir?.exportName);
      return this.envIssue(row, [...rows, row]);
    },

    async confirmInlineExport() {
      if (!this.inlineExportDir || this.inlineExportIssue || this.inlineExportSaving) return;
      const name = this.inlineExportName.trim();
      this.inlineExportSaving = true;
      try {
        await UpdateDirectoryExport(this.inlineExportDir, name);
        await this.loadConfig();
        this.inlineExportDir = null;
        this.inlineExportName = '';
        this.showSuccess(`$${name} 已写入 ~/.zshrc`);
      } catch (e) { this.showError(`设置导出失败: ${e}`); }
      finally { this.inlineExportSaving = false; }
    },

    async clearExport(dir) {
      if (!(await this.askConfirm(`取消「${dir.path}」的路径导出？\n会从 ~/.zshrc 的 Hatch 区块中移除该导出。`, { title: '取消路径导出', confirmText: '取消导出' }))) return;
      try {
        await UpdateDirectoryExport(dir.path, '');
        await this.loadConfig();
        this.showSuccess('路径导出已取消');
      } catch (e) { this.showError(`取消导出失败: ${e}`);   }
    },

    shellValue(value) {
      const text = String(value || '');
      if (!text) return '""';
      return /^[A-Za-z0-9/._\-+:]+$/.test(text) ? text : this.shellSingleQuote(text);
    },

    shellSingleQuote(value) {
      return "'" + String(value).replaceAll("'", "'\\''") + "'";
    },

    // v1.1: Run history.
    async openHistory(script, { refresh = false } = {}) {
      if (!refresh || this.historyTarget?.path !== script.path) this.closeHistory();
      const version = ++historyVersion;
      this.historyTarget = script;
      this.historyLoading = true;
      try {
        const records = await ListRuns(script.path);
        if (historyVersion === version) this.historyRecords = records || [];
      } catch (e) {
        if (historyVersion === version) this.showError(`加载历史失败: ${e}`);
      } finally {
        if (historyVersion === version) this.historyLoading = false;
      }
    },
    closeHistoryLog() {
      historyLogVersion++;
      this.historyOpenId = null;
      this.historyLogText = '';
      this.historyLogOffset = 0;
      this.historyLogMore = false;
      this.historyLogBusy = false;
      this.historyLogError = '';
    },
    closeHistory() {
      historyVersion++;
      this.historyTarget = null;
      this.historyRecords = [];
      this.historyLoading = false;
      this.closeHistoryLog();
    },
    viewHistoryLog(r) {
      const wasOpen = this.historyOpenId === r.id;
      this.closeHistoryLog();
      if (wasOpen || !this.historyTarget) return;
      this.historyOpenId = r.id;
      return this.loadHistoryLogChunk();
    },
    async loadHistoryLogChunk() {
      const path = this.historyTarget?.path;
      const id = this.historyOpenId;
      if (!path || !id || this.historyLogBusy) return;
      const version = historyLogVersion;
      const current = () => version === historyLogVersion && this.historyTarget?.path === path && this.historyOpenId === id;
      this.historyLogBusy = true;
      this.historyLogError = '';
      try {
        const offset = this.historyLogOffset;
        const chunk = await GetRunLogChunk(path, id, offset, 65536);
        if (!current()) return;
        this.historyLogText += chunk.content || '';
        this.historyLogOffset = chunk.nextOffset;
        this.historyLogMore = !chunk.eof && chunk.nextOffset > offset;
      } catch (e) {
        if (current()) this.historyLogError = `读取失败: ${e}`;
      } finally {
        if (current()) this.historyLogBusy = false;
      }
    },
    async deleteHistory(r) {
      const path = this.historyTarget?.path;
      if (!path || !(await this.askConfirm('删除这条运行记录及其日志？此操作不可撤销。'))) return;
      try {
        await DeleteRun(path, r.id);
        this.loadRecentRuns({ afterWrite: true });
        if (this.historyTarget?.path !== path) return;
        if (this.historyOpenId === r.id) this.closeHistoryLog();
        this.historyRecords = this.historyRecords.filter(x => x.id !== r.id);
        if (this.historyLoading) this.openHistory(this.historyTarget, { refresh: true });
      } catch (e) {
        this.showError(`删除失败: ${e}`);
      }
    },
    rerunFromHistory(r) {
      const script = this.scriptByPath.get(this.historyTarget?.path);
      if (!script) return;
      this.wbOpenPane('run');
      this.wbRun(script, r.args || []);
    },

    addEnvPair() {
      if (!this.editForm.envPairs) this.editForm.envPairs = [];
      this.editForm.envPairs = [...this.editForm.envPairs, { key: '', value: '' }];
    },
    removeEnvPair(i) {
      this.editForm.envPairs = this.editForm.envPairs.filter((_, idx) => idx !== i);
    },

    removePreset(i) {
      this.editForm.presets = this.editForm.presets.filter((_, idx) => idx !== i);
    },

    langIcon(lang) {
      return { python: '🐍', shell: '🐚', ruby: '💎', node: '🟩', binary: '⚙️' }[lang] || '📄';
    },

    cmdLabel(cmd) {
      return {
        start:   '▶ start',
        stop:    '■ stop',
        restart: '↺ restart',
        reload:  '↺ reload',
        status:  '? status',
      }[cmd] || cmd;
    },

    // List subtitle: description, else the file name when it differs from the
    // display name, else the kind of file — never the name repeated.
    wbItemSub(s) {
      if (s.desc) return s.desc;
      const file = this.baseName(s.path);
      if (file !== s.name) return file;
      const lang = { shell: 'Shell 脚本', python: 'Python 脚本', ruby: 'Ruby 脚本', node: 'Node 脚本', binary: '可执行文件' }[s.language];
      return lang || '脚本';
    },

    // Shell-like split: whitespace separates, '…' and "…" group, \ escapes.
    splitArgs(raw) {
      const out = [];
      let cur = '', quote = '', has = false;
      const text = String(raw || '');
      for (let i = 0; i < text.length; i++) {
        const c = text[i];
        if (quote) {
          if (c === quote) quote = '';
          else if (c === '\\' && quote === '"' && i + 1 < text.length) cur += text[++i];
          else cur += c;
        } else if (c === '"' || c === "'") { quote = c; has = true; }
        else if (c === '\\' && i + 1 < text.length) { cur += text[++i]; has = true; }
        else if (/\s/.test(c)) { if (has || cur) out.push(cur); cur = ''; has = false; }
        else { cur += c; has = true; }
      }
      if (has || cur) out.push(cur);
      return out;
    },

    // Safe DOM id from a path (avoids btoa encoding issues)
    safeId(path) {
      return path.replace(/[^a-zA-Z0-9]/g, '_');
    },

    normalizePresetList(presets) {
      return (presets || [])
        .map(p => ({
          name: String(p?.name ?? p?.Name ?? '').trim(),
          args: String(p?.args ?? p?.Args ?? '').trim(),
        }))
        .filter(p => p.name || p.args)
        .map(p => ({ ...p, name: p.name || p.args }));
    },

    normalizedPresets(script) {
      return this.normalizePresetList(script?.presets || script?.Presets || []);
    },
  };
}
