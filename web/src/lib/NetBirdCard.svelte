<script>
	// Network › NetBird (owner, 2026-12-16; design
	// canvas/network-services/Main.dc.html), a details panel of the Network
	// page. Set up as a job, connect (sign in from the link NetBird gives,
	// or with a setup key), connected with its peers, disconnect, remove.
	import LogLink from '#lib/LogLink.svelte';
	import { api, applyReviewed, changedNote } from './api.js';
	import { hidden, poll, SLOW_LIMIT } from './poll.js';

	let { readOnly = false, onchange = () => {} } = $props();
	let nb = $state(null), plan = $state(null), busy = $state(false), err = $state(''), copied = $state(false);
	// the connect settings, asked with setup and with Connect; the setup key
	// stays in this page only, until the connect that uses it
	let server = $state(''), key = $state(''), dns = $state(false), routes = $state(true), afterSetup = $state(false);

	const ms = (v) => (v < 10 ? v.toFixed(1) : Math.round(v)) + ' ms';
	const seen = (t) => {
		if (!t) return 'Not connected';
		const s = (Date.now() - new Date(t)) / 1000;
		return 'Seen ' + (s < 3600 ? `${Math.max(1, Math.round(s / 60))} min ago` : s < 86400 ? `${Math.round(s / 3600)} h ago` : new Date(t).toLocaleDateString());
	};
	const path = (p) => (p.connection === 'direct' ? `Direct · ${p.endpoint}` : p.connection === 'relayed' ? `Relayed${p.relay ? ' · ' + p.relay : ''}` : '—');

	async function load(signal) {
		try {
			const was = nb;
			nb = await api.netbird(signal);
			// setup's job ended: connect, with the settings reviewed
			if (afterSetup && was?.job && !nb.job && nb.installed && nb.running && nb.state !== 'Connected' && !readOnly) {
				afterSetup = false;
				await connect();
			}
			if (was && was.state !== nb.state) onchange();
		} catch (e) { err = e.message; }
	}
	$effect(() => poll(load, () => (nb?.job || nb?.state === 'NeedsLogin' || nb?.state === 'Connecting' ? 3000 : 30000), () => hidden() && !afterSetup, SLOW_LIMIT));

	const q = (action) => action === 'up' ? { action, management_url: server.trim() || undefined, setup_key: key.trim() || undefined, dns, use_routes: routes } : { action };
	async function review(action) {
		busy = true; err = '';
		const req = q(action);
		try { plan = { ...(await api.netbirdPlan(req)), q: req }; } catch (e) { err = e.message; } finally { busy = false; }
	}
	async function apply() {
		busy = true; err = '';
		try {
			const { res, replanned, gone } = await applyReviewed(api.netbirdPlan, api.netbirdApply, plan.q, plan);
			if (replanned || gone) { plan = replanned ? { ...replanned, q: plan.q } : null; err = gone ?? ''; await load(); return; }
			if (plan.action === 'setup') afterSetup = true;
			if (plan.action === 'up') key = '';
			onchange();
			plan = null;
			if (res.status) nb = { ...nb, ...res.status };
			await load();
		} catch (e) { err = e.message; } finally { busy = false; }
	}
	async function connect() {
		busy = true; err = '';
		try {
			const pl = await api.netbirdPlan(q('up'));
			const res = await api.netbirdApply({ ...q('up'), revision: pl.revision });
			key = '';
			if (res.status) nb = { ...nb, ...res.status };
		} catch (e) { err = e.message; } finally { busy = false; }
	}
	async function copy() {
		try { await navigator.clipboard.writeText(nb.login_url); copied = true; setTimeout(() => (copied = false), 2000); } catch { /* the link is there to select */ }
	}
	const connected = $derived(nb?.state === 'Connected');
	const own = $derived(nb?.management && !nb.management.includes('api.netbird.io') ? nb.management : '');
	const addr = $derived((nb?.address ?? '').split('/')[0]);
	const pill = $derived(!nb ? '' : connected ? 'Connected' : nb.state === 'NeedsLogin' ? 'Waiting for sign-in' : nb.state === 'Connecting' ? 'Connecting' : nb.state === 'Idle' ? 'Disconnected' : nb.installed ? (nb.state || 'Off') : 'Not set up');
</script>

{#snippet settings()}
	<div class="grid">
		<label class="field">Management server <span class="muted" style="font-weight: 400">(empty: {own ? 'the one it has' : 'NetBird’s cloud'})</span>
			<input class="mono" placeholder={own || 'https://netbird.example.com'} bind:value={server} />
		</label>
		<label class="field">Setup key <span class="muted" style="font-weight: 400">(optional: else a sign-in link)</span>
			<input class="mono" type="password" autocomplete="off" placeholder="From Setup Keys in the dashboard" bind:value={key} />
		</label>
	</div>
	<div class="checks">
		<label><input type="checkbox" bind:checked={routes} /><span><strong>Use the network’s routes</strong><br /><span class="muted">Networks other peers route, as the dashboard grants them. An exit node is never used.</span></span></label>
		<label><input type="checkbox" bind:checked={dns} /><span><strong>Use NetBird’s DNS</strong><br /><span class="muted">Off: the NAS keeps its own DNS servers.</span></span></label>
	</div>
{/snippet}

{#if nb}
<section aria-labelledby="nb-h" class="card ra">
	<div class="dhead">
		<div><div class="kind">VPN service</div><h2 id="nb-h">NetBird</h2></div>
		<span class="pill" class:ok={connected} class:info={nb.state === 'NeedsLogin' || nb.state === 'Connecting'} class:idle={!connected && nb.state !== 'NeedsLogin' && nb.state !== 'Connecting'}>{pill}</span>
	</div>
	<p class="lead">Puts the NAS on your <strong>NetBird</strong> network, a WireGuard mesh with your other devices, without opening ports on your router. The network is run by a management server: NetBird’s cloud, or your own.</p>
	{#if nb.installed}<LogLink service="netbird">NetBird’s log</LogLink>{/if}
	{#if err}<p class="note err" role="alert">{err}</p>{/if}
	{#if !plan && nb.installed && !connected && nb.management_error}<p class="note warn">NetBird says: {nb.management_error}</p>{/if}

	{#if plan}
		<div class="stack">
			<h3>{({ setup: 'Set up NetBird', up: 'Connect to NetBird', down: 'Disconnect', remove: 'Remove NetBird' })[plan.action]}: the plan</h3>
			{#if plan.replanned}<p class="note warn" role="status">{changedNote}</p>{/if}
			{#if plan.action === 'setup'}{@render settings()}{/if}
			<div>
				<div class="small muted" style="margin-bottom: 6px">What Packrat will run{plan.action === 'setup' || plan.action === 'remove' ? ' (as a job)' : ''}</div>
				<pre class="code mono">{plan.commands.join('\n')}{plan.action === 'setup' ? `\nnetbird up --hostname=${nb.hostname}${server.trim() ? ' --management-url=' + server.trim() : ''}${dns ? ' --disable-dns=false' : ' --disable-dns'}${routes ? ' --disable-client-routes=false' : ' --disable-client-routes'}${key.trim() ? ' --setup-key-file=/dev/stdin' : ' --no-browser   # then sign in from the link it gives'}` : ''}</pre>
			</div>
			{#each plan.notes as n, i (i)}<p class="note info">{n}</p>{/each}
			<div class="row actions">
				<span class="mono small muted">{plan.pkr}</span>
				<span class="spacer"></span>
				<button class="btn" onclick={() => (plan = null)}>Cancel</button>
				<button class={plan.action === 'remove' ? 'btn danger' : 'primary'} disabled={busy || readOnly} onclick={apply}>{busy ? 'Working…' : ({ setup: 'Set up NetBird', up: 'Connect', down: 'Disconnect', remove: 'Remove NetBird' })[plan.action]}</button>
			</div>
			{#if readOnly}<p class="small muted" style="margin: 0">Read-only mode: switch to managing to apply it.</p>{/if}
		</div>
	{:else if nb.job}
		<p class="note info" role="status">{nb.job.title}: {nb.job.progress_text || nb.job.state}… <a href="/jobs?job={nb.job.id}">job {nb.job.id}</a>{afterSetup ? '. Connecting comes next.' : ''}</p>
	{:else if !nb.supported}
		<p class="small muted" style="margin: 0">Packrat sets NetBird up on AlmaLinux 10, Fedora and Debian 13.</p>
	{:else if !nb.installed}
		<div class="box">
			<div style="flex: 1; min-width: 0">
				<div style="font-weight: 600">Not installed</div>
				<div class="small" style="color: var(--t2); line-height: 1.5; margin-top: 4px">Setting it up adds NetBird’s package repository, installs <span class="mono">netbird</span> and starts its service. Then you sign the NAS in from a link, or with a setup key.</div>
			</div>
			<button class="primary" disabled={busy} onclick={() => review('setup')}>Set up NetBird…</button>
		</div>
		<p class="small muted" style="margin: 0">Already running NetBird? Packrat finds it and shows its peers as they are: nothing is reinstalled or signed in again.</p>
	{:else if nb.state === 'NeedsLogin' && nb.login_url}
		<div class="signin">
			<div style="font-weight: 600; color: var(--at)">Sign the NAS in to NetBird</div>
			<div class="small" style="color: var(--t2); line-height: 1.5">Open the link, sign in with your NetBird account (or your own server’s sign-in) and approve <span class="mono">{nb.hostname}</span>. This panel notices when it’s done.</div>
			<a class="mono url" href={nb.login_url} target="_blank" rel="noopener">{nb.login_url}</a>
			<div class="row" style="gap: 8px; flex-wrap: wrap">
				<a class="primary linkbtn" href={nb.login_url} target="_blank" rel="noopener">Open the sign-in link</a>
				<button class="btn" onclick={copy}>{copied ? 'Copied' : 'Copy'}</button>
			</div>
			<div class="small muted">The link stops working 15 minutes after it was made; <button class="linkish" disabled={busy || readOnly} onclick={() => review('up')}>get a new one</button>.</div>
		</div>
	{:else if connected}
		<dl class="facts big">
			<dt>Name</dt><dd class="mono">{nb.fqdn}</dd>
			<dt>Address</dt><dd class="mono">{nb.address} · {nb.interface}</dd>
			<dt>Management</dt><dd>{own || 'NetBird’s cloud'} · {nb.management_connected ? 'connected' : 'not reachable'}</dd>
			<dt>Signal and relays</dt><dd>{nb.signal_connected ? 'Connected' : 'Not connected'} · {nb.relays_available} of {nb.relays} relays</dd>
			{#if nb.version}<dt>Version</dt><dd class="mono">{nb.version}</dd>{/if}
			<dt>Routes in use</dt><dd class="mono">{nb.routes.length ? nb.routes.join(', ') : '—'}</dd>
		</dl>
		<div>
			<h3 style="margin-bottom: 6px">Peers <span class="muted" style="font-weight: 400">· {nb.connected} of {nb.peers.length} connected</span></h3>
			<div class="peers">
				<div class="ph"><span>Peer</span><span>Address</span><span>Status</span><span>Latency</span><span>Path</span></div>
				{#each nb.peers as p (p.fqdn || p.address)}
					<div class="pr">
						<span><span style="font-weight: 500">{p.name}</span>{#if p.routes?.length}<span class="small" style="display: block; color: var(--t2)">Routes {p.routes.join(', ')}</span>{/if}</span>
						<span class="mono small">{p.address}</span>
						<span><span class="dot" class:on={p.status === 'Connected'}></span>{p.status === 'Connected' ? 'Connected' : p.status === 'Connecting' ? 'Connecting' : seen(p.last_handshake)}</span>
						<span class="small" style="color: var(--t2)">{p.status === 'Connected' ? ms(p.latency_ms) : '—'}</span>
						<span class="small" class:relay={p.connection === 'relayed'} style="color: var(--t2)">{path(p)}</span>
					</div>
				{:else}
					<div class="pr"><span class="muted small">No other peers yet, or the dashboard’s access policies let none reach the NAS.</span></div>
				{/each}
			</div>
			<p class="small muted" style="margin: 6px 0 0; line-height: 1.5">NetBird connects to a peer when there’s traffic for it, so idle ones aren’t offline. Which peers may reach the NAS is set by the access policies in your NetBird dashboard, not here.</p>
		</div>
		<p class="note plain">From your NetBird peers: <span class="mono">https://{nb.fqdn}:{location.port || 443}</span> for the web UI, <span class="mono">\\{addr}</span> or <span class="mono">smb://{nb.fqdn}</span> for SMB. NetBird puts <span class="mono">{nb.interface}</span> in the firewall’s trusted zone and applies your dashboard’s access policies itself.</p>
		<div class="row actions">
			<span class="mono small muted">pkr netbird · pkr netbird peers</span>
			<span class="spacer"></span>
			<button class="btn" disabled={busy} onclick={() => review('down')}>Disconnect…</button>
			<button class="btn danger" disabled={busy} onclick={() => review('remove')}>Remove NetBird…</button>
		</div>
	{:else}
		<div class="box col">
			<div style="font-weight: 600">{nb.state === 'Idle' ? 'NetBird is installed and signed in, but disconnected' : nb.running ? 'NetBird is installed: connect it' : 'NetBird is installed, but its service isn’t running'}</div>
			{#if nb.running && nb.state !== 'Idle'}{@render settings()}{/if}
			<div class="row" style="gap: 8px; flex-wrap: wrap">
				<button class="primary" disabled={busy || readOnly || !nb.running} onclick={() => review('up')}>{nb.state === 'Idle' ? 'Connect…' : 'Sign in…'}</button>
				<button class="btn danger" disabled={busy} onclick={() => review('remove')}>Remove…</button>
			</div>
		</div>
	{/if}
</section>
{/if}

<style>
	.ra { display: flex; flex-direction: column; gap: 14px; }
	.stack { display: flex; flex-direction: column; gap: 10px; }
	h3 { margin: 0; font-size: 14px; font-weight: 600; }
	.lead { margin: 0; font-size: 13px; color: var(--t2); line-height: 1.55; }
	.box { display: flex; flex-wrap: wrap; gap: 14px; align-items: flex-start; padding: 14px; border-radius: 10px; border: 1px solid var(--bd); background: var(--bg); }
	.box.col { flex-direction: column; align-items: stretch; }
	.signin { display: flex; flex-direction: column; gap: 10px; padding: 16px; border-radius: 10px; border: 1px solid var(--ac); background: var(--as); }
	.url { font-size: 13px; word-break: break-all; }
	.grid { display: grid; grid-template-columns: repeat(auto-fill, minmax(240px, 1fr)); gap: 12px; }
	.field { display: flex; flex-direction: column; gap: 6px; font-size: 13px; font-weight: 500; }
	.field input { min-height: 44px; padding: 0 12px; border-radius: 8px; border: 1px solid var(--bd); background: var(--bg); color: var(--tx); font-size: 13px; }
	.checks { display: flex; flex-direction: column; gap: 8px; font-size: 13px; }
	.checks label { display: flex; gap: 10px; align-items: flex-start; line-height: 1.45; }
	.checks input { margin: 2px 0 0; width: 18px; height: 18px; flex: none; }
	.checks strong { font-weight: 500; }
	.code { margin: 0; padding: 12px 14px; border-radius: 8px; background: var(--code); color: var(--code-tx); font-size: 12px; line-height: 1.6; white-space: pre-wrap; word-break: break-all; }
	.actions { gap: 8px; flex-wrap: wrap; align-items: center; }
	.primary { min-height: 44px; padding: 0 16px; border-radius: 8px; border: 0; background: var(--ac); color: var(--on); font: inherit; font-weight: 600; cursor: pointer; }
	.linkbtn { display: inline-flex; align-items: center; text-decoration: none; }
	.linkish { border: 0; padding: 0; background: none; color: var(--ac); font: inherit; cursor: pointer; text-decoration: underline; }
	.primary:disabled, .btn:disabled, .linkish:disabled { opacity: 0.55; cursor: not-allowed; }
	.btn { min-height: 44px; }
	.danger { color: var(--er); }
	.relay { color: var(--wn) !important; }
	.note { margin: 0; padding: 10px 12px; border-radius: 8px; font-size: 13px; line-height: 1.5; }
	.note.info { background: var(--as); color: var(--at); }
	.note.err { background: var(--es); color: var(--er); }
	.note.warn { background: var(--ws); color: var(--wn); }
	.note.plain { background: var(--sb); color: var(--t2); }
	.peers { border: 1px solid var(--bd); border-radius: 10px; overflow-x: auto; }
	.ph, .pr { display: grid; grid-template-columns: 1.5fr 1fr 1fr 0.7fr 1.4fr; gap: 12px; align-items: center; padding: 8px 14px; border-bottom: 1px solid var(--bd); font-size: 13px; min-width: 560px; }
	.pr:last-child { border-bottom: 0; }
	.ph { font-size: 12px; color: var(--mu); }
	.dot { display: inline-block; width: 8px; height: 8px; border-radius: 50%; margin-right: 6px; background: var(--mu); }
	.dot.on { background: var(--ok); }
</style>
