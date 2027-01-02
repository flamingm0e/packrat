<script>
	// Network › Firewall (Phase 10, owner 2026-12-11; design
	// NetworkFirewall.dc.html): what the firewall allows; turning it on as
	// a reviewed opt-in with a rollback; keeping it; who may reach SMB and
	// NFS (anyone, or local networks only); turning it off.
	import { api, applyReviewed, changedNote } from './api.js';

	let { fw, readOnly = false, onchange = () => {} } = $props();
	let plan = $state(null), busy = $state(false), err = $state(''), done = $state('');
	let now = $state(Date.now());
	$effect(() => { const t = setInterval(() => (now = Date.now()), 1000); return () => clearInterval(t); });

	// LAN only, as edited before Apply
	let lan = $state(null), picked = $state([]), extra = $state('');
	$effect(() => {
		if (fw && lan === null) {
			lan = fw.lan_only;
			picked = fw.networks.length ? [...fw.networks] : fw.local.map((n) => n.network);
		}
	});
	const nets = $derived.by(() => {
		const rows = (fw?.local ?? []).map((n) => ({ network: n.network, why: n.interface }));
		for (const n of picked) if (!rows.some((r) => r.network === n)) rows.push({ network: n, why: 'added by hand' });
		return rows;
	});
	const changedLan = $derived(fw && lan !== null && (lan !== fw.lan_only || (lan && [...picked].sort().join() !== [...fw.networks].sort().join())));
	const deadline = $derived(fw?.rollback);
	const secsLeft = $derived(deadline ? Math.max(0, Math.ceil((new Date(deadline) - now) / 1000)) : 0);

	$effect(() => {
		if (!fw.rollback) {
			if (fw.rolled_back && !fw.running) done = '';
			return;
		}
		const timer = setInterval(() => { if (!busy && !document.hidden) onchange(); }, 4000);
		return () => clearInterval(timer);
	});
	$effect(() => {
		if (deadline && secsLeft === 0 && !busy) onchange();
	});

	const summary = $derived.by(() => {
		if (!fw.handled) return `${fw.backend}: Packrat doesn't handle it on this system yet`;
		if (fw.backend === 'ufw') return 'ufw · active';
		if (fw.backend === 'none') return 'no firewall installed';
		if (fw.running) return `firewalld · running · zone ${fw.zone}`;
		return fw.installed ? 'firewalld · installed but off' : 'firewalld · not installed';
	});

	function request(action) {
		const q = { action };
		if (action === 'set' || action === 'on') {
			q.lan_only = !!lan;
			if (lan) q.networks = picked;
		}
		return q;
	}
	// the plan keeps the request it was made from: Apply sends that, not
	// the form as it is by then
	async function review(action) {
		busy = true; err = ''; done = '';
		const q = request(action);
		try { plan = { ...(await api.firewallPlan(q)), q }; } catch (e) { err = e.message; } finally { busy = false; }
	}
	async function apply() {
		busy = true; err = '';
		const q = plan.q;
		try {
			// changed since the review (kept, turned off by its rollback,
			// changed from pkr): nothing ran; the plan as it is now is shown
			const { res, replanned, gone } = await applyReviewed(api.firewallPlan, api.firewallApply, q, plan);
			if (replanned || gone) { plan = replanned ? { ...replanned, q } : null; err = gone ?? ''; await onchange(); return; }
			if (!res.ok) err = res.error;
			else done = { on: 'The firewall is on. Keep it below, or it turns off again by itself.', keep: 'Kept: the firewall stays on.', off: 'The firewall is off.', set: 'Saved.' }[plan.action];
			plan = null;
			await onchange();
			lan = null;
		} catch (e) { err = e.message; } finally { busy = false; }
	}
	// Keep: one click (the plan is a single systemctl stop)
	async function keep() {
		busy = true; err = '';
		try {
			const pl = await api.firewallPlan({ action: 'keep' });
			const res = await api.firewallApply({ action: 'keep', revision: pl.revision });
			if (!res.ok) err = res.error; else done = 'Kept: the firewall stays on.';
			await onchange();
		} catch (e) { err = e.message; } finally { busy = false; }
	}
	function addNet() {
		const n = extra.trim();
		if (n && !picked.includes(n)) picked = [...picked, n];
		extra = '';
	}
	const toggle = (n) => (picked = picked.includes(n) ? picked.filter((x) => x !== n) : [...picked, n]);
</script>

<section aria-labelledby="fw-h" class="card stack col fw">
	<div class="dhead">
		<div><div class="kind mono">{summary}</div><h2 id="fw-h">Firewall</h2></div>
		<span class="pill" class:ok={fw.running} class:idle={!fw.running}>{fw.running ? 'On' : 'Off'}</span>
	</div>

	{#if fw.rollback}
		<div class="note warn stack" role="status">
			<strong>The firewall was turned on. Can you still see this page?</strong>
			<span>Keep it, or it turns off again by itself in {secsLeft} seconds.</span>
			<div><button class="primary" disabled={busy || readOnly || secsLeft === 0} onclick={keep}>Keep the firewall on</button></div>
		</div>
	{:else if fw.rolled_back && !fw.running}
		<p class="note warn">The firewall was turned on but not kept in time, so it turned off again by itself.</p>
	{/if}
	{#if done}<p class="note ok-note" role="status">{done}</p>{/if}
	{#if err}<p class="note err" role="alert">{err}</p>{/if}

	{#if plan}
		<div class="stack">
			<h3>{({ on: 'Turn on the firewall', off: 'Turn off the firewall', set: 'Who may reach SMB and NFS', keep: 'Keep the firewall' })[plan.action]}: the plan</h3>
			{#if plan.replanned}<p class="note warn" role="status">{changedNote}</p>{/if}
			{#each plan.notes as n, i (i)}<p class="note info">{n}</p>{/each}
			{#each plan.warnings as w, i (i)}<p class="note warn">{w}</p>{/each}
			{#if plan.commands.length}
				<div>
					<div class="small muted" style="margin-bottom: 6px">What Packrat will run</div>
					<pre class="code mono">{plan.commands.join('\n')}</pre>
				</div>
			{:else}
				<p class="small muted" style="margin: 0">Nothing to run: the rules are as they should be.</p>
			{/if}
			<div class="row actions">
				<span class="mono small muted">{plan.pkr}</span>
				<span class="spacer"></span>
				<button class="btn" onclick={() => (plan = null)}>Cancel</button>
				<button class={plan.action === 'off' ? 'btn danger' : 'primary'} disabled={busy || readOnly} onclick={apply}>{busy ? 'Working…' : ({ on: 'Turn on with rollback', off: 'Turn off', set: 'Apply', keep: 'Keep' })[plan.action]}</button>
			</div>
			{#if readOnly}<p class="small muted" style="margin: 0">Read-only mode: switch to managing to apply it.</p>{/if}
		</div>
	{:else if fw.can_turn_on}
		<p class="lead">{fw.installed ? 'firewalld is installed but off' : fw.backend === 'none' ? 'There is no firewall: a default Debian install has none' : 'firewalld is not installed'}, so nothing filters what reaches this NAS. Packrat can {fw.installed ? 'turn it on' : 'install firewalld and turn it on'}, allowing SSH, the web UI and what your shares and users need. Other permanent rules stay in effect. You review it first, and it turns on with a 60-second rollback.</p>
		<div><button class="primary" disabled={busy} onclick={() => review('on')}>Turn on the firewall…</button></div>
	{/if}

	{#if fw.running && !plan}
		{#if fw.backend === 'firewalld'}
			<fieldset class="stack">
				<legend>Who can reach the file services (SMB, NFS)</legend>
				<div class="seg" role="group" aria-label="Who can reach SMB and NFS">
					<button aria-pressed={!lan} onclick={() => (lan = false)}>Anyone who can reach the NAS</button>
					<button aria-pressed={!!lan} onclick={() => (lan = true)}>Only local networks</button>
				</div>
				{#if lan}
					<div class="nets">
						{#each nets as n (n.network)}
							<label class="net"><input type="checkbox" checked={picked.includes(n.network)} onchange={() => toggle(n.network)} /><span class="mono addr">{n.network}</span><span class="muted">{n.why}</span></label>
						{/each}
						{#if !nets.some((n) => n.why === 'Tailscale')}
							<div class="net off"><input type="checkbox" disabled aria-label="Tailscale (not set up)" /><span class="mono addr">100.64.0.0/10</span><span class="muted">Tailscale · once it's set up under Remote access, below</span></div>
						{/if}
						<div class="net add">
							<input class="mono" placeholder="Another network, like 10.8.0.0/24" bind:value={extra} onkeydown={(e) => e.key === 'Enter' && addNet()} aria-label="Another network" />
							<button class="btn" onclick={addNet}>Add</button>
						</div>
					</div>
					<p class="small muted" style="margin: 0; line-height: 1.5">SSH and the web UI stay reachable from anywhere the firewall lets through, so this can't lock you out. Other rules may still allow SMB and NFS from outside these networks. SFTP and rsync run over SSH, so they stay as they are.</p>
				{/if}
				{#if changedLan}<div><button class="primary" disabled={busy || (lan && !picked.length)} onclick={() => review('set')}>Review…</button></div>{/if}
			</fieldset>
		{:else if fw.backend === 'ufw'}
			<p class="small muted" style="margin: 0">Limiting SMB and NFS to local networks needs firewalld. With ufw, add rules like <span class="mono">ufw allow from 192.168.1.0/24 to any app Samba</span> yourself: Packrat keeps a limited rule as it is.</p>
		{/if}
	{/if}

	{#if !plan && fw.needs.length}
		<div>
			<div class="small muted" style="margin-bottom: 6px">What shares and users need</div>
			<div class="tablewrap"><table>
				<thead><tr><th>Service</th><th>For</th><th>Status</th></tr></thead>
				<tbody>
					{#each fw.needs as n (n.service)}
						<tr>
							<td class="mono">{n.service}</td>
							<td>{n.for}</td>
							<td>{#if !fw.running}<span class="muted">No firewall running</span>{:else if n.open}<span class="pill ok">{fw.lan_only && n.service !== 'ssh' ? `Allowed from ${fw.networks.join(', ')}` : 'Allowed'}</span>{:else if n.limited}<span class="pill warn">Allowed {n.limited}</span>{:else}<span class="pill warn">Not allowed yet</span>{/if}</td>
						</tr>
					{/each}
				</tbody>
			</table></div>
		</div>
	{/if}
	{#if fw.running && !plan}
		<dl class="facts big">
			<dt>Allowed services</dt><dd>{fw.services.join(' ') || '—'}</dd>
			<dt>Allowed ports</dt><dd class="mono">{fw.ports.join(' ') || '—'}</dd>
			<dt>Opened by Packrat</dt><dd class="mono">{fw.opened.join(', ') || '—'}</dd>
		</dl>
		<p class="small muted" style="margin: 0">When a share or a user needs SMB, NFS or SSH, its plan allows it{fw.backend === 'ufw' ? ' with ufw rules tagged "packrat: …"' : ` in the ${fw.zone} zone`}. Packrat removes only what it added, when nothing needs it any more. Docker opens the ports its containers publish itself: the firewall doesn't block them.</p>
		{#if fw.backend === 'firewalld'}<div><button class="btn danger" disabled={busy} onclick={() => review('off')}>Turn off…</button></div>{/if}
	{/if}
	{#if fw.warning}<p class="note warn">{fw.warning}</p>{/if}
	<p class="mono small muted" style="margin: 0">From a terminal: <span style="color: var(--tx)">pkr firewall</span>{#if fw.can_turn_on}&nbsp;· <span style="color: var(--tx)">pkr firewall on</span>{/if}</p>
</section>

<style>
	.fw { display: flex; flex-direction: column; gap: 16px; }
	.stack { display: flex; flex-direction: column; gap: 10px; }
	h3 { margin: 0; font-size: 14px; font-weight: 600; }
	.lead { margin: 0; font-size: 13px; color: var(--t2); line-height: 1.55; }
	fieldset { margin: 0; padding: 0; border: 0; min-width: 0; gap: 10px; }
	legend { padding: 0; margin-bottom: 8px; font-size: 14px; font-weight: 600; }
	.seg { align-self: flex-start; flex-wrap: wrap; }
	.seg button { min-height: 40px; }
	.nets { display: flex; flex-direction: column; border: 1px solid var(--bd); border-radius: 10px; overflow: hidden; }
	.net { display: flex; align-items: center; gap: 12px; min-height: 48px; padding: 0 14px; border-bottom: 1px solid var(--bd); font-size: 13px; }
	.net input[type='checkbox'] { width: 18px; height: 18px; accent-color: var(--ac); }
	.net .addr { width: 160px; flex: none; }
	.net.off { color: var(--mu); }
	.net.add { border-bottom: 0; padding: 10px 14px; gap: 8px; }
	.net.add input { flex: 1; min-width: 0; min-height: 40px; padding: 0 10px; border-radius: 8px; border: 1px solid var(--bd); background: var(--bg); color: var(--tx); font-size: 13px; }
	.code { margin: 0; padding: 12px 14px; border-radius: 8px; background: var(--code); color: var(--code-tx); font-size: 12px; line-height: 1.6; white-space: pre-wrap; word-break: break-all; }
	.actions { gap: 8px; flex-wrap: wrap; align-items: center; }
	.primary { min-height: 44px; padding: 0 16px; border-radius: 8px; border: 0; background: var(--ac); color: var(--on); font: inherit; font-weight: 600; cursor: pointer; }
	.primary:disabled, .btn:disabled { opacity: 0.55; cursor: not-allowed; }
	.btn { min-height: 44px; }
	.danger { color: var(--er); }
	.note { margin: 0; padding: 10px 12px; border-radius: 8px; font-size: 13px; line-height: 1.5; }
	.note.info { background: var(--as); color: var(--at); }
	.note.warn { background: var(--ws); color: var(--wn); }
	.note.err { background: var(--es); color: var(--er); }
	.ok-note { background: var(--os); color: var(--ok); }
</style>
