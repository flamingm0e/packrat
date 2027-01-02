<script>
	// System › Monitoring › Beszel agent (Phase 19, owner 2026-12-26;
	// design canvas/beszel-agent/Main.dc.html), a details panel of the
	// System page. Connect the NAS to a Beszel hub (Packrat downloads the
	// agent and runs it), whether it reaches the hub, and the pools it
	// reports.
	import { api, applyReviewed, changedNote } from './api.js';
	import { hidden, poll } from './poll.js';

	let { readOnly = false, onchange = () => {} } = $props();
	let bz = $state(null), form = $state(null), plan = $state(null), log = $state(null);
	let busy = $state(false), err = $state(''), takeContainers = $state(false);
	// an agent set up outside Packrat (Packrat can take it over)
	const ext = $derived(bz?.external ?? null);

	async function load(signal) {
		try { bz = await api.beszel(signal); onchange(bz); } catch (e) { err = e.message; }
	}
	$effect(() => poll(load, () => (bz?.job || (bz?.configured && bz.state !== 'connected') ? 3000 : 30000), hidden));

	const host = (u) => (u ?? '').replace(/^https?:\/\//, '');
	const down = $derived(bz?.configured && !bz.job && bz.state === 'down');
	const pill = $derived(!bz ? '' : bz.job ? 'Working…' : !bz.configured && ext?.running ? 'Outside Packrat' : !bz.configured ? 'Off' : { connected: 'Connected', connecting: 'Connecting…' }[bz.state] ?? 'Not connected');
	const headline = $derived({ unreachable: 'The agent can’t reach the hub', token: 'The hub refused the token', key: 'The public key is wrong', fingerprint: 'The hub takes this NAS for another system', stopped: 'The agent isn’t running' }[bz?.problem] ?? 'The agent isn’t connected');

	function start() {
		plan = null; err = '';
		form = { hub: bz.hub || 'http://localhost:8090', key: '', token: '', containers: bz.containers };
	}
	const same = $derived(!!bz?.configured && form?.hub.trim().replace(/\/+$/, '') === bz.hub);
	const ready = $derived(!!form?.hub.trim() && (same || (!!form.key.trim() && !!form.token.trim())));

	async function review(q) {
		busy = true; err = '';
		try { plan = { ...(await api.beszelPlan(q)), q }; } catch (e) { err = e.message; } finally { busy = false; }
	}
	const connect = () => review({ action: 'connect', hub: form.hub.trim(), key: form.key.trim() || undefined, token: form.token.trim() || undefined, containers: form.containers });
	async function apply() {
		busy = true; err = '';
		try {
			const { res: r, replanned, gone } = await applyReviewed(api.beszelPlan, api.beszelApply, plan.q, plan);
			if (replanned || gone) { plan = replanned ? { ...replanned, q: plan.q } : null; err = gone ?? ''; await load(); return; }
			plan = null; form = null; log = null;
			if (r.status) bz = r.status;
			await load();
		} catch (e) { err = e.message; } finally { busy = false; }
	}
	async function showLog() {
		if (log) { log = null; return; }
		try { log = (await api.beszelLog()).lines; } catch (e) { err = e.message; }
	}
	const titles = { connect: 'Connect to Beszel', 'take-over': 'Take over the agent', containers: 'Containers in Beszel', update: 'Update the agent', restart: 'Restart the agent', remove: 'Remove the agent' };
	const buttons = { connect: 'Connect', 'take-over': 'Take it over', containers: 'Save', update: 'Update', restart: 'Restart', remove: 'Remove' };
	const warning = 'With this on, whoever controls the agent can control this NAS through Docker.';
</script>

{#snippet containers(on, onpick, disabled = false)}
	<label class="check">
		<input type="checkbox" checked={on} {disabled} onchange={(e) => { const want = e.currentTarget.checked; e.currentTarget.checked = on; onpick(want); }} />
		<span><strong>Show containers in Beszel</strong><br /><span class="small muted">Off by default. The agent needs Docker’s socket for it, which is as good as root on this NAS.</span></span>
	</label>
	{#if on}<p class="note warn">{warning}</p>{/if}
{/snippet}

{#if !bz && err}<section class="card"><p class="note err" role="alert">{err}</p></section>{/if}
{#if bz}
<section aria-labelledby="bz-h" class="card bz">
	<div class="dhead">
		<div><div class="small muted">Monitoring</div><h2 id="bz-h">Beszel agent</h2></div>
		<span class="pill" class:ok={pill === 'Connected'} class:warn={down} class:idle={!down && pill !== 'Connected'}>{pill}</span>
	</div>
	<p class="lead">Sends this NAS’s CPU, memory, network, temperatures and pool space to your Beszel hub. The hub can run in Docker, on this NAS or on another machine.</p>
	{#if err}<p class="note err" role="alert">{err}</p>{/if}

	{#if plan}
		<h3>{titles[plan.action]}: the plan</h3>
		{#if plan.replanned}<p class="note warn" role="status">{changedNote}</p>{/if}
		<div>
			<div class="small muted" style="margin-bottom: 6px">What Packrat will do{plan.commands.some((c) => c.startsWith('curl')) ? ' (the download as a job)' : ''}</div>
			<pre class="code mono">{plan.commands.join('\n')}</pre>
		</div>
		{#if plan.warning}<p class="note warn">{plan.warning}</p>{/if}
		{#each plan.notes as n, i (i)}<p class="note info">{n}</p>{/each}
		<div class="actions">
			<span class="mono small muted cmd">{plan.pkr}</span><span class="spacer"></span>
			<button class="btn" onclick={() => (plan = null)}>{form ? 'Back' : 'Cancel'}</button>
			<button class={plan.action === 'remove' ? 'btn danger' : 'primary'} disabled={busy || readOnly} onclick={apply}>{busy ? 'Working…' : buttons[plan.action]}</button>
		</div>
		{#if readOnly}<p class="small muted" style="margin: 0">Read-only mode: switch to managing to apply it.</p>{/if}
	{:else if bz.job}
		<p class="note info" role="status">{bz.job.title}: {bz.job.progress_text || bz.job.state}… <a href="/jobs?job={bz.job.id}">job {bz.job.id}</a></p>
	{:else if form}
		<h3>{bz.configured ? 'Change the hub' : 'Connect to Beszel'}</h3>
		<div class="grid">
			<label class="field">Hub address<input class="mono" bind:value={form.hub} /><span class="small muted hint">The hub’s port on this NAS, or its address on another machine.</span></label>
			<label class="field">Public key<input class="mono" autocomplete="off" placeholder={same ? 'Empty: keep the saved one' : 'ssh-ed25519 …'} bind:value={form.key} /></label>
			<label class="field">Token<input class="mono" type="password" autocomplete="off" placeholder={same ? 'Empty: keep the saved one' : ''} bind:value={form.token} /></label>
		</div>
		{@render containers(form.containers, (on) => (form.containers = on))}
		<div class="actions">
			<span class="mono small muted cmd">pkr beszel connect --hub {form.hub.trim() || 'URL'}{form.containers ? ' --containers' : ''}</span><span class="spacer"></span>
			<button class="btn" onclick={() => { form = null; err = ''; }}>Cancel</button>
			<button class="primary" disabled={busy || !ready} onclick={connect}>{busy ? 'Working out…' : 'Review…'}</button>
		</div>
	{:else if !bz.supported}
		<p class="small muted" style="margin: 0">There’s no Beszel agent release for this system’s architecture: Packrat runs it on x86-64 and ARM64.</p>
	{:else if !bz.configured && ext}
		<div class="box">
			<div>
				<strong>The agent {ext.running ? 'runs' : 'is set up'} as <span class="mono">{ext.unit}</span>, outside Packrat</strong><br />
				{#if ext.hub}It {ext.state === 'down' ? 'can’t reach' : 'reports to'} <span class="mono">{ext.hub}</span>.{' '}{/if}{#if ext.take_over}Take it over to run it as Packrat’s own <span class="mono">{bz.unit}</span>: no privileges, updated with Packrat. The NAS keeps its system and its history in Beszel.{:else}Packrat can’t take it over: {ext.why_not}.{/if}
			</div>
			{#if ext.take_over}<button class="primary" disabled={busy} onclick={() => review({ action: 'take-over', containers: takeContainers })}>Take it over…</button>{:else}<button class="btn" onclick={start}>Connect to Beszel…</button>{/if}
		</div>
		{#if ext.take_over}{@render containers(takeContainers, (on) => (takeContainers = on))}{/if}
	{:else if !bz.configured}
		<div class="box">
			<div>Not connected. In Beszel, choose <strong>Add system</strong>. It shows a public key and a token. Paste them here, and Packrat installs the agent and keeps it running.</div>
			<button class="primary" onclick={start}>Connect to Beszel…</button>
		</div>
		<p class="small muted" style="margin: 0">Already running the agent in a container? Stop it before you connect, so the NAS doesn’t report twice.</p>
	{:else}
		{#if down}
			<div class="note warn" role="status">
				<strong>{headline}</strong><br />
				<span class="why">{bz.detail}</span>
				{#if bz.problem === 'unreachable' && bz.hub_local}<br /><a class="tap" href="/docker">Open Docker</a>{/if}
			</div>
		{/if}
		{#if ext}<p class="note warn">Another agent runs outside Packrat, as <span class="mono">{ext.unit}</span>. Stop it: <span class="mono">systemctl disable --now {ext.unit}</span>.</p>{/if}
		{#if bz.update_available}
			<div class="box"><div>Agent {bz.available} comes with this Packrat; the NAS runs {bz.version}.</div><button class="btn" disabled={busy} onclick={() => review({ action: 'update' })}>Update…</button></div>
		{/if}
		<dl>
			<div><dt>Hub</dt><dd class="mono">{bz.hub}</dd></div>
			<div><dt>Containers</dt><dd>{bz.containers ? 'Shown in Beszel' : 'Not shown'}</dd></div>
			<div><dt>Runs as</dt><dd class="mono">{bz.unit}</dd></div>
			<div><dt>Agent</dt><dd class="mono">{bz.version || '—'}</dd></div>
		</dl>
		<div>
			<h3 style="margin-bottom: 6px">Pools it reports</h3>
			{#each bz.pools as p (p.path)}<div class="pool"><span class="pn">{p.name}</span><span class="mono pp">{p.path}</span>{#if p.skipped}<span class="small skipped">Not reported: {p.skipped}</span>{/if}</div>{/each}
			<p class="small muted" style="margin: 0">{bz.pools.length ? '' : 'No pool is mounted. '}Pools you add or remove in Packrat change here too. Disk health stays in Packrat, under Storage › Disks.</p>
		</div>
		{@render containers(bz.containers, (on) => review({ action: 'containers', containers: on }), busy || !bz.installed)}
		<div class="actions">
			{#if bz.installed}<button class="btn" disabled={busy} onclick={() => review({ action: 'restart' })}>Restart</button>{/if}
			<button class="btn" onclick={showLog}>{log ? 'Hide the log' : 'Show the log'}</button>
			<button class="btn" onclick={start}>Change…</button>
			<button class="btn danger" disabled={busy} onclick={() => review({ action: 'remove' })}>Remove…</button>
			<span class="spacer"></span><span class="mono small muted">pkr beszel</span>
		</div>
		{#if log}<pre class="code mono log">{log.join('\n') || 'Nothing logged yet.'}</pre>{/if}
	{/if}
</section>
{/if}

<style>
	.bz { display: flex; flex-direction: column; gap: 16px; }
	.dhead { display: flex; align-items: flex-start; gap: 12px; }
	.dhead > div { flex: 1; min-width: 0; }
	h2 { margin: 2px 0 0; }
	h3 { margin: 0; font-size: 14px; font-weight: 600; }
	.lead { margin: 0; font-size: 13px; color: var(--t2); line-height: 1.5; }
	.box { display: flex; flex-wrap: wrap; gap: 14px; align-items: flex-start; padding: 14px; border-radius: 10px; border: 1px solid var(--bd); background: var(--bg); }
	.box > div { flex: 1 1 280px; min-width: 0; font-size: 13px; color: var(--t2); line-height: 1.5; }
	.box strong { font-weight: 600; }
	.grid { display: grid; grid-template-columns: repeat(auto-fit, minmax(min(240px, 100%), 1fr)); gap: 12px; }
	.field { display: flex; flex-direction: column; gap: 6px; font-size: 13px; font-weight: 500; }
	.field input { min-height: 44px; width: 100%; box-sizing: border-box; padding: 0 12px; border-radius: 8px; border: 1px solid var(--bd); background: var(--bg); color: var(--tx); font-size: 13px; }
	.hint { font-weight: 400; line-height: 1.5; }
	.check { display: flex; gap: 12px; align-items: flex-start; min-height: 44px; font-size: 13px; line-height: 1.5; cursor: pointer; }
	.check input { width: 20px; height: 20px; margin: 2px 0 0; flex: none; accent-color: var(--ac); }
	.check strong { font-weight: 500; }
	.code { margin: 0; padding: 12px 14px; border-radius: 8px; background: var(--code); color: var(--code-tx); font-size: 12px; line-height: 1.6; white-space: pre-wrap; overflow-wrap: anywhere; }
	.log { max-height: 320px; overflow: auto; }
	.actions { display: flex; flex-wrap: wrap; align-items: center; gap: 8px; }
	.cmd { overflow-wrap: anywhere; min-width: 0; }
	.spacer { flex: 1; }
	.primary { min-height: 44px; padding: 0 16px; border-radius: 8px; border: 0; background: var(--ac); color: var(--on); font: inherit; font-weight: 600; cursor: pointer; }
	.primary:disabled, .btn:disabled { opacity: 0.55; cursor: not-allowed; }
	.btn { min-height: 44px; }
	.danger { color: var(--er); }
	.note { margin: 0; padding: 10px 12px; border-radius: 8px; font-size: 13px; line-height: 1.5; }
	.note.info { background: var(--as); color: var(--at); }
	.note.err { background: var(--es); color: var(--er); }
	.note.warn { background: var(--ws); color: var(--wn); }
	.note strong { font-weight: 600; }
	.why { color: var(--t2); }
	.tap { display: inline-flex; align-items: center; min-height: 44px; }
	dl { margin: 0; display: grid; grid-template-columns: repeat(auto-fill, minmax(190px, 1fr)); gap: 12px 24px; }
	dt { font-size: 12px; color: var(--mu); }
	dd { margin: 2px 0 0; font-size: 13px; overflow-wrap: anywhere; }
	dd.mono { font-size: 12px; }
	.pool { display: flex; flex-wrap: wrap; gap: 4px 12px; padding: 10px 0; border-top: 1px solid var(--bd); font-size: 13px; }
	.pn { font-weight: 500; min-width: 90px; }
	.pp { font-size: 12px; color: var(--t2); overflow-wrap: anywhere; }
	.skipped { color: var(--wn); flex-basis: 100%; }
</style>
