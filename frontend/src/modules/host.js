import {
  ApplyHostStorageCleanup,
  GetHostHardware,
  GetHostPorts,
  GetHostSnapshot,
  PreviewHostStorageCleanup,
  RunHostDiskBenchmark,
  RunHostNetworkBenchmark,
  ScanHostStorage,
} from '../api.js';

export function hostState() {
  return {
    hostSnapshot: null,
    hostHardware: null,
    hostPrevious: null,
    hostRates: [],
    hostShowIdleNet: false,   // idle (0 B/s) interfaces are folded behind a toggle
    hostDiskResult: null,
    hostNetworkResult: null,
    hostDiskBusy: false,
    hostNetworkBusy: false,
    hostStorageBusy: false,
    hostStorage: null,
    hostCleanupBusy: false,
    hostCleanupApplying: false,
    hostStorageSelection: [],
    hostCleanupResults: [],
    hostPorts: null,
    hostPortsBusy: false,
    hostLoading: false,
    hostError: '',
    hostTimer: null,

    hostNetActive(n) { return n.receive == null || (n.receive + n.send) > 0; },
    get hostVisibleRates() {
      return this.hostShowIdleNet ? this.hostRates : this.hostRates.filter(n => this.hostNetActive(n));
    },
    get hostIdleNetCount() {
      return this.hostRates.filter(n => !this.hostNetActive(n)).length;
    },

    async openHost() {
      this.hostPrevious = null;
      this.hostRates = [];
      this.refreshHost();
      // Benchmarks are heavy (64 MiB disk write, networkQuality download):
      // run them on the first visit only and keep the result until re-tested.
      if (!this.hostDiskResult) this.hostDiskTest();
      if (!this.hostNetworkResult) this.hostNetworkTest();
      try { this.hostHardware = await GetHostHardware(); }
      catch (error) { this.hostError = '硬件信息获取失败：' + error; }
    },
    async refreshHost() {
      if (this.hostLoading) return;
      this.hostLoading = true;
      try {
        const snapshot = await GetHostSnapshot();
        const previous = this.hostPrevious;
        const seconds = previous ? (snapshot.timestamp - previous.timestamp) / 1000 : 0;
        this.hostRates = (snapshot.networks || []).map(network => {
          const old = (previous?.networks || []).find(item => item.name === network.name);
          return { name: network.name, receive: old && seconds > 0 && network.received >= old.received ? (network.received - old.received) / seconds : null, send: old && seconds > 0 && network.sent >= old.sent ? (network.sent - old.sent) / seconds : null };
        }).sort((left, right) => ((right.receive || 0) + (right.send || 0)) - ((left.receive || 0) + (left.send || 0)));
        this.hostPrevious = snapshot;
        this.hostSnapshot = snapshot;
        this.hostError = (snapshot.errors || []).join('；');
      } catch (error) { this.hostError = '采集失败：' + error; }
      finally {
        this.hostLoading = false;
        if (this.hostTimer) clearTimeout(this.hostTimer);
        if (this.tab === 'host') this.hostTimer = setTimeout(() => this.refreshHost(), 3000);
      }
    },
    hostBytes(value) {
      if (value == null || !Number.isFinite(Number(value))) return '—';
      const units = ['B', 'KiB', 'MiB', 'GiB', 'TiB'];
      let amount = Number(value), unit = 0;
      while (amount >= 1024 && unit < units.length - 1) { amount /= 1024; unit++; }
      return amount.toFixed(unit ? 1 : 0) + ' ' + units[unit];
    },
    async hostDiskTest() {
      if (this.hostDiskBusy) return;
      this.hostDiskBusy = true;
      this.hostDiskResult = null;
      try { this.hostDiskResult = await RunHostDiskBenchmark(); }
      catch (error) { this.showError('磁盘测速失败：' + error); }
      finally { this.hostDiskBusy = false; }
    },
    async hostAnalyzeStorage() {
      if (this.hostStorageBusy || this.hostCleanupBusy) return;
      this.hostStorageBusy = true;
      this.hostStorage = null;
      this.hostStorageSelection = [];
      this.hostCleanupResults = [];
      try { this.hostStorage = await ScanHostStorage(); }
      catch (error) { this.showError('磁盘分析失败：' + error); }
      finally { this.hostStorageBusy = false; }
    },
    get hostSelectedStorageBytes() {
      return (this.hostStorage?.candidates || []).reduce(
        (total, item) => total + (this.hostStorageSelection.includes(item.id) ? item.bytes : 0), 0);
    },
    hostSelectStorage(id, selected) {
      if (this.hostCleanupBusy) return;
      this.hostStorageSelection = this.hostStorage.candidates
        .filter(item => item.id === id ? selected : this.hostStorageSelection.includes(item.id))
        .map(item => item.id);
    },
    hostSelectAllStorage(mode) {
      if (this.hostCleanupBusy) return;
      const ids = this.hostStorage.candidates.map(item => item.id);
      this.hostStorageSelection = mode === 'all' ? ids
        : mode === 'invert' ? ids.filter(id => !this.hostStorageSelection.includes(id)) : [];
    },
    async hostCleanStorage(ids = this.hostStorageSelection) {
      if (this.hostStorageBusy || this.hostCleanupBusy || !ids.length) return;
      this.hostCleanupBusy = true;
      try {
        const preview = await PreviewHostStorageCleanup(this.hostStorage.id, [...ids]);
        const bytes = preview.items.reduce((total, item) => total + item.bytes, 0);
        const paths = preview.items.map(item => item.path + ' · ' + this.hostBytes(item.bytes)).join('\n');
        const note = preview.items.some(item => item.userFile)
          ? '请确认这些下载文件已不再需要。' : '请先结束相关安装和构建。';
        const message = '将以下 ' + preview.items.length + ' 项移到废纸篓，占用约 ' + this.hostBytes(bytes) +
          '。' + note + '\n\n' + paths +
          '\n\n如需恢复，可按原路径手动移回。空间通常在清空废纸篓后释放。';
        if (!(await this.askConfirm(message, { title: '清理所选项目？', confirmText: '移到废纸篓' }))) return;

        this.hostCleanupApplying = true;
        const results = await ApplyHostStorageCleanup(preview.token);
        this.hostCleanupResults = results;
        this.hostStorageSelection = this.hostStorageSelection.filter(id => !ids.includes(id));
        const resolved = new Set(results.filter(item => item.status !== 'skipped').map(item => item.id));
        const moved = new Set(results.filter(item => item.status === 'moved').map(item => item.path));
        const changedPaths = results.filter(item => resolved.has(item.id)).map(item => item.path);
        this.hostStorage.candidates = this.hostStorage.candidates.filter(item => !resolved.has(item.id));
        for (const group of this.hostStorage.groups) {
          group.entries = group.entries.filter(entry => !moved.has(entry.path));
          for (const entry of group.entries) {
            if (changedPaths.some(path => path === entry.path || path.startsWith(entry.path + '/'))) {
              entry.stale = true;
              entry.cleanupId = '';
            }
          }
        }
      } catch (error) {
        this.showError('清理失败：' + error);
      } finally {
        this.hostCleanupApplying = false;
        this.hostCleanupBusy = false;
      }
    },
    async hostLoadPorts() {
      if (this.hostPortsBusy) return;
      this.hostPortsBusy = true;
      try { this.hostPorts = await GetHostPorts(); }
      catch (error) { this.showError('端口读取失败：' + error); }
      finally { this.hostPortsBusy = false; }
    },
    async hostNetworkTest() {
      if (this.hostNetworkBusy) return;
      this.hostNetworkBusy = true;
      this.hostNetworkResult = null;
      try { this.hostNetworkResult = await RunHostNetworkBenchmark(); }
      catch (error) { this.showError('网络测速失败：' + error); }
      finally { this.hostNetworkBusy = false; }
    },
  };
}
