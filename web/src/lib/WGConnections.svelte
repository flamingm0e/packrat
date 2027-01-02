<script>
	// Network › Remote access: connections to other sites, the NAS as a
	// WireGuard client (Phase 10, owner 2026-12-12, #182; design
	// NetworkWireGuardClient.dc.html). Split tunnel only, each on wg1 … wg9,
	// brought up with a 60-second rollback that the page keeps. On the
	// Network page (NetworkSplit.dc.html) it shows one connection (only), or
	// the form that makes one (adding: Add… › Connection to another site).
	import { api, applyReviewed, changedNote } from './api.js';
	import { hidden, poll, SLOW_LIMIT } from './poll.js';

	let { readOnly = false, only = '', adding = false, onchange = () => {}, onadded = () => {}, oncancel = () => {} } = $props();
	let st = $state(null), plan = $state(null), pending = $state(null), busy = $state(false), err = $state(''), formErr = $state('');
	let open = $state(false), mode = $state('paste'), name = $state(''), conf = $state('');
	$effect(() => { if (adding) open = true; });
	let hand = $state({ privateKey: '', address: '', publicKey: '', preshared: '', endpoint: '', allowed: '', keepalive: 25 });
	let now = $state(Date.now());

	async function load(signal) {
		try { st = await api.wgConnections(signal); now = Date.now(); } catch (e) { err = e.message; }
	}
	const pendingKeep = $derived(st?.connections.filter((c) => c.waiting && (!only || c.name === only)) ?? []);
	const one = $derived(only ? st?.connections.find((c) => c.name === only) : null);
	const waiting = $derived(pendingKeep.length > 0);
	$effect(() => poll(load, () => (st?.job || waiting ? 3000 : 30000), hidden, SLOW_LIMIT));
	$effect(() => {
		if (!waiting) return;
		const t = setInterval(() => (now = Date.now()), 1000);
		return () => clearInterval(t);
	});
	const left = (c) => Math.max(0, Math.ceil((new Date(c.rollback_until) - now) / 1000));

	function handConf() {
		const h = hand;
		return `[Interface]\nPrivateKey = ${h.privateKey.trim()}\nAddress = ${h.address.trim()}\n\n[Peer]\nPublicKey = ${h.publicKey.trim()}\n` +
			(h.preshared.trim() ? `PresharedKey = ${h.preshared.trim()}\n` : '') +
			`Endpoint = ${h.endpoint.trim()}\nAllowedIPs = ${h.allowed.trim()}\nPersistentKeepalive = ${+h.keepalive || 25}\n`;
	}
	async function upload(e) {
		const input = e.currentTarget;
		const f = input.files?.[0];
		if (!f) return;
		conf = await f.text();
		if (!name) name = f.name.replace(/\.conf$/i, '').toLowerCase().replace(/[^a-z0-9._-]/g, '-').slice(0, 32);
		input.value = '';
	}
	async function review(q) {
		busy = true; err = ''; formErr = '';
		try { pending = q; plan = await api.wgConnPlan(q); } catch (e) { (q.action === 'connect' ? (formErr = e.message) : (err = e.message)); pending = null; } finally { busy = false; }
	}
	const reviewConnect = () => review({ action: 'connect', name: name.trim(), conf: mode === 'paste' ? conf : handConf() });
	async function apply() {
		busy = true; err = '';
		try {
			const { replanned, gone } = await applyReviewed(api.wgConnPlan, api.wgConnApply, pending, plan);
			if (replanned || gone) { plan = replanned ?? null; if (gone) { err = gone; pending = null; } await load(); return; }
			const made = pending.action === 'connect' ? pending.name : '';
			if (made) { open = false; name = ''; conf = ''; hand = { privateKey: '', address: '', publicKey: '', preshared: '', endpoint: '', allowed: '', keepalive: 25 }; }
			plan = null; pending = null;
			await load();
			if (made) onadded(made); else onchange();
		} catch (e) { err = e.message; } finally { busy = false; }
	}
	// keep, undo, disconnect: what the plan shows is what the button says
	async function quick(action, n) {
		busy = true; err = '';
		try {
			const q = { action, name: n };
			const pl = await api.wgConnPlan(q);
			await api.wgConnApply({ ...q, revision: pl.revision });
			await load(); onchange();
		} catch (e) { err = e.message; } finally { busy = false; }
	}
	const ago = (t) => {
		if (!t) return 'never';
		const s = (now - new Date(t)) / 1000;
		return s < 120 ? `${Math.max(0, Math.round(s))} s ago` : s < 3600 ? `${Math.round(s / 60)} min ago` : s < 86400 ? `${Math.round(s / 3600)} h ago` : new Date(t).toLocaleDateString();
	};
	const stale = (c) => c.running && !c.waiting && now - new Date(c.up) > 600000 && (!c.last_handshake || now - new Date(c.last_handshake) > 600000);
	const n = $derived(st?.connections.filter((c) => c.running).length ?? 0);
	const titleOf = (a) => ({ install: 'Install wireguard-tools', connect: `Connect ${pending?.name}`, up: `Reconnect ${pending?.name}`, remove: `Remove ${pending?.name}` })[a] ?? a;
</script>

{#if st}
<section class="card sec" aria-labelledby="wc-h">
	{#if only}
		<div class="dhead">
			<div><div class="kind">Connection to another site{one ? ` · ${one.interface}` : ''}</div><h2 id="wc-h">{only}</h2></div>
			{#if one}<span class="pill" class:ok={one.running && !one.waiting && !stale(one)} class:info={one.waiting} class:warn={stale(one) || (one.enabled && !one.running && !one.rolled_back)} class:idle={!one.running && !(one.enabled && !one.rolled_back)}>{one.waiting ? 'Waiting to be kept' : one.running ? (stale(one) ? 'No handshake' : 'Connected') : one.rolled_back ? 'Not kept in time' : one.enabled ? 'Should be up' : 'Disconnected'}</span>{/if}
		</div>
	{:else}
		<div class="dhead">
			<div><div class="kind">Add</div><h2 id="wc-h">Connect to another site</h2></div>
		</div>
	{/if}
	<p class="lead">The NAS joins a WireGuard server somewhere else, such as a backup box at another house or a VPS, and reaches only the networks you list through it. Its own internet traffic, the LAN and the web UI don't go through the tunnel.</p>
	{#if err}<p class="note err" role="alert">{err}</p>{/if}

	{#each pendingKeep as c (c.name)}
		<div class="conf" role="status">
			<div style="font-weight: 600; color: var(--at)">Can you still see this page? Keep {c.name}</div>
			<div class="small" style="color: var(--t2); line-height: 1.5">{c.interface} is {c.running ? 'up' : 'starting'}{c.last_handshake ? `, with a handshake with ${c.endpoint} (${ago(c.last_handshake)})` : `; no handshake with ${c.endpoint} yet`}. It comes down again in <strong>{left(c)} s</strong> unless you keep it.</div>
			<div class="row" style="gap: 8px; flex-wrap: wrap">
				<button class="primary" disabled={busy || readOnly || !c.running || !left(c)} onclick={() => quick('keep', c.name)}>Keep the connection</button>
				<button class="btn" disabled={busy || readOnly} onclick={() => quick('undo', c.name)}>Undo now</button>
			</div>
		</div>
	{/each}

	{#if plan}
		<div class="stack">
			<h4>{titleOf(plan.action)}: the plan</h4>
			{#if plan.replanned}<p class="note warn" role="status">{changedNote}</p>{/if}
			{#if plan.read}
				<dl class="facts">
					<dt>Other side</dt><dd class="mono">{plan.read.endpoint}</dd>
					<dt>This NAS in the tunnel</dt><dd class="mono">{plan.read.address.join(', ')}</dd>
					<dt>Reaches</dt><dd class="mono">{plan.read.allowed_ips.join(', ')}</dd>
					<dt>Keepalive</dt><dd>every {plan.read.keepalive} s</dd>
				</dl>
			{/if}
			<pre class="code mono">{plan.commands.join('\n')}</pre>
			{#each plan.notes as t, i (i)}<p class="note info">{t}</p>{/each}
			{#each plan.warnings as w, i (i)}<p class="note warn">{w}</p>{/each}
			{#if plan.action === 'connect'}<p class="small muted" style="margin: 0">The private key is kept root-only in <span class="mono">/etc/wireguard/{plan.read?.interface}.conf</span> and never shown again.</p>{/if}
			<div class="row actions">
				<span class="mono small muted">{plan.pkr}</span>
				<span class="spacer"></span>
				<button class="btn" disabled={busy} onclick={() => { plan = null; pending = null; }}>Back</button>
				<button class={plan.action === 'remove' ? 'btn danger' : 'primary'} disabled={busy || readOnly} onclick={apply}>{busy ? 'Working…' : ({ install: 'Install', connect: 'Connect with rollback', up: 'Connect with rollback', remove: 'Remove the connection' })[plan.action]}</button>
			</div>
			{#if readOnly}<p class="small muted" style="margin: 0">Read-only mode: switch to managing to apply it.</p>{/if}
		</div>
	{:else if st.job}
		<p class="note info" role="status">{st.job.title}: {st.job.progress_text || st.job.state}… <a href="/jobs?job={st.job.id}">job {st.job.id}</a></p>
	{:else if !st.supported}
		<p class="small muted" style="margin: 0">Packrat sets WireGuard up on AlmaLinux 10, Fedora and Debian 13.</p>
	{:else if open}
		<div class="form">
			{#if !st.tools}
				<p class="note warn">wireguard-tools isn't installed. <button class="btn" disabled={busy} onclick={() => review({ action: 'install' })}>Install it…</button></p>
			{/if}
			<div class="grid">
				<label>Name<input class="mono" placeholder="offsite" bind:value={name} /><span class="hint">Lowercase letters, digits, . _ -</span></label>
			</div>
			<div class="row" style="gap: 8px; flex-wrap: wrap" role="group" aria-label="How to fill it in">
				<button class="seg" aria-pressed={mode === 'paste'} onclick={() => (mode = 'paste')}>Paste or upload a .conf</button>
				<button class="seg" aria-pressed={mode === 'hand'} onclick={() => (mode = 'hand')}>Fill in by hand</button>
			</div>
			{#if mode === 'paste'}
				<label>The config from the other side
					<textarea class="mono" rows="10" class:bad={formErr} spellcheck="false" placeholder={'[Interface]\nPrivateKey = …\nAddress = 10.20.0.2/32\n\n[Peer]\nPublicKey = …\nEndpoint = backup.example.net:51820\nAllowedIPs = 10.50.0.0/24'} bind:value={conf}></textarea>
				</label>
				<div><label class="btn upload">Upload a file…<input type="file" accept=".conf,text/plain" onchange={upload} /></label></div>
			{:else}
				<div class="grid">
					<label>This NAS's private key<input class="mono" type="password" autocomplete="off" bind:value={hand.privateKey} /></label>
					<label>This NAS in the tunnel<input class="mono" placeholder="10.20.0.2/32" bind:value={hand.address} /></label>
					<label>Other side's public key<input class="mono" bind:value={hand.publicKey} /></label>
					<label>Other side (endpoint)<input class="mono" placeholder="backup.example.net:51820" bind:value={hand.endpoint} /></label>
					<label>Networks to reach<input class="mono" placeholder="10.50.0.0/24" bind:value={hand.allowed} /></label>
					<label>Keepalive (seconds)<input class="mono" type="number" min="1" max="600" bind:value={hand.keepalive} /></label>
					<label>Preshared key <span class="muted" style="font-weight: 400">(optional)</span><input class="mono" type="password" autocomplete="off" bind:value={hand.preshared} /></label>
				</div>
			{/if}
			{#if formErr}<p class="note err" role="alert">{formErr}</p>{/if}
			<div class="row" style="gap: 8px; flex-wrap: wrap">
				<button class="primary" disabled={busy || !name.trim() || !st.tools || (mode === 'paste' && !conf.trim())} onclick={reviewConnect}>Review…</button>
				<button class="btn" onclick={() => { open = false; formErr = ''; oncancel(); }}>Cancel</button>
			</div>
		</div>
	{/if}

	{#if !plan && only && one}
		<dl class="facts big">
			<dt>Other side</dt><dd class="mono">{one.endpoint}</dd>
			<dt>Reaches</dt><dd class="mono">{one.allowed_ips.join(', ')}</dd>
			<dt>This NAS</dt><dd class="mono">{one.address.join(', ')} on {one.interface}</dd>
			<dt>Last handshake</dt><dd style="color: {stale(one) ? 'var(--wn)' : 'inherit'}">{one.running ? ago(one.last_handshake) : '—'}</dd>
			<dt>Firewall</dt><dd style="color: {one.in_drop === false ? 'var(--wn)' : 'inherit'}">{!st.firewall ? 'firewalld is off: nothing filters what comes in on ' + one.interface : one.in_drop ? `${one.interface} is in the drop zone: the other site can't open connections to the NAS` : `firewalld runs, but ${one.interface} isn't in its drop zone: the other site may reach services on the NAS. Disconnect and Connect to put it there.`}</dd>
		</dl>
		<div class="row actions">
			<span class="mono small muted">pkr wireguard connections</span>
			<span class="spacer"></span>
			<button class="btn danger" disabled={busy} onclick={() => review({ action: 'remove', name: one.name })}>Remove…</button>
			{#if one.running}
				<button class="btn" disabled={busy || readOnly || one.waiting} onclick={() => quick('down', one.name)}>Disconnect</button>
			{:else}
				<button class="primary" disabled={busy || readOnly} onclick={() => review({ action: 'up', name: one.name })}>Connect</button>
			{/if}
		</div>
		<p class="small muted" style="margin: 0">Use it from a replication plan or a sync job: a host on {one.allowed_ips.at(-1)} is reached through {one.interface}. No handshake for 10 minutes sends an alert.</p>
	{:else if only && !plan}
		<p class="small muted" style="margin: 0">There is no connection called {only} any more.</p>
	{:else if !plan && !adding && st.connections.length}
		<div class="peers">
			<div class="ph"><span>Connection</span><span>Other side</span><span>Reaches</span><span>Last handshake</span><span></span></div>
			{#each st.connections as c (c.name)}
				<div class="pr">
					<span><span style="font-weight: 500">{c.name}</span> <span class="mono small muted">{c.interface}</span></span>
					<span class="mono small">{c.endpoint}</span>
					<span class="mono small">{c.allowed_ips.join(', ')}</span>
					<span style="color: {stale(c) || (c.enabled && !c.running && !c.rolled_back) ? 'var(--wn)' : 'var(--t2)'}">{c.rolled_back ? 'Not kept in time: down' : c.running ? ago(c.last_handshake) : c.enabled ? 'Should be up, isn\'t' : 'Disconnected'}</span>
					<span class="row" style="gap: 6px">
						{#if c.running}
							<button class="btn small-btn" disabled={busy || readOnly || c.waiting} onclick={() => quick('down', c.name)}>Disconnect</button>
						{:else}
							<button class="btn small-btn" disabled={busy || readOnly} onclick={() => review({ action: 'up', name: c.name })}>Connect</button>
						{/if}
						<button class="btn danger small-btn" disabled={busy} onclick={() => review({ action: 'remove', name: c.name })}>Remove…</button>
					</span>
				</div>
			{/each}
			{#if !open}<div class="add"><button class="btn" disabled={busy} onclick={() => (open = true)}>Connect to another site…</button></div>{/if}
		</div>
		<p class="small muted" style="margin: 0">Use it from a replication plan or a sync job: a host on {st.connections[0].allowed_ips.at(-1)} is reached through {st.connections[0].interface}. A connection with no handshake for 10 minutes sends an alert. <span class="mono">pkr wireguard connections</span></p>
	{:else if !plan && !open && !st.job && st.supported && !only}
		<div class="row" style="align-items: center; gap: 12px; flex-wrap: wrap"><button class="primary" disabled={busy} onclick={() => (open = true)}>Connect to a site…</button><span class="small muted">You'll need the config file the other side made for this NAS.</span></div>
	{/if}
</section>
{/if}

<style>
	.sec { display: flex; flex-direction: column; gap: 12px; }
	.stack { display: flex; flex-direction: column; gap: 10px; }
	.form { display: flex; flex-direction: column; gap: 14px; padding: 16px; border-radius: 10px; border: 1px solid var(--bd); background: var(--bg); }
	h4 { margin: 0; font-size: 14px; font-weight: 600; }
	.lead { margin: 0; font-size: 13px; color: var(--t2); line-height: 1.55; max-width: 820px; }
	.grid { display: grid; grid-template-columns: repeat(auto-fill, minmax(220px, 1fr)); gap: 12px; }
	label { display: flex; flex-direction: column; gap: 6px; font-size: 13px; font-weight: 500; }
	.hint { font-size: 12px; font-weight: 400; color: var(--mu); }
	input, textarea { min-height: 44px; padding: 0 12px; border-radius: 8px; border: 1px solid var(--bd); background: var(--sf); color: var(--tx); font: inherit; font-size: 13px; }
	textarea { padding: 10px 12px; font-size: 12px; line-height: 1.6; resize: vertical; }
	textarea.bad { border-color: var(--er); }
	.upload { display: inline-flex; flex-direction: row; align-items: center; cursor: pointer; }
	.upload input { display: none; }
	.seg { min-height: 44px; padding: 0 16px; border-radius: 8px; border: 1px solid var(--bd); background: var(--sf); color: var(--tx); font: inherit; cursor: pointer; }
	.seg[aria-pressed='true'] { border-color: var(--ac); background: var(--as); color: var(--at); font-weight: 600; }
	.facts { margin: 0; display: grid; grid-template-columns: max-content 1fr; gap: 6px 16px; font-size: 13px; }
	.facts dt { color: var(--mu); font-size: 12px; }
	.facts dd { margin: 0; font-size: 12px; }
	.peers { border: 1px solid var(--bd); border-radius: 10px; overflow: hidden; }
	.ph, .pr { display: grid; grid-template-columns: 1fr 1.4fr 1.4fr 1fr auto; gap: 12px; align-items: center; padding: 8px 14px; border-bottom: 1px solid var(--bd); font-size: 13px; }
	.ph { font-size: 12px; color: var(--mu); }
	.add { display: flex; gap: 8px; padding: 10px 14px; }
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
	@media (max-width: 640px) { .ph { display: none; } .pr { grid-template-columns: 1fr; } .facts { grid-template-columns: 1fr; } }
</style>
