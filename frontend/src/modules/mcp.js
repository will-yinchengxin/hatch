import {
  ApplyMCP,
  CopyMCPEntry,
  DiscardLegacyMCP,
  GetMCPCatalog,
  GetMCPInventory,
  LookupMCPRegistry,
  ParseMCPInput,
  PreviewMCPApply,
  ProbeMCP,
  ProbeMCPBatch,
  RemoveMCPEntry,
  SearchMCPRegistry,
  SetMCPDisabledTools,
  SetMCPEnabled,
} from '../api.js';

export function mcpState() {
  return {
    // MCP (live view of Claude Code / Codex config)
    mcpInventory: null,      // GetMCPInventory result: { rows, projects, sources, legacy, cliIncluded }
    mcpCatalog: [],
    mcpLoading: false,
    mcpCLILoading: false,
    mcpLoadRequest: null,
    mcpProbingAll: false,
    mcpProbeProgress: { done: 0, total: 0 },
    mcpSearch: '',
    mcpFilter: 'all',        // all | claude | codex | antigravity | drift | off | readonly
    mcpExpanded: {},         // { name: true }
    mcpBusy: {},             // { "name|locationKey|op": true }
    mcpAddSnapshot: '',
    mcpAdd: null,            // add / edit / copy drawer state

    // ── MCP ───────────────────────────────────────────────────────────
    // Claude Code / Codex config files are the source of truth; the page shows
    // GetMCPInventory rows (one per server name, one entry per location) and
    // every write goes through preview → apply.
    async loadMCP(includeCLI = false, { afterWrite = false } = {}) {
      if (this.mcpLoadRequest && !afterWrite) return;
      // A scan started before a write may still return the old inventory.
      while (this.mcpLoadRequest) await this.mcpLoadRequest;
      this.mcpLoadRequest = this.scanMCP(includeCLI);
      try {
        return await this.mcpLoadRequest;
      } finally {
        this.mcpLoadRequest = null;
      }
    },

    async scanMCP(includeCLI) {
      if (includeCLI) this.mcpCLILoading = true; else this.mcpLoading = true;
      try {
        const [inv, catalog] = await Promise.all([
          GetMCPInventory(includeCLI),
          this.mcpCatalog.length ? Promise.resolve(this.mcpCatalog) : GetMCPCatalog(),
        ]);
        this.mcpInventory = inv || { rows: [], projects: [], sources: [] };
        this.mcpCatalog = catalog || [];
        return true;
      } catch (e) {
        this.showError(`读取 MCP 配置失败: ${e}`);
        return false;
      } finally {
        this.mcpLoading = false;
        this.mcpCLILoading = false;
      }
    },

    mcpBusyKey(name, key, op) { return `${name}|${key}|${op}`; },
    mcpIsBusy(name, key, op) { return !!this.mcpBusy[this.mcpBusyKey(name, key, op)]; },
    async mcpRun(name, key, op, fn) {
      const k = this.mcpBusyKey(name, key, op);
      if (this.mcpBusy[k]) return;
      this.mcpBusy = { ...this.mcpBusy, [k]: true };
      try { return await fn(); }
      finally { const b = { ...this.mcpBusy }; delete b[k]; this.mcpBusy = b; }
    },

    toggleMCPRow(name) {
      this.mcpExpanded = { ...this.mcpExpanded, [name]: !this.mcpExpanded[name] };
    },

    mcpSummary(spec) {
      if (!spec) return '';
      if (spec.transport === 'stdio') return [spec.command, ...(spec.args || [])].join(' ');
      return spec.url || '';
    },

    mcpEntryState(e) {
      if (e.stale) return { cls: 'mcp-chip-stale', text: '目录已不存在' };
      if (e.readOnly) return { cls: 'mcp-chip-ro', text: '只读' };
      if (e.parked) return { cls: 'mcp-chip-off', text: '已停用' };
      return e.enabled ? { cls: 'mcp-chip-on', text: '启用' } : { cls: 'mcp-chip-off', text: '已停用' };
    },

    mcpProbeClass(p) {
      if (!p) return 'mcp-probe-none';
      return { ok: 'mcp-probe-ok', failed: 'mcp-probe-fail', timeout: 'mcp-probe-fail', auth_required: 'mcp-probe-auth' }[p.status] || 'mcp-probe-none';
    },

    mcpProbeLabel(p) {
      if (!p) return '未测试';
      return { ok: `✓ ${(p.tools || []).length} 个工具`, failed: '✕ 失败', timeout: '✕ 超时', auth_required: '需授权', unsupported: '不支持探测' }[p.status] || p.status;
    },

    async setMCPEntryEnabled(row, e, enabled) {
      await this.mcpRun(row.name, e.locationKey, 'toggle', async () => {
        try {
          await SetMCPEnabled(row.name, e.locationKey, enabled);
          this.showSuccess(`「${row.name}」已在 ${e.label} ${enabled ? '启用' : '停用（配置已保留，可随时恢复）'}`);
        } catch (err) {
          this.showError(`切换失败: ${err}`);
        }
        await this.loadMCP(false, { afterWrite: true });
      });
    },

    async probeMCPEntry(row, e, quiet = false) {
      if (this.mcpProbingAll) return;
      return this.mcpRun(row.name, e.locationKey, 'probe', async () => {
        try {
          const res = await ProbeMCP(row.name, e.locationKey);
          if (!quiet) {
            if (res.status === 'ok') this.showSuccess(`「${row.name}」${res.summary}`);
            else this.showError(`「${row.name}」@${e.label}：${res.summary}`);
          }
          this.patchMCPProbe(row.name, e.locationKey, res);
          return res;
        } catch (err) {
          if (!quiet) this.showError(`测试失败: ${err}`);
        }
      });
    },

    patchMCPProbe(name, key, res) {
      const inv = this.mcpInventory;
      if (!inv) return;
      const rows = inv.rows.map(r => r.name !== name ? r : {
        ...r, entries: r.entries.map(x => x.locationKey === key ? { ...x, probe: res } : x),
      });
      this.mcpInventory = { ...inv, rows };
    },

    async probeAllMCP() {
      if (this.mcpProbingAll || this.mcpLoading || this.mcpCLILoading ||
          Object.keys(this.mcpBusy).some(key => key.endsWith('|probe'))) return;
      const targets = new Set();
      const filterByClient = this.skillClients.some(client => client.id === this.mcpFilter);
      for (const row of this.filteredMCPRows) {
        for (const entry of row.entries) {
          const clientMatches = !filterByClient || entry.location.client === this.mcpFilter;
          if (clientMatches && !entry.readOnly && !entry.stale && entry.enabled) {
            targets.add(`${row.name}|${entry.locationKey}`);
          }
        }
      }
      const keys = [...targets];
      if (!keys.length) { this.showError('没有可测试的已启用 MCP'); return; }
      return this.probeMCPKeys(keys);
    },

    async probeMCPKeys(keys, { quiet = false } = {}) {
      if (this.mcpProbingAll) return;
      this.mcpProbeProgress = { done: 0, total: keys.length };
      this.mcpProbingAll = true;
      try {
        const results = await ProbeMCPBatch(keys);
        const inventory = this.mcpInventory;
        if (inventory) {
          this.mcpInventory = {
            ...inventory,
            rows: inventory.rows.map(row => ({
              ...row,
              entries: row.entries.map(entry => {
                const probe = results?.[`${row.name}|${entry.locationKey}`];
                return probe ? { ...entry, probe } : entry;
              }),
            })),
          };
        }
        this.mcpProbeProgress.done = keys.length;
        if (!quiet) {
          const failures = keys.filter(key => results?.[key]?.status !== 'ok').length;
          if (failures) this.showError(`已测试 ${keys.length} 项，${failures} 项未通过`);
          else this.showSuccess(`已测试 ${keys.length} 项，全部连接成功`);
        }
      } catch (error) {
        this.showError(`批量测试失败: ${error}`);
      } finally { this.mcpProbingAll = false; }
    },

    async removeMCPEntry(row, e) {
      const extra = e.location.scope === 'project' ? '\n这会修改项目内共享的配置文件。' : '';
      if (!(await this.askConfirm(`从 ${e.label} 删除 MCP「${row.name}」？\n文件：${e.file || ''}${extra}`))) return;
      await this.mcpRun(row.name, e.locationKey, 'remove', async () => {
        try {
          await RemoveMCPEntry(row.name, e.locationKey);
          this.showSuccess(`已从 ${e.label} 删除「${row.name}」`);
        } catch (err) {
          this.showError(`删除失败: ${err}`);
        }
        await this.loadMCP(false, { afterWrite: true });
      });
    },

    // Drift fix: copy one location's version over every other writable one.
    async syncMCPFrom(row, e) {
      const targets = row.entries.filter(x => !x.readOnly && !x.stale && x.locationKey !== e.locationKey);
      if (!targets.length) return;
      const labels = targets.map(x => x.label).join('、');
      if (!(await this.askConfirm(`以 ${e.label} 的配置为准，覆盖 ${labels} 中的「${row.name}」？\n各位置独有的扩展字段（如 Codex 工具审批）会保留。`, { title: '同步配置', confirmText: '同步', danger: false }))) return;
      await this.mcpRun(row.name, e.locationKey, 'sync', async () => {
        try {
          await CopyMCPEntry(row.name, e.locationKey, targets.map(x => x.locationKey));
          this.showSuccess(`已用 ${e.label} 的配置同步「${row.name}」`);
        } catch (err) {
          this.showError(`同步失败: ${err}`);
        }
        await this.loadMCP(false, { afterWrite: true });
      });
    },

    mcpDisabledTools(e) {
      return (e?.spec?.extra?.disabled_tools || []).map(String);
    },

    async toggleMCPTool(row, e, tool, on) {
      const set = new Set(this.mcpDisabledTools(e));
      on ? set.delete(tool) : set.add(tool);
      await this.mcpRun(row.name, e.locationKey, 'tools', async () => {
        try {
          await SetMCPDisabledTools(row.name, e.locationKey, [...set]);
          this.showSuccess(`Codex 已${on ? '启用' : '禁用'}工具 ${tool}`);
        } catch (err) {
          this.showError(`保存失败: ${err}`);
        }
        await this.loadMCP(false, { afterWrite: true });
      });
    },

    async discardLegacyMCP(d) {
      if (!(await this.askConfirm(`丢弃旧版 Hatch 注册表中的「${d.name}」？它从未写入 Claude / Codex，丢弃后不可恢复。`, { title: '丢弃旧条目', confirmText: '丢弃' }))) return;
      try {
        await DiscardLegacyMCP(d.name);
        await this.loadMCP(false, { afterWrite: true });
      } catch (err) { this.showError(`丢弃失败: ${err}`); }
    },

    // ── MCP add / edit drawer ─────────────────────────────────────────
    blankMCPForm() {
      return { name: '', title: '', description: '', transport: 'stdio', command: '', argsRaw: '', cwd: '', url: '', envRows: [], headerRows: [], bearerTokenEnvVar: '', startupTimeoutSec: 0, toolTimeoutSec: 0, extra: null, sourceClient: '', origin: 'manual', notes: [], homepage: '', variant: '' };
    },

    openMCPAdd(tab = 'paste') {
      if (!this.mcpInventory) this.loadMCP();
      this.mcpAdd = {
        open: true, mode: 'add', tab, editKey: '',
        pasteText: '', parsing: false, parseNotes: [],
        registryQuery: '', registryHits: [], registryBusy: false, registryLooked: false,
        drafts: [], draftIdx: 0,
        form: this.blankMCPForm(),
        targets: { 'claude:user': this.mcpFilter !== 'antigravity', 'codex:user': false, 'antigravity:user': this.mcpFilter === 'antigravity' },
        project: '', projectLocal: false, projectShared: false, projectCodex: false, projectAntigravity: false,
        plan: null, previewSeq: 0, previewSnapshot: '', previewing: false, applying: false, reveal: {},
      };
      this.mcpAddSnapshot = this.mcpDraftSnapshot();
    },

    openMCPEdit(row, e) {
      this.openMCPAdd('form');
      this.mcpAdd.mode = 'edit';
      this.mcpAdd.editKey = e.locationKey;
      this.mcpAdd.editLabel = e.label;
      this.mcpAdd.form = this.mcpFormFromDraft({ name: row.name, spec: e.spec, sourceClient: e.location.client === 'desktop' ? 'claude' : e.location.client, origin: 'edit' });
      this.mcpAddSnapshot = this.mcpDraftSnapshot();
    },

    openMCPCopy(row, e) {
      this.openMCPAdd('form');
      this.mcpAdd.form = this.mcpFormFromDraft({ name: row.name, spec: e.spec, sourceClient: e.location.client === 'desktop' ? 'claude' : e.location.client, origin: 'copy:' + e.locationKey });
      this.mcpAdd.targets = { 'claude:user': false, 'codex:user': false, 'antigravity:user': false };
      this.mcpAdd.copyFrom = e.label;
      this.mcpAddSnapshot = this.mcpDraftSnapshot();
    },

    openMCPLegacy(d) {
      this.openMCPAdd('form');
      this.loadMCPDrafts([d]);
      this.mcpAdd.form.origin = 'legacy';
    },

    mcpDraftSnapshot() {
      const a = this.mcpAdd;
      return JSON.stringify([a.form, a.targets, a.project, a.projectLocal, a.projectShared,
        a.projectCodex, a.projectAntigravity, a.pasteText, a.drafts]);
    },

    get mcpAddDirty() {
      return !!this.mcpAdd && (!!this.mcpAdd.plan || this.mcpDraftSnapshot() !== this.mcpAddSnapshot);
    },

    async closeMCPAdd() {
      if (this.mcpAdd?.applying || this.mcpAdd?.previewing) return false;
      if (this.mcpAddDirty && !(await this.confirmDiscard('MCP 草稿'))) return false;
      this.mcpAdd = null;
      return true;
    },

    mcpFormFromDraft(d) {
      const spec = d.spec || {};
      const inputs = {};
      for (const i of d.inputs || []) inputs[i.kind + ':' + i.key] = i;
      const rows = (map, kind) => Object.keys(map || {}).sort().map(k => {
        const i = inputs[kind + ':' + k] || {};
        let value = map[k] ?? '';
        // README placeholders ("YOUR_API_KEY", "<token>") must not count as filled.
        const bare = String(value).replace(/^Bearer\s*/, '');
        if (i.key && /^(<.*>|your[-_ ].*|xxx+|\.\.\.|changeme|todo|replace[-_ ]?me)$/i.test(bare)) value = String(value).startsWith('Bearer ') ? 'Bearer ' : '';
        return { key: k, value, secret: !!i.secret, required: !!i.required, desc: i.description || (bare && value !== map[k] ? bare : '') };
      });
      return {
        ...this.blankMCPForm(),
        name: d.name || '', title: d.title || '', description: d.description || '', variant: d.variant || '',
        transport: spec.transport || 'stdio', command: spec.command || '', argsRaw: (spec.args || []).join('\n'),
        cwd: spec.cwd || '', url: spec.url || '', envRows: rows(spec.env, 'env'), headerRows: rows(spec.headers, 'header'),
        bearerTokenEnvVar: spec.bearerTokenEnvVar || '', startupTimeoutSec: spec.startupTimeoutSec || 0, toolTimeoutSec: spec.toolTimeoutSec || 0,
        extra: spec.extra || null, sourceClient: d.sourceClient || '', origin: d.origin || 'manual', notes: d.notes || [], homepage: d.homepage || '',
      };
    },

    loadMCPDrafts(drafts, scope = '') {
      if (!this.mcpAdd || !drafts?.length) return;
      this.mcpAdd.drafts = drafts;
      this.selectMCPDraft(0);
      const hint = scope || drafts[0].scope;
      if (drafts[0].sourceClient === 'antigravity' && !this.mcpLegacyTransport) {
        this.mcpAdd.targets = { 'claude:user': false, 'codex:user': false, 'antigravity:user': true };
      } else if (hint === 'user') {
        this.mcpAdd.targets = { 'claude:user': true, 'codex:user': false, 'antigravity:user': false };
      }
    },

    selectMCPDraft(i) {
      const d = this.mcpAdd.drafts[i];
      if (!d) return;
      this.mcpAdd.draftIdx = i;
      this.mcpAdd.form = this.mcpFormFromDraft(d);
      this.onMCPTransportChange();
    },

    get mcpLegacyTransport() {
      return ['sse', 'ws'].includes(this.mcpAdd?.form.transport);
    },

    invalidateMCPPreview() {
      const a = this.mcpAdd;
      a.previewSeq++;
      a.previewing = false;
      a.plan = null;
      a.previewSnapshot = '';
    },

    onMCPTransportChange() {
      const a = this.mcpAdd;
      this.invalidateMCPPreview();
      if (!this.mcpLegacyTransport) return;
      a.targets['codex:user'] = false;
      a.targets['antigravity:user'] = false;
      a.projectCodex = false;
      a.projectAntigravity = false;
    },

    async parseMCPPaste() {
      const a = this.mcpAdd;
      if (!a || !a.pasteText.trim()) { this.showError('请先粘贴内容'); return; }
      const seq = a.previewSeq;
      a.parsing = true;
      try {
        const res = await ParseMCPInput(a.pasteText);
        if (this.mcpAdd !== a || seq !== a.previewSeq || a.applying) return;
        a.parseNotes = res.notes || [];
        this.loadMCPDrafts(res.drafts || []);
        a.tab = 'form';
      } catch (err) {
        this.showError(`${err}`);
      } finally { a.parsing = false; }
    },

    pickMCPCatalog(item) {
      const d = { name: item.id, title: item.title, description: item.description, spec: item.spec, inputs: item.inputs, origin: 'catalog:' + item.id, notes: item.notes, homepage: item.homepage };
      this.loadMCPDrafts([d]);
      this.mcpAdd.tab = 'form';
      if (item.registryName) this.mcpAdd.form.notes = [...(this.mcpAdd.form.notes || []), `Registry 名称：${item.registryName}（可在 Registry 页签获取最新版本信息）`];
    },

    async searchMCPRegistry() {
      const a = this.mcpAdd;
      const q = (a?.registryQuery || '').trim();
      if (!q) return;
      a.registryBusy = true;
      try {
        if (/^[a-zA-Z0-9-]+(\.[a-zA-Z0-9-]+)+\/[a-zA-Z0-9._-]+$/.test(q)) {
          await this.lookupMCPRegistry(q);
          return;
        }
        a.registryHits = (await SearchMCPRegistry(q)) || [];
        a.registryLooked = true;
      } catch (err) {
        this.showError(`${err}`);
      } finally { a.registryBusy = false; }
    },

    async lookupMCPRegistry(name) {
      const a = this.mcpAdd;
      const seq = a.previewSeq;
      a.registryBusy = true;
      try {
        const drafts = await LookupMCPRegistry(name);
        if (this.mcpAdd !== a || seq !== a.previewSeq || a.applying) return;
        this.loadMCPDrafts(drafts || []);
        a.tab = 'form';
      } catch (err) {
        this.showError(`${err}`);
      } finally { a.registryBusy = false; }
    },

    addMCPFormRow(kind) {
      const f = this.mcpAdd?.form;
      if (!f) return;
      this.invalidateMCPPreview();
      f[kind] = [...(f[kind] || []), { key: '', value: '', secret: false, required: false, desc: '' }];
    },

    removeMCPFormRow(kind, idx) {
      const f = this.mcpAdd?.form;
      if (!f) return;
      this.invalidateMCPPreview();
      f[kind] = f[kind].filter((_, i) => i !== idx);
    },

    mcpSpecFromForm() {
      const f = this.mcpAdd.form;
      const toMap = rows => {
        const out = {};
        for (const r of rows || []) { const k = (r.key || '').trim(); if (k) out[k] = r.value ?? ''; }
        return out;
      };
      const spec = { transport: f.transport };
      if (f.transport === 'stdio') {
        spec.command = (f.command || '').trim();
        spec.args = (f.argsRaw || '').split('\n').map(s => s.trim()).filter(Boolean);
        spec.cwd = (f.cwd || '').trim();
        spec.env = toMap(f.envRows);
      } else {
        spec.url = (f.url || '').trim();
        spec.headers = toMap(f.headerRows);
        spec.bearerTokenEnvVar = (f.bearerTokenEnvVar || '').trim();
      }
      spec.startupTimeoutSec = Number(f.startupTimeoutSec || 0);
      spec.toolTimeoutSec = Number(f.toolTimeoutSec || 0);
      if (f.extra && Object.keys(f.extra).length) spec.extra = f.extra;
      return spec;
    },

    mcpTargetsFromForm() {
      const a = this.mcpAdd;
      if (a.mode === 'edit') return [this.mcpLocFromKey(a.editKey)];
      const out = [];
      if (a.targets['claude:user']) out.push({ client: 'claude', scope: 'user' });
      if (a.targets['codex:user']) out.push({ client: 'codex', scope: 'user' });
      if (a.targets['antigravity:user']) out.push({ client: 'antigravity', scope: 'user' });
      if (a.project) {
        if (a.projectLocal) out.push({ client: 'claude', scope: 'local', project: a.project });
        if (a.projectShared) out.push({ client: 'claude', scope: 'project', project: a.project });
        if (a.projectCodex) out.push({ client: 'codex', scope: 'project', project: a.project });
        if (a.projectAntigravity) out.push({ client: 'antigravity', scope: 'project', project: a.project });
      }
      return out;
    },

    mcpLocFromKey(key) {
      const [client, scope, ...rest] = key.split(':');
      const project = rest.join(':');
      return project ? { client, scope, project } : { client, scope };
    },

    mcpApplyRequest() {
      const f = this.mcpAdd.form;
      return { name: (f.name || '').trim(), spec: this.mcpSpecFromForm(), targets: this.mcpTargetsFromForm(), sourceClient: f.sourceClient || '', origin: f.origin || 'manual' };
    },

    get mcpMissingInputs() {
      const f = this.mcpAdd?.form;
      if (!f) return [];
      const rows = f.transport === 'stdio' ? f.envRows : f.headerRows;
      return (rows || []).filter(r => r.required && !String(r.value || '').replace(/^Bearer\s*/, '').trim()).map(r => r.key);
    },

    get mcpSelectedProject() {
      const p = this.mcpAdd?.project;
      return (this.mcpInventory?.projects || []).find(x => x.path === p) || null;
    },

    async previewMCPApply() {
      const a = this.mcpAdd;
      if (!a || a.applying) return;
      this.invalidateMCPPreview();
      const seq = a.previewSeq;
      const req = this.mcpApplyRequest();
      const snapshot = JSON.stringify(req);
      if (!req.targets.length) { this.showError('请至少选择一个写入位置'); return; }
      a.previewing = true;
      try {
        const plan = await PreviewMCPApply(JSON.parse(snapshot));
        if (a !== this.mcpAdd || seq !== a.previewSeq || snapshot !== JSON.stringify(this.mcpApplyRequest())) return;
        a.previewSnapshot = snapshot;
        a.plan = plan;
      } catch (err) {
        if (a === this.mcpAdd && seq === a.previewSeq) this.showError(`预览失败: ${err}`);
      } finally {
        if (seq === a.previewSeq) a.previewing = false;
      }
    },

    async applyMCPForm() {
      const a = this.mcpAdd;
      if (!a || a.applying || a.previewing) return;
      if (!a.plan?.canApply || a.previewSnapshot !== JSON.stringify(this.mcpApplyRequest())) {
        this.invalidateMCPPreview();
        this.showError('配置或写入目标已变化，请重新预览');
        return;
      }
      const req = JSON.parse(a.previewSnapshot);
      const plan = a.plan;
      a.applying = true;
      try {
        await ApplyMCP(req);
        this.showSuccess(`「${req.name}」已写入 ${plan.items.map(i => i.label).join('、')}`);
        this.mcpAdd = null;
        if (!(await this.loadMCP(false, { afterWrite: true }))) return;
        // Probe right away so the user sees whether it actually starts.
        const row = (this.mcpInventory?.rows || []).find(r => r.name === req.name);
        if (row) {
          this.mcpExpanded = { ...this.mcpExpanded, [row.name]: true };
          const keys = new Set(req.targets.map(t => this.mcpLocKey(t)));
          const targets = row.entries.filter(entry => keys.has(entry.locationKey) && entry.enabled);
          if (targets.length === 1) this.probeMCPEntry(row, targets[0], true);
          else if (targets.length > 1) {
            this.probeMCPKeys(targets.map(entry => `${row.name}|${entry.locationKey}`), { quiet: true });
          }
        }
      } catch (err) {
        this.showError(`写入失败: ${err}`);
      } finally { a.applying = false; }
    },

    mcpLocKey(loc) {
      return loc.client + ':' + loc.scope + (loc.project ? ':' + loc.project : '');
    },

    get mcpEnabledCount() {
      return (this.mcpInventory?.rows || []).filter(r => r.entries.some(e => e.enabled && !e.readOnly)).length;
    },

    get mcpFailedCount() {
      return (this.mcpInventory?.rows || []).filter(r => r.entries.some(e => ['failed', 'timeout'].includes(e.probe?.status))).length;
    },

    get mcpRowCount() {
      return (this.mcpInventory?.rows || []).filter(r => r.entries.some(e => e.location.client !== 'desktop')).length;
    },

    mcpClientCount(client) {
      return (this.mcpInventory?.rows || []).filter(r => r.entries.some(e => e.location.client === client)).length;
    },

    get filteredMCPRows() {
      let rows = this.mcpInventory?.rows || [];
      const f = this.mcpFilter;
      if (this.skillClients.some(client => client.id === f)) rows = rows.filter(r => r.entries.some(e => e.location.client === f));
      else if (f === 'drift') rows = rows.filter(r => r.drift);
      else if (f === 'off') rows = rows.filter(r => r.entries.some(e => !e.readOnly && !e.enabled));
      else if (f === 'readonly') rows = rows.filter(r => r.entries.every(e => e.readOnly));
      const q = (this.mcpSearch || '').trim().toLowerCase();
      if (q) rows = rows.filter(r => r.name.toLowerCase().includes(q) || r.entries.some(e => this.mcpSummary(e.spec).toLowerCase().includes(q)));
      return rows;
    },
  };
}
