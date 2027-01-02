<script>
	// A restic plan's detail, and the form that creates or edits one
	// (owner decisions 2026-12-05). A plan picks a repository set up once
	// (Phase 13, owner 2026-12-16; design canvas/restic-restore/ResticPlan):
	// its password and keys belong to the repository (ResticRepo.svelte),
	// and "Add a repository…" sets one up right here. Folders are picked
	// with the folder picker (owner, 2026-12-07). On an append-only REST
	// server there's nothing to keep. A plan can run after an rclone job
	// instead of on a schedule (owner, 2026-12-12, #215): a remote is backed
	// up from the folder it copies to. Stacks can be picked too (Phase 18 part
	// 3; design canvas/nas-recovery/AppsPlan). A new plan picks its backup
	// program first (Phase 24; design canvas/more-backups/Main, program and
	// borg): the repositories offered are that program's.
	import { untrack } from 'svelte';
	import { api } from '#lib/api.js';
	import { bytes } from '#lib/format.js';
	import { about, note, pick, picked as takes, sources, total } from '#lib/appdata.js';
	import FolderPicker from '#lib/FolderPicker.svelte';
	import ResticRepo from './ResticRepo.svelte';

	// picking: '' (closed) or 'source'
	let picking = $state(''), typed = $state('');

	let { plan = null, editing = undefined, preset = null, readOnly = true, onclose, onsaved, onstale, onrepo, onpassword, when = (t) => t ?? '—', status = () => ['', 'idle'], rclone = [], repos = [], copies = [], programs = [] } = $props();

	let form = $state(null), preview = $state(null), planned = null, planErr = $state(''), planning = $state(false), busy = $state(false), result = $state(null);
	let confirmDelete = $state(false), runMsg = $state(''), copied = $state(false), confirmRun = $state(false), added = $state('');
	const KEEPS = [['frequent', 'Most recent'], ['hourly', 'Hourly'], ['daily', 'Daily'], ['weekly', 'Weekly'], ['monthly', 'Monthly'], ['yearly', 'Yearly']];
	// an append-only plan keeps nothing itself: editing one starts from these
	const DEFAULT_KEEP = { frequent: 0, hourly: 0, daily: 7, weekly: 4, monthly: 24, yearly: 0 };
	const EVERY = [['manual', 'Manual'], ['hourly', 'Every hour'], ['daily', 'Daily'], ['after', 'After a sync job']];
	// the rclone jobs a plan can run after: a copy or sync from a remote into
	// a pool folder (Followable in internal/config)
	const followable = $derived(rclone.filter((j) => (j.mode === 'copy' || j.mode === 'sync') && j.to.startsWith('/') && !j.from.startsWith('/')));
	const skipped = (p) => p?.last?.state === 'canceled' && (p.last.result ?? '').startsWith('Skipped');
	function removeSource(path) {
		form.sources = form.sources.filter((s) => s !== path);
		if (added === path) added = '';
	}
	function pickAfter(name) {
		if (added) removeSource(added);
		form.after = name;
		const target = followable.find((j) => j.name === name)?.to.replace(/\/+$/, '');
		if (target && !form.sources.some((s) => s === target || target.startsWith(s + '/'))) {
			addSource(target);
			added = target;
		}
	}
	function setEvery(k) {
		if (k === form.every) return;
		form.every = k;
		if (k !== 'after') pickAfter('');
		else if (followable.length) pickAfter(followable[0].name);
	}

	// editing: undefined (closed), null (a new plan) or the plan to edit. Only
	// that and the preset start the form over: the lists are read again while
	// it's open, e.g. once a repository is added in it (#495).
	$effect(() => { const p = editing, start = preset; untrack(() => open(p, start)); });
	function open(p, preset) {
		result = null;
		if (p === undefined) { form = null; return; }
		picking = ''; typed = ''; added = ''; addingRepo = false;
		opened = '';
		form = p
			? { action: 'set', program: p.repo.program || 'restic', name: p.name, sources: [...p.sources], stacks: (p.stacks ?? []).map((s) => ({ name: s.name, folders: s.folders ?? [], left_out: s.left_out ?? [], stop: !!s.stop })), repository: p.repository, every: p.every, time: p.time || '03:30', after: p.after || '', enabled: p.enabled, keep: Object.values(p.keep).some((n) => n > 0) ? { ...p.keep } : { ...DEFAULT_KEEP }, excludes: (p.excludes ?? []).join('\n'), test: p.test === 'monthly' }
			: { action: 'create', program: 'restic', name: '', sources: preset?.sources ?? [], stacks: preset?.stacks ?? [], repository: onlyRepo('restic'), every: 'daily', time: '03:30', after: '', enabled: true, keep: { ...DEFAULT_KEEP }, excludes: '', test: true };
	}
	// the one repository there is, when the list comes after the form
	$effect(() => { if (form?.action === 'create' && !form.repository) { const one = onlyRepo(form.program); if (one) form.repository = one; } });
	// the stacks a plan can back up: listed at once, their sizes a few seconds
	// later
	let stacks = $state(null), stacksErr = $state('');
	$effect(() => {
		if (editing === undefined) return;
		const name = editing?.name ?? '';
		let on = true;
		stacks = null; stacksErr = '';
		(async () => {
			try {
				for (const sizes of [false, true]) {
					const r = await api.resticStacks(name, sizes);
					if (!on) return;
					stacks = r.stacks;
					if (!stacks.length) return;
				}
			} catch (e) { if (on) stacksErr = e.message; }
		})();
		return () => (on = false);
	});
	const choice = (name) => form.stacks.find((c) => c.name === name);
	const change = (c) => (form.stacks = form.stacks.map((x) => (x.name === c.name ? c : x)));
	function toggleStack(name) {
		form.stacks = choice(name) ? form.stacks.filter((c) => c.name !== name) : [...form.stacks, { name, folders: [], left_out: [], stop: false }];
	}
	// in the plan, and not managed here any more
	const lost = $derived(stacks && form ? form.stacks.filter((c) => !stacks.some((s) => s.name === c.name)) : []);
	const programOf = (r) => r.repo.program || 'restic';
	function onlyRepo(prog) { const l = repos.filter((r) => programOf(r) === prog); return l.length === 1 ? l[0].name : ''; }
	const ABOUT = { restic: 'Folders, S3, B2, REST servers and every rclone remote. The best start if you have no backups yet.', borg: 'Folders, and machines with Borg over SSH. No cloud storage of its own.' };
	function pickProgram(k) {
		if (k === form.program) return;
		form.program = k; form.repository = onlyRepo(k); addingRepo = false; opened = '';
	}
	const borg = $derived((form ? form.program : plan?.repo.program) === 'borg');
	const points = $derived(borg ? ['archive', 'archives'] : ['snapshot', 'snapshots']);
	// opened: what a repository that was there already holds
	let opened = $state('');
	async function setUp(name, r) {
		addingRepo = false; opened = '';
		onrepo?.(name);
		form.repository = name;
		if (r.password) onpassword?.(r.password);
		if (r.repository !== 'existing' || !borg) return;
		try {
			const { snapshots } = await api.resticSnapshots(name);
			if (!snapshots.length) return;
			const hosts = [...new Set(snapshots.map((s) => s.host))];
			opened = `Opened: ${snapshots.length} ${snapshots.length === 1 ? 'archive' : 'archives'} from ${hosts.length > 3 ? `${hosts.length} machines` : hosts.join(' and ')}. They show under Restore points, and Keep never removes them. It removes only what this plan makes.`;
		} catch { /* the plan's page says why it can't be read */ }
	}
	// addingRepo: the new-repository form is open under Where it goes
	let addingRepo = $state(false);

	function request() {
		if (confirmDelete && plan) return { action: 'delete', name: plan.name };
		if (!form || !form.name || !(form.sources.length + form.stacks.length) || !form.repository) return null;
		const keep = Object.fromEntries(Object.entries(form.keep).map(([a, b]) => [a, Math.max(0, parseInt(b) || 0)]));
		return {
			action: form.action, name: form.name.trim(), sources: form.sources, stacks: $state.snapshot(form.stacks), repository: form.repository,
			every: form.every, time: form.every === 'daily' ? form.time : '', after: form.every === 'after' ? form.after : '', enabled: form.enabled, keep,
			excludes: form.excludes.split('\n').map((s) => s.trim()).filter(Boolean), test: form.test ? 'monthly' : ''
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
			try { const p = await api.planRestic(q); if (n === seq) { preview = p; planned = q; planErr = ''; } }
			catch (e) { if (n === seq) { preview = null; planned = null; planErr = e.message; } }
			if (n === seq) planning = false;
		}, 400);
		return () => clearTimeout(timer);
	});
	async function apply() {
		busy = true; result = null;
		try {
			const r = await api.applyRestic({ ...planned, revision: preview.revision });
			result = r;
			if (r.ok) { form = null; preview = null; confirmDelete = false; onsaved?.(planned.action === 'delete' ? '' : planned.name, r); }
		} catch (e) { result = { ok: false, log: [], error: e.message }; }
		busy = false;
	}
	// a run names the settings shown here: edited since, it's refused, and
	// onstale reads them again
	async function run(task) {
		runMsg = '';
		const of = task !== 'restic-check' ? plan : repos.find((r) => r.name === plan.repository);
		try { const j = await api.runJob({ task, pool: of?.name ?? plan.repository, revision: of?.revision }); runMsg = `Started job ${j.id}. Follow it on the Jobs page.`; }
		catch (e) { runMsg = e.message; onstale?.(); }
	}
	async function copy(t) { try { await navigator.clipboard.writeText(t); copied = true; } catch { copied = false; } }
	function addSource(p) {
		p = p.trim().replace(/\/+$/, '') || p.trim();
		if (p && !form.sources.includes(p)) form.sources = [...form.sources, p];
	}
	const picked = $derived(repos.find((r) => r.name === form?.repository));
	const noKeep = $derived(!!picked?.repo.append_only);
	const afterJob = $derived(plan?.every === 'after' ? rclone.find((j) => j.name === plan.after) : null);
	// test restores (Phase 24): the last one that ran to its end counts
	const lastTest = $derived(plan?.tests?.find((t) => t.state !== 'canceled' && t.state !== 'skipped'));
	const testFailed = $derived(lastTest?.state === 'failed' && !!lastTest.failed_count);
	const second = $derived(plan ? copies.find((c) => c.from === plan.repository && c.copied.includes(plan.name) && c.last?.state === 'done') : null);
	const kindName = (r) => ({ local: 'Folder', s3: 'S3', b2: 'Backblaze B2', rclone: 'rclone remote', rest: 'REST server', ssh: 'SSH' })[r.repo.kind];
</script>

{#if form}
	<section class="card stack" aria-labelledby="rf-h">
		<h2 id="rf-h">{form.action === 'create' ? 'New backup plan' : `Edit ${form.name}`}</h2>
		{#if form.action === 'create'}
			<label class="fld">Name<input class="mono" bind:value={form.name} placeholder="e.g. offsite" spellcheck="false" autocomplete="off" /></label>
			<div class="fld">Backup program
				<div class="progs" role="radiogroup" aria-label="Backup program">
					{#each programs as p (p.key)}
						<label class:on={form.program === p.key}><input type="radio" name="rf-prog" checked={form.program === p.key} onchange={() => pickProgram(p.key)} />
							<span><strong>{p.title}</strong><span class="hint">{ABOUT[p.key]}</span><span class="hint got">{p.installed ? `Installed · ${p.version}` : `Not installed · from ${p.source}`}</span></span></label>
					{/each}
				</div>
				<span class="hint">The program can’t be changed later: another one can’t read this one’s repository. A new plan can use another.</span>
			</div>
		{/if}
		<div class="fld">Folders to back up
			<div class="chips">
				{#each form.sources as s (s)}
					<span class="chip mono">{s}<button aria-label="Remove {s}" onclick={() => removeSource(s)}>✕</button></span>
				{:else}
					<span class="small muted" style="font-weight: 400">None yet: add the folders this plan backs up.</span>
				{/each}
			</div>
			{#if picking === 'source'}
				<FolderPicker action="Back up this folder" onpick={(p) => { addSource(p); picking = ''; }} oncancel={() => (picking = '')} />
			{:else}
				<div class="row" style="gap: 8px; flex-wrap: wrap">
					<button class="btn" onclick={() => (picking = 'source')}>Add a folder…</button>
					<input class="mono typed" aria-label="Or type a folder" bind:value={typed} placeholder="or type one: /NASPool/photos" spellcheck="false"
						onkeydown={(e) => { if (e.key === 'Enter' && typed.trim()) { e.preventDefault(); addSource(typed); typed = ''; } }} />
					{#if typed.trim()}<button class="btn" onclick={() => { addSource(typed); typed = ''; }}>Add</button>{/if}
				</div>
			{/if}
		</div>
		{#if stacks?.length || lost.length || stacksErr}
			<div class="fld">Stacks to back up
				<span class="hint">With each stack go its compose folder, the folders its containers write to, and its Docker volumes. Containers keep running, unless you choose otherwise for a stack.</span>
				{#if stacksErr}<p class="note warn" style="font-weight: 400">{stacksErr}</p>{/if}
				{#each stacks ?? [] as s (s.name)}
					{@const c = choice(s.name)}
					{@const parts = c ? s.parts.filter((p) => takes(c, p)) : s.parts.filter((p) => p.in)}
					<div class="stk" class:on={!!c}>
						<label class="head"><input type="checkbox" checked={!!c} disabled={!!s.problem && !c} onchange={() => toggleStack(s.name)} />
							<span class="what"><strong class="mono">{s.name}</strong>{#if s.database}<span class="pill warn">Database</span>{/if}<span class="small muted spacer">{total(parts)}</span></span></label>
						{#if s.problem}<p class="note warn">It can’t be backed up now: {s.problem}</p>{/if}
						{#if c}
							{@const n = note(s, parts, c.stop)}
							<div class="in">
								{#each s.parts as p (p.id)}
									<label class="part"><input type="checkbox" checked={takes(c, p)} onchange={(e) => change(pick(c, p, e.currentTarget.checked))} /><span><span class="mono">{p.id}</span> <span class="muted">{about(p)}</span></span></label>
								{/each}
								<button type="button" class="switch" role="switch" aria-checked={c.stop} onclick={() => change({ ...c, stop: !c.stop })}><span class="track" aria-hidden="true"><span></span></span>Stop the stack during its backup</button>
								{#if parts.length}<p class={n.warn ? 'note warn' : 'plain'}>{n.text}</p>{:else}<p class="note warn">Pick at least one folder, or leave the stack out.</p>{/if}
								{#each s.missed ?? [] as t (t)}<p class="note warn">{t}</p>{/each}
							</div>
						{/if}
					</div>
				{/each}
				{#each lost as c (c.name)}
					<div class="stk on"><label class="head"><input type="checkbox" checked onchange={() => toggleStack(c.name)} /><span class="what"><strong class="mono">{c.name}</strong></span></label>
						<p class="note warn">Packrat doesn’t manage this stack any more. Until you take it out of the plan, or adopt it again, nothing is backed up.</p></div>
				{/each}
			</div>
		{/if}
		<div class="fld">Where it goes
			<span class="hint">Pick a repository you have set up, or add one. Plans can share a repository: {borg ? 'Borg' : 'restic'} stores what they have in common once.</span>
			<div class="repos" role="radiogroup" aria-label="Repository">
				{#each repos.filter((r) => programOf(r) === form.program) as r (r.name)}
					<button role="radio" aria-checked={form.repository === r.name} class:on={form.repository === r.name} onclick={() => { form.repository = r.name; addingRepo = false; opened = ''; }}>
						<span class="dot" aria-hidden="true"></span>
						<span class="what"><span><span class="mono" style="font-weight: 600">{r.name}</span> <span class="small muted">{kindName(r)}</span></span>
							<span class="mono small" style="color: var(--t2); overflow-wrap: anywhere">{r.where.split(' · ').slice(1).join(' · ') || r.where}</span>
							<span class="small muted">{r.plans.length ? 'Used by ' + r.plans.join(', ') : 'No plan yet'}</span></span>
					</button>
				{/each}
				<button role="radio" aria-checked={addingRepo} class:on={addingRepo} onclick={() => { addingRepo = true; form.repository = ''; opened = ''; }}>
					<span class="dot" aria-hidden="true"></span>
					<span class="what"><strong>Add a repository…</strong><span class="small muted">{borg ? 'A folder, or another machine over SSH' : 'A folder, S3, B2, an rclone remote or a REST server'}: set up once, later plans can pick it</span></span>
				</button>
			</div>
		</div>
		{#if addingRepo}
			{#key form.program}<ResticRepo editing={null} program={form.program} embedded {readOnly} onclose={() => (addingRepo = false)} onsaved={setUp} />{/key}
		{/if}
		{#if opened}<p class="note ok">{opened}</p>{/if}
		<div class="fields">
			<div class="fld">When
				<div class="seg" role="group" aria-label="When">
					{#each EVERY as [k, l] (k)}<button aria-pressed={form.every === k} onclick={() => setEvery(k)}>{l}</button>{/each}
				</div>
			</div>
			{#if form.every === 'daily'}<label class="fld">At<input class="mono" type="time" bind:value={form.time} /></label>{/if}
		</div>
		{#if form.every === 'after'}
			{#if followable.length || form.after}
				<label class="fld">Runs after
					<select value={form.after} onchange={(e) => pickAfter(e.currentTarget.value)}>
						{#if form.after && !followable.some((j) => j.name === form.after)}<option value={form.after}>{form.after}</option>{/if}
						{#each followable as j (j.name)}<option value={j.name}>{j.name} · rclone {j.mode} {j.from} → {j.to} · {j.schedule.split(' · ')[0].toLowerCase()}</option>{/each}
					</select>
					<span class="hint">rclone jobs that copy or sync from a remote into a folder on a pool. No such job yet? <a href="/sync">New rclone job</a> on Sync jobs.</span>
				</label>
				{#if added}<p class="note ok">Added <span class="mono">{added}</span> to the folders to back up: it's the folder <span class="mono">{form.after}</span> copies into.</p>{/if}
			{:else}
				<p class="note warn">No rclone job copies from a remote into a pool folder yet. Make one on <a href="/sync">Sync jobs</a> first: the plan backs up the folder it copies into.</p>
			{/if}
		{/if}
		{#if noKeep}
			<div class="fld">Keep<span class="hint">Every {points[0]}: {borg ? 'the server is append-only' : 'an append-only server refuses deletes'}, so Packrat never runs {borg ? 'prune or compact' : 'forget or prune'} there: old snapshots are removed on the server, or from a machine allowed to delete.</span></div>
		{:else}
			<div class="fld">Keep
				<div class="keeps">{#each KEEPS as [k, l] (k)}<label class="fld small">{l}<input inputmode="numeric" bind:value={form.keep[k]} /></label>{/each}</div>
				{#if borg}<span class="hint">After a run, Packrat also frees the space (borg compact).</span>{/if}
			</div>
		{/if}
		<label class="fld">Leave out (one pattern per line, optional)<textarea class="mono" rows="2" bind:value={form.excludes} placeholder="*.tmp&#10;**/cache"></textarea></label>
		<label class="check"><input type="checkbox" bind:checked={form.test} /><span>Test a restore every month<br /><span class="small muted">Restores up to 1 GB to a scratch folder and checks it.</span></span></label>
		<label class="check"><input type="checkbox" bind:checked={form.enabled} /> Plan on</label>
		{#if planErr}<p class="note err">{planErr}</p>{/if}
		{#if preview}
			{#each preview.warnings ?? [] as w, i (i)}<p class="note warn">{w}</p>{/each}
			{#each preview.notes ?? [] as w, i (i)}<p class="note info">{w}</p>{/each}
			{#if preview.commands.length}<pre class="mono code" class:stale={planning}>{preview.commands.join('\n')}</pre>{/if}
			<div class="mono small muted">Same thing from a terminal: <span style="color: var(--tx)">{preview.pkr}</span></div>
		{/if}
		{#if result && !result.ok}<div class="note err" role="status"><strong>Failed: {result.error}</strong></div>{/if}
		<div class="row" style="gap: 8px">
			<button class="btn big" onclick={() => { form = null; onclose?.(); }}>Cancel</button>
			<button class="primary big2" disabled={readOnly || !preview || planning || busy} onclick={apply}>{busy ? 'Working…' : form.action === 'create' ? 'Create plan' : 'Save changes'}</button>
		</div>
		{#if readOnly}<p class="small muted" style="margin: 0">Read-only mode: you can see the plan; saving needs managing mode.</p>{/if}
	</section>
{:else if plan}
	<section class="card detail" aria-labelledby="rd-h">
		<div class="row" style="align-items: flex-start">
			<div style="min-width: 0"><div class="small muted">{borg ? 'Borg' : 'restic'}</div><h2 id="rd-h" class="mono big-name">{plan.name}</h2></div>
			{#if status(plan)[0]}<span class="pill {status(plan)[1]} spacer">{status(plan)[0]}</span>{/if}
		</div>
		{#if skipped(plan)}
			<div class="note warn skip" role="status">
				<strong>{plan.last.result.replace(/ \(.*\)$/, '')}</strong>
				<span>{plan.snapshots.length ? `The newest ${points[0]} (${when(plan.snapshots[0].time)}) holds the last complete copy. ` : ''}Fix the job, then run it again: this plan follows once it finishes. Packrat sends no second alert; the job's failure already sent one.</span>
				{#if confirmRun}
					<span>Back up <span class="mono">{sources(plan)}</span> as it is now? Files {plan.after} didn't finish copying may be missing or old.</span>
					<span class="row" style="gap: 8px"><button class="btn" onclick={() => (confirmRun = false)}>Cancel</button><button class="btn" disabled={readOnly} onclick={() => { confirmRun = false; run('restic'); }}>Back up now</button></span>
				{:else}
					<span class="row" style="gap: 8px">{#if plan.after}<a class="btn" href="/sync?rclone={encodeURIComponent(plan.after)}">Open {plan.after}</a>{/if}<button class="btn" disabled={readOnly || !plan.enabled} onclick={() => (confirmRun = true)}>Back up now anyway…</button></span>
				{/if}
			</div>
		{/if}
		{#if testFailed}
			<div class="note err" role="status"><strong>Test restore failed.</strong> The last one ({when(lastTest.finished)}) couldn't read {lastTest.failed_count} of {lastTest.files} files from <span class="mono">{plan.repository}</span>. The backups themselves went through, so only a restore showed it.{#if second}{' '}The copy on <span class="mono">{second.to}</span> may still have these files: try restoring them from there.{/if}</div>
		{/if}
		<dl class="facts big">
			{#if plan.sources.length}<dt>Source</dt><dd class="mono">{plan.sources.join(', ')}</dd>{/if}
			{#each plan.stacks ?? [] as s (s.name)}<dt>Stack</dt><dd><a class="mono" href="/docker?stack={encodeURIComponent(s.name)}">{s.name}</a> · <span class="mono">{(s.folders ?? []).join(', ')}</span>{#if s.left_out?.length} · without <span class="mono">{s.left_out.join(', ')}</span>{/if}{s.stop ? ' · stopped during its backup' : ''}</dd>{/each}
			<dt>Repository</dt><dd><a class="mono" href="/backups?repo={encodeURIComponent(plan.repository)}">{plan.repository}</a> · <span class="mono">{plan.where}</span>{(repos.find((r) => r.name === plan.repository)?.plans.length ?? 0) > 1 ? ' · shared with ' + repos.find((r) => r.name === plan.repository).plans.filter((x) => x !== plan.name).join(', ') : ''}</dd>
			<dt>Schedule</dt><dd>{#if plan.every === 'after'}After <a class="mono" href="/sync?rclone={encodeURIComponent(plan.after)}">{plan.after}</a>{#if afterJob}{' '}(rclone {afterJob.mode} from <span class="mono">{afterJob.from}</span>, {afterJob.schedule.split(' · ')[0].toLowerCase()}){/if}{plan.enabled ? '' : ' · off'}{:else}{plan.schedule}{plan.enabled ? '' : ' · off'}{plan.next ? ` · next ${when(plan.next)}` : ''}{/if}</dd>
			<dt>Keep</dt><dd>{plan.keep_text}</dd>
			<dt>Test restore</dt><dd>{plan.test === 'monthly' ? `Monthly, up to 1 GB${plan.next_test ? ` · next ${when(plan.next_test)}` : ''}` : 'Off'}</dd>
			<dt>Encryption</dt><dd>{borg ? 'Borg (AES-256, BLAKE2b)' : 'restic (AES-256)'} · the repository's password, in <span class="mono">/etc/packrat/secrets</span></dd>
			{#if plan.excludes.length}<dt>Leaves out</dt><dd class="mono">{plan.excludes.join(', ')}</dd>{/if}
			<dt>Last run</dt><dd>{plan.last ? `${when(plan.last.finished)} · ${plan.last.result || plan.last.state}` : 'Not run yet'}</dd>
		</dl>
		{#if plan.repo_error}<p class="note err">The repository can't be read: {plan.repo_error}</p>
		{:else if plan.reading}<p class="note info" role="status">The repository hasn't answered yet{plan.snapshots.length ? ': these restore points are the ones read before' : ''}. Packrat keeps trying for a minute and a half; this page shows the answer when it comes.</p>{/if}
		<div>
			<h3>Restore points {#if plan.snapshots.length || !(plan.reading || plan.repo_error)}<span class="small muted">· {plan.snapshots.length}{plan.snapshots.length === 10 ? '+' : ''} {points[plan.snapshots.length === 1 ? 0 : 1]}</span>{/if}</h3>
			{#each plan.snapshots as s (s.id)}
				<div class="point"><span>{when(s.time)}</span><span class="mono small muted">{s.id}</span><span class="small muted spacer">{s.added_bytes ? `+${bytes(s.added_bytes)}` : ''}</span></div>
			{:else}
				<p class="small muted">{plan.reading ? 'Reading the repository…' : plan.repo_error ? 'Not known: the repository can\'t be read.' : `No ${points[1]} yet.`}</p>
			{/each}
			<p class="small muted" style="margin: 8px 0 0">To restore, open the repository <a class="mono" href="/backups?repo={encodeURIComponent(plan.repository)}">{plan.repository}</a>.</p>
		</div>
		<div>
			<h3>Test restores</h3>
			<p class="small muted" style="margin: 0 0 8px">Restores a different part of the newest {points[0]} to a scratch folder, checks every file against the {points[0]}, then deletes the folder. Nothing of yours is touched.</p>
			{#if plan.tests?.length}
				<div class="scroll"><table class="tbl">
					<thead><tr><th>When</th><th>What</th><th>Result</th></tr></thead>
					<tbody>{#each plan.tests as t (t.id)}
						<tr><td>{when(t.finished)}</td><td class="muted">{t.files ? `${t.files} ${t.files === 1 ? 'file' : 'files'}, ${bytes(t.bytes)}` : t.result || '—'}</td>
							<td><span class="pill {t.state === 'failed' ? 'err' : t.state === 'done' && t.files ? (t.outcome === 'warn' ? 'warn' : 'ok') : 'idle'}">{t.state === 'failed' ? 'Failed' : t.state === 'canceled' ? 'Canceled' : t.state === 'skipped' ? 'Skipped' : t.files ? 'Restored' : 'Nothing to test'}</span></td></tr>
					{/each}</tbody>
				</table></div>
			{/if}
			{#if testFailed && lastTest.failed?.length}
				<h3 style="margin-top: 12px">Files that didn't restore</h3>
				<ul class="lost mono small">{#each lastTest.failed.slice(0, 20) as f (f)}<li>{f}</li>{/each}</ul>
				{#if lastTest.failed_count > 20}<p class="small muted" style="margin: 0">and {lastTest.failed_count - 20} more: the job's log has the list.</p>{/if}
			{/if}
			<div class="row" style="gap: 8px; margin-top: 10px; flex-wrap: wrap">
				{#if testFailed}
					<a class="btn" href="/backups?repo={encodeURIComponent(plan.repository)}&check=full">Check all of {plan.repository}…</a>
					{#if second}<a class="btn" href="/backups?repo={encodeURIComponent(second.to)}">Restore from {second.to}…</a>{/if}
				{/if}
				<button class="btn" disabled={readOnly} onclick={() => run('restic-test')}>{testFailed ? 'Test again' : 'Test a restore now'}</button>
			</div>
		</div>
		{#if runMsg}<p class="note info" role="status">{runMsg}</p>{/if}
		{#if confirmDelete}
			<p class="note warn">Delete the plan <strong>{plan.name}</strong>? It stops backing up. Its {points[1]} stay in <span class="mono">{plan.repository}</span>, and the repository stays set up.</p>
			<div class="row" style="gap: 8px">
				<button class="btn big" onclick={() => (confirmDelete = false)}>Keep the plan</button>
				<button class="primary big2 danger-btn" disabled={readOnly || !preview || planning || busy} onclick={apply}>{busy ? 'Working…' : `Delete ${plan.name}`}</button>
			</div>
		{:else}
			<div class="row" style="gap: 8px">
				<button class="btn danger" disabled={readOnly} onclick={() => (confirmDelete = true)}>Delete plan…</button>
				<span class="spacer"></span>
				<button class="btn" disabled={readOnly} onclick={() => run('restic-check')}>Check repository</button>
				<button class="btn" onclick={() => onclose?.('edit')}>Edit plan</button>
				<button class="primary" disabled={readOnly || !plan.enabled} onclick={() => run('restic')}>Run now</button>
			</div>
			{#if plan.every === 'after'}<p class="small muted" style="margin: 0">Run now backs the folder up as it is, without running <span class="mono">{plan.after}</span> first.</p>{/if}
		{/if}
	</section>
{/if}

<style>
	h2 { margin: 0 0 8px; font-size: 16px; font-weight: 600; }
	h3 { margin: 0 0 6px; font-size: 14px; font-weight: 600; }
	.stack, .detail { display: flex; flex-direction: column; gap: 14px; }
	.fields { display: flex; flex-wrap: wrap; gap: 16px; align-items: flex-end; }
	.fld { display: flex; flex-direction: column; gap: 6px; font-size: 13px; font-weight: 500; }
	.fld.grow { flex: 1 1 260px; }
	.fld input, .fld textarea, .fld select { min-height: 40px; box-sizing: border-box; padding: 0 10px; border-radius: 8px; border: 1px solid var(--bd); background: var(--sf); color: var(--tx); font: inherit; font-size: 14px; }
	.fld textarea { padding: 8px 10px; resize: vertical; }
	.fld.small input { width: 84px; }
	.hint { font-size: 12px; font-weight: 400; color: var(--mu); }
	.keeps { display: flex; flex-wrap: wrap; gap: 12px; }
	.chips { display: flex; flex-wrap: wrap; gap: 6px; align-items: center; min-height: 32px; }
	.chip { display: inline-flex; align-items: center; gap: 6px; padding: 4px 6px 4px 10px; border-radius: 999px; background: var(--sb); color: var(--tx); font-size: 13px; font-weight: 400; }
	.chip button { border: 0; background: transparent; color: var(--mu); cursor: pointer; font: inherit; min-width: 24px; min-height: 24px; border-radius: 999px; }
	.chip button:hover { background: var(--bd); color: var(--tx); }
	.stk { display: flex; flex-direction: column; gap: 8px; padding: 12px 14px; border-radius: 10px; border: 1px solid var(--bd); font-weight: 400; }
	.stk.on { border-color: var(--ac); }
	.stk input { width: 18px; height: 18px; min-height: 0; margin: 1px 0 0; padding: 0; flex: none; accent-color: var(--ac); }
	.stk .head { display: flex; align-items: flex-start; gap: 12px; min-height: 32px; cursor: pointer; }
	.stk .what { flex: 1; min-width: 0; display: flex; flex-wrap: wrap; gap: 4px 10px; align-items: center; }
	.stk strong { font-size: 14px; font-weight: 500; overflow-wrap: anywhere; }
	.stk .in { padding-left: 30px; display: flex; flex-direction: column; gap: 6px; }
	.stk .part { display: flex; align-items: flex-start; gap: 10px; min-height: 28px; cursor: pointer; }
	.stk .part > span { min-width: 0; }
	.stk .part .mono { overflow-wrap: anywhere; }
	.stk .plain { margin: 0; line-height: 1.5; color: var(--mu); }
	.switch { display: inline-flex; align-items: center; align-self: flex-start; gap: 10px; min-height: 44px; padding: 0; border: 0; background: transparent; color: var(--tx); font: inherit; font-weight: 500; cursor: pointer; text-align: left; }
	.track { width: 44px; height: 26px; flex: none; box-sizing: border-box; border-radius: 13px; padding: 3px; display: flex; background: var(--pa); }
	.track span { width: 20px; height: 20px; border-radius: 50%; background: var(--code-tx); box-shadow: var(--knob-shadow); }
	.switch[aria-checked='true'] .track { justify-content: flex-end; background: var(--ac); }
	.typed { min-height: 36px; padding: 0 10px; border-radius: 8px; border: 1px solid var(--bd); background: var(--sf); color: var(--tx); font-size: 13px; flex: 1 1 240px; }
	.check { display: flex; align-items: center; gap: 8px; font-size: 13px; min-height: 32px; }
	.big-name { margin: 0; font-size: 22px; font-weight: 500; }
	dl.facts.big { font-size: 13px; gap: 8px 16px; }
	.point { display: flex; flex-wrap: wrap; gap: 6px 12px; align-items: baseline; padding: 8px 0; border-top: 1px solid var(--bd); font-size: 13px; }
	.note { margin: 0; padding: 10px 12px; border-radius: 8px; font-size: 13px; line-height: 1.45; }
	.note.warn { background: var(--ws); color: var(--wn); }
	.note.info { background: var(--as); color: var(--at); }
	.note.err { background: var(--es); color: var(--er); }
	.note.ok { background: var(--os); color: var(--ok); }
	.note.skip { display: flex; flex-direction: column; gap: 6px; }
	.note.skip > span:not(.row) { color: var(--t2); }
	.note.skip .row > * { display: inline-flex; align-items: center; min-height: 40px; box-sizing: border-box; text-decoration: none; }
	.code { margin: 0; padding: 12px 14px; border-radius: 8px; background: var(--code); color: var(--code-tx); font-size: 12px; line-height: 1.6; overflow-x: auto; white-space: pre-wrap; word-break: break-word; }
	.code.stale { opacity: 0.6; }
	.primary { display: inline-flex; align-items: center; justify-content: center; min-height: 40px; padding: 0 16px; border-radius: 8px; border: 0; background: var(--ac); color: var(--on); font: inherit; font-weight: 600; cursor: pointer; }
	.primary:disabled, .btn:disabled { opacity: 0.5; cursor: not-allowed; }
	.danger { color: var(--er); }
	.danger-btn { background: var(--es); color: var(--er); border: 1px solid var(--er); }
	.big { min-height: 44px; flex: 1; }
	.big2 { flex: 2; min-height: 44px; }
	.progs { display: grid; grid-template-columns: repeat(auto-fit, minmax(190px, 1fr)); gap: 8px; }
	.progs label { display: flex; align-items: flex-start; gap: 12px; padding: 12px 14px; border-radius: 10px; border: 1px solid var(--bd); cursor: pointer; }
	.progs label.on { border-color: var(--ac); }
	.progs input { flex: none; width: 18px; height: 18px; min-height: 0; margin: 1px 0 0; accent-color: var(--ac); }
	.progs span { display: flex; flex-direction: column; gap: 3px; min-width: 0; }
	.progs strong { font-size: 14px; font-weight: 600; }
	.progs .hint { line-height: 1.5; }
	.progs .got { margin-top: 3px; color: var(--t2); }
	.repos { display: flex; flex-direction: column; gap: 8px; }
	.repos button { display: flex; gap: 12px; align-items: flex-start; width: 100%; padding: 12px 14px; border-radius: 10px; text-align: left; font: inherit; font-weight: 400; color: var(--tx); cursor: pointer; background: var(--sf); border: 1px solid var(--bd); }
	.repos button.on { background: var(--as); border-color: var(--ac); }
	.repos .dot { flex: none; margin-top: 3px; width: 14px; height: 14px; border-radius: 50%; box-sizing: border-box; border: 2px solid var(--pa); }
	.repos button.on .dot { border: 4px solid var(--ac); }
	.repos .what { display: flex; flex-direction: column; gap: 3px; min-width: 0; }
	.scroll { overflow-x: auto; }
	.tbl { width: 100%; border-collapse: collapse; font-size: 13px; }
	.tbl th { text-align: left; font-weight: 500; color: var(--mu); padding: 6px 8px; }
	.tbl td { padding: 8px; border-top: 1px solid var(--bd); }
	.lost { margin: 0; padding-left: 18px; overflow-wrap: anywhere; }
	a.btn { display: inline-flex; align-items: center; text-decoration: none; }
	@media (max-width: 760px) { .fld.small input { width: 72px; } }
</style>
