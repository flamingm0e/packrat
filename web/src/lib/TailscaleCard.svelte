<script>
	// Network › Tailscale (Phase 10, owner 2026-12-12; design
	// NetworkTailscale.dc.html), a details panel of the Network page
	// (NetworkSplit.dc.html). Set up as a job, sign in from the link
	// Tailscale gives, connected, disconnect, remove. Connected, the NAS can
	// share networks with the tailnet or be an exit node (owner, 2026-12-26).
	import LogLink from '#lib/LogLink.svelte';
	import { api, applyReviewed, changedNote } from './api.js';
	import { hidden, poll, SLOW_LIMIT } from './poll.js';

	let { readOnly = false, onchange = () => {} } = $props();
	let ts = $state(null), plan = $state(null), busy = $state(false), err = $state(''), copied = $state(false);
	let server = $state(''), afterSetup = $state(false);
	// the other devices on the tailnet (owner, 2026-12-13): how each is
	// reached: straight to it, through a Tailscale relay, or idle
	const seen = (t) => {
		if (!t) return 'Offline';
		const s = (Date.now() - new Date(t)) / 1000;
		return 'Last seen ' + (s < 3600 ? `${Math.max(1, Math.round(s / 60))} min ago` : s < 86400 ? `${Math.round(s / 3600)} h ago` : new Date(t).toLocaleDateString());
	};
	// sharing: the form has the NAS's own network as a checkbox, others as text
	let editing = $state(false), lanOn = $state(false), others = $state(''), exitNode = $state(false);
	const shared = $derived(ts?.share ? [...ts.share.routes.map((r) => ({ name: r.network, what: 'Network', ok: r.approved, unsure: r.unsure })), ...(ts.share.exit_node ? [{ name: 'Exit node', what: '', ok: ts.share.exit_node_approved }] : [])] : []);
	const waiting = $derived(shared.some((s) => !s.ok));
	// Headscale before 0.30 may not tell the NAS that its networks are approved
	const unsure = $derived(shared.filter((s) => s.unsure).map((s) => s.name).join(', '));
	const official = $derived(!!ts?.dns_name?.endsWith('.ts.net'));
	const approveRoutes = $derived(ts?.share ? [...ts.share.routes.map((r) => r.network), ...(ts.share.exit_node ? ['0.0.0.0/0', '::/0'] : [])].join(',') : '');
	function edit() {
		const nets = ts.share.routes.map((r) => r.network);
		lanOn = !!ts.lan && (nets.includes(ts.lan) || !shared.length);
		others = nets.filter((n) => n !== ts.lan).join(', ');
		exitNode = ts.share.exit_node;
		err = ''; editing = true;
	}
	const wanted = $derived([...(lanOn && ts?.lan ? [ts.lan] : []), ...others.split(/[\s,]+/).filter(Boolean)]);
	const path = (p) => (p.connection === 'direct' ? `Direct · ${p.endpoint}` : p.connection === 'relay' ? `Relay · ${p.relay}` : 'Idle');

	async function load(signal) {
		try {
			const was = ts;
			ts = await api.tailscale(signal);
			// setup's job ended: sign in, as reviewed (tailscale up was in its plan)
			if (afterSetup && was?.job && !ts.job && ts.installed && ts.running && ts.state !== 'Running' && !readOnly) {
				afterSetup = false;
				await connect();
			}
			if (was && was.state !== ts.state) onchange();
		} catch (e) { err = e.message; }
	}
	$effect(() => poll(load, () => (ts?.job || ts?.state === 'NeedsLogin' ? 3000 : waiting ? 10000 : 30000), () => hidden() && !afterSetup, SLOW_LIMIT));

	const q = (action) => action === 'share' ? { action, routes: wanted, exit_node: exitNode } : ({ action, login_server: action === 'up' ? server.trim() : undefined });
	async function review(action) {
		busy = true; err = '';
		const req = q(action);
		try { plan = { ...(await api.tailscalePlan(req)), q: req }; } catch (e) { err = e.message; } finally { busy = false; }
	}
	async function apply() {
		busy = true; err = '';
		try {
			const { res, replanned, gone } = await applyReviewed(api.tailscalePlan, api.tailscaleApply, plan.q, plan);
			if (replanned || gone) { plan = replanned ? { ...replanned, q: plan.q } : null; err = gone ?? ''; await load(); return; }
			if (plan.action === 'setup') afterSetup = true;
			editing = false;
			onchange();
			plan = null;
			if (res.status) ts = { ...ts, ...res.status };
			await load();
		} catch (e) { err = e.message; } finally { busy = false; }
	}
	async function connect() {
		busy = true; err = '';
		try {
			const pl = await api.tailscalePlan(q('up'));
			const res = await api.tailscaleApply({ ...q('up'), revision: pl.revision });
			if (res.status) ts = { ...ts, ...res.status };
		} catch (e) { err = e.message; } finally { busy = false; }
	}
	async function copy() {
		try { await navigator.clipboard.writeText(ts.auth_url); copied = true; setTimeout(() => (copied = false), 2000); } catch { /* the link is there to select */ }
	}
	const connected = $derived(ts?.state === 'Running');
</script>

{#if ts}
<section aria-labelledby="ts-h" class="card ra">
	<div class="dhead">
		<div><div class="kind">VPN service</div><h2 id="ts-h">Tailscale</h2></div>
		<span class="pill" class:ok={connected} class:info={ts.state === 'NeedsLogin'} class:idle={!connected && ts.state !== 'NeedsLogin'}>{connected ? 'Connected' : ts.state === 'NeedsLogin' ? 'Waiting for sign-in' : ts.installed ? 'Off' : 'Not set up'}</span>
	</div>
	<p class="lead">Reach the NAS from anywhere without opening ports on your router. <strong>Tailscale</strong> connects it to your own private network (a tailnet) with your other devices.</p>
	{#if ts.installed}<LogLink service="tailscaled">Tailscale’s log</LogLink>{/if}
	{#if err}<p class="note err" role="alert">{err}</p>{/if}
	{#if !plan && ts.installed && ts.state !== 'Running'}
		{#each ts.health as h, i (i)}<p class="note warn">Tailscale says: {h}</p>{/each}
	{/if}

	{#if plan}
		<div class="stack">
			<h3>{({ setup: 'Set up Tailscale', up: 'Connect to the tailnet', share: 'Share with your tailnet', down: 'Disconnect', remove: 'Remove Tailscale' })[plan.action]}: the plan</h3>
			{#if plan.replanned}<p class="note warn" role="status">{changedNote}</p>{/if}
			{#if plan.action === 'setup'}
				<label class="field">Login server <span class="muted" style="font-weight: 400">(optional)</span>
					<input class="mono" placeholder="Tailscale's (leave empty), or https://headscale.example.com" bind:value={server} />
					<span class="small muted" style="font-weight: 400">For your own Headscale server instead of Tailscale's.</span>
				</label>
			{/if}
			<div>
				<div class="small muted" style="margin-bottom: 6px">What Packrat will run{plan.action === 'setup' || plan.action === 'remove' ? ' (as a job)' : ''}</div>
				<pre class="code mono">{plan.commands.join('\n')}{plan.action === 'setup' ? `\ntailscale up --hostname=${ts.hostname} --accept-dns=false${server.trim() ? ' --login-server=' + server.trim() : ''} --timeout=15s   # then sign in from the link it gives` : ''}</pre>
			</div>
			{#each plan.notes as n, i (i)}<p class="note info">{n}</p>{/each}
			<div class="row actions">
				<span class="mono small muted">{plan.pkr}</span>
				<span class="spacer"></span>
				<button class="btn" onclick={() => (plan = null)}>Cancel</button>
				<button class={plan.action === 'remove' ? 'btn danger' : 'primary'} disabled={busy || readOnly} onclick={apply}>{busy ? 'Working…' : ({ setup: 'Set up Tailscale', up: 'Connect', share: 'Apply', down: 'Disconnect', remove: 'Remove Tailscale' })[plan.action]}</button>
			</div>
			{#if readOnly}<p class="small muted" style="margin: 0">Read-only mode: switch to managing to apply it.</p>{/if}
		</div>
	{:else if ts.job}
		<p class="note info" role="status">{ts.job.title}: {ts.job.progress_text || ts.job.state}… <a href="/jobs?job={ts.job.id}">job {ts.job.id}</a>{afterSetup ? '. Signing in comes next.' : ''}</p>
	{:else if !ts.supported}
		<p class="small muted" style="margin: 0">Packrat sets Tailscale up on AlmaLinux 10, Fedora and Debian 13.</p>
	{:else if !ts.installed}
		<div class="box">
			<div style="flex: 1; min-width: 0">
				<div style="font-weight: 600">Not installed</div>
				<div class="small" style="color: var(--t2); line-height: 1.5; margin-top: 4px">Setting it up adds Tailscale's package repository, installs <span class="mono">tailscale</span> and starts it; then you sign in with your Tailscale account (or your own Headscale server) to add this NAS to your tailnet.</div>
			</div>
			<button class="primary" disabled={busy} onclick={() => review('setup')}>Set up Tailscale…</button>
		</div>
	{:else if ts.state === 'NeedsLogin' && ts.auth_url}
		<div class="signin">
			<div style="font-weight: 600; color: var(--at)">Sign in to add this NAS to your tailnet</div>
			<div class="small" style="color: var(--t2); line-height: 1.5">Open the link, sign in and approve <span class="mono">{ts.hostname}</span>. This card notices when it's done.</div>
			<a class="mono url" href={ts.auth_url} target="_blank" rel="noopener">{ts.auth_url}</a>
			<div class="row" style="gap: 8px; flex-wrap: wrap">
				<a class="primary linkbtn" href={ts.auth_url} target="_blank" rel="noopener">Open the sign-in page</a>
				<button class="btn" onclick={copy}>{copied ? 'Copied' : 'Copy the link'}</button>
			</div>
		</div>
		<p class="small muted" style="margin: 0">Or with an auth key from the Tailscale admin console: <span class="mono">pkr tailscale up --auth-key</span></p>
	{:else if connected}
		<dl class="facts big">
			<dt>Tailscale address</dt><dd class="mono">{ts.addresses.join(' ')}</dd>
			<dt>Name on the tailnet</dt><dd class="mono">{ts.dns_name}</dd>
			{#if ts.tailnet}<dt>Tailnet</dt><dd>{ts.tailnet}</dd>{/if}
			<dt>Devices online</dt><dd>{ts.online} of {ts.devices}</dd>
			{#if ts.version}<dt>Version</dt><dd class="mono">{ts.version}</dd>{/if}
		</dl>
		<div class="peers">
			<div class="ph"><span>Device</span><span>Address</span><span>Status</span><span>Connection</span></div>
			{#each ts.peers ?? [] as p (p.dns_name || p.name)}
				<div class="pr">
					<span><span style="font-weight: 500">{p.name}</span>{#if p.os}<span class="small muted">{` · ${p.os}`}</span>{/if}{#if p.exit_node || p.routes?.length}<span class="small" style="display: block; color: var(--t2)">{[p.exit_node ? 'Exit node' : '', p.routes?.length ? 'Routes ' + p.routes.join(', ') : ''].filter(Boolean).join(' · ')}</span>{/if}</span>
					<span class="mono small">{p.addresses[0] ?? '—'}</span>
					<span><span class="dot" class:on={p.online}></span>{p.online ? 'Online' : seen(p.last_seen)}</span>
					<span class="small" style="color: var(--t2)" title={p.connection === 'idle' ? 'No traffic lately, so Tailscale has not picked a path' : ''}>{p.online ? path(p) : '—'}</span>
				</div>
			{:else}
				<div class="pr"><span class="muted small">No other devices on the tailnet yet.</span></div>
			{/each}
		</div>
		{#if ts.share}
			<div class="stack share">
				<div class="row" style="gap: 8px; align-items: center">
					<h3>Share with your tailnet</h3>
					<span class="spacer"></span>
					{#if !editing}<button class="btn" disabled={busy} onclick={edit}>{shared.length ? 'Change…' : 'Share…'}</button>{/if}
				</div>
				{#if editing}
					{#if ts.lan}
						<label class="check"><input type="checkbox" bind:checked={lanOn} /><span><strong>This NAS's network</strong> <span class="mono">{ts.lan}</span><br /><span class="small muted">Your tailnet's devices reach everything on it, through the NAS.</span></span></label>
					{/if}
					<label class="field"><span>Other networks <span class="muted" style="font-weight: 400">(optional)</span></span>
						<input class="mono" placeholder="192.168.20.0/24, 10.0.5.0/24" bind:value={others} />
						<span class="small muted" style="font-weight: 400">Networks the NAS can reach, such as a VLAN.</span>
					</label>
					<label class="check"><input type="checkbox" bind:checked={exitNode} /><span><strong>Offer as an exit node</strong><br /><span class="small muted">Devices that pick it send all their internet traffic through the NAS and your connection.</span></span></label>
					<div class="row actions">
						<span class="spacer"></span>
						<button class="btn" onclick={() => (editing = false)}>Cancel</button>
						<button class="primary" disabled={busy} onclick={() => review('share')}>Review…</button>
					</div>
				{:else}
					{#if ts.share.problem}<p class="note warn">{ts.share.problem}</p>{/if}
					{#each shared as s (s.name)}
						<div class="sh"><span>{#if s.what}{s.what} <span class="mono">{s.name}</span>{:else}{s.name}{/if}</span><span class="pill" class:ok={s.ok} class:info={!s.ok}>{s.ok ? 'Active' : s.unsure ? 'Not confirmed' : 'Waiting for approval'}</span></div>
					{:else}
						<p class="small muted" style="margin: 0">Nothing: your devices reach only the NAS itself. Share your network to reach everything on it, or offer the NAS as an exit node.</p>
					{/each}
					{#if waiting}
						{#if official}
							<p class="note info">Approve it in Tailscale's <a href="https://login.tailscale.com/admin/machines" target="_blank" rel="noopener">admin console</a>: find <span class="mono">{ts.hostname}</span>, then <strong>Edit route settings</strong>. This panel notices when it's done.</p>
						{:else}
							{#if unsure}<p class="note info">Packrat can't tell whether your login server has approved <span class="mono">{unsure}</span>: Headscale before 0.30 may not tell the NAS. If <span class="mono">headscale nodes list-routes</span> shows it as approved, it works and there's nothing to do.</p>{/if}
							<p class="note info">Approve {unsure ? "what isn't approved yet" : 'it'} in your login server. For Headscale 0.30 or newer (<span class="mono">headscale nodes routes list</span> shows the ID): <span class="mono">headscale nodes routes set ID {approveRoutes}</span><br />Before 0.30 (<span class="mono">headscale nodes list-routes</span> shows the ID): <span class="mono">headscale nodes approve-routes --identifier ID --routes {approveRoutes}</span></p>
						{/if}
					{/if}
				{/if}
			</div>
		{/if}
		<p class="note plain">From your devices on the tailnet: <span class="mono">https://{ts.dns_name}:{location.port || 443}</span> for the web UI, <span class="mono">\\{ts.hostname}</span> or <span class="mono">smb://{ts.dns_name}</span> for SMB. The firewall's <strong>Only local networks</strong> list can include Tailscale's network.</p>
		<div class="row actions">
			<span class="mono small muted">pkr tailscale</span>
			<span class="spacer"></span>
			<button class="btn" disabled={busy} onclick={() => review('down')}>Disconnect…</button>
			<button class="btn danger" disabled={busy} onclick={() => review('remove')}>Remove Tailscale…</button>
		</div>
	{:else}
		<div class="box">
			<div style="flex: 1; min-width: 0">
				<div style="font-weight: 600">Tailscale is installed{ts.state === 'Stopped' ? ' and signed in, but disconnected' : ''}</div>
				{#if ts.state !== 'Stopped'}
					<label class="field" style="margin-top: 8px">Login server <span class="muted" style="font-weight: 400">(optional, for Headscale)</span>
						<input class="mono" placeholder="Tailscale's (leave empty), or https://headscale.example.com" bind:value={server} />
					</label>
				{/if}
			</div>
			<div class="row" style="gap: 8px; flex-wrap: wrap">
				<button class="primary" disabled={busy || readOnly} onclick={() => review('up')}>{ts.state === 'Stopped' ? 'Connect…' : 'Sign in…'}</button>
				<button class="btn danger" disabled={busy} onclick={() => review('remove')}>Remove…</button>
			</div>
		</div>
	{/if}
</section>
{/if}

<style>
	.ra { display: flex; flex-direction: column; gap: 14px; }
	.stack { display: flex; flex-direction: column; gap: 10px; }
	.share { padding: 14px; border-radius: 10px; border: 1px solid var(--bd); }
	.sh { display: flex; flex-wrap: wrap; gap: 8px; justify-content: space-between; align-items: center; font-size: 13px; }
	.check { display: flex; gap: 10px; align-items: flex-start; font-size: 13px; }
	.check strong { font-weight: 500; }
	.check input { margin: 2px 0 0; width: 18px; height: 18px; flex: none; }
	h3 { margin: 0; font-size: 14px; font-weight: 600; }
	.lead { margin: 0; font-size: 13px; color: var(--t2); line-height: 1.55; }
	.box { display: flex; flex-wrap: wrap; gap: 14px; align-items: flex-start; padding: 14px; border-radius: 10px; border: 1px solid var(--bd); background: var(--bg); }
	.signin { display: flex; flex-direction: column; gap: 10px; padding: 16px; border-radius: 10px; border: 1px solid var(--ac); background: var(--as); }
	.url { font-size: 13px; word-break: break-all; }
	.field { display: flex; flex-direction: column; gap: 6px; font-size: 13px; font-weight: 500; max-width: 520px; }
	.field input { min-height: 44px; padding: 0 12px; border-radius: 8px; border: 1px solid var(--bd); background: var(--bg); color: var(--tx); font-size: 13px; }
	.code { margin: 0; padding: 12px 14px; border-radius: 8px; background: var(--code); color: var(--code-tx); font-size: 12px; line-height: 1.6; white-space: pre-wrap; word-break: break-all; }
	.actions { gap: 8px; flex-wrap: wrap; align-items: center; }
	.primary { min-height: 44px; padding: 0 16px; border-radius: 8px; border: 0; background: var(--ac); color: var(--on); font: inherit; font-weight: 600; cursor: pointer; }
	.linkbtn { display: inline-flex; align-items: center; text-decoration: none; }
	.primary:disabled, .btn:disabled { opacity: 0.55; cursor: not-allowed; }
	.btn { min-height: 44px; }
	.danger { color: var(--er); }
	.note { margin: 0; padding: 10px 12px; border-radius: 8px; font-size: 13px; line-height: 1.5; }
	.note.info { background: var(--as); color: var(--at); }
	.note.err { background: var(--es); color: var(--er); }
	.note.warn { background: var(--ws); color: var(--wn); }
	.note.plain { background: var(--sb); color: var(--t2); }
	.peers { border: 1px solid var(--bd); border-radius: 10px; overflow: hidden; }
	.ph, .pr { display: grid; grid-template-columns: 1.5fr 1fr 1fr 1.2fr; gap: 12px; align-items: center; padding: 8px 14px; border-bottom: 1px solid var(--bd); font-size: 13px; }
	.pr:last-child { border-bottom: 0; }
	.ph { font-size: 12px; color: var(--mu); }
	.dot { display: inline-block; width: 8px; height: 8px; border-radius: 50%; margin-right: 6px; background: var(--mu); }
	.dot.on { background: var(--ok); }
</style>
