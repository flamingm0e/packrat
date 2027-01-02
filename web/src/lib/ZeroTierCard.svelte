<script>
	// Network › ZeroTier (Phase 10, owner 2026-12-14; design
	// NetworkZeroTier.dc.html), a details panel of the Network page
	// (NetworkSplit.dc.html). Set up as a job (then join the network given),
	// join networks by ID, wait for the controller's approval, each
	// network's routes and DNS, the peers, leave, remove.
	import LogLink from '#lib/LogLink.svelte';
	import { api, applyReviewed, changedNote } from './api.js';
	import { hidden, poll, SLOW_LIMIT } from './poll.js';

	let { readOnly = false, joining = false, onchange = () => {} } = $props();
	let zt = $state(null), plan = $state(null), busy = $state(false), err = $state(''), copied = $state(false);
	// the join form (setup's too): the network, its routes (on) and DNS (off)
	let nwid = $state(''), routes = $state(true), dns = $state(false), adding = $state(joining), afterSetup = $state(null);

	async function load(signal) {
		try {
			const was = zt;
			zt = await api.zerotier(signal);
			// setup's job ended: join the network, as reviewed (its plan's
			// "then"), only once that job is done; canceled or failed, the
			// join is dropped
			const pending = afterSetup;
			if (pending && zt.job?.id !== pending.job && !readOnly) {
				let j = null;
				try { j = await api.job(pending.job); } catch { /* unknown: not joined */ }
				if (afterSetup === pending && j?.state !== 'waiting' && j?.state !== 'running') {
					if (!j || j.state !== 'done' || j.outcome === 'error') {
						afterSetup = null;
						err = (j ? `${j.title} ended ${j.state}${j.result ? ` (${j.result})` : ''}` : `Packrat can't read how job ${pending.job} ended`) + `, so ${pending.q.network} wasn't joined. Once ZeroTier is set up, join it here.`;
					} else if (zt.installed && zt.node_id) {
						afterSetup = null;
						await run({ ...pending.q, action: 'join' });
					}
				}
			}
			if (was && JSON.stringify(was.networks?.map((n) => n.status)) !== JSON.stringify(zt.networks?.map((n) => n.status))) onchange();
		} catch (e) { err = e.message; }
	}
	const waiting = $derived(zt?.networks?.some((n) => n.status !== 'OK'));
	$effect(() => poll(load, () => (zt?.job || waiting ? 3000 : 30000), () => hidden() && !afterSetup, SLOW_LIMIT));

	const form = () => ({ network: nwid.trim().toLowerCase() || undefined, routes, dns });
	async function review(action, extra = {}) {
		busy = true; err = '';
		const req = { action, ...extra };
		try { plan = { ...(await api.zerotierPlan(req)), q: req }; } catch (e) { err = e.message; if (action !== 'setup') plan = null; } finally { busy = false; }
	}
	// setup's form changes its plan: plan it again
	function replan() { if (plan?.action === 'setup') review('setup', form()); }
	async function apply() {
		// the network typed after the last plan: plan it again first
		if (plan.action === 'setup' && (plan.q.network ?? '') !== (form().network ?? '')) return review('setup', form());
		busy = true; err = '';
		try {
			const { res, replanned, gone } = await applyReviewed(api.zerotierPlan, api.zerotierApply, plan.q, plan);
			if (replanned || gone) { plan = replanned ? { ...replanned, q: plan.q } : null; err = gone ?? ''; await load(); return; }
			if (plan.action === 'setup' && plan.q.network && res.job) afterSetup = { q: plan.q, job: res.job.id };
			if (plan.action === 'join') { adding = false; nwid = ''; }
			onchange();
			plan = null;
			if (res.status) zt = res.status;
			await load();
		} catch (e) { err = e.message; } finally { busy = false; }
	}
	// the reviewed join after setup: planned and applied at once
	async function run(q) {
		busy = true; err = '';
		try {
			const pl = await api.zerotierPlan(q);
			const res = await api.zerotierApply({ ...q, revision: pl.revision });
			if (res.status) zt = res.status;
			onchange();
		} catch (e) { err = e.message; } finally { busy = false; }
	}
	async function copyNode() {
		try { await navigator.clipboard.writeText(zt.node_id); copied = true; setTimeout(() => (copied = false), 2000); } catch { /* the ID is there to select */ }
	}
	const status = (s) => ({ OK: ['Connected', 'ok'], ACCESS_DENIED: ['Waiting for approval', 'info'], REQUESTING_CONFIGURATION: ['Asking its controller', 'info'], NOT_FOUND: ['No such network', 'warn'], PORT_ERROR: ['Interface error', 'warn'], CLIENT_TOO_OLD: ['ZeroTier too old', 'warn'] })[s] ?? [s, 'warn'];
	const pill = $derived(!zt ? null : zt.job ? ['Working…', 'idle'] : !zt.installed ? ['Not set up', 'idle'] : !zt.running || zt.error ? ['Not running', 'warn'] : waiting && zt.networks.every((n) => n.status !== 'OK') ? ['Waiting for approval', 'info'] : zt.online ? ['Online', 'ok'] : ['Offline', 'warn']);
	const routeText = (n) => (n.routes.length ? 'Routes: ' + n.routes.map((r) => r.target + (r.via ? ' via ' + r.via : '')).join(' · ') + (n.use_routes ? ' (used)' : ' (not used)') : 'No routes') + (n.use_dns ? ' · DNS: used' : ' · DNS: not used');
	const ok = $derived(zt?.networks?.find((n) => n.status === 'OK' && n.addresses.length));
	const title = { setup: 'Set up ZeroTier', join: 'Join a network', set: 'Change its settings', leave: 'Leave the network', remove: 'Remove ZeroTier' };
	const go = { setup: 'Set up ZeroTier', join: 'Join', set: 'Save', leave: 'Leave', remove: 'Remove ZeroTier' };
</script>

{#snippet options(onc)}
	<label class="check"><input type="checkbox" bind:checked={routes} onchange={onc} /><span><strong>Use the network's routes</strong><br /><span class="small muted">Routes the controller hands out, to reach other networks behind it. Global and default routes are never used.</span></span></label>
	<label class="check"><input type="checkbox" bind:checked={dns} onchange={onc} /><span><strong>Use the network's DNS</strong><br /><span class="small muted">Off: the NAS keeps its own DNS servers.</span></span></label>
{/snippet}

{#if zt}
<section aria-labelledby="zt-h" class="card ra">
	<div class="dhead">
		<div><div class="kind">VPN service</div><h2 id="zt-h">ZeroTier</h2></div>
		<span class="pill {pill[1]}">{pill[0]}</span>
	</div>
	<p class="lead">Puts the NAS on your ZeroTier networks, beside your other devices, without opening ports on your router. Networks are run by a controller: ZeroTier Central, or your own.</p>
	{#if zt.installed}<LogLink service="zerotier-one">ZeroTier’s log</LogLink>{/if}
	{#if err}<p class="note err" role="alert">{err}</p>{/if}

	{#if plan}
		<div class="stack">
			<h3>{title[plan.action]}: the plan</h3>
			{#if plan.replanned}<p class="note warn" role="status">{changedNote}</p>{/if}
			{#if plan.action === 'setup'}
				<label class="field">Network ID <span class="muted" style="font-weight: 400">(optional: join later)</span>
					<input class="mono" placeholder="16 characters, such as 8056c2e21c000001" bind:value={nwid} onchange={replan} maxlength="16" spellcheck="false" autocomplete="off" />
				</label>
				{#if nwid.trim()}{@render options(replan)}{/if}
			{/if}
			<div>
				<div class="small muted" style="margin-bottom: 6px">What Packrat will run{plan.action === 'setup' || plan.action === 'remove' ? ' (as a job)' : ''}</div>
				<pre class="code mono">{[...plan.commands, ...(plan.then ?? [])].join('\n')}</pre>
			</div>
			{#each plan.notes as n, i (i)}<p class="note info">{n}</p>{/each}
			<div class="row actions">
				<span class="mono small muted">{plan.pkr}</span>
				<span class="spacer"></span>
				<button class="btn" onclick={() => (plan = null)}>Cancel</button>
				<button class={plan.action === 'remove' || plan.action === 'leave' ? 'btn danger' : 'primary'} disabled={busy || readOnly} onclick={apply}>{busy ? 'Working…' : go[plan.action]}</button>
			</div>
			{#if readOnly}<p class="small muted" style="margin: 0">Read-only mode: switch to managing to apply it.</p>{/if}
		</div>
	{:else if zt.job}
		<p class="note info" role="status">{zt.job.title}: {zt.job.progress_text || zt.job.state}… <a href="/jobs?job={zt.job.id}">job {zt.job.id}</a>{afterSetup ? `. Joining ${afterSetup.q.network} comes next.` : ''}</p>
	{:else if !zt.installed && !zt.supported}
		<p class="small muted" style="margin: 0">Packrat sets ZeroTier up on AlmaLinux 10, Fedora and Debian 13. Installed some other way, it shows here.</p>
	{:else if !zt.installed}
		<div class="box">
			<div style="flex: 1 1 280px; min-width: 0; font-size: 13px; color: var(--t2); line-height: 1.5">Not installed. Setting it up adds ZeroTier's package repository, installs <span class="mono">zerotier-one</span> and starts it. Then you join a network by its ID and approve the NAS in your controller.</div>
			<button class="primary" disabled={busy} onclick={() => review('setup', {})}>Set up ZeroTier…</button>
		</div>
		<p class="small muted" style="margin: 0">Already running ZeroTier? Packrat finds it and shows its networks as they are: nothing is reinstalled or rejoined.</p>
	{:else if !zt.running || zt.error}
		<p class="note warn">{zt.running ? `ZeroTier doesn't answer: ${zt.error}` : 'zerotier-one is installed but not running.'} <span class="mono">systemctl status zerotier-one</span> says why.</p>
		{#if zt.supported}<div class="row actions"><span class="spacer"></span><button class="btn danger" disabled={busy} onclick={() => review('remove')}>Remove ZeroTier…</button></div>{/if}
	{:else}
		<dl class="facts big">
			<dt>Node ID</dt><dd class="mono">{zt.node_id}</dd>
			<dt>Status</dt><dd>{zt.online ? 'Online' : 'Offline: it can’t reach ZeroTier’s root servers'}</dd>
			<dt>Port</dt><dd class="mono">{zt.port}/udp</dd>
			<dt>Version</dt><dd class="mono">{zt.version}</dd>
		</dl>
		{#each zt.networks.filter((n) => n.status === 'ACCESS_DENIED' || n.status === 'REQUESTING_CONFIGURATION') as n (n.id)}
			<div class="signin">
				<div style="font-weight: 600; color: var(--at)">Approve this NAS on {n.name || n.id}</div>
				<div class="small" style="color: var(--t2); line-height: 1.5">The NAS asked to join <span class="mono">{n.id}</span>. In ZeroTier Central (or your own controller), open the network, find member <span class="mono">{zt.node_id}</span> and tick Auth. This panel notices when it's done.</div>
				<div class="row" style="gap: 8px; flex-wrap: wrap">
					<a class="primary linkbtn" href="https://my.zerotier.com/network/{n.id}" target="_blank" rel="noopener">Open ZeroTier Central</a>
					<button class="btn" onclick={copyNode}>{copied ? 'Copied' : 'Copy the node ID'}</button>
				</div>
			</div>
		{/each}

		<div>
			<div class="row" style="align-items: baseline; gap: 12px; margin-bottom: 6px">
				<h3>Networks</h3>
				<span class="spacer"></span>
				<button class="btn" aria-expanded={adding} onclick={() => { adding = !adding; routes = true; dns = false; }}>Join a network…</button>
			</div>
			{#if adding}
				<div class="box" style="flex-direction: column; align-items: stretch">
					<label class="field">Network ID
						<input class="mono" placeholder="16 characters, such as 8056c2e21c000001" bind:value={nwid} maxlength="16" spellcheck="false" autocomplete="off" />
					</label>
					{@render options(() => {})}
					<div class="row actions"><span class="spacer"></span><button class="btn" onclick={() => (adding = false)}>Cancel</button><button class="primary" disabled={busy || !nwid.trim()} onclick={() => review('join', form())}>Review…</button></div>
				</div>
			{/if}
			{#each zt.networks as n (n.id)}
				<div class="net">
					<span class="nm"><span style="font-weight: 500">{n.name || 'Unnamed network'}</span><span class="mono small muted">{n.id}</span></span>
					<span class="nm"><span class="mono small" style="color: var(--t2); overflow-wrap: anywhere">{n.addresses.length ? n.addresses.join(' ') : 'No address yet'}{n.interface ? ' · ' + n.interface : ''}</span><span class="small muted">{routeText(n)}</span></span>
					<span class="pill {status(n.status)[1]}">{status(n.status)[0]}</span>
					<span class="row" style="gap: 6px">
						<button class="btn sm" disabled={busy} onclick={() => { routes = n.use_routes; dns = n.use_dns; review('set', { network: n.id, routes: !n.use_routes, dns: n.use_dns }); }}>{n.use_routes ? 'Stop using its routes…' : 'Use its routes…'}</button>
						<button class="btn sm" disabled={busy} onclick={() => review('set', { network: n.id, routes: n.use_routes, dns: !n.use_dns })}>{n.use_dns ? 'Stop using its DNS…' : 'Use its DNS…'}</button>
						<button class="btn sm danger" disabled={busy} onclick={() => review('leave', { network: n.id })}>Leave…</button>
					</span>
					{#each n.warnings as w, i (i)}<p class="note warn" style="flex-basis: 100%">{w}</p>{/each}
				</div>
			{:else}
				{#if !adding}<p class="small muted" style="margin: 0; padding: 10px 0; border-top: 1px solid var(--bd)">On no network yet: join one by its ID.</p>{/if}
			{/each}
		</div>

		<div>
			<h3 style="margin-bottom: 6px">Peers <span class="muted" style="font-weight: 400">· {zt.peers.length}</span></h3>
			<div class="peers">
				<div class="ph"><span>Node</span><span>Path</span><span>Latency</span><span>Version</span></div>
				{#each zt.peers as p (p.node)}
					<div class="pr">
						<span class="mono small">{p.node}</span>
						<span class="mono small" style="color: var(--t2)">{p.path === 'direct' ? 'Direct · ' + p.endpoint : 'Relay'}</span>
						<span class="small" style="color: var(--t2)">{p.latency_ms >= 0 ? p.latency_ms + ' ms' : '—'}</span>
						<span class="mono small muted">{p.version || '—'}</span>
					</div>
				{:else}
					<div class="pr"><span class="muted small">No peers yet.</span></div>
				{/each}
			</div>
			<p class="small muted" style="margin: 6px 0 0; line-height: 1.5">ZeroTier's own service knows peers by node ID only; their names live in your controller. ZeroTier's root servers are left out.</p>
		</div>
		{#if ok}
			<p class="note plain">From your devices on {ok.name || ok.id}: <span class="mono">https://{ok.addresses[0].split('/')[0]}:{location.port || 443}</span> for the web UI, <span class="mono">\\{ok.addresses[0].split('/')[0]}</span> for SMB. The firewall's <strong>Only local networks</strong> list can include its network.</p>
		{/if}
		<div class="row actions">
			{#if zt.supported}<button class="btn danger" disabled={busy} onclick={() => review('remove')}>Remove ZeroTier…</button>{/if}
			<span class="spacer"></span>
			<span class="mono small muted">pkr zerotier · pkr zerotier peers</span>
		</div>
	{/if}
</section>
{/if}

<style>
	.ra { display: flex; flex-direction: column; gap: 14px; }
	.stack { display: flex; flex-direction: column; gap: 10px; }
	h3 { margin: 0; font-size: 14px; font-weight: 600; }
	.lead { margin: 0; font-size: 13px; color: var(--t2); line-height: 1.55; }
	.box { display: flex; flex-wrap: wrap; gap: 14px; align-items: flex-start; padding: 14px; border-radius: 10px; border: 1px solid var(--bd); background: var(--bg); margin-bottom: 8px; }
	.signin { display: flex; flex-direction: column; gap: 10px; padding: 16px; border-radius: 10px; border: 1px solid var(--ac); background: var(--as); }
	.field { display: flex; flex-direction: column; gap: 6px; font-size: 13px; font-weight: 500; max-width: 420px; }
	.field input { min-height: 44px; padding: 0 12px; border-radius: 8px; border: 1px solid var(--bd); background: var(--bg); color: var(--tx); font-size: 13px; }
	.check { display: flex; gap: 10px; align-items: flex-start; font-size: 13px; }
	.check strong { font-weight: 500; }
	.check input { margin: 2px 0 0; width: 18px; height: 18px; flex: none; }
	.code { margin: 0; padding: 12px 14px; border-radius: 8px; background: var(--code); color: var(--code-tx); font-size: 12px; line-height: 1.6; white-space: pre-wrap; word-break: break-all; }
	.actions { gap: 8px; flex-wrap: wrap; align-items: center; }
	.primary { min-height: 44px; padding: 0 16px; border-radius: 8px; border: 0; background: var(--ac); color: var(--on); font: inherit; font-weight: 600; cursor: pointer; }
	.linkbtn { display: inline-flex; align-items: center; text-decoration: none; }
	.primary:disabled, .btn:disabled { opacity: 0.55; cursor: not-allowed; }
	.btn { min-height: 44px; }
	.btn.sm { min-height: 36px; font-size: 13px; padding: 0 10px; }
	.danger { color: var(--er); }
	.note { margin: 0; padding: 10px 12px; border-radius: 8px; font-size: 13px; line-height: 1.5; }
	.note.info { background: var(--as); color: var(--at); }
	.note.err { background: var(--es); color: var(--er); }
	.note.warn { background: var(--ws); color: var(--wn); }
	.note.plain { background: var(--sb); color: var(--t2); }
	.net { display: flex; flex-wrap: wrap; gap: 8px 12px; align-items: baseline; padding: 10px 0; border-top: 1px solid var(--bd); font-size: 13px; }
	.nm { flex: 1 1 200px; min-width: 0; display: flex; flex-direction: column; gap: 3px; }
	.peers { border: 1px solid var(--bd); border-radius: 10px; overflow: hidden; }
	.ph, .pr { display: grid; grid-template-columns: 1fr 1.6fr 0.6fr 0.6fr; gap: 12px; align-items: center; padding: 8px 14px; border-bottom: 1px solid var(--bd); font-size: 13px; }
	.pr:last-child { border-bottom: 0; }
	.ph { font-size: 12px; color: var(--mu); }
</style>
