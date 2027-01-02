<script>
	import { poll } from '#lib/poll.js';
	// Network (owner 2026-12-12: the Backups / Jobs layout, design
	// NetworkSplit.dc.html): one list on the left (Interfaces, Protection,
	// Remote access, Services) and the picked item, or a summary, on the right;
	// one Add… for bonds, VLANs, connections to other sites, WireGuard
	// devices and proxy names. An interface's settings (DHCP or static, DNS,
	// MTU) change with a 60-second rollback: NetworkManager puts the old
	// settings back unless the change is confirmed from wherever the NAS
	// answers now; the change waiting to be kept stays across the top. Debian
	// without NetworkManager (Phase 8, Q19): "Move to NetworkManager" is a
	// row that needs attention, reviewed, with a restore timer.
	import { mtuOf, vlanID } from '#lib/whole.js';
	import { onMount, tick } from 'svelte';
	import { page } from '$app/state';
	import { api } from '#lib/api.js';
	import FirewallCard from '#lib/FirewallCard.svelte';
	import TailscaleCard from '#lib/TailscaleCard.svelte';
	import ZeroTierCard from '#lib/ZeroTierCard.svelte';
	import NetBirdCard from '#lib/NetBirdCard.svelte';
	import PangolinCard from '#lib/PangolinCard.svelte';
	import WireGuardSection from '#lib/WireGuardSection.svelte';
	import WGConnections from '#lib/WGConnections.svelte';
	import DDNSSection from '#lib/DDNSSection.svelte';
	import ProxyCard from '#lib/ProxyCard.svelte';

	let ov = $state(null), fw = $state(null), mon = $state(null), error = $state(''), mode = $state('read-only'), host = $state('');
	let sel = $state(''), form = $state(null), bonding = $state(false), unbond = $state(false), vlanning = $state(false), unvlan = $state(false);
	let plan = $state(null), planned = null, planErr = $state(''), planning = $state(false), busy = $state(false);
	let token = $state(''), now = $state(Date.now()), copied = $state(false), sysnet = $state(null), sysnetAt = 0;
	// a new device's one-time config, kept here so leaving the WireGuard
	// server panel doesn't lose it (#237); never in browser storage
	let wgPeer = $state(null);
	let moving = $state(false), staticPorts = $state({});
	// the list's other items, and what's picked: '' (the summary), if:<name>,
	// port:<name> (read-only), move, fw, ts, zt, nb, wg, site:<name>, dd, px, pg, or a
	// form: add (the choice), bond, vlan, site+ (a new connection), zt+ (join a ZeroTier network)
	let ts = $state(null), zt = $state(null), nb = $state(null), pg = $state(null), wg = $state(null), wc = $state(null), dd = $state(null), px = $state(null), clients = $state(null);
	let show = $state(page.url.searchParams.get('show') ?? ''), filter = $state('all'), q = $state(''), detailEl = $state(null);

	async function load(signal) {
		try {
			const [o, s, st] = await Promise.all([api.network(signal), api.authState(signal), api.status(signal)]);
			ov = o; mode = s.mode; host = st.hostname ?? ''; error = '';
			// without NetworkManager the ports come from System, refreshed with
			// the network state (#246)
			if (!o.handled && Date.now() - sysnetAt > 30000) { sysnetAt = Date.now(); api.system().then((v) => (sysnet = v.network)).catch(() => {}); }
			if (show.startsWith('if:') && !o.interfaces.some((i) => 'if:' + i.name === show)) choose('');
			else if (show.startsWith('if:') && sel !== show.slice(3)) pick(show.slice(3));
			if (o.pending?.state !== 'applying' && o.pending?.state !== 'waiting') { token = ''; sessionStorage.removeItem('packrat-net-token'); }
		} catch (e) {
			// no answer while a change counts down is expected (#470)
			if (!pending || left === 0 || e.status) error = e.message;
		}
	}
	async function traffic(signal) { try { mon = await api.monitor('live', true, 'cpu', false, signal); } catch { /* the list shows no traffic */ } }
	// what the list shows of the rest; each panel loads its own details
	async function others(signal) {
		const [a, b, c, d, e, f, g, h, i, j] = await Promise.allSettled([api.firewall(signal), api.tailscale(signal), api.wireguard(signal), api.wgConnections(signal), api.ddns(signal), api.proxy(signal), api.netClients(signal), api.zerotier(signal), api.netbird(signal), api.pangolin(signal)]);
		if (a.status === 'fulfilled') fw = a.value;
		if (b.status === 'fulfilled') ts = b.value;
		if (c.status === 'fulfilled') wg = c.value;
		if (d.status === 'fulfilled') wc = d.value;
		if (e.status === 'fulfilled') dd = e.value;
		if (f.status === 'fulfilled') px = f.value;
		if (g.status === 'fulfilled') clients = g.value.clients ?? [];
		if (h.status === 'fulfilled') zt = h.value;
		if (i.status === 'fulfilled') nb = i.value;
		if (j.status === 'fulfilled') pg = j.value;
	}
	onMount(() => {
		token = sessionStorage.getItem('packrat-net-token') ?? '';
		const t = setInterval(() => { now = Date.now(); }, 1000);
		// A slow service must not queue more requests or hold up traffic
		// and pending network change checks.
		const hidden = () => document.hidden;
		const state = poll(load, () => 4000, () => hidden() || ((plan || planning) && !pending));
		const rates = poll(traffic, () => 4000, hidden);
		const services = poll(others, () => 15000, hidden);
		return () => { clearInterval(t); state(); rates(); services(); };
	});
	$effect(() => {
		const on = (e) => { mode = e.detail; };
		window.addEventListener('packrat:mode', on);
		return () => window.removeEventListener('packrat:mode', on);
	});

	const readOnly = $derived(mode === 'read-only');
	const cur = $derived(ov?.interfaces.find((i) => i.name === sel));
	const pending = $derived(ov?.pending && (ov.pending.state === 'applying' || ov.pending.state === 'waiting') ? ov.pending : null);
	const ended = $derived(ov?.pending && !pending ? ov.pending : null);
	const left = $derived(pending ? Math.max(0, Math.round((new Date(pending.deadline).getTime() - now) / 1000)) : 0);
	const ports = $derived(ov?.interfaces.filter((i) => i.kind === 'ethernet' && !i.member_of) ?? []);
	const MODES = [['lacp', 'LACP (802.3ad)'], ['active-backup', 'Active-backup'], ['balance-alb', 'Balance-alb']];

	function settingsOf(i) {
		return { mode: i.mode || 'dhcp', address: i.mode === 'static' ? i.address : '', gateway: i.mode === 'static' ? i.gateway || '' : '',
			dns: (i.dns ?? []).join(', '), search: (i.search ?? []).join(', '), mtu: i.mtu ? String(i.mtu) : '' };
	}
	function pick(name) {
		sel = name; bonding = false; unbond = false; vlanning = false; unvlan = false;
		const i = ov?.interfaces.find((x) => x.name === name);
		form = i && !i.why ? settingsOf(i) : null;
	}
	// Make a VLAN (Phase 10, owner 2026-12-12; NetworkVLANProxy.dc.html)
	function startVLAN() {
		show = 'vlan';
		vlanning = true; bonding = false; unbond = false; unvlan = false;
		const p = ov.interfaces.find((i) => (i.kind === 'ethernet' || i.kind === 'bond') && !i.member_of);
		form = { parent: p?.name ?? '', vlan_id: '', mode: 'dhcp', address: '', gateway: '', dns: '', search: '', mtu: '' };
	}
	function startBond() {
		show = 'bond';
		bonding = true; unbond = false; vlanning = false; unvlan = false;
		let n = 0;
		while (ov.interfaces.some((i) => i.name === `bond${n}`)) n++;
		form = { name: `bond${n}`, bond_mode: 'active-backup', members: [], mode: 'dhcp', address: '', gateway: '', dns: '', search: '', mtu: '' };
	}
	const list = (s) => s.split(/[\s,]+/).map((x) => x.trim()).filter(Boolean);
	function ip(f) {
		const q = { mode: f.mode, dns: list(f.dns), search: list(f.search) };
		if (f.mode === 'static') { q.address = f.address.trim(); q.gateway = f.gateway.trim(); }
		return q;
	}
	function request() {
		if (moving && ov && !ov.handled && ov.move && !ov.move.why && !pending) return { action: 'move', static_ports: Object.keys(staticPorts).filter((k) => staticPorts[k]) };
		if (!ov?.handled || pending) return null;
		if (unbond && cur?.bond) return { action: 'unbond', interface: cur.name };
		if (unvlan && cur?.vlan) return { action: 'unvlan', interface: cur.name };
		if (!form) return null;
		if (vlanning) {
			const id = vlanID(form.vlan_id);
			if (!form.parent || !id || (form.mode === 'static' && !form.address.trim())) return null;
			const q = { action: 'vlan', interface: form.parent, vlan_id: id, ...ip(form) };
			if (form.mtu.trim()) q.mtu = mtuOf(form.mtu);
			return q;
		}
		if (bonding) {
			if (form.members.length < 2 || (form.mode === 'static' && !form.address.trim())) return null;
			const q = { action: 'bond', name: form.name, bond_mode: form.bond_mode, members: form.members, ...ip(form) };
			if (form.mtu.trim()) q.mtu = mtuOf(form.mtu);
			return q;
		}
		if (!cur || cur.why) return null;
		const was = settingsOf(cur);
		if (JSON.stringify(was) === JSON.stringify(form)) return null;
		if (form.mode === 'static' && !form.address.trim()) return null;
		const q = { action: 'set', interface: cur.name, ...ip(form) };
		if (form.mtu !== was.mtu) q.mtu = mtuOf(form.mtu);
		return q;
	}
	let timer, seq = 0;
	$effect(() => {
		const q = request();
		clearTimeout(timer);
		if (!q) { seq++; plan = null; planned = null; planErr = ''; planning = false; return; }
		const n = ++seq;
		planning = true;
		timer = setTimeout(async () => {
			try { const p = await api.planNetwork(q); if (n === seq) { plan = p; planned = q; planErr = ''; } }
			catch (e) { if (n === seq) { plan = null; planned = null; planErr = e.message; } }
			if (n === seq) planning = false;
		}, 300);
		return () => clearTimeout(timer);
	});

	async function apply() {
		busy = true;
		try {
			const res = await api.applyNetwork({ ...planned, revision: plan.revision });
			token = res.pending.token;
			sessionStorage.setItem('packrat-net-token', token);
			ov = { ...ov, pending: res.pending };
			plan = null; bonding = false; unbond = false; vlanning = false; unvlan = false; moving = false;
		} catch (e) { planErr = e.message; }
		busy = false;
		setTimeout(load, 2500);
	}
	let actErr = $state(''); // why Keep or Undo failed: apart from error, which each load clears (#496)
	async function keep() {
		busy = true; actErr = '';
		// the token when this browser applied the change; otherwise the
		// session (logged in at the address the NAS answers on now)
		try { await (token ? api.confirmNetwork(token) : api.keepNetwork()); token = ''; sessionStorage.removeItem('packrat-net-token'); } catch (e) { actErr = `The change couldn't be kept: ${e.message}`; }
		busy = false;
		await load(); pick(sel);
	}
	async function undo() {
		busy = true; actErr = '';
		try { await api.undoNetwork(); } catch (e) { actErr = `The change couldn't be undone: ${e.message}`; }
		busy = false;
		await load(); pick(sel);
	}
	// The page at the NAS's new address that keeps the change.
	const confirmURL = $derived(pending?.new_address && token ? `https://${pending.new_address}${location.port ? ':' + location.port : ''}/network/confirm#${token}` : '');
	async function copy() { try { await navigator.clipboard.writeText(confirmURL); copied = true; setTimeout(() => (copied = false), 1500); } catch { /* select it by hand */ } }

	function kindText(i) {
		if (i.bond) return `Bond · ${({ '802.3ad': '802.3ad (LACP)' })[i.bond.mode] ?? i.bond.mode}`;
		if (i.vlan) return `VLAN ${i.vlan.id} on ${i.vlan.parent}`;
		if (i.member_of) return `Port of ${i.member_of}`;
		const sp = !i.speed_mbps ? '' : i.speed_mbps >= 1000 ? ` · ${i.speed_mbps / 1000} GbE` : ` · ${i.speed_mbps} Mb/s`;
		return `Ethernet${sp}${i.driver ? ' · ' + i.driver : ''}`;
	}
	const stateText = (i) => (i.state.startsWith('connected') ? (i.speed_mbps ? `Up · ${i.speed_mbps >= 1000 ? i.speed_mbps / 1000 + ' Gb/s' : i.speed_mbps + ' Mb/s'}` : 'Up') : i.link ? i.state : 'No link');
	const rate = (b) => (b >= 125e6 ? `${(b * 8 / 1e9).toFixed(1)} Gb/s` : b >= 125e3 ? `${Math.round(b * 8 / 1e6)} Mb/s` : b >= 125 ? `${Math.round(b * 8 / 1e3)} kb/s` : '0 b/s');
	const io = (name) => mon?.io?.find((x) => x.kind === 'net' && x.name === name);
	const subtitle = $derived(ov ? [host, ov.gateway ? `gateway ${ov.gateway}` : '', ov.dns.length ? `DNS ${ov.dns.join(', ')}` : ''].filter(Boolean).join(' · ') : '');
	const canApply = $derived(!readOnly && plan && planned && !planning && !busy);

	// ---- the list ------------------------------------------------------------
	const ago = (t) => {
		if (!t) return 'never';
		const x = (now - new Date(t)) / 1000;
		return x < 120 ? 'just now' : x < 3600 ? `${Math.round(x / 60)} min ago` : x < 86400 ? `${Math.round(x / 3600)} h ago` : new Date(t).toLocaleDateString();
	};
	const staleSite = (c) => c.running && !c.waiting && now - new Date(c.up) > 600000 && (!c.last_handshake || now - new Date(c.last_handshake) > 600000);
	function ifRow(i) {
		const up = i.state.startsWith('connected');
		const kind = i.bond ? 'Bond' : i.vlan ? `VLAN ${i.vlan.id}` : i.member_of ? `Port of ${i.member_of}` : 'Ethernet';
		const addr = i.addresses[0] ? `${i.mode === 'static' ? 'static' : 'DHCP'} · ${i.addresses.join(', ')}` : i.member_of ? 'no address of its own' : 'no address';
		const t = io(i.name);
		const line = [addr, i.default ? 'default route' : '', up && i.speed_mbps ? (i.speed_mbps >= 1000 ? `${i.speed_mbps / 1000} Gb/s` : `${i.speed_mbps} Mb/s`) : '', t ? `↓ ${rate(t.read_bps)} ↑ ${rate(t.write_bps)}` : ''].filter(Boolean).join(' · ');
		return { id: 'if:' + i.name, g: 'Interfaces', name: i.name, mono: true, kind, line, st: up ? ['Up', 'ok'] : i.member_of ? ['In a bond', 'idle'] : ['No link', 'idle'], find: [i.name, ...i.addresses, i.mac ?? ''].join(' ') };
	}
	function siteRow(c) {
		const st = c.waiting ? ['Waiting to be kept', 'warn'] : c.running ? (staleSite(c) ? ['No handshake', 'warn'] : ['Connected', 'ok']) : c.rolled_back ? ['Not kept in time', 'warn'] : c.enabled ? ['Should be up', 'err'] : ['Disconnected', 'idle'];
		return { id: 'site:' + c.name, g: 'Remote access', name: c.name, kind: 'WireGuard client', line: `${c.interface} · ${c.endpoint}${c.running ? ' · handshake ' + ago(c.last_handshake) : ''}`, st, find: ['wireguard client another site', c.name, c.endpoint, ...c.allowed_ips].join(' ') };
	}
	const rows = $derived.by(() => {
		const r = [];
		if (ov?.handled) r.push(...ov.interfaces.map(ifRow));
		if (ov && !ov.handled) {
			if (ov.move && !ov.move.why && !pending) r.push({ id: 'move', g: 'Interfaces', name: 'Move to NetworkManager', kind: ov.move.from, line: `${ov.move.from} sets up the network: Packrat changes it through NetworkManager`, st: ['Needs a move', 'warn'], find: 'move networkmanager' });
			for (const p of sysnet?.ports ?? []) r.push({ id: 'port:' + p.name, g: 'Interfaces', name: p.name, mono: true, kind: p.bond ? 'Bond' : 'Port', line: [p.addresses?.join(', ') || 'no address', p.dhcp ? 'DHCP' : '', p.default ? 'default route' : ''].filter(Boolean).join(' · '), st: p.link === 'up' ? ['Up', 'ok'] : ['No link', 'idle'], find: [p.name, ...(p.addresses ?? [])].join(' ') });
		}
		if (fw) r.push({ id: 'fw', g: 'Protection', name: 'Firewall', kind: fw.backend === 'none' ? 'none' : fw.backend, line: fw.running ? (fw.lan_only ? 'On · SMB and NFS from local networks only' : 'On · SMB and NFS from anyone') : fw.backend === 'none' ? 'No firewall installed: nothing filters' : 'Off: nothing filters what reaches the NAS', st: fw.running ? ['On', 'ok'] : ['Off', 'idle'], find: 'firewall firewalld ufw' });
		if (ts) {
			const st = ts.state === 'Running' ? ['Connected', 'ok'] : ts.state === 'NeedsLogin' ? ['Waiting for sign-in', 'warn'] : ts.installed && ts.health?.length ? ['Check', 'warn'] : ts.installed ? ['Off', 'idle'] : ['Not set up', 'idle'];
			r.push({ id: 'ts', g: 'Remote access', name: 'Tailscale', kind: 'VPN service', line: ts.job ? `${ts.job.title}…` : ts.state === 'Running' ? `${ts.dns_name} · ${ts.online} of ${ts.devices} devices online` : ts.state === 'NeedsLogin' ? 'Sign in to add this NAS to your tailnet' : ts.installed ? (ts.health?.[0] ?? 'Installed, not connected') : 'Reach the NAS from anywhere, no ports opened', st, find: ['tailscale', ts.dns_name ?? '', ...(ts.addresses ?? [])].join(' ') });
		}
		if (zt) {
			const okn = zt.networks.filter((n) => n.status === 'OK');
			const wait = zt.networks.find((n) => n.status === 'ACCESS_DENIED' || n.status === 'REQUESTING_CONFIGURATION');
			const st = !zt.installed ? ['Not set up', 'idle'] : zt.job ? ['Working…', 'idle'] : !zt.running || zt.error ? ['Not running', 'err'] : wait && !okn.length ? ['Waiting for approval', 'warn'] : zt.networks.some((n) => n.warnings.length || !['OK', 'ACCESS_DENIED', 'REQUESTING_CONFIGURATION'].includes(n.status)) ? ['Check', 'warn'] : !zt.online ? ['Offline', 'warn'] : ['Online', 'ok'];
			const line = zt.job ? `${zt.job.title}…` : !zt.installed ? 'Join your ZeroTier networks, no ports opened' : wait ? `${wait.name || wait.id} · approve member ${zt.node_id}` : zt.node_id ? `${zt.networks.length} ${zt.networks.length === 1 ? 'network' : 'networks'}${okn[0]?.addresses[0] ? ' · ' + okn[0].addresses[0].split('/')[0] : ''} · ${zt.peers.length} ${zt.peers.length === 1 ? 'peer' : 'peers'}` : zt.error || 'zerotier-one isn’t running';
			r.push({ id: 'zt', g: 'Remote access', name: 'ZeroTier', kind: 'VPN service', line, st, find: ['zerotier', zt.node_id ?? '', ...zt.networks.flatMap((n) => [n.id, n.name, ...n.addresses])].join(' ') });
		}
		if (nb) {
			const st = !nb.installed ? ['Not set up', 'idle'] : nb.job ? ['Working…', 'idle'] : !nb.running ? ['Not running', 'err'] : nb.state === 'Connected' ? (nb.management_connected ? ['Connected', 'ok'] : ['Check', 'warn']) : nb.state === 'NeedsLogin' ? ['Waiting for sign-in', 'warn'] : nb.state === 'Connecting' ? ['Connecting', 'idle'] : nb.state === 'Idle' ? ['Disconnected', 'idle'] : ['Check', 'warn'];
			const line = nb.job ? `${nb.job.title}…` : !nb.installed ? 'Join your NetBird network, no ports opened' : nb.state === 'Connected' ? `${nb.fqdn} · ${nb.connected} of ${nb.peers.length} ${nb.peers.length === 1 ? 'peer' : 'peers'} connected` : nb.state === 'NeedsLogin' ? 'Sign in to add this NAS to your NetBird network' : nb.state === 'Idle' ? 'Signed in, not connected' : nb.running ? (nb.management_error || nb.state || 'Installed, not connected') : 'The netbird service isn’t running';
			r.push({ id: 'nb', g: 'Remote access', name: 'NetBird', kind: 'VPN service', line, st, find: ['netbird', nb.fqdn ?? '', nb.address ?? '', ...nb.peers.map((p) => p.name)].join(' ') });
		}
		if (wg) r.push({ id: 'wg', g: 'Remote access', name: 'WireGuard server', kind: 'VPN on the NAS', line: wg.job ? `${wg.job.title}…` : wg.on ? `wg0 · ${wg.peers.length} ${wg.peers.length === 1 ? 'device' : 'devices'} · ${wg.config?.endpoint}:${wg.config?.port}` : 'Your devices connect straight to the NAS', st: wg.on ? (wg.running ? ['On', 'ok'] : ['Stopped', 'err']) : ['Off', 'idle'], find: ['wireguard wg0', wg.config?.endpoint ?? '', ...wg.peers.map((x) => x.name)].join(' ') });
		r.push(...(wc?.connections ?? []).map(siteRow));
		// with no connection yet, a row to make one, as Tailscale and the
		// WireGuard server are always listed (it had no way in but Add…)
		if (wc && !wc.connections.length) r.push({ id: 'site+', g: 'Remote access', name: 'Connect to another site', kind: 'WireGuard client', line: wc.supported ? 'Join a WireGuard server elsewhere (a backup box, a VPS)' : 'Not supported on this system', st: ['Not set up', 'idle'], find: 'wireguard client another site vpn offsite' });
		if (dd) r.push({ id: 'dd', g: 'Services', name: 'Dynamic DNS', kind: dd.on ? ({ duckdns: 'DuckDNS', cloudflare: 'Cloudflare', url: 'Update URL' })[dd.provider] ?? dd.provider : 'off', line: dd.on ? `${dd.name} · ${dd.error ? 'can’t update: ' + dd.error : dd.ip ? 'points at ' + dd.ip : 'not checked yet'}` : 'Keeps a name pointing at your home', st: dd.on ? (dd.error ? ['Can’t update', 'warn'] : ['On', 'ok']) : ['Off', 'idle'], find: ['dynamic dns', dd.name ?? '', dd.ip ?? ''].join(' ') });
		if (px) r.push({ id: 'px', g: 'Services', name: 'Reverse proxy', kind: 'Caddy', line: px.job ? `${px.job.title}…` : px.on ? `${px.routes.length} ${px.routes.length === 1 ? 'name' : 'names'}${px.signin?.names ? ` · ${px.signin.names} with sign-in` : ''} · ports 80 and 443` : 'Friendly names with HTTPS for your apps', st: px.on ? (px.running ? ['On', 'ok'] : ['Caddy stopped', 'err']) : ['Off', 'idle'], find: ['reverse proxy caddy', ...px.routes.map((x) => x.name)].join(' ') });
		if (pg) {
			const h = (pg.endpoint ?? '').replace(/^https:\/\//, '').replace(/\/.*$/, '');
			const n = pg.api && !pg.api.error ? pg.api.resources.length : null;
			const down = pg.connected && pg.tunnel === 'down';
			const min = down && pg.down_since ? Math.max(1, Math.round((Date.now() - new Date(pg.down_since)) / 60000)) : 0;
			const st = pg.job ? ['Working…', 'idle'] : !pg.connected ? ['Off', 'idle'] : down ? ['Tunnel down', 'warn'] : ['Connected', 'ok'];
			const line = pg.job ? `${pg.job.title}…` : !pg.connected ? 'Publish apps on your Pangolin server' : down ? `Can’t reach ${h} · ${min} min` : n !== null ? `${h} · ${n} ${n === 1 ? 'resource' : 'resources'}` : `Connected · ${h}`;
			r.push({ id: 'pg', g: 'Services', name: 'Pangolin', kind: 'Pangolin site', line, st, find: ['pangolin newt', h, ...(pg.api?.resources ?? []).map((x) => x.host)].join(' ') });
		}
		return r;
	});
	const attention = (r) => r.st[1] === 'err' || r.st[1] === 'warn';
	const GROUPS = ['Interfaces', 'Protection', 'Remote access', 'Services'];
	const FILTERS = [['all', 'All', () => true], ...GROUPS.map((g) => [g, g, (r) => r.g === g]), ['attention', 'Needs attention', attention]];
	const shown = $derived.by(() => {
		const f = FILTERS.find(([k]) => k === filter)?.[2] ?? (() => true);
		const words = q.trim().toLowerCase();
		return rows.filter((r) => f(r) && (!words || `${r.name} ${r.kind} ${r.line} ${r.find}`.toLowerCase().includes(words)));
	});

	// picking: again goes back to the summary; on a phone the panel scrolls into view
	async function choose(id) {
		show = id === show ? '' : id;
		moving = false;
		if (show.startsWith('if:')) pick(show.slice(3));
		else { sel = ''; form = null; bonding = false; vlanning = false; unbond = false; unvlan = false; }
		const u = new URL(location.href);
		if (show && !['add', 'bond', 'vlan', 'site+', 'zt+', 'pg+'].includes(show)) u.searchParams.set('show', show); else u.searchParams.delete('show');
		history.replaceState(history.state, '', u);
		if (show && matchMedia('(max-width: 760px)').matches) { await tick(); detailEl?.scrollIntoView({ behavior: 'smooth', block: 'start' }); }
	}
	$effect(() => { if (show.startsWith('if:') && ov?.handled && sel !== show.slice(3) && ov.interfaces.some((i) => 'if:' + i.name === show)) pick(show.slice(3)); });

	// the summary
	const webPort = location.port || '443';
	// this NAS's own addresses: NetworkManager's interfaces, or (without it,
	// on Debian) the ports System reads (#246)
	const own = $derived.by(() => {
		const r = [];
		for (const i of ov?.handled ? ov.interfaces : []) for (const a of i.addresses) r.push({ addr: a.split('/')[0], note: i.name + (i.default ? ' · default route' : '') });
		for (const p of ov && !ov.handled ? sysnet?.ports ?? [] : []) for (const a of p.addresses ?? []) r.push({ addr: a.split('/')[0], note: p.name + (p.default ? ' · default route' : '') });
		return r;
	});
	// a proxy name leads to Packrat only when its upstream is Packrat's port
	// on this NAS (loopback or one of its addresses), not any :8484 (#245)
	const selfPort = $derived.by(() => {
		const to = px?.apps?.find((a) => a.label.startsWith('Packrat'))?.to;
		try { return to ? new URL(to).port : ''; } catch { return ''; }
	});
	function toPackrat(to) {
		if (!selfPort) return false;
		let u;
		try { u = new URL(/^\w+:\/\//.test(to) ? to : 'http://' + to); } catch { return false; }
		const host = u.hostname.replace(/^\[|\]$/g, '');
		return u.port === selfPort && (['127.0.0.1', 'localhost', '::1'].includes(host) || own.some((o) => o.addr === host));
	}
	const reach = $derived.by(() => {
		const r = own.map((o) => ({ how: 'On your network', addr: `https://${o.addr.includes(':') ? `[${o.addr}]` : o.addr}:${webPort}`, note: o.note }));
		for (const x of px?.on && px.running ? px.routes : []) if (toPackrat(x.to)) r.push({ how: 'By name', addr: `https://${x.name}`, note: 'reverse proxy' });
		if (ts?.state === 'Running') r.push({ how: 'Tailscale', addr: `https://${ts.dns_name}:${webPort}`, note: 'from your tailnet' });
		for (const n of zt?.networks ?? []) if (n.status === 'OK' && n.addresses[0]) r.push({ how: 'ZeroTier', addr: `https://${n.addresses[0].split('/')[0]}:${webPort}`, note: n.name || n.id });
		if (nb?.state === 'Connected' && nb.fqdn) r.push({ how: 'NetBird', addr: `https://${nb.fqdn}:${webPort}`, note: nb.address.split('/')[0] });
		for (const x of pg?.connected && pg.tunnel === 'up' && pg.api && !pg.api.error ? pg.api.resources : []) if (x.self && x.host) r.push({ how: 'Pangolin', addr: `https://${x.host}`, note: x.open ? 'open to anyone' : x.sign_in.join(', ') + ' sign-in' });
		if (wg?.on && wg.running && wg.address) r.push({ how: 'WireGuard', addr: `https://${wg.address}:${webPort}`, note: `${wg.peers.length} ${wg.peers.length === 1 ? 'device' : 'devices'}` });
		return r;
	});
	// loaded far enough to say "none": the network state, and System's ports without NetworkManager
	const reachKnown = $derived(!!ov && (ov.handled || !!sysnet));
	const ifs = $derived(rows.filter((r) => r.g === 'Interfaces' && (r.id.startsWith('if:') || r.id.startsWith('port:'))));
	const tiles = $derived([
		[ifs.length ? `${ifs.filter((r) => r.st[0] === 'Up').length} of ${ifs.length}` : '—', 'Interfaces up'],
		[fw ? (fw.running ? 'On' : 'Off') : '—', 'Firewall'],
		[String((ts?.state === 'Running' ? 1 : 0) + (zt?.networks?.some((n) => n.status === 'OK') ? 1 : 0) + (nb?.state === 'Connected' ? 1 : 0) + (wg?.on && wg.running ? 1 : 0)), 'Ways in from outside'],
		[String((dd?.on ? 1 : 0) + (px?.on ? px.routes.length : 0) + (pg?.api && !pg.api.error ? pg.api.resources.length : 0)), 'Names']
	]);
	const connected = $derived.by(() => {
		if (!clients) return 'Looking…';
		if (!clients.length) return 'No SMB, NFS or SSH clients are connected.';
		const n = (p) => clients.filter((c) => c.proto === p).length;
		return [['smb', 'SMB'], ['nfs', 'NFS'], ['ssh', 'SSH']].filter(([p]) => n(p)).map(([p, l]) => `${n(p)} ${l} ${n(p) === 1 ? 'client' : 'clients'}`).join(' · ');
	});
	const ADDS = $derived([
		['bond', 'Bond', 'Two or more ports as one, for a failover or a faster link.', ov?.handled && ports.length >= 2 && !pending],
		['vlan', 'VLAN', 'A tagged network on a port or bond, with its own address.', ov?.handled && !pending],
		['site+', 'Connection to another site', 'Join a WireGuard server elsewhere, from the config the other side made.', true],
		['zt+', 'ZeroTier network', 'Join a ZeroTier network by its ID (setting ZeroTier up first, if it isn’t).', true],
		['wg', 'WireGuard device', 'A phone or laptop that connects to the NAS’s WireGuard server.', true],
		['px', 'Reverse proxy name', 'A friendly name with HTTPS for an app, or for Packrat itself.', true],
		['pg+', 'Pangolin resource', 'Publish an app on your Pangolin server through this site.', !!pg?.api && !pg.api.error]
	]);
	function add(k) {
		if (k === 'bond') startBond();
		else if (k === 'vlan') startVLAN();
		else choose(k);
	}
	const curRow = $derived(rows.find((r) => r.id === show));
	const sysPort = $derived(show.startsWith('port:') ? sysnet?.ports.find((p) => 'port:' + p.name === show) : null);
</script>

<div class="page">
	<header class="row" style="align-items: flex-end">
		<div style="flex: 1 1 280px; min-width: 0">
			<h1>Network</h1>
			{#if subtitle}<div class="mono small muted" style="margin-top: 6px">{subtitle}</div>{/if}
		</div>
		<button class="primary" aria-expanded={show === 'add'} onclick={() => choose('add')}>Add…</button>
	</header>
	{#if error}<div class="banner err" role="alert">{error}</div>{/if}
	{#if actErr}<div class="banner err" role="alert">{actErr}</div>{/if}
	{#if ov && !ov.handled}<div class="banner warn" role="status">{ov.why}</div>{/if}
	{#if wgPeer && show !== 'wg'}<div class="banner info" role="status"><span style="flex: 1">{wgPeer.name} is added, and its config is shown only once: get it before you leave this page.</span><button class="btn" onclick={() => choose('wg')}>Open WireGuard server</button></div>{/if}

	{#if pending}
		<section class="card pend" aria-live="polite">
			<div class="row" style="align-items: baseline">
				<h2 style="margin: 0">{pending.state === 'applying' ? (pending.summary.startsWith('Move') ? 'Moving to NetworkManager…' : 'Applying the change…') : 'Keep the new settings?'}</h2>
				<span class="pill warn spacer mono">rolls back in {left} s</span>
			</div>
			<p class="mono small" style="margin: 0; color: var(--t2)">{pending.summary}</p>
			{#if confirmURL}
				<p class="note warn">The NAS moves to <strong class="mono">{pending.new_address}</strong>. Open this link there and confirm, or the old settings come back by themselves:</p>
				<div class="row"><a class="mono small grow-link" href={confirmURL}>{confirmURL}</a><button class="btn" onclick={copy}>{copied ? 'Copied' : 'Copy link'}</button></div>
			{:else if pending.state === 'waiting'}
				<p class="note info">You can still reach the NAS here, so it works. Keep the settings, or undo them now; if nobody answers in time, {pending.summary.startsWith('Move') ? 'the restore timer puts the old network setup back' : 'NetworkManager puts the old settings back'} by itself.</p>
			{/if}
			<div class="row">
				<button class="btn" disabled={busy || pending.state !== 'waiting'} onclick={undo}>Undo now</button>
				<button class="primary spacer" disabled={busy || pending.state !== 'waiting'} onclick={keep}>Keep these settings</button>
			</div>
		</section>
	{:else if ended}
		<div class="banner {ended.state === 'kept' ? 'info' : 'warn'}" role="status">
			{ended.state === 'kept' ? 'The new network settings were kept.' : ended.state === 'failed' ? `The change failed. ${ended.error}` : 'The change wasn’t confirmed in time (or was undone): the old settings are back.'}
		</div>
	{/if}

	<div class="row toolbar">
		<div class="chips" role="group" aria-label="Show">
			{#each FILTERS as [k, l, f] (k)}
				<button aria-pressed={filter === k} onclick={() => (filter = k)}>{l} <span class="cnt">{rows.filter(f).length}</span></button>
			{/each}
		</div>
		<input class="find spacer" type="search" bind:value={q} placeholder="Find an interface, address or name" aria-label="Find" />
	</div>

	<div class="split">
		<section class="card list" aria-label="Network">
			{#each GROUPS as g (g)}
				{@const rs = shown.filter((r) => r.g === g)}
				{#if rs.length}
					<h2 class="grp">{g}</h2>
					{#each rs as r (r.id)}
						<button class="item" aria-pressed={show === r.id} onclick={() => choose(r.id)}>
							<span class="dot {r.st[1]}" aria-hidden="true"></span>
							<span class="it">
								<span class="il"><span class="name" class:mono={r.mono}>{r.name}</span><span class="small muted kind">{r.kind}</span></span>
								<span class="small muted name">{r.line}</span>
							</span>
						</button>
					{/each}
				{/if}
			{:else}
				<p class="small muted" style="margin: 10px">Loading…</p>
			{/each}
			{#if rows.length && !shown.length}<p class="small muted" style="margin: 10px">Nothing matches.</p>{/if}
		</section>

		<div class="side" bind:this={detailEl}>
			{#if show === 'add'}
				<section class="card stack" aria-labelledby="add-h">
					<h2 id="add-h" style="margin: 0">Add</h2>
					<div class="kinds">
						{#each ADDS as [k, t, d, ok] (k)}
							<button disabled={!ok} onclick={() => add(k)}><strong>{t}</strong><span class="small">{d}</span></button>
						{/each}
					</div>
					<p class="small muted" style="margin: 0">Tailscale, the WireGuard server, connections to other sites (WireGuard client), Dynamic DNS, the reverse proxy and Pangolin are always in the list: pick one to set it up.</p>
					<div><button class="btn" onclick={() => choose('')}>Cancel</button></div>
				</section>
			{:else if show === 'vlan' && ov?.handled && vlanning && form}
				<section aria-labelledby="vlan-h" class="card stack">
					<div class="dhead"><div><div class="kind">Add</div><h2 id="vlan-h">Make a VLAN</h2></div></div>
				<p class="small" style="margin: 0; color: var(--t2); line-height: 1.55">A VLAN is a separate network on the same cable, told apart by its ID: your switch (or router) sends it to the NAS tagged. The NAS gets an address on it as on any port.</p>
				<div class="fields">
					<label class="fld grow">On port
						<select bind:value={form.parent}>{#each ov.interfaces.filter((i) => (i.kind === 'ethernet' || i.kind === 'bond') && !i.member_of) as p (p.name)}<option value={p.name}>{p.name}</option>{/each}</select>
					</label>
					<label class="fld">VLAN ID<input class="mono short" inputmode="numeric" placeholder="20" bind:value={form.vlan_id} /></label>
					<label class="fld">Name<input class="mono short" value={form.parent && vlanID(form.vlan_id) ? `${form.parent}.${vlanID(form.vlan_id)}` : ''} disabled /></label>
				</div>
				<p class="small muted" style="margin: 0">The ID is from 1 to 4094, as set on your switch.</p>
				{@render ipFields(form, false)}
					<div class="row"><button class="btn" onclick={() => choose('')}>Cancel</button></div>
					{@render planBox()}
				</section>
			{:else if show === 'bond' && ov?.handled && bonding && form}
				<section aria-labelledby="bond-h" class="card stack">
					<div class="dhead"><div><div class="kind">Add</div><h2 id="bond-h">New bond</h2></div></div>
				<div class="fields">
					<label class="fld">Name<input class="mono short" bind:value={form.name} spellcheck="false" /></label>
					<label class="fld grow">Mode
						<select bind:value={form.bond_mode}>{#each MODES as [v, l] (v)}<option value={v}>{l}</option>{/each}</select>
					</label>
				</div>
				<fieldset class="ports">
					<legend>Ports (at least two)</legend>
					{#each ports as p (p.name)}
						<label class="check"><input type="checkbox" value={p.name} bind:group={form.members} /> <span class="mono">{p.name}</span> <span class="small muted">{kindText(p)}{p.addresses.length ? ' · ' + p.addresses.join(', ') : ''}</span></label>
					{/each}
				</fieldset>
				{@render ipFields(form, false)}
				<p class="note info">LACP needs the switch ports set up as one link aggregation group; active-backup works with any switch. The ports' own settings are switched off and come back if you take the bond apart.</p>
					<div class="row"><button class="btn" onclick={() => choose('')}>Cancel</button></div>
					{@render planBox()}
				</section>
			{:else if show.startsWith('if:') && ov?.handled && cur}
				<section aria-labelledby="cfg-h" class="card stack">
					<div class="dhead">
						<div><div class="kind">{kindText(cur)}</div><h2 id="cfg-h" class="mono">{cur.name}</h2></div>
						<span class="pill {cur.state.startsWith('connected') ? 'ok' : 'idle'}">{stateText(cur)}</span>
					</div>
				{#if cur.why}
					<p class="note info">{cur.why}.</p>
				{:else if form}
					{@render ipFields(form, true)}
				{/if}
				<dl class="facts big">
					<dt>Type</dt><dd>{kindText(cur)}</dd>
					<dt>MTU</dt><dd class="mono">{cur.mtu_now || '—'}{cur.mtu ? '' : ' (automatic)'}</dd>
					<dt>Members</dt><dd class="mono">{cur.bond ? cur.bond.members.join(', ') || '—' : cur.member_of ? 'port of ' + cur.member_of : '—'}</dd>
					<dt>MAC</dt><dd class="mono">{cur.mac || '—'}</dd>
					<dt>Profile</dt><dd class="mono">{cur.connection || '—'}</dd>
				</dl>
				{#if cur.bond}
					<div class="row"><button class="btn danger" disabled={!!pending} aria-pressed={unbond} onclick={() => { unbond = !unbond; if (unbond) form = settingsOf(cur); }}>{unbond ? 'Keep the bond' : 'Take the bond apart…'}</button></div>
				{/if}
				{#if cur.vlan}
					<div class="row"><button class="btn danger" disabled={!!pending} aria-pressed={unvlan} onclick={() => { unvlan = !unvlan; if (unvlan) form = settingsOf(cur); }}>{unvlan ? 'Keep the VLAN' : 'Remove the VLAN…'}</button></div>
				{/if}
					<p class="note info">Changes apply with a {ov.rollback_seconds}-second rollback. If you can't confirm from the new address, Packrat restores the old settings.</p>
					{@render planBox()}
				</section>
			{:else if show === 'move' && ov && !ov.handled && ov.move && !ov.move.why}
				<section class="card stack" aria-labelledby="move-h">
					<div class="dhead"><div><div class="kind">{ov.move.from}</div><h2 id="move-h">Move to NetworkManager</h2></div><span class="pill warn">Needs a move</span></div>
					<p class="small" style="margin: 0; color: var(--t2); line-height: 1.5">{ov.move.from} sets up this system's network. Packrat changes the network through NetworkManager, with a 60-second rollback for every change. Moving copies the old setup first and recreates each port's settings; unless you keep it within 2 minutes, a timer puts the old setup back by itself.</p>
					<div class="tablewrap"><table>
						<thead><tr><th>Port</th><th>Now ({ov.move.from})</th><th>Gateway</th><th>DNS</th><th></th></tr></thead>
						<tbody>
							{#each ov.move.ports as p (p.name)}
								<tr>
									<td class="mono">{p.name}</td>
									<td class="mono">{p.mode === 'dhcp' ? 'DHCP' : 'static'} · {p.address}</td>
									<td class="mono">{p.gateway || '—'}</td>
									<td class="mono">{p.dns.join(', ') || '—'}</td>
									<td>{#if p.address_may_change}<label class="small" style="display: flex; gap: 6px; align-items: center"><input type="checkbox" bind:checked={staticPorts[p.name]} /> Keep {p.address.split('/')[0]} (static)</label>{/if}</td>
								</tr>
							{/each}
						</tbody>
					</table></div>
					{#if !moving}<div><button class="btn" onclick={() => (moving = true)}>Review the move…</button></div>{:else}{@render planBox()}{/if}
				</section>
			{:else if sysPort}
				<section class="card stack" aria-labelledby="port-h">
					<div class="dhead"><div><div class="kind">Network port{sysPort.bond ? ' · bond' : ''}</div><h2 id="port-h" class="mono">{sysPort.name}</h2></div><span class="pill {sysPort.link === 'up' ? 'ok' : 'idle'}">{sysPort.link === 'up' ? 'Link up' : 'No link'}</span></div>
					<dl class="facts big">
						<dt>Address</dt><dd class="mono">{sysPort.addresses?.join(', ') || '—'}{sysPort.dhcp ? ' · DHCP' : ''}{sysPort.default ? ' · default route' : ''}</dd>
						<dt>Driver</dt><dd class="mono">{sysPort.driver || '—'}</dd>
					</dl>
					<p class="note info">Packrat shows this port; changing it needs NetworkManager{ov?.move && !ov.move.why ? ' (Move to NetworkManager, in this list)' : ''}.</p>
				</section>
			{:else if show === 'fw' && fw}
				<FirewallCard {fw} {readOnly} onchange={others} />
			{:else if show === 'ts'}
				<TailscaleCard {readOnly} onchange={others} />
			{:else if show === 'zt' || show === 'zt+'}
				{#key show}<ZeroTierCard {readOnly} joining={show === 'zt+'} onchange={others} />{/key}
			{:else if show === 'nb'}
				<NetBirdCard {readOnly} onchange={others} />
			{:else if show === 'wg'}
				<WireGuardSection {readOnly} lanNets={(fw?.local ?? []).map((n) => n.network)} onchange={others} peer={wgPeer} onpeer={(p) => (wgPeer = p)} />
			{:else if show === 'site+'}
				<WGConnections {readOnly} adding onadded={(n) => { others(); choose('site:' + n); }} oncancel={() => choose('')} onchange={others} />
			{:else if show.startsWith('site:')}
				<!-- a fresh panel per site: no plan or late reply carries over (#231) -->
				{#key show}<WGConnections {readOnly} only={show.slice(5)} onchange={others} />{/key}
			{:else if show === 'dd'}
				<DDNSSection {readOnly} onchange={others} />
			{:else if show === 'px'}
				<ProxyCard {readOnly} onchange={others} />
			{:else if show === 'pg' || show === 'pg+'}
				{#key show}<PangolinCard {readOnly} publishing={show === 'pg+'} onchange={others} />{/key}
			{:else}
				<section class="card stack" aria-labelledby="sum-h">
					<h2 id="sum-h" style="margin: 0">The network</h2>
					<div class="tiles">{#each tiles as [n, l] (l)}<div><strong>{n}</strong><span class="small muted">{l}</span></div>{/each}</div>
					{#if rows.some(attention)}
						<div>
							<h3>Needs attention</h3>
							{#each rows.filter(attention) as r (r.id)}
								<div class="line"><span class="pill {r.st[1]}">{r.st[0]}</span><button class="linkish" class:mono={r.mono} onclick={() => choose(r.id)}>{r.name}</button><span class="small" style="color: var(--t2)">{r.line}</span></div>
							{/each}
						</div>
					{/if}
					<div>
						<h3>Ways to reach this NAS</h3>
						{#each reach as w, i (i)}
							<div class="line"><span class="how">{w.how}</span><span class="mono small">{w.addr}</span><span class="small muted spacer">{w.note}</span></div>
						{:else}
							<p class="small muted" style="margin: 0">{reachKnown ? 'No address known: the NAS has no IPv4 address on a port Packrat sees.' : 'Looking…'}</p>
						{/each}
					</div>
					<div>
						<h3>Connected now</h3>
						<div class="line"><span class="small">{connected}</span><span class="mono small muted spacer">pkr net clients</span></div>
					</div>
					<p class="small muted" style="margin: 0">Pick something on the left to see it and change it.</p>
				</section>
			{/if}
		</div>
	</div>
</div>

{#snippet ipFields(f, live)}
	<div class="seg" role="group" aria-label="IPv4 mode">
		{#each [['dhcp', 'DHCP'], ['static', 'Static']] as [v, l] (v)}<button aria-pressed={f.mode === v} onclick={() => { f.mode = v; if (v === 'static' && live && !f.address) { f.address = cur.addresses[0] ?? ''; f.gateway = cur.gateway ?? ''; } }}>{l}</button>{/each}
	</div>
	<div class="two">
		{#if f.mode === 'static'}
			<label class="fld">IPv4 address<input class="mono" bind:value={f.address} placeholder="192.168.1.20/24" spellcheck="false" autocomplete="off" /></label>
			<label class="fld">Gateway<input class="mono" bind:value={f.gateway} placeholder="192.168.1.1" spellcheck="false" autocomplete="off" /></label>
		{:else}
			<label class="fld">IPv4 address<input class="mono ro" value={live ? cur.addresses.join(', ') || 'from DHCP' : 'from DHCP'} readonly /></label>
			<label class="fld">Gateway<input class="mono ro" value={live ? cur.gateway || 'from DHCP' : 'from DHCP'} readonly /></label>
		{/if}
		<label class="fld">DNS servers<input class="mono" bind:value={f.dns} placeholder={f.mode === 'dhcp' ? (live && cur.dns_now.length ? cur.dns_now.join(', ') + ' (DHCP)' : 'from DHCP') : '9.9.9.9, 1.1.1.1'} spellcheck="false" autocomplete="off" /></label>
		<label class="fld">Search domain<input class="mono" bind:value={f.search} placeholder="home.arpa" spellcheck="false" autocomplete="off" /></label>
		<label class="fld">MTU<input class="mono" bind:value={f.mtu} placeholder="automatic" inputmode="numeric" /></label>
	</div>
{/snippet}

{#snippet planBox()}
	{#if planErr}<p class="note err">{planErr}</p>{/if}
	{#if plan}
		<div class="stack plan" class:stale={planning}>
			<div class="tablewrap"><table>
				<thead><tr><th>Setting</th><th>Now</th><th>After</th></tr></thead>
				<tbody>{#each plan.changes as c, i (i)}<tr><td>{c.label}</td><td class="mono">{c.before}</td><td class="mono">{c.after}</td></tr>{/each}</tbody>
			</table></div>
			{#each plan.warnings as w, i (i)}<p class="note warn">{w}</p>{/each}
			{#each plan.notes as n, i (i)}<p class="note info">{n}</p>{/each}
			<div>
				<div class="small muted" style="margin-bottom: 6px">{plan.action === 'move' ? 'What Packrat will run, with a timer that puts the old setup back unless you keep it' : 'What Packrat will run, inside a NetworkManager checkpoint'}</div>
				<pre class="code">{plan.commands.join('\n')}</pre>
			</div>
			<p class="mono small muted" style="margin: 0">Same thing from a terminal: <span style="color: var(--tx)">{plan.pkr}</span></p>
			<div class="row"><button class="primary big" disabled={!canApply} onclick={apply}>{busy ? 'Applying…' : 'Apply with rollback'}</button></div>
			{#if readOnly}<p class="small muted" style="margin: 0">Read-only mode: you can see the plan; applying needs managing mode.</p>{/if}
		</div>
	{/if}
{/snippet}

<style>
	h1 { margin: 0; font-size: 28px; font-weight: 700; letter-spacing: -0.02em; }
	h2 { margin: 0 0 12px; font-size: 16px; font-weight: 600; }
	h3 { margin: 0 0 6px; font-size: 14px; font-weight: 600; }
	/* the list and its details, as on Backups and Jobs */
	.toolbar { gap: 8px; }
	.find { min-height: 36px; width: 260px; max-width: 100%; box-sizing: border-box; padding: 0 10px; border-radius: 8px; border: 1px solid var(--bd); background: var(--sf); color: var(--tx); font: inherit; font-size: 13px; }
	.cnt { opacity: 0.75; }
	.split { display: flex; flex-wrap: wrap; gap: 16px; align-items: flex-start; }
	.list { flex: 1 1 320px; max-width: 400px; min-width: 0; padding: 6px; display: flex; flex-direction: column; }
	.side { flex: 2 1 420px; min-width: 0; display: flex; flex-direction: column; gap: 16px; }
	.grp { margin: 0; padding: 12px 12px 6px; font-size: 12px; font-weight: 600; color: var(--mu); text-transform: uppercase; letter-spacing: 0.04em; }
	.item { display: flex; align-items: center; gap: 12px; width: 100%; min-height: 56px; padding: 10px 12px; border: 0; border-radius: 8px; background: transparent; color: var(--tx); font: inherit; text-align: left; cursor: pointer; }
	.item:hover { background: var(--sb); }
	.item[aria-pressed='true'] { background: var(--as); box-shadow: inset 0 0 0 1px var(--ac); }
	.dot { flex: none; width: 10px; height: 10px; border-radius: 50%; background: var(--pa); }
	.dot.ok { background: var(--ok); }
	.dot.warn { background: var(--wn); }
	.dot.err { background: var(--er); }
	.it { flex: 1; min-width: 0; display: flex; flex-direction: column; gap: 3px; }
	.il { display: flex; align-items: center; gap: 8px; min-width: 0; }
	.name { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; min-width: 0; }
	.il .name { font-weight: 500; }
	.kind { margin-left: auto; white-space: nowrap; }
	.tiles { display: grid; grid-template-columns: repeat(auto-fit, minmax(120px, 1fr)); gap: 12px; }
	.tiles div { display: flex; flex-direction: column; gap: 2px; padding: 12px 14px; border-radius: 10px; background: var(--bg); border: 1px solid var(--bd); }
	.tiles strong { font-size: 22px; font-weight: 700; }
	.line { display: flex; flex-wrap: wrap; gap: 6px 12px; align-items: baseline; padding: 8px 0; border-top: 1px solid var(--bd); font-size: 13px; }
	.line .how { min-width: 140px; color: var(--t2); }
	.linkish { padding: 0; border: 0; background: none; color: var(--ac); font: inherit; font-size: 13px; cursor: pointer; text-align: left; }
	.linkish:hover { text-decoration: underline; }
	.kinds { display: grid; grid-template-columns: repeat(auto-fit, minmax(200px, 1fr)); gap: 10px; }
	.kinds button { display: flex; flex-direction: column; gap: 6px; min-height: 44px; padding: 14px; border-radius: 10px; border: 1px solid var(--bd); background: var(--sf); color: var(--tx); font: inherit; text-align: left; cursor: pointer; }
	.kinds button:hover:not(:disabled) { border-color: var(--ac); background: var(--as); }
	.kinds button:disabled { opacity: 0.5; cursor: not-allowed; }
	.kinds .small { color: var(--t2); line-height: 1.45; }
	.small { font-size: 13px; }
	.xs { font-size: 11px; }
	.stack { display: flex; flex-direction: column; gap: 14px; }
	.seg { align-self: flex-start; }
	.two { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 12px; }
	.fields { display: flex; flex-wrap: wrap; gap: 12px; align-items: flex-end; }
	.fld { display: flex; flex-direction: column; gap: 6px; font-size: 12px; color: var(--mu); }
	.fld.grow { flex: 1 1 200px; }
	.fld input, .fld select { min-height: 40px; box-sizing: border-box; padding: 0 10px; border-radius: 8px; border: 1px solid var(--bd); background: var(--sf); color: var(--tx); font: inherit; font-size: 13px; }
	.fld input.ro { color: var(--mu); background: var(--sb); }
	.fld input.short { width: 110px; }
	.ports { margin: 0; padding: 10px 12px; border: 1px solid var(--bd); border-radius: 8px; display: flex; flex-direction: column; gap: 4px; }
	.ports legend { padding: 0 4px; font-size: 12px; color: var(--mu); }
	.check { display: flex; align-items: center; gap: 8px; font-size: 13px; min-height: 32px; flex-wrap: wrap; }
	.pend { display: flex; flex-direction: column; gap: 12px; border-color: var(--wn); }
	.grow-link { flex: 1 1 260px; overflow-wrap: anywhere; }
	.note { margin: 0; padding: 10px 12px; border-radius: 8px; font-size: 13px; line-height: 1.45; }
	.note.warn { background: var(--ws); color: var(--wn); }
	.note.info { background: var(--as); color: var(--at); }
	.note.err { background: var(--es); color: var(--er); }
	.code { margin: 0; padding: 12px 14px; border-radius: 8px; background: var(--code); color: var(--code-tx); font-size: 12px; line-height: 1.6; overflow-x: auto; white-space: pre-wrap; word-break: break-all; }
	.plan.stale { opacity: 0.6; }
	dl.facts.big { font-size: 13px; gap: 8px 16px; }
	.primary { display: inline-flex; align-items: center; justify-content: center; min-height: 40px; padding: 0 16px; border-radius: 8px; border: 0; background: var(--ac); color: var(--on); font: inherit; font-weight: 600; cursor: pointer; }
	.primary:disabled, .btn:disabled { opacity: 0.5; cursor: not-allowed; }
	.big { min-height: 44px; flex: 1; }
	.danger { color: var(--er); }
	.pill { margin-bottom: 0; }
	@media (max-width: 760px) {
		.two { grid-template-columns: minmax(0, 1fr); }
		.list { max-width: none; }
		.find { width: 100%; margin-left: 0; }
	}
</style>
