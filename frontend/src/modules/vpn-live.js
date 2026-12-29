import {
  CheckVPNEndpoints, CloseVPNConnections, FlushVPNFakeIP, GetVPNConnections,
  GetVPNHealthReport, GetVPNLiveGroups, GetVPNProxyPorts, GetVPNStatus, SelectVPNNode, SetVPNMode, TestVPNGroupDelay,
} from '../api.js';
import { createKeyedLoader, createPoller } from '../lib/ipc-guard.js';

const CONNECTION_PAGE_SIZE = 150;

export function vpnLiveState(reads = createKeyedLoader()) {
  let poller;
  let filterTimer;
  let connectionFilter, connectionWindow;
  return {
    vpnModeChanging: false,
    vpnGroupTesting: false,
    vpnNodes: { groups: [], group: '', search: '', sort: false, hideTimeout: false, busy: false, error: '' },
    vpnConnLimit: CONNECTION_PAGE_SIZE,
    vpnConnections: { rows: [], search: '', query: '', route: '', polling: true, loading: false, acting: false, error: '' },
    vpnShell: 'posix',
    vpnEndpoints: [],
    vpnEndpointsLoading: false,
    vpnEndpointsError: '',

    async changeVPNMode(mode) {
      if (this.vpnModeChanging || mode === this.vpnStatus?.mode) return;
      this.vpnModeChanging = true;
      try {
        await SetVPNMode(mode);
        this.clearVPNReads();
        await this.loadVPNStatus({ reportError: true });
        this.refreshVPNCurrentIP(true);
      } catch (e) {
        this.showError('切换模式失败：' + e);
      } finally {
        this.vpnModeChanging = false;
      }
    },

    async loadVPNNodes() {
      const state = this.vpnNodes;
      if (state.busy) return;
      state.busy = true;
      state.error = '';
      try {
        state.groups = (await GetVPNLiveGroups()) || [];
        if (!this.vpnSelectedGroup()) {
          state.group = state.groups.find(g => g.name === this.vpnStatus?.currentGroup)?.name || state.groups[0]?.name || '';
        }
      } catch (e) {
        state.error = String(e);
      } finally {
        state.busy = false;
      }
    },

    vpnSelectedGroup() {
      return this.vpnNodes.groups.find(g => g.name === this.vpnNodes.group);
    },

    vpnVisibleNodes() {
      const { search, hideTimeout, sort } = this.vpnNodes;
      const query = search.trim().toLowerCase();
      const nodes = (this.vpnSelectedGroup()?.nodes || []).filter(node =>
        (!hideTimeout || node.kind !== 'node' || node.delay >= 0) && node.name.toLowerCase().includes(query));
      const rank = delay => delay > 0 ? delay : delay === 0 ? Number.MAX_SAFE_INTEGER - 1 : Number.MAX_SAFE_INTEGER;
      if (sort) nodes.sort((a, b) => rank(a.delay) - rank(b.delay));
      return nodes;
    },

    async updateVPNNode(group, node) {
      const state = this.vpnNodes;
      if (!group || state.busy) return;
      state.busy = true;
      state.error = '';
      try {
        let delays;
        if (node !== undefined) {
          await SelectVPNNode(group.name, node);
          this.refreshVPNCurrentIP(true);
        } else {
          if (group.type !== 'Selector' && !(await this.askConfirm(
            '整组测速可能清除当前自动策略组的手动固定节点。', { title: '测速策略组', confirmText: '开始测速' }))) return;
          this.vpnGroupTesting = true;
          delays = (await TestVPNGroupDelay(group.name)) || {};
        }
        state.groups = (await GetVPNLiveGroups()) || [];
        const current = state.groups.find(g => g.name === group.name);
        if (delays && current) {
          for (const member of current.nodes) {
            if (member.kind !== 'node') continue;
            const delay = Object.prototype.hasOwnProperty.call(delays, member.name) ? delays[member.name] : 0;
            member.delay = delay > 0 ? delay : -1;
          }
        }
        this.clearVPNReads();
        await this.loadVPNStatus({ reportError: true });
      } catch (e) {
        state.error = String(e);
      } finally {
        this.vpnGroupTesting = false;
        state.busy = false;
      }
    },

    clearVPNReads() { reads.clear(); },

    invalidateVPNOverviewReads() {
      reads.invalidate('status');
      reads.invalidate('health');
    },

    async loadVPNStatus({ reportError = false } = {}) {
      if (this.rootDestroyed) return;
      try {
        const status = await reads.load('status', GetVPNStatus, { ttl: 250 });
        if (status !== undefined) this.vpnStatus = status;
      } catch (e) {
        if (reportError) throw e;
      }
    },

    async loadVPNHealth() {
      if (this.rootDestroyed) return;
      const report = await reads.load('health', GetVPNHealthReport, { ttl: 250 });
      if (report !== undefined) this.vpnHealthReport = report;
    },

    vpnConnectionsActive() {
      return !this.rootDestroyed && !globalThis.document?.hidden && this.modules?.vpn !== false &&
        this.tab === 'vpn' && this.vpnSubTab === 'connections';
    },

    stopVPNConnectionPolling() {
      poller?.stop();
      clearTimeout(filterTimer);
      this.applyVPNConnectionQuery(this.vpnConnections.search);
      this.vpnConnections.loading = false;
    },

    pollVPNConnections({ afterWrite = false } = {}) {
      if (!this.vpnConnectionsActive()) return;
      poller ??= createPoller({
        read: () => {
          this.vpnConnections.loading = true;
          return GetVPNConnections();
        },
        apply: rows => {
          if (!this.vpnConnectionsActive()) return;
          this.vpnConnections.rows = rows || [];
          this.vpnConnections.error = '';
          this.vpnConnections.loading = false;
        },
        onError: error => {
          if (!this.vpnConnectionsActive()) return;
          this.vpnConnections.error = String(error);
          this.vpnConnections.loading = false;
        },
        delay: () => this.vpnConnectionsActive() && this.vpnConnections.polling ? 3000 : 0,
      });
      return poller.refresh({ invalidate: afterWrite });
    },

    setVPNConnectionSearch(text) {
      this.vpnConnections.search = text;
      clearTimeout(filterTimer);
      if (text) filterTimer = setTimeout(() => this.applyVPNConnectionQuery(text), 150);
      else this.applyVPNConnectionQuery(text);
    },

    applyVPNConnectionQuery(text) {
      if (text.trim().toLowerCase() !== this.vpnConnections.query.trim().toLowerCase()) {
        this.vpnConnLimit = CONNECTION_PAGE_SIZE;
      }
      this.vpnConnections.query = text;
    },

    setVPNConnectionRoute(route) {
      if (route !== this.vpnConnections.route) this.vpnConnLimit = CONNECTION_PAGE_SIZE;
      this.vpnConnections.route = route;
    },

    loadMoreVPNConnections() {
      this.vpnConnLimit += CONNECTION_PAGE_SIZE;
    },

    vpnConnectionView() {
      const { rows, query: search, route } = this.vpnConnections;
      const query = search.trim().toLowerCase();
      const limit = this.vpnConnLimit;
      if (connectionFilter?.rows !== rows || connectionFilter.query !== query || connectionFilter.route !== route) {
        connectionFilter = { rows, query, route, filtered: this.filterVPNConnectionRows(rows, query, route) };
      }
      const filtered = connectionFilter.filtered;
      if (connectionWindow?.filtered !== filtered || connectionWindow.limit !== limit) {
        const visible = filtered.slice(0, limit);
        connectionWindow = { filtered, visible, limit, total: filtered.length, remaining: filtered.length - visible.length };
      }
      return connectionWindow;
    },

    vpnConnectionRows() { return this.vpnConnectionView().filtered; },

    filterVPNConnectionRows(rows, query, route) {
      return rows.filter(c => {
        const chains = c.chains || [];
        const direct = chains.some(name => name === 'DIRECT' || name === 'COMPATIBLE');
        if (route === 'direct' && !direct || route === 'proxy' && (direct || !chains.length)) return false;
        return !query || [
          c.metadata.host, c.metadata.destinationIP, c.metadata.process, c.metadata.processPath,
          c.rule, c.rulePayload, ...chains,
        ].some(value => value?.toLowerCase().includes(query));
      }).sort((a, b) => String(b.start || '').localeCompare(String(a.start || '')));
    },

    vpnLiveBytes(bytes) {
      const power = Math.max(0, Math.min(4, Math.floor(Math.log(Math.max(1, bytes)) / Math.log(1024))));
      return (bytes / 1024 ** power).toLocaleString('zh-CN', { maximumFractionDigits: 1 }) + ' ' +
        ['B', 'KB', 'MB', 'GB', 'TB'][power];
    },

    async closeVPNConnection(connection) {
      const state = this.vpnConnections;
      if (state.acting || (connection && !connection.id)) return;
      state.acting = true;
      try {
        const target = connection ? '断开 ' + (connection.metadata.host || connection.metadata.destinationIP || '此连接') + '？' : '断开 Mihomo 的全部连接？';
        if (!(await this.askConfirm(target, { title: '断开 VPN 连接', confirmText: '断开' }))) return;
        await CloseVPNConnections(connection?.id || '');
        this.invalidateVPNOverviewReads();
        this.showSuccess('已断开连接');
        await this.pollVPNConnections({ afterWrite: true });
      } catch (e) {
        this.showError('断开失败：' + e);
      } finally {
        state.acting = false;
      }
    },

    async flushVPNFakeIP() {
      if (!(await this.askConfirm('清空 Mihomo 中已有的 Fake-IP 映射？', { title: '清空 Fake-IP 缓存', confirmText: '清空' }))) return;
      try {
        await FlushVPNFakeIP();
        this.invalidateVPNOverviewReads();
        this.showSuccess('已清空 Fake-IP 缓存');
      } catch (e) {
        this.showError('清空失败：' + e);
      }
    },

    async copyVPNProxyCommand() {
      try {
        const ports = await GetVPNProxyPorts();
        const http = ports['mixed-port'] || ports.port;
        const socks = ports['mixed-port'] || ports['socks-port'];
        const entries = [];
        if (http > 0) {
          const address = 'http://127.0.0.1:' + http;
          entries.push(['http_proxy', address], ['https_proxy', address]);
        }
        if (socks > 0) entries.push(['all_proxy', 'socks5://127.0.0.1:' + socks]);
        if (!entries.length) throw new Error('Mihomo 没有启用本地代理端口');
        const command = this.vpnShell === 'fish'
          ? entries.map(([key, value]) => 'set -gx ' + key + ' ' + value).join('\n')
          : 'export ' + entries.map(([key, value]) => key + '=' + value).join(' ');
        await this.copyToClipboard(command, '终端代理命令');
      } catch (e) {
        this.showError('读取代理端口失败：' + e);
      }
    },

    async checkVPNEndpoints() {
      if (this.vpnEndpointsLoading) return;
      this.vpnEndpointsLoading = true;
      this.vpnEndpointsError = '';
      try {
        this.vpnEndpoints = (await CheckVPNEndpoints()) || [];
      } catch (e) {
        this.vpnEndpoints = [];
        this.vpnEndpointsError = String(e);
      } finally {
        this.vpnEndpointsLoading = false;
      }
    },
  };
}
