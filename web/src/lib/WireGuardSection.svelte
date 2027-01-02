<script>
	// Network › Remote access: the WireGuard server (Phase 10, owner
	// 2026-12-12; design NetworkWireGuard.dc.html). A device's config is
	// shown once: it holds that device's private key.
	import { api, applyReviewed, changedNote } from './api.js';
	import { hidden, poll, SLOW_LIMIT } from './poll.js';

	// peer / onpeer: a new device's one-time config lives with the page, so
	// leaving this panel before Apply returns doesn't lose it (#237); Done
	// clears it. Never kept in browser storage.
	let { readOnly = false, lanNets = [], onchange = () => {}, peer = null, onpeer = () => {} } = $props();
	let wg = $state(null), plan = $state(null), pending = $state(null), busy = $state(false), err = $state('');
	let port = $state(51820), network = $state('10.8.0.0/24'), endpoint = $state(''), reach = $state('nas'), peerName = $state('');
	const shown = $derived(peer); // { name, conf }
	let copied = $state(false);

	async function load(signal) {
		try {
			wg = await api.wireguard(signal);
			if (!endpoint && wg.suggest) endpoint = wg.suggest;
		} catch (e) { err = e.message; }
	}
	$effect(() => poll(load, () => (wg?.job ? 3000 : 30000), hidden, SLOW_LIMIT));

	const lan = $derived(lanNets.filter((n) => /^\d+\.\d+\.\d+\.\d+\/\d+$/.test(n) && !n.startsWith('100.64.')));
	function request(action, peer) {
		if (action === 'setup') return { action, port: +port, network: network.trim(), endpoint: endpoint.trim(), reach_lan: reach === 'lan' ? lan : [] };
		return { action, peer };
	}
	async function review(action, peer) {
		busy = true; err = '';
		try { pending = request(action, peer); plan = await api.wireguardPlan(pending); } catch (e) { err = e.message; pending = null; } finally { busy = false; }
	}
	async function apply() {
		busy = true; err = '';
		try {
			const { res, replanned, gone } = await applyReviewed(api.wireguardPlan, api.wireguardApply, pending, plan);
			if (replanned || gone) { plan = replanned ?? null; if (gone) { err = gone; pending = null; } await load(); return; }
			if (res.peer_config) onpeer({ name: pending.peer, conf: res.peer_config });
			if (pending.action === 'peer-add') peerName = '';
			plan = null; pending = null;
			await load(); onchange();
		} catch (e) { err = e.message; } finally { busy = false; }
	}
	function download() {
		const a = document.createElement('a');
		a.href = URL.createObjectURL(new Blob([shown.conf], { type: 'text/plain' }));
		a.download = `${shown.name}.conf`;
		a.click();
		URL.revokeObjectURL(a.href);
	}
	async function copy() {
		try { await navigator.clipboard.writeText(shown.conf); copied = true; setTimeout(() => (copied = false), 2000); } catch { /* select the text */ }
	}
	const ago = (t) => {
		if (!t) return 'never';
		const s = (Date.now() - new Date(t)) / 1000;
		return s < 120 ? 'just now' : s < 3600 ? `${Math.round(s / 60)} min ago` : s < 86400 ? `${Math.round(s / 3600)} h ago` : new Date(t).toLocaleDateString();
	};
</script>

{#if wg}
<section class="card sec" aria-labelledby="wg-h">
	<div class="dhead">
		<div><div class="kind">VPN on the NAS{wg.on ? ' · wg0' : ''}</div><h2 id="wg-h">WireGuard server</h2></div>
		<span class="pill" class:ok={wg.on && wg.running} class:warn={wg.on && !wg.running} class:idle={!wg.on}>{wg.on ? (wg.running ? `On · ${wg.peers.length} ${wg.peers.length === 1 ? 'device' : 'devices'}` : 'Stopped') : 'Off'}</span>
	</div>
	{#if err}<p class="note err" role="alert">{err}</p>{/if}

	{#if plan}
		<div class="stack">
			<h4>{({ setup: 'Set up WireGuard', 'peer-add': `Add ${pending.peer}`, 'peer-remove': `Remove ${pending.peer}`, remove: 'Remove WireGuard' })[plan.action]}: the plan</h4>
			{#if plan.replanned}<p class="note warn" role="status">{changedNote}</p>{/if}
			<pre class="code mono">{plan.commands.join('\n')}</pre>
			{#each plan.notes as n, i (i)}<p class="note info">{n}</p>{/each}
			{#each plan.warnings as w, i (i)}<p class="note warn">{w}</p>{/each}
			<div class="row actions">
				<span class="mono small muted">{plan.pkr}</span>
				<span class="spacer"></span>
				<button class="btn" onclick={() => { plan = null; pending = null; }}>Cancel</button>
				<button class={plan.action.includes('remove') ? 'btn danger' : 'primary'} disabled={busy || readOnly} onclick={apply}>{busy ? 'Working…' : ({ setup: 'Set up WireGuard', 'peer-add': 'Add the device', 'peer-remove': 'Remove the device', remove: 'Remove WireGuard' })[plan.action]}</button>
			</div>
			{#if readOnly}<p class="small muted" style="margin: 0">Read-only mode: switch to managing to apply it.</p>{/if}
		</div>
	{:else if wg.job}
		<p class="note info" role="status">{wg.job.title}: {wg.job.progress_text || wg.job.state}… <a href="/jobs?job={wg.job.id}">job {wg.job.id}</a></p>
	{:else if !wg.supported}
		<p class="small muted" style="margin: 0">Packrat sets WireGuard up on AlmaLinux 10, Fedora and Debian 13.</p>
	{:else if !wg.on}
		<p class="lead">A VPN server on the NAS, without any outside service: your devices connect straight to it. It needs a UDP port forwarded on your router to this NAS, and a name for your public address (Dynamic DNS, below) unless it never changes.</p>
		<div class="grid">
			<label>Port (UDP)<input class="mono" type="number" min="1024" max="65535" bind:value={port} /></label>
			<label>VPN network<input class="mono" bind:value={network} /></label>
			<label>Devices reach
				<select bind:value={reach}>
					<option value="nas">The NAS only</option>
					<option value="lan" disabled={!lan.length}>The NAS and my LAN{lan.length ? ` (${lan.join(', ')})` : ''}</option>
				</select>
			</label>
			<label>Endpoint (what devices dial)<input class="mono" placeholder="home.duckdns.org or your public address" bind:value={endpoint} /></label>
		</div>
		<div><button class="primary" disabled={busy || !endpoint.trim()} onclick={() => review('setup')}>Set up WireGuard…</button></div>
	{:else}
		<dl class="facts big">
			<dt>Endpoint</dt><dd class="mono">{wg.config.endpoint}:{wg.config.port}</dd>
			<dt>VPN network</dt><dd class="mono">{wg.config.network} (NAS {wg.address})</dd>
			<dt>Devices reach</dt><dd>{wg.config.reach_lan?.length ? `The NAS and ${wg.config.reach_lan.join(', ')}` : 'The NAS only'}</dd>
		</dl>
		<div class="peers">
			<div class="ph"><span>Device</span><span>Address</span><span>Last seen</span><span></span></div>
			{#each wg.peers as p (p.name)}
				<div class="pr"><span style="font-weight: 500">{p.name}</span><span class="mono small">{p.address}</span><span style="color: var(--t2)">{ago(p.last_seen)}</span><button class="btn danger small-btn" disabled={busy} onclick={() => review('peer-remove', p.name)}>Remove…</button></div>
			{:else}
				<div class="pr"><span class="muted small">No devices yet: add one below.</span></div>
			{/each}
			<div class="add">
				<input placeholder="New device's name, like alex-phone" bind:value={peerName} onkeydown={(e) => e.key === 'Enter' && peerName.trim() && review('peer-add', peerName.trim().toLowerCase())} aria-label="New device's name" />
				<button class="primary" disabled={busy || !peerName.trim()} onclick={() => review('peer-add', peerName.trim().toLowerCase())}>Add device</button>
			</div>
		</div>
		{#if shown}
			<div class="conf">
				<div style="font-weight: 600; color: var(--at)">{shown.name} is added. Import this into its WireGuard app</div>
				<div class="small" style="color: var(--t2); line-height: 1.5">It holds the device's private key: Packrat shows it this once and doesn't keep it. Download the file, or copy the text into the app's "Create from file" or "Add empty tunnel".</div>
				<pre class="code mono">{shown.conf}</pre>
				<div class="row" style="gap: 8px; flex-wrap: wrap">
					<button class="primary" onclick={download}>Download {shown.name}.conf</button>
					<button class="btn" onclick={copy}>{copied ? 'Copied' : 'Copy the text'}</button>
					<button class="btn" onclick={() => onpeer(null)}>Done</button>
				</div>
			</div>
		{/if}
		<p class="small muted" style="margin: 0">On your router, forward UDP port {wg.config.port} to this NAS. <span class="mono">pkr wireguard peer add NAME</span></p>
		<div><button class="btn danger" disabled={busy} onclick={() => review('remove')}>Remove WireGuard…</button></div>
	{/if}
</section>
{/if}

<style>
	.sec { display: flex; flex-direction: column; gap: 12px; }
	.stack { display: flex; flex-direction: column; gap: 10px; }
	h4 { margin: 0; font-size: 14px; font-weight: 600; }
	.lead { margin: 0; font-size: 13px; color: var(--t2); line-height: 1.55; max-width: 820px; }
	.grid { display: grid; grid-template-columns: repeat(auto-fill, minmax(220px, 1fr)); gap: 12px; max-width: 900px; }
	label { display: flex; flex-direction: column; gap: 6px; font-size: 13px; font-weight: 500; }
	input, select { min-height: 44px; padding: 0 12px; border-radius: 8px; border: 1px solid var(--bd); background: var(--bg); color: var(--tx); font: inherit; font-size: 13px; }
	.peers { border: 1px solid var(--bd); border-radius: 10px; overflow: hidden; }
	.ph, .pr { display: grid; grid-template-columns: 1.4fr 1fr 1.2fr auto; gap: 12px; align-items: center; padding: 8px 14px; border-bottom: 1px solid var(--bd); font-size: 13px; }
	.ph { font-size: 12px; color: var(--mu); }
	.add { display: flex; gap: 8px; padding: 10px 14px; }
	.add input { flex: 1; min-width: 0; }
	.conf { display: flex; flex-direction: column; gap: 10px; padding: 14px; border-radius: 10px; border: 1px solid var(--ac); background: var(--as); }
	.code { margin: 0; padding: 12px 14px; border-radius: 8px; background: var(--code); color: var(--code-tx); font-size: 12px; line-height: 1.6; white-space: pre-wrap; word-break: break-all; }
	.actions { gap: 8px; flex-wrap: wrap; align-items: center; }
	.primary { min-height: 44px; padding: 0 16px; border-radius: 8px; border: 0; background: var(--ac); color: var(--on); font: inherit; font-weight: 600; cursor: pointer; }
	.primary:disabled, .btn:disabled { opacity: 0.55; cursor: not-allowed; }
	.btn { min-height: 44px; }
	.small-btn { min-height: 40px; font-size: 13px; }
	.danger { color: var(--er); }
	.note { margin: 0; padding: 10px 12px; border-radius: 8px; font-size: 13px; line-height: 1.5; }
	.note.info { background: var(--as); color: var(--at); }
	.note.warn { background: var(--ws); color: var(--wn); }
	.note.err { background: var(--es); color: var(--er); }
	@media (max-width: 640px) { .ph { display: none; } .pr { grid-template-columns: 1fr auto; } }
</style>
