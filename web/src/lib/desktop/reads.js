import { api } from '../api.js';

// What the desktop's widgets read. Each takes the refresh's signal, so a
// request that is never answered ends at its time limit (#480).
export const widgetReads = {
	status: api.status,
	pools: api.pools,
	disks: api.disks,
	mon: (s) => api.monitor('live', true, 'cpu', false, s),
	net: api.throughput,
	notify: api.notifications,
	jobs: (s) => api.jobs(undefined, undefined, s, true),
	docker: api.dockerBrief,
	maint: api.maintenance,
	restic: (s) => api.restic(false, s),
	repl: (s) => api.replication(false, s),
	syncs: api.syncs,
	shares: api.shares,
	ts: api.tailscale,
	zt: api.zerotier,
	nb: api.netbird,
	wg: api.wireguard,
	wgc: api.wgConnections,
	proxy: api.proxy,
	clients: api.netClients,
	updates: api.updates,
	systems: (s) => api.systems(false, s)
};

// The rail's meters: processor, memory and the network now.
export const railReads = (s) => Promise.all([widgetReads.mon(s).catch(() => null), widgetReads.net(s).catch(() => null)]);
