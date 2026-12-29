import {
  CreateSkillTemplate,
  DeleteSkill,
  DeleteSkillEverywhere,
  GetSkillContent,
  GetSkills,
  ImportSkillsFrom,
  ResolveSkillImportConflict,
  SaveSkillContent,
  SetSkillSync,
  SuggestSkillContent,
} from '../api.js';
import { createKeyedLoader } from '../lib/ipc-guard.js';

export function skillsState() {
  const reads = createKeyedLoader();
  let loadSeq = 0;
  return {
    // Skills management
    skills: [],
    skillsStats: { total: 0, claude: 0, codex: 0, antigravity: 0, both: 0 },
    skillClients: [
      { id: 'claude', label: 'Claude', field: 'inClaude', dir: '~/.claude/skills' },
      { id: 'codex', label: 'Codex', field: 'inCodex', dir: '~/.codex/skills' },
      { id: 'antigravity', label: 'Antigravity', field: 'inAntigravity', dir: '~/.gemini/config/skills' },
    ],
    skillBatchBusy: false,
    skillBatchProgress: { done: 0, total: 0 },
    skillsLoading: false,
    skillsLoaded: false,
    skillsLoadError: '',
    skillSearch: '',
    skillFilter: 'all',   // 'all' | 'claude' | 'codex'
    skillEditTarget: null,   // skill name being edited, or null
    skillEditContent: '',
    skillEditOriginal: '',
    skillEditLoading: false,
    skillEditSaving: false,
    skillEditIsNew: false,
    skillNewName: '',
    skillSyncBusy: {},       // { "name:target": true }
    skillImporting: null,    // null | "claude" | "codex"
    skillImportResult: null,
    skillConflictBusy: {},   // { "source:name": true }

    // ── Skills management ─────────────────────────────────────────────
    async loadSkills({ afterWrite = false } = {}) {
      if (afterWrite) reads.clear();
      this.skillsLoadError = '';
      const seq = ++loadSeq;
      this.skillsLoading = true;
      try {
        const list = await reads.load('skills', GetSkills, { ttl: 250 });
        if (seq !== loadSeq || list === undefined) return;
        this.skills = list || [];
        this.skillsLoaded = true;
        const stats = { total: this.skills.length, claude: 0, codex: 0, antigravity: 0, both: 0 };
        for (const skill of this.skills) {
          if (skill.inClaude) stats.claude++;
          if (skill.inCodex) stats.codex++;
          if (skill.inAntigravity) stats.antigravity++;
          if (skill.inClaude && skill.inCodex) stats.both++;
        }
        this.skillsStats = stats;
      } catch (e) {
        if (seq !== loadSeq) return;
        this.skillsLoadError = `加载 Skills 失败: ${e}`;
        this.showError(this.skillsLoadError);
      } finally {
        if (seq === loadSeq) this.skillsLoading = false;
      }
    },

    clearSkillReads() {
      loadSeq++;
      this.skillsLoading = false;
      reads.clear();
    },

    get skillEditDirty() {
      return !!this.skillEditTarget && this.skillEditContent !== this.skillEditOriginal;
    },

    async openSkillEditor(name) {
      if (name === this.skillEditTarget || !(await this.canReplaceSkill())) return;
      this.skillEditLoading = true;
      try {
        this.setSkillEditor(name, await GetSkillContent(name), false);
      } catch (e) { this.showError(`读取 Skill 失败: ${e}`); }
      finally { this.skillEditLoading = false; }
    },

    async openNewSkillEditor() {
      const name = (this.skillNewName || '').trim();
      if (!name) { this.showError('请先输入 Skill 名称'); return; }
      if (!/^[\w-]+$/.test(name)) { this.showError('名称只能含字母、数字、连字符'); return; }
      if (!(await this.canReplaceSkill())) return;
      this.skillEditLoading = true;
      try {
        this.setSkillEditor(name, await CreateSkillTemplate(name), true);
        this.skillNewName = '';
      } catch (e) { this.showError(`创建 Skill 草稿失败: ${e}`); }
      finally { this.skillEditLoading = false; }
    },

    setSkillEditor(name, content, isNew) {
      this.skillEditTarget = name;
      this.skillEditContent = content;
      this.skillEditOriginal = content;
      this.skillEditIsNew = isNew;
      this.skillAIInstruction = '';
    },

    async canReplaceSkill() {
      if (this.skillEditLoading || this.skillEditSaving || this.skillAIBusy) return false;
      return !this.skillEditDirty || await this.confirmDiscard('Skill 草稿');
    },

    async closeSkillEditor() {
      if (await this.canReplaceSkill()) this.resetSkillEditor();
    },

    resetSkillEditor() {
      this.skillAIInstruction = '';
      this.skillEditTarget = null;
      this.skillEditContent = '';
      this.skillEditIsNew = false;
    },

    // v1.3+: Skill AI optimization
    skillAIInstruction: '',
    skillAIBusy: false,
    async optimizeSkillWithAI() {
      if (!this.skillEditTarget || this.skillAIBusy || this.skillEditSaving || this.skillEditLoading) return;
      const instruction = (this.skillAIInstruction || '').trim();
      if (!instruction) {
        this.showError('请先填写优化指令，例如"补全 frontmatter / 加触发词 / 重写工作流程"');
        return;
      }
      this.skillAIBusy = true;
      try {
        const out = await SuggestSkillContent(this.skillEditTarget, this.skillEditContent || '', instruction);
        if (out) {
          this.skillEditContent = out;
          this.showSuccess('已用 AI 生成新内容，确认后点保存。');
        }
      } catch (e) {
        this.showError(`AI 优化失败: ${e}`);
      } finally {
        this.skillAIBusy = false;
      }
    },

    async saveSkillContent() {
      if (!this.skillEditTarget || this.skillEditSaving || this.skillAIBusy || this.skillEditLoading) return;
      this.skillEditSaving = true;
      try {
        const name = this.skillEditTarget;
        // capture current sync state before saving
        const skill = this.skills.find(s => s.name === name);
        await SaveSkillContent(name, this.skillEditContent);
        // re-sync to any targets that were already enabled
        const resynced = [], failures = [];
        for (const client of this.skillClients) {
          if (!skill?.[client.field]) continue;
          try {
            await SetSkillSync(name, client.id, true);
            resynced.push(client.label);
          } catch (e) {
            failures.push(`${client.label}（${e}）`);
          }
        }
        await this.loadSkills({ afterWrite: true });
        this.resetSkillEditor();
        const syncNote = resynced.length ? `，已同步到 ${resynced.join(' / ')}` : '';
        if (failures.length) this.showError(`Skill「${name}」已保存${syncNote}，同步失败：${failures.join('、')}`);
        else this.showSuccess(`Skill「${name}」已保存${syncNote}`);
      } catch (e) { this.showError(`保存 Skill 失败: ${e}`); }
      finally { this.skillEditSaving = false; }
    },

    async deleteSkill(name) {
      if (!(await this.askConfirm(`仅从 Hatch 主库删除 Skill「${name}」？`))) return;
      try {
        await DeleteSkill(name);
        if (this.skillEditTarget === name) this.resetSkillEditor();
        await this.loadSkills({ afterWrite: true });
        this.showSuccess(`Skill「${name}」已从 Hatch 主库删除`);
      } catch (e) { this.showError(`删除 Skill 失败: ${e}`); }
    },

    async deleteSkillEverywhere(name) {
      const locations = ['Hatch', ...this.skillClients.map(client => client.label)].join('、');
      if (!(await this.askConfirm(`从 ${locations} 全部删除 Skill「${name}」？此操作不可撤销。`))) return;
      try {
        await DeleteSkillEverywhere(name);
        if (this.skillEditTarget === name) this.resetSkillEditor();
        await this.loadSkills({ afterWrite: true });
        this.showSuccess(`Skill「${name}」已从 ${locations} 删除`);
      } catch (e) { this.showError(`删除 Skill 失败: ${e}`); }
    },

    async toggleSkillSync(name, client, input) {
      const enabled = input.checked;
      input.checked = !enabled;
      const key = name + ':' + client.id;
      if (this.skillBatchBusy || this.skillSyncBusy[key]) return;
      this.skillSyncBusy = { ...this.skillSyncBusy, [key]: true };
      try {
        if (!enabled && !(await this.askConfirm(`从 ${client.label} 移除 Skill「${name}」的同步副本？`,
          { title: '取消同步', confirmText: '取消同步' }))) return;
        try {
          await SetSkillSync(name, client.id, enabled);
        } catch (e) {
          this.showError(`同步失败: ${e}`);
          return;
        }
        const idx = this.skills.findIndex(s => s.name === name);
        if (idx >= 0) this.skills[idx][client.field] = enabled;
        this.showSuccess(enabled ? `「${name}」已同步到 ${client.label}` : `「${name}」已从 ${client.label} 移除`);
        await this.loadSkills({ afterWrite: true });
      } finally {
        const b = { ...this.skillSyncBusy };
        delete b[key];
        this.skillSyncBusy = b;
      }
    },

    async importSkills(source) {
      const { label, dir } = this.skillClients.find(client => client.id === source);
      if (!(await this.askConfirm(
        `把 ${dir} 中 Hatch 还没有的 Skill 复制到 Hatch 主库。\n同名且内容一致的会跳过；内容不同的列为冲突，由你逐个选择，不会自动覆盖。`,
        { title: `从 ${label} 导入 Skills`, confirmText: '导入', danger: false }))) return;
      this.skillImporting = source;
      this.skillImportResult = null;
      try {
        const r = await ImportSkillsFrom(source);
        this.skillImportResult = r;
        await this.loadSkills({ afterWrite: true });
        const n = (r?.imported || []).length;
        const c = (r?.conflicts || []).length;
        if (n > 0 || c > 0) {
          const parts = [];
          if (n > 0) parts.push(`导入 ${n} 个`);
          if (c > 0) parts.push(`发现冲突 ${c} 个`);
          this.showSuccess(`已从 ${label} ${parts.join('，')}`);
        } else {
          this.showSuccess('无变化');
        }
      } catch (e) { this.showError(`导入失败: ${e}`); }
      finally { this.skillImporting = null; }
    },

    skillSourceLabel(source) {
      return this.skillClients.find(client => client.id === source)?.label || source;
    },

    async resolveSkillConflict(conflict, useSource) {
      if (!conflict?.name || !conflict?.source) return;
      const key = conflict.source + ':' + conflict.name;
      this.skillConflictBusy = { ...this.skillConflictBusy, [key]: true };
      try {
        await ResolveSkillImportConflict(conflict.name, conflict.source, useSource);
        const rest = (this.skillImportResult?.conflicts || []).filter(c => !(c.name === conflict.name && c.source === conflict.source));
        this.skillImportResult = { ...(this.skillImportResult || {}), conflicts: rest };
        await this.loadSkills({ afterWrite: true });
        const label = this.skillSourceLabel(conflict.source);
        this.showSuccess(useSource ? `Skill「${conflict.name}」已使用 ${label} 版本` : `Skill「${conflict.name}」已保留 Hatch 版本`);
      } catch (e) {
        this.showError(`处理冲突失败: ${e}`);
      } finally {
        const b = { ...this.skillConflictBusy };
        delete b[key];
        this.skillConflictBusy = b;
      }
    },

    async bulkSkillSync(client) {
      if (this.skillBatchBusy) return;
      const pending = this.filteredSkills.filter(s => !s[client.field]);
      if (!pending.length) { this.showSuccess(`当前筛选下的 Skill 已全部同步到 ${client.label}`); return; }
      if (!(await this.askConfirm(
        `把当前筛选下 ${pending.length} 个 Skill 从 Hatch 主库复制到 ${client.dir}。`,
        { title: `全部同步到 ${client.label}`, confirmText: '同步', danger: false }))) return;
      await this.applySkillBatch(pending.map(skill => ({ skill, client })), true);
    },

    async bulkSkillUnsyncAll() {
      if (this.skillBatchBusy) return;
      const entries = this.skillClients.flatMap(client =>
        this.filteredSkills.filter(s => s[client.field]).map(skill => ({ skill, client })));
      if (!entries.length) { this.showSuccess('当前筛选下没有已同步的 Skill'); return; }
      const counts = this.skillClients.map(client => ({
        label: client.label, count: entries.filter(entry => entry.client.id === client.id).length,
      })).filter(item => item.count).map(item => `${item.label} ${item.count} 个`);
      if (!(await this.askConfirm(
        `移除当前筛选下的同步副本？\n${counts.join('、')}`,
        { title: '全部取消同步', confirmText: '取消同步' }))) return;
      await this.applySkillBatch(entries, false);
    },

    async applySkillBatch(entries, enabled) {
      if (this.skillBatchBusy) return;
      this.skillBatchProgress = { done: 0, total: entries.length };
      this.skillBatchBusy = true;
      let succeeded = 0;
      const failures = [];
      try {
        for (const { skill, client } of entries) {
          try {
            await SetSkillSync(skill.name, client.id, enabled);
            succeeded++;
          } catch (e) {
            failures.push(`${skill.name} · ${client.label}（${e}）`);
          } finally { this.skillBatchProgress.done++; }
        }
        await this.loadSkills({ afterWrite: true });
        const summary = enabled ? `已同步 ${succeeded} 项` : `已取消 ${succeeded} 项同步`;
        if (failures.length) this.showError(`${summary}，${failures.length} 项失败：${failures[0]}`);
        else this.showSuccess(summary);
      } finally {
        this.skillBatchBusy = false;
      }
    },

    get filteredSkills() {
      let list = this.skills;
      const field = this.skillClients.find(client => client.id === this.skillFilter)?.field;
      if (field) list = list.filter(s => s[field]);
      const q = (this.skillSearch || '').trim().toLowerCase();
      if (q) list = list.filter(s => s.name.toLowerCase().includes(q));
      return list;
    },
  };
}
