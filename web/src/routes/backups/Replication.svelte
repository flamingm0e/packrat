<script>
	// A ZFS replication plan's detail, and the form that creates or edits
	// one (owner, 2026-12-07; design: Backups.dc.html, "Replicate to
	// backup-02"): datasets sent with zfs send/receive to a dataset on
	// another pool here, or on another host over SSH with Packrat's key
	// (its host key trusted once its fingerprint is checked, as for sync
	// jobs). Plan → review → apply.
	import { api } from '#lib/api.js';
	import { bytes, size } from '#lib/format.js';
	import BringBack from './BringBack.svelte';

	let { plan = null, editing = undefined, readOnly = true, datasets = [], key = '', held = null, pools = [], onclose, onsaved, onstale, when = (t) => t ?? '—', status = () => ['', 'idle'] } = $props();

	let form = $state(null), preview = $state(null), planned = null, planErr = $state(''), planning = $state(false), busy = $state(false), result = $state(null);
	let confirmDelete = $state(false), runMsg = $state(''), copied = $state(false);
	const KEEPS = [['frequent', 'Most recent'], ['hourly', 'Hourly'], ['daily', 'Daily'], ['weekly', 'Weekly'], ['monthly', 'Monthly'], ['yearly', 'Yearly']];
	const EVERY = [['manual', 'Manual'], ['hourly', 'Every hour'], ['daily', 'Daily']];

	// editing: undefined (closed), null (a new plan) or the plan to edit
	$effect(() => {
		const p = editing;
		result = null;
		if (p === undefined) { form = null; return; }
		form = p
			? { action: 'set', name: p.name, datasets: [...p.datasets], recursive: p.recursive, kind: p.target.kind, system: p.target.system || '', host: p.target.host || '', port: p.target.port || '', user: p.target.user || 'root',
				dataset: p.target.dataset, every: p.every, time: p.time || '02:00', enabled: p.enabled, keep: { ...p.keep }, trust: '' }
			: { action: 'create', name: '', datasets: [], recursive: false, kind: 'local', system: '', host: '', port: '', user: 'root', dataset: '', every: 'daily', time: '02:00', enabled: true,
				keep: { frequent: 0, hourly: 0, daily: 30, weekly: 0, monthly: 12, yearly: 0 }, trust: '' };
	});

	const base = (d) => d.split('/').pop();
	// the linked systems (Phase 20), asked when that choice is made; the
	// dataset there is the system's to choose
	let systems = $state(null), sysErr = $state('');
	$effect(() => {
		if (form?.kind !== 'linked' || systems || sysErr) return;
		api.replicationSystems().then((x) => {
			systems = x.systems;
			const can = systems.filter((s) => s.ok);
			if (form?.kind === 'linked' && !form.system && can.length) form.system = can[0].name;
		}, (e) => (sysErr = e.message));
	});
	const picked = $derived(form?.kind === 'linked' ? systems?.find((s) => s.name === form.system) : null);
	const there = $derived(form?.kind === 'linked' ? (picked?.dataset ?? '') : (form?.dataset.trim() ?? ''));
	const arrive = (d) => `${there || '…'}/${base(d)}`;
	const room = (s) => `Pool ${s.pool} · ${bytes(s.free_bytes)} free${s.limit ? ` of the ${s.limit.replace(/([KMGTP])$/, ' $1iB')} it allows this NAS` : ''}`;
	// where a copy can go here: the pools and their datasets
	const targets = $derived([...new Set(datasets.flatMap((d) => [d.split('/')[0], d]))].sort());
	function toggleDs(d) { form.datasets = form.datasets.includes(d) ? form.datasets.filter((x) => x !== d) : [...form.datasets, d]; }

	function request() {
		if (confirmDelete && plan) return { action: 'delete', name: plan.name };
		if (!form || !form.name || !form.datasets.length) return null;
		if (form.kind === 'linked' ? !form.system : !form.dataset.trim()) return null;
		if (form.kind === 'ssh' && (!form.host.trim() || !form.user.trim())) return null;
		const keep = Object.fromEntries(Object.entries(form.keep).map(([a, b]) => [a, Math.max(0, parseInt(b) || 0)]));
		return {
			action: form.action, name: form.name.trim(), datasets: form.datasets, recursive: form.recursive,
			target: form.kind === 'ssh' ? { kind: 'ssh', host: form.host.trim(), user: form.user.trim(), port: parseInt(form.port) || 0, dataset: form.dataset.trim() } : form.kind === 'linked' ? { kind: 'linked', system: form.system, dataset: '' } : { kind: 'local', dataset: form.dataset.trim() },
			every: form.every, time: form.every === 'daily' ? form.time : '', enabled: form.enabled, keep, trust_key: form.trust
		};
	}
	let timer, seq = 0;
	$effect(() => {
		const q = request();
		clearTimeout(timer);
		if (!q) { seq++; preview = null; planned = null; planErr = ''; planning = false; return; }
		const n = ++seq;
		planning = true;
		timer = setTimeout(async () => {
			try { const p = await api.planReplication(q); if (n === seq) { preview = p; planned = q; planErr = ''; } }
			catch (e) { if (n === seq) { preview = null; planned = null; planErr = e.message; } }
			if (n === seq) planning = false;
		}, 400);
		return () => clearTimeout(timer);
	});
	const needsTrust = $derived(!!preview?.host_keys?.length && !preview.host_keys.some((k) => k.fingerprint === form?.trust));
	async function apply() {
		busy = true; result = null;
		try {
			const r = await api.applyReplication({ ...planned, revision: preview.revision });
			result = r;
			if (r.ok) { form = null; preview = null; confirmDelete = false; onsaved?.(planned.action === 'delete' ? '' : planned.name, r); }
		} catch (e) { result = { ok: false, log: [], error: e.message }; }
		busy = false;
	}
	async function run() {
		runMsg = '';
		try { const j = await api.runJob({ task: 'replication', pool: plan.name, revision: plan.revision }); runMsg = `Started job ${j.id}. Follow it on the Jobs page.`; }
		catch (e) { runMsg = e.message; onstale?.(); }
	}
	// held: this plan's linked system and the copies there; null until it
	// answers (Phase 20). A row of the first dataset stands for the run.
	const mine = $derived(plan?.target.kind === 'linked' ? (held?.datasets ?? []).filter((d) => d.plan === plan.name) : []);
	const points = $derived(mine.find((d) => d.name === base(plan.datasets[0]))?.copies);
	let back = $state(null), showAll = $state(false), backJob = $state(null);
	async function copy(t) { try { await navigator.clipboard.writeText(t); copied = true; } catch { copied = false; } }
</script>

{#if form}
	<section class="card stack" aria-labelledby="pf-h">
		<h2 id="pf-h">{form.action === 'create' ? 'New replication plan' : `Edit ${form.name}`}</h2>
		{#if form.action === 'create'}
			<label class="fld">Name<input class="mono" bind:value={form.name} placeholder="e.g. backup-02" spellcheck="false" autocomplete="off" />
				<span class="hint">Snapshots are named @packrat-repl-{form.name || 'name'}-&lt;date&gt;-&lt;time&gt;</span></label>
		{/if}
		<div class="fld">Datasets to replicate
			<div class="dslist">
				{#each datasets as d (d)}
					<label class="check"><input type="checkbox" checked={form.datasets.includes(d)} onchange={() => toggleDs(d)} /><span class="mono small">{d}</span></label>
				{:else}
					<span class="small muted" style="font-weight: 400">No ZFS datasets here.</span>
				{/each}
			</div>
			<label class="check"><input type="checkbox" bind:checked={form.recursive} /> With every dataset inside them</label>
		</div>
		<div class="fld">Send the copies to
			<div class="seg" role="group" aria-label="Target">
				<button aria-pressed={form.kind === 'local'} onclick={() => (form.kind = 'local')}>Another pool here</button>
				<button aria-pressed={form.kind === 'linked'} onclick={() => { sysErr = ''; form.kind = 'linked'; }}>A linked system</button>
				<button aria-pressed={form.kind === 'ssh'} onclick={() => (form.kind = 'ssh')}>Another host (SSH)</button>
			</div>
		</div>
		{#if form.kind === 'linked'}
			{#if sysErr}<p class="note err">{sysErr}</p>
			{:else if !systems}<p class="small muted" style="margin: 0">Asking the linked systems…</p>
			{:else if !systems.length}<p class="small muted" style="margin: 0">No linked systems yet. Link the NAS that will keep the copies on <a href="/system?show=systems">System › Systems</a>, then allow this NAS there.</p>
			{:else}
				<div class="syslist" role="radiogroup" aria-label="Linked systems">
					{#each systems as s (s.name)}
						<label class="sysrow" class:off={!s.ok} class:on={form.system === s.name}>
							<input type="radio" name="repl-system" value={s.name} bind:group={form.system} disabled={!s.ok} />
							<span class="sq" style="background: var(--sys{s.color})" aria-hidden="true"></span>
							<span class="sd"><span class="sh"><b class="mono">{s.name}</b><span class="small muted">{s.access === 'watch' ? 'Watch only' : 'Full control'}{s.how ? ` · ${s.how}` : ''}</span></span><span class="small muted">{s.ok ? room(s) : s.reason}</span></span>
						</label>
					{/each}
				</div>
			{/if}
		{:else if form.kind === 'ssh'}
			<div class="fields">
				<label class="fld">User<input class="mono short" bind:value={form.user} spellcheck="false" autocomplete="off" /></label>
				<label class="fld grow">Host<input class="mono" bind:value={form.host} placeholder="backup-02.lan" spellcheck="false" autocomplete="off" /></label>
				<label class="fld">Port<input class="mono tiny" inputmode="numeric" bind:value={form.port} placeholder="22" /></label>
				<label class="fld grow">Dataset there<input class="mono" bind:value={form.dataset} placeholder="rpool/vault01" spellcheck="false" /></label>
			</div>
			<p class="small muted" style="margin: 0">Packrat signs in with its own SSH key{key ? '' : ' (made when the plan is saved)'}. The user needs zfs rights on that dataset: root, or <span class="mono">zfs allow</span>.</p>
		{:else}
			<label class="fld">Dataset here<input class="mono" list="repl-targets" bind:value={form.dataset} placeholder="backup/vault01" spellcheck="false" />
				<datalist id="repl-targets">{#each targets as t (t)}<option value={t}></option>{/each}</datalist>
				<span class="hint">It must exist. Best on another pool: a copy on the same pool doesn't survive losing the pool.</span></label>
		{/if}
		{#if form.datasets.length && there}
			<p class="small muted" style="margin: 0">Arrives as {#each form.datasets as d, i (d)}{i ? ', ' : ''}<span class="mono">{arrive(d)}</span>{/each}, read-only.{picked ? ` ${picked.name} chose the pool.` : ''}</p>
		{/if}
		<div class="fields">
			<div class="fld">When
				<div class="seg" role="group" aria-label="When">
					{#each EVERY as [k, l] (k)}<button aria-pressed={form.every === k} onclick={() => (form.every = k)}>{l}</button>{/each}
				</div>
			</div>
			{#if form.every === 'daily'}<label class="fld">At<input class="mono" type="time" bind:value={form.time} /></label>{/if}
		</div>
		<div class="fld">Keep on {picked ? picked.name : 'the target'}
			<div class="keeps">{#each KEEPS as [k, l] (k)}<label class="fld small">{l}<input inputmode="numeric" bind:value={form.keep[k]} /></label>{/each}</div>
			{#if picked}<span class="hint">{picked.name} removes the older ones itself{picked.always_keep ? `, and always keeps at least ${picked.always_keep}` : ''}. This NAS can't delete copies there. Here only the newest snapshot stays: the next run starts from it.</span>
			{:else}<span class="hint">How many of the plan's snapshots the copy keeps. Here only the newest stays: the next run starts from it.</span>{/if}
		</div>
		<label class="check"><input type="checkbox" bind:checked={form.enabled} /> Plan on</label>
		{#if planErr}<p class="note err">{planErr}</p>{/if}
		{#if preview}
			{#each preview.warnings ?? [] as w, i (i)}<p class="note warn">{w}</p>{/each}
			{#if preview.host_keys?.length}
				<fieldset class="hostkeys">
					<legend>{form.host}'s keys: check one against what that machine shows (<span class="mono">ssh-keygen -lf /etc/ssh/ssh_host_ed25519_key.pub</span>)</legend>
					{#each preview.host_keys as k (k.fingerprint)}
						<label class="check"><input type="radio" name="repl-trust" value={k.fingerprint} bind:group={form.trust} /> <span class="mono small">{k.type} {k.fingerprint}</span></label>
					{/each}
				</fieldset>
			{/if}
			{#each preview.notes ?? [] as w, i (i)}<p class="note info">{w}</p>{/each}
			{#if preview.commands.length}<pre class="mono code" class:stale={planning}>{preview.commands.join('\n')}</pre>{/if}
			<div class="mono small muted">Same thing from a terminal: <span style="color: var(--tx)">{preview.pkr}</span></div>
		{/if}
		{#if result && !result.ok}<div class="note err" role="status"><strong>Failed: {result.error}</strong></div>{/if}
		<div class="row" style="gap: 8px">
			<button class="btn big" onclick={() => { form = null; onclose?.(); }}>Cancel</button>
			<button class="primary big2" disabled={readOnly || !preview || planning || busy || needsTrust} onclick={apply}>{busy ? 'Working…' : needsTrust ? 'Check a host key first' : form.action === 'create' ? 'Create plan' : 'Save changes'}</button>
		</div>
		{#if readOnly}<p class="small muted" style="margin: 0">Read-only mode: you can see the plan; saving needs managing mode.</p>{/if}
	</section>
{:else if plan && back && mine.length}
	<BringBack system={plan.target.system} datasets={mine} plan={plan.name} start={back} {pools} {readOnly} {when} onclose={() => (back = null)} onstarted={(j) => { back = null; backJob = j; }} />
{:else if plan}
	<section class="card detail" aria-labelledby="pd-h">
		<div class="row" style="align-items: flex-start">
			<div style="min-width: 0"><div class="small muted">ZFS send / receive{plan.target.kind === 'linked' ? ' · to a linked system' : ''}</div><h2 id="pd-h" class="mono big-name">{plan.name}</h2></div>
			{#if status(plan)[0]}<span class="pill {status(plan)[1]} spacer">{status(plan)[0]}</span>{/if}
		</div>
		<dl class="facts big">
			<dt>Source</dt><dd class="mono">{plan.datasets.join(', ')}{plan.recursive ? ' (and everything inside)' : ''}</dd>
			<dt>Destination</dt><dd class="mono">{plan.where}</dd>
			<dt>Schedule</dt><dd>{plan.schedule}{plan.enabled ? '' : ' · off'}{plan.next ? ` · next ${when(plan.next)}` : ''}</dd>
			<dt>Keep there</dt><dd>{plan.keep_text}</dd>
			<dt>Encryption</dt><dd>Raw send · keys stay here</dd>
			<dt>Last run</dt><dd>{plan.last ? `${when(plan.last.finished)} · ${plan.last.result || plan.last.state}` : 'Not run yet'}</dd>
		</dl>
		{#if plan.target_error}<p class="note err">The target can't be read: {plan.target_error}</p>
		{:else if plan.reading}<p class="note info" role="status">The target hasn't answered yet{plan.points.length ? ': these restore points are the ones read before' : ''}. This page shows the answer when it comes.</p>{/if}
		{#if plan.target.kind === 'ssh' && key}
			<div class="note info">Packrat's key, for <span class="mono">~{plan.target.user}/.ssh/authorized_keys</span> on {plan.target.host}:
				<div class="row" style="margin-top: 6px; gap: 8px"><span class="mono small keyline">{key}</span><button class="btn spacer" onclick={() => copy(key)}>{copied ? 'Copied' : 'Copy'}</button></div>
			</div>
		{/if}
		<div>
			<h3>Restore points on {plan.target.kind === 'linked' ? plan.target.system : 'the target'} <span class="small muted">· {points ? points.length : plan.points.length + (plan.points.length === 10 ? '+' : '')}</span></h3>
			{#if points}
				{#each showAll ? points : points.slice(0, 5) as s (s.name)}
					<div class="point back"><span title={s.name}>{when(s.created)}</span><span class="mono small muted">{size(s.size_bytes)}</span><button class="btn sm spacer" aria-label="Bring back the copy of {when(s.created)}" onclick={() => { backJob = null; back = { dataset: base(plan.datasets[0]), copy: s.name }; }}>Bring back…</button></div>
				{/each}
				{#if points.length > 5 && !showAll}<button class="btn sm" style="margin-top: 6px" onclick={() => (showAll = true)}>Show all {points.length}</button>{/if}
			{:else}
				{#each plan.points as s (s.name)}
					<div class="point"><span>{when(s.created)}</span><span class="mono small muted">{s.name}</span><span class="small muted spacer">{bytes(s.used_bytes)}</span></div>
				{:else}
					<p class="small muted">{plan.reading ? 'Reading the target…' : plan.target_error ? 'Not known: the target can\'t be read.' : 'No copies yet: the first run sends everything.'}</p>
				{/each}
				{#if plan.points.length && held && !held.ok}<p class="small muted" style="margin: 8px 0 0">A copy can't be brought back now. {held.reason}</p>{/if}
			{/if}
		</div>
		{#if backJob}<p class="note info" role="status">Started job {backJob.id}: {backJob.title}. Follow it on the <a href="/jobs">Jobs page</a>.</p>{/if}
		{#if runMsg}<p class="note info" role="status">{runMsg}</p>{/if}
		{#if confirmDelete}
			<p class="note warn">Delete the plan <strong>{plan.name}</strong>? Packrat stops replicating. The copies on the target stay, and so does the newest of the plan's snapshots here.</p>
			<div class="row" style="gap: 8px">
				<button class="btn big" onclick={() => (confirmDelete = false)}>Keep the plan</button>
				<button class="primary big2 danger-btn" disabled={readOnly || !preview || busy} onclick={apply}>{busy ? 'Working…' : `Delete ${plan.name}`}</button>
			</div>
		{:else}
			<div class="row" style="gap: 8px">
				<button class="btn danger" disabled={readOnly} onclick={() => (confirmDelete = true)}>Delete plan…</button>
				<span class="spacer"></span>
				<button class="btn" onclick={() => onclose?.('edit')}>Edit plan</button>
				<button class="primary" disabled={readOnly || !plan.enabled} onclick={run}>Run now</button>
			</div>
		{/if}
	</section>
{/if}

<style>
	h2 { margin: 0 0 8px; font-size: 16px; font-weight: 600; }
	h3 { margin: 0 0 6px; font-size: 14px; font-weight: 600; }
	.stack, .detail { display: flex; flex-direction: column; gap: 14px; }
	.fields { display: flex; flex-wrap: wrap; gap: 16px; align-items: flex-end; }
	.fld { display: flex; flex-direction: column; gap: 6px; font-size: 13px; font-weight: 500; }
	.fld.grow { flex: 1 1 220px; }
	.fld input { min-height: 40px; box-sizing: border-box; padding: 0 10px; border-radius: 8px; border: 1px solid var(--bd); background: var(--sf); color: var(--tx); font: inherit; font-size: 14px; }
	.fld input.short { width: 120px; }
	.fld input.tiny { width: 72px; }
	.fld.small input { width: 84px; }
	.hint { font-size: 12px; font-weight: 400; color: var(--mu); }
	.dslist { display: grid; gap: 4px 16px; grid-template-columns: repeat(auto-fill, minmax(220px, 1fr)); max-height: 220px; overflow-y: auto; padding: 8px 10px; border: 1px solid var(--bd); border-radius: 8px; }
	.syslist { display: flex; flex-direction: column; gap: 8px; }
	.sysrow { display: flex; align-items: flex-start; gap: 12px; padding: 12px 14px; border-radius: 10px; border: 1px solid var(--bd); font-size: 14px; cursor: pointer; }
	.sysrow.on { border-color: var(--ac); }
	.sysrow.off { background: var(--bg); cursor: default; }
	.sq { flex: none; width: 12px; height: 12px; border-radius: 4px; margin-top: 4px; }
	.sd { flex: 1; min-width: 0; display: flex; flex-direction: column; gap: 2px; }
	.sh { display: flex; flex-wrap: wrap; gap: 2px 10px; align-items: baseline; justify-content: space-between; }
	.keeps { display: flex; flex-wrap: wrap; gap: 12px; }
	.check { display: flex; align-items: center; gap: 8px; font-size: 13px; font-weight: 400; min-height: 32px; }
	.hostkeys { margin: 0; padding: 10px 12px; border: 1px solid var(--bd); border-radius: 8px; font-size: 13px; }
	.big-name { margin: 0; font-size: 22px; font-weight: 500; }
	dl.facts.big { font-size: 13px; gap: 8px 16px; }
	.point { display: flex; flex-wrap: wrap; gap: 6px 12px; align-items: baseline; padding: 8px 0; border-top: 1px solid var(--bd); font-size: 13px; }
	.point.back { align-items: center; }
	.sm { min-height: 32px; padding: 0 10px; font-size: 13px; }
	.keyline { word-break: break-all; }
	.note { margin: 0; padding: 10px 12px; border-radius: 8px; font-size: 13px; line-height: 1.45; }
	.note.warn { background: var(--ws); color: var(--wn); }
	.note.info { background: var(--as); color: var(--at); }
	.note.err { background: var(--es); color: var(--er); }
	.code { margin: 0; padding: 12px 14px; border-radius: 8px; background: var(--code); color: var(--code-tx); font-size: 12px; line-height: 1.6; overflow-x: auto; white-space: pre-wrap; word-break: break-word; }
	.code.stale { opacity: 0.6; }
	.primary { display: inline-flex; align-items: center; justify-content: center; min-height: 40px; padding: 0 16px; border-radius: 8px; border: 0; background: var(--ac); color: var(--on); font: inherit; font-weight: 600; cursor: pointer; }
	.primary:disabled, .btn:disabled { opacity: 0.5; cursor: not-allowed; }
	.danger { color: var(--er); }
	.danger-btn { background: var(--es); color: var(--er); border: 1px solid var(--er); }
	.big { min-height: 44px; flex: 1; }
	.big2 { flex: 2; min-height: 44px; }
	@media (max-width: 760px) { .fld.small input { width: 72px; } }
</style>
