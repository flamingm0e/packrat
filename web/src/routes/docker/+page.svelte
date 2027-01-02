<script>
	import { poll } from '#lib/poll.js';
	// Docker (design: Docker.dc.html): stacks where they live (adopted in
	// place, owner decision 2026-12-05), their containers, compose file and
	// storage. Images, volumes and networks, editing compose files and a
	// terminal in the browser come later. Every action is a plan first.
	import { goto } from '$app/navigation';
	import { page } from '$app/state';
	import { onMount, tick } from 'svelte';
	import LogLink from '#lib/LogLink.svelte';
	import { logName, logsHref } from '#lib/dockerlogs.js';
	import { api, linked } from '#lib/api.js';
	import { bytes } from '#lib/format.js';
	import DockerResources from '#lib/DockerResources.svelte';
	import ComposeEditor from '#lib/ComposeEditor.svelte';
	import EnvEditor from '#lib/EnvEditor.svelte';
	import Modal from '#lib/Modal.svelte';
	import StackUpdates from '#lib/StackUpdates.svelte';

	// a linked system that lets this one watch only doesn't show its containers' logs
	const showLogs = linked?.access !== 'watch';
	let ov = $state(null), error = $state(''), mode = $state('read-only'), sel = $state('');
	// Stacks, or the Images, Volumes and Networks tabs (DockerResources.dc.html)
	let tab = $state('stacks');
	// adopting a stack that isn't on a pool: it stays there, unless a move is picked
	let after = $state('stay');
	// deleting a stack: what else goes, and its name typed
	let delFolder = $state(false), delVolumes = $state(false), typed = $state('');
	// Redeploy: every container again, not only the changed ones
	let recreate = $state(false);
	// the last delete: { name, id, folder, state: running | done | failed },
	// shown above the stacks, since its own page is gone
	let deleted = $state(null);
	// planned: the request that plan answers, null while a new one is on its
	// way or failed: then there is nothing to apply
	let plan = $state(null), planned = $state(null), planErr = $state(''), busy = $state(false), result = $state(null);
	let shell = $state(null), shellOpen = $state(false), copied = $state(false);

	async function load(signal) {
		try {
			const [d, s] = await Promise.all([api.docker(signal), api.authState(signal)]);
			ov = d; mode = s.mode; error = '';
			const want = page.url.searchParams.get('stack');
			// never fall back to the stack that was just deleted
			const left = d.stacks.filter((x) => x.name !== deleted?.name);
			if (!d.stacks.some((x) => x.name === sel)) sel = (left.find((x) => x.name === want) ?? left[0])?.name ?? '';
			if (deleted?.state === 'running') {
				const x = deleted, j = await api.job(x.id, signal);
				if (deleted === x && j.state !== 'waiting' && j.state !== 'running') { deleted = { ...x, state: j.state === 'done' ? 'done' : 'failed' }; await load(signal); }
			}
		} catch (e) { error = e.message; }
	}
	// One timer for both rates. Check for new jobs every three seconds
	// so a deletion started during an idle interval shows progress promptly.
	onMount(() => {
		let next = 0;
		return poll(async (signal) => {
			if (Date.now() < next && deleted?.state !== 'running' && !ov?.stacks.some((s) => s.job)) return;
			await load(signal);
			if (!signal.aborted) next = Date.now() + 15000;
		}, () => 3000, () => plan || busy || document.hidden);
	});
	$effect(() => {
		const on = (e) => { mode = e.detail; };
		window.addEventListener('packrat:mode', on);
		return () => window.removeEventListener('packrat:mode', on);
	});

	const readOnly = $derived(mode === 'read-only');
	const cur = $derived(ov?.stacks.find((s) => s.name === sel));
	// newer images (docker-updates/Main.dc.html): what the last check found
	let checking = $state(false), checkErr = $state('');
	const REG = { newer: 'Newer image', current: 'Up to date', pinned: 'Pinned', built: 'Built here', unchecked: 'Can’t be checked' };
	// the stack's own card: what the registries have for its images
	function registryLine(s) {
		const by = {};
		for (const c of s.containers) by[c.image] = c.update || by[c.image] || '';
		const all = Object.values(by), n = (k) => all.filter((x) => x === k).length, k = n('newer');
		if (!all.length) return 'No containers, so nothing to check';
		if (k) return all.length === 1 ? 'A newer build of the same tag' : `${k} of ${all.length} images ${k === 1 ? 'has' : 'have'} a newer build of the same tag`;
		const rest = [[n('unchecked'), 'can’t be checked'], [n('pinned'), 'pinned to an exact image'], [n('built'), 'built here'], [n(''), 'not checked yet']].filter((x) => x[0]);
		if (!rest.length) return 'Up to date';
		if (rest.length === 1 && rest[0][0] === all.length) return rest[0][1][0].toUpperCase() + rest[0][1].slice(1);
		return [n('current') ? `${n('current')} up to date` : '', ...rest.map((x) => `${x[0]} ${x[1]}`)].filter(Boolean).join(' · ');
	}
	// Update all, and the updates under way (StackUpdates)
	let allOpen = $state(false), updates = $state();
	async function leave() { try { await api.dismissJob(cur.updated.job); await load(); } catch (e) { planErr = e.message; } }
	const failed = (s) => s.updated?.state === 'failed' && !s.updated.seen && !s.job;
	// Packrat went back by itself, and nobody has dismissed that yet
	const wentBack = (s) => s.updated?.state === 'back' && s.updated.auto && !s.updated.seen && !s.job;
	let autoErr = $state(null);
	let autoBusy = $state(false);
	async function setAuto() {
		const s = cur;
		autoErr = null; autoBusy = true;
		try { await api.autoStackUpdates(s.name, !s.auto_update); await load(); } catch (e) { autoErr = { name: s.name, text: e.message }; }
		autoBusy = false;
	}
	const upWhat = (u) => u.trouble === "it didn't finish" ? `${u.undo ? 'Going back' : u.auto ? 'The automatic update' : 'The last update'} didn’t finish` : u.undo ? `It’s back on the previous images, but ${u.trouble}` : `The ${u.auto ? 'automatic update' : 'update'} is installed, but ${u.trouble}`;
	const when = (t) => { const d = checkedAt(t); return d[0].toUpperCase() + d.slice(1); };
	const newer = $derived(ov?.updates?.stacks ?? 0);
	function checkedAt(t) {
		const d = new Date(t), time = d.toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' });
		return d.toDateString() === new Date().toDateString() ? `today at ${time}` : `${d.toLocaleDateString([], { month: 'short', day: 'numeric' })} at ${time}`;
	}
	async function checkNow() {
		checking = true; checkErr = '';
		try { const r = await api.checkStackUpdates(); if (!plan && !busy) ov = r; else ov.updates = r.updates; } catch (e) { checkErr = e.message; }
		checking = false;
	}
	async function setDaily(e) {
		const box = e.currentTarget, on = box.checked;
		checkErr = '';
		try { await api.dailyStackUpdates(on); ov.updates.daily = on; } catch (err) { checkErr = err.message; box.checked = !on; }
	}
	const summary = (s) => s.state === 'none' ? 'no containers' : `${s.running} of ${s.containers.length} running`;
	const dotClass = (s) => failed(s) ? 'bad' : s.state === 'running' ? 'ok' : s.state === 'none' || s.state === 'stopped' ? 'idle' : 'warn';
	function pick(name) { sel = name; cancel(); result = null; if (deleted?.state !== 'running') deleted = null; }

	// each review asked for has a number: an answer that comes after a newer
	// one, or after Cancel, is dropped
	let seq = 0;
	function cancel() { seq++; plan = planned = null; planErr = typed = ''; }
	async function ask(action, scroll = false) {
		cancel(); result = null; after = 'stay'; recreate = false;
		const n = seq, q = { action, name: cur.name };
		try {
			const p = await api.planStack(q);
			if (n !== seq) return;
			plan = p; planned = q;
			if (action.startsWith('delete') || action === 'unmanage' || scroll) { await tick(); document.getElementById('st-plan')?.scrollIntoView({ block: 'center' }); }
		} catch (e) { if (n === seq) planErr = e.message; }
	}
	function askDelete() { delFolder = delVolumes = false; return ask('delete'); }
	// a box ticked: the same plan, with what it adds
	const redelete = () => replan({ action: 'delete', name: plan.name, folder: delFolder, volumes: delVolumes });
	const reup = () => replan({ action: 'up', name: plan.name, recreate });
	async function replan(q) {
		const n = ++seq;
		planned = null; planErr = '';
		try { const p = await api.planStack(q); if (n === seq) { plan = p; planned = q; } }
		catch (e) { if (n === seq) planErr = e.message; }
	}
	// what deletes files asks for the stack's name; an old folder that is gone
	// already has no commands, and is only forgotten
	const needsName = $derived(plan?.action === 'delete' || (plan?.action === 'delete-old' && plan.commands.length > 0));
	const ready = $derived(!readOnly && !busy && !!plan && !!planned && (!needsName || typed.trim() === plan.name));
	async function apply() {
		if (!ready) return;
		const q = planned;
		busy = true; result = null;
		try {
			const r = await api.applyStack({ ...q, revision: plan.revision, ...(needsName ? { confirm: typed.trim() } : {}) });
			result = r;
			if (r.ok) {
				const move = q.action === 'adopt' && after === 'move';
				cancel();
				if (move) { await goto(`/docker/move?stack=${encodeURIComponent(q.name)}`); return; }
				if (q.action === 'delete') {
					// back to the main Docker page: this stack's own is on its way out
					deleted = { name: q.name, id: r.job.id, folder: q.folder, state: 'running' };
					sel = ''; result = null;
					if (page.url.search) await goto('/docker', { replaceState: true });
				}
				if (r.job && (q.action === 'redeploy' || q.action === 'rollback')) { updates?.follow(r.job.id, q.name); result = null; await load(); await tick(); document.getElementById('up-h')?.scrollIntoView({ block: 'center' }); return; }
				await load();
				if (q.action === 'delete') { await tick(); window.scrollTo(0, 0); }
			}
		} catch (e) { result = { ok: false, log: [], error: e.message }; }
		finally { busy = false; }
	}
	const TITLES = { adopt: 'Adopt', unmanage: 'Stop managing', start: 'Start', up: 'Redeploy', stop: 'Stop', restart: 'Restart', redeploy: 'Update stack', rollback: 'Go back to the previous images of', 'delete-old': 'Delete the old folder of', delete: 'Delete' };
	const BUTTONS = { ...TITLES, 'delete-old': 'Delete the old folder', rollback: 'Go back to these images' };

	// a running container's shell opens in the page (DockerTerminal.dc.html);
	// in read-only mode, or for a stopped one, the command to run over SSH
	let term = $state(null);
	function openShell(c) {
		if (!readOnly && c.state === 'running') { term = c; return; }
		shell = c; copied = false; shellOpen = true;
	}
	async function copy(text) {
		try { await navigator.clipboard.writeText(text); copied = true; } catch { copied = false; }
	}
	function ago(t) {
		if (!t) return '';
		const d = (Date.now() - new Date(t)) / 1000;
		if (d < 3600) return `${Math.max(1, Math.round(d / 60))} minutes ago`;
		if (d < 86400) return `${Math.round(d / 3600)} hours ago`;
		return `${Math.round(d / 86400)} days ago`;
	}
	const mode2 = (m) => m.read_only ? 'read only' : 'read / write';
	// #124: an engine that's installed but not running can be started here
	let starting = $state(false), startErr = $state('');
	async function startEngine() {
		starting = true; startErr = '';
		try { await api.startDocker(); await load(); } catch (e) { startErr = e.message; }
		starting = false;
	}
	// Open: a running container's ports published to the LAN, at the name
	// this page was reached by (the NAS's), in a new tab
	const webOf = (s) => s.containers.flatMap((c) => (c.web ?? []).map((w) => ({ ...w, service: c.service })));
	// location.hostname keeps an IPv6 address's brackets: one pair, never two (#279)
	const hostOf = () => { const h = location.hostname.replace(/^\[|\]$/g, ''); return h.includes(':') ? `[${h}]` : h; };
	const urlOf = (w) => `${w.scheme}://${hostOf()}:${w.port}/`;
</script>

<div class="page">
	<header class="row" style="align-items: flex-end">
		<div style="flex: 1; min-width: 0">
			<h1>Docker</h1>
			{#if ov?.running}<p class="small muted" style="margin: 6px 0 0">Engine {ov.engine} · Compose {ov.compose} · data root <span class="mono">{ov.data_root}</span> · {ov.stacks.length} {ov.stacks.length === 1 ? 'stack' : 'stacks'} · {ov.containers} {ov.containers === 1 ? 'container' : 'containers'}</p>{/if}
		</div>
		{#if showLogs && ov?.running && ov.stacks.length}<a class="small" href="/docker/logs">Container logs</a>{/if}
		{#if ov?.installed}<LogLink service="docker">Docker’s log</LogLink>{/if}
		{#if ov?.running && ov.stacks.length}<a class="btn primary-link" href="/docker/new">New stack</a>{/if}
	</header>

	{#if error}<div class="banner err" role="alert">{error}</div>{/if}
	{#if ov?.running}
		<div class="seg tabs" role="tablist" aria-label="Docker">
			{#each [['stacks', 'Stacks'], ['images', 'Images'], ['volumes', 'Volumes'], ['networks', 'Networks']] as [k, l] (k)}
				<button role="tab" aria-selected={tab === k} onclick={() => (tab = k)}>{l}</button>
			{/each}
		</div>
	{/if}
	{#if deleted && tab === 'stacks'}
		<p class="note {deleted.state === 'failed' ? 'err' : 'info'}" id="st-deleted" role="status">{#if deleted.state === 'running'}Deleting <strong>{deleted.name}</strong>…{:else if deleted.state === 'done'}<strong>{deleted.name}</strong> is deleted.{#if !deleted.folder && ov?.stacks.some((s) => s.name === deleted.name)}{' '}You kept its folder, so it's still listed as found.{/if}{:else}<strong>{deleted.name}</strong> wasn't fully deleted.{/if} <a href="/jobs?job={deleted.id}">job {deleted.id}</a></p>
	{/if}
	{#if ov?.running && tab !== 'stacks'}
		<DockerResources {tab} {readOnly} />
	{:else if ov && !ov.installed}
		<section class="card"><h2>Docker isn't installed</h2><p class="muted">Install Docker Engine with the Compose plugin; Packrat then shows its stacks here.</p></section>
	{:else if ov && !ov.running}
		<div class="banner err stack-err" role="alert">
			<span>Docker: {ov.error}</span>
			<button class="btn" disabled={readOnly || starting} onclick={startEngine}>{starting ? 'Starting…' : 'Start Docker'}</button>
		</div>
		{#if startErr}<pre class="mono start-err" role="alert">{startErr}</pre>{/if}
	{:else if ov && !ov.stacks.length}
		<section class="card"><h2>No stacks yet</h2><p class="muted">Packrat lists every Docker Compose project on this NAS here, whatever started it. None were found. Make one here from a compose file, or install a Docker manager with its own web UI. A stack you start yourself (<span class="mono">docker compose up -d</span>) shows up here too, ready to adopt.</p>
			<div class="row" style="gap: 8px"><a class="btn primary-link" href="/docker/new">New stack</a><a class="btn" href="/docker/new?template=dockge">Install a Docker manager</a></div></section>
	{:else if ov}
		{#if ov.stacks.some((s) => !s.managed)}
			<p class="note info">Packrat manages <strong>{ov.stacks.filter((s) => s.managed).length} of {ov.stacks.length}</strong> stacks. It shows the others but changes nothing until you adopt them. Adopting records a stack where it is; its files stay as they are, so whatever else manages it keeps working.</p>
		{/if}
		{#if ov.updates && ov.stacks.some((s) => s.managed)}
			<section class="card updates" aria-label="Newer images">
				<div class="what" role="status">
					<strong>{checking ? 'Asking the registries…' : newer ? `${newer} ${newer === 1 ? 'stack has' : 'stacks have'} newer images` : ov.updates.checked ? 'No newer images' : 'Not checked for newer images yet'}</strong>
					<span class="small muted">{ov.updates.checked ? `Checked ${checkedAt(ov.updates.checked)}` : ov.updates.daily ? 'The first full check comes a few minutes after Packrat starts' : 'Nothing is downloaded to find out'}{ov.updates.unchecked ? ` · ${ov.updates.unchecked} ${ov.updates.unchecked === 1 ? 'stack' : 'stacks'} can’t be checked` : ''}{ov.updates.checked && !ov.updates.daily ? ' · the daily check is off' : ''}</span>
				</div>
				<label class="daily"><input type="checkbox" checked={ov.updates.daily} onchange={setDaily} /> Check daily</label>
				<button class="btn" disabled={checking} onclick={checkNow}>{checking ? 'Checking…' : 'Check for updates'}</button>
				{#if newer}<button class="btn open" disabled={readOnly || allOpen} onclick={() => (allOpen = true)}>Update all…</button>{/if}
				{#if checkErr}<p class="note err" role="alert" style="flex: 1 1 100%">{checkErr}</p>{/if}
			</section>
		{/if}
		<StackUpdates bind:this={updates} bind:open={allOpen} stacks={ov.stacks} {readOnly} onchange={() => load()} />
		<div class="stacks" role="group" aria-label="Stacks">
			{#each ov.stacks as s (s.name)}
				<button class="stack" aria-pressed={s.name === sel} onclick={() => pick(s.name)}>
					<span class="row" style="gap: 8px; width: 100%"><span class="mono name">{s.name}</span><span class="dot {dotClass(s)}" aria-hidden="true"></span></span>
					<span class="small muted">{summary(s)}{s.managed ? '' : ' · found'}{s.update === 'pinned' ? ' · pinned' : s.update === 'built' ? ' · built here' : ''}</span>
					{#if failed(s)}<span class="tag bad">Didn’t come up</span>{:else if wentBack(s)}<span class="tag back">Went back</span>{:else if s.update === 'newer'}<span class="tag new">Update</span>{:else if s.update === 'unchecked'}<span class="tag">Can’t be checked</span>{/if}
				</button>
			{/each}
		</div>

		{#if cur}
			<section class="card detail" aria-labelledby="st-h">
				<div class="row" style="align-items: flex-start">
					<div style="flex: 1 1 260px; min-width: 0">
						<h2 id="st-h" class="mono big-name">{cur.name}</h2>
						<div class="mono small muted path">{cur.files.join(', ')}</div>
					</div>
					<div class="row" style="gap: 8px">
						{#each webOf(cur) as w (w.port)}<a class="btn open" href={urlOf(w)} target="_blank" rel="noopener noreferrer" title="Open {w.service}'s web UI on port {w.port} in a new tab">Open{webOf(cur).length > 1 ? ` :${w.port}` : ''}<span aria-hidden="true" class="arrow">↗</span></a>{/each}
						{#if showLogs && cur.containers.length}<a class="btn" href={logsHref({ of: [cur.name] })}>Logs</a>{/if}
						{#if cur.job}
							<!-- a move holds it -->
						{:else if cur.managed}
							{#if cur.state !== 'running'}<button class="btn" disabled={readOnly} onclick={() => ask('start')}>Start</button>{/if}
							{#if cur.state !== 'none'}<button class="btn" disabled={readOnly} onclick={() => ask('restart')}>Restart</button>{/if}
							{#if cur.running > 0}<button class="btn" disabled={readOnly} onclick={() => ask('up')}>Redeploy…</button>{/if}
							<button class="btn" class:open={cur.update === 'newer'} disabled={readOnly} onclick={() => ask('redeploy')}>Update stack</button>
							{#if cur.running > 0}<button class="btn" disabled={readOnly} onclick={() => ask('stop')}>Stop</button>{/if}
						{:else}
							<button class="primary" disabled={readOnly} onclick={() => ask('adopt')}>Adopt</button>
						{/if}
					</div>
				</div>
				{#if readOnly}<p class="small muted" style="margin: 0">Read-only mode: actions show their plan once Packrat manages this NAS.</p>{/if}

				{#if cur.job}<p class="note info" role="status">{cur.job.title}{cur.job.progress ? `: ${cur.job.progress}` : ''}… <a href="/jobs?job={cur.job.id}">job {cur.job.id}</a></p>{/if}
				{#if failed(cur) && !plan}
					<div class="note err stack-col" role="alert">
						<strong>{upWhat(cur.updated)}</strong>
						<span>{cur.updated.rest} {cur.updated.left ? `Because ${cur.updated.left}, Packrat left it as it is.` : 'Packrat left it as it is.'}</span>
						{#if cur.updated.log?.length}<pre class="mono code">{cur.updated.log.join('\n')}</pre>{/if}
						<div class="row" style="gap: 8px">
							{#if cur.updated.back?.length}<button class="btn" disabled={readOnly} onclick={() => ask('rollback')}>Go back to the previous images…</button>{/if}
							<a class="btn" href="/jobs?job={cur.updated.job}">Open the job’s log</a>
							<button class="btn" onclick={leave}>Leave it</button>
						</div>
					</div>
				{/if}
				{#if wentBack(cur) && !plan}
					<div class="note warn stack-col" role="status">
						<strong>The automatic update didn’t come up, so Packrat went back</strong>
						<span>With the new image, {cur.updated.trouble}. {cur.updated.rest} {when(cur.updated.at)} it went back to the previous one. Packrat won’t try this image by itself again; it waits for a newer one.</span>
						<div class="row" style="gap: 8px">
							<button class="btn" disabled={readOnly} onclick={() => ask('redeploy')}>Try the update again…</button>
							<a class="btn" href="/jobs?job={cur.updated.job}">Open the job’s log</a>
							<button class="btn" onclick={leave}>Dismiss</button>
						</div>
					</div>
				{/if}
				{#if planErr}<p class="note err">{planErr}</p>{/if}
				{#if plan}
					<div class="stack-col" id="st-plan">
						<h3>{TITLES[plan.action]} {plan.name}</h3>
						{#each plan.warnings ?? [] as w, i (i)}<p class="note warn">{w}</p>{/each}
						{#each plan.notes ?? [] as w, i (i)}<p class="note info">{w}</p>{/each}
						{#if plan.update}
							{@const u = plan.update}
							<dl class="facts">
								<dt>Changes</dt><dd>{u.changes.length ? `${u.changes.join(', ')} ${u.changes.length === 1 ? 'gets' : 'get'} a newer image` : 'No newer image is known. Packrat looks again when it downloads'}</dd>
								{#if u.changes.length && u.stays.length}<dt>Stays</dt><dd>{u.stays.join(', ')}</dd>{/if}
								<dt>Snapshot</dt><dd>{u.snapshot ? `${u.snapshot}, just before the new containers start.${u.not_in?.length ? ` Not in it: ${u.not_in.join(', ')}` : ''}` : `None: ${u.no_snapshot}`}</dd>
							</dl>
						{/if}
						{#if plan.rollback}<dl class="facts"><dt>Images</dt><dd>{plan.rollback.images.join(', ')}, as before the update</dd>{#if plan.rollback.snapshot}<dt>Snapshot</dt><dd class="mono">{plan.rollback.snapshot}</dd>{/if}</dl>{/if}
						{#if plan.move && plan.move.files}<p style="margin: 0"><span class="mono">{plan.move.from}</span>: {plan.move.partial ? 'more than ' : ''}{bytes(plan.move.bytes)} in {plan.move.files} {plan.move.files === 1 ? 'file' : 'files'}</p>{/if}
						{#if plan.delete}
							{@const d = plan.delete}
							<p style="margin: 0">{d.containers.length ? `Removes ${d.containers.length === 1 ? 'its container' : `its ${d.containers.length} containers`} and its network, and Packrat forgets the stack.` : 'It has no containers. Packrat forgets the stack.'} Choose what else goes:</p>
							<div class="stack-col" style="gap: 8px">
								<label class="pick" class:off={!!d.no_folder}><input type="checkbox" bind:checked={delFolder} disabled={!!d.no_folder || busy} onchange={redelete} /><span><strong>{d.dataset ? 'Delete its folder and dataset' : 'Delete its folder'}</strong>{#if !d.no_folder}{' '}· {d.partial ? 'more than ' : ''}{bytes(d.bytes)} in {d.files} {d.files === 1 ? 'file' : 'files'}{/if}<span class="small muted sub">{#if d.no_folder}Can't be deleted: {d.no_folder}{:else}<span class="mono">{d.dir}</span>, with the compose file and everything the apps keep in it{#if d.dataset}. Destroys the dataset <span class="mono">{d.dataset}</span>{#if d.snapshots}{' '}and its <strong>{d.snapshots} {d.snapshots === 1 ? 'snapshot' : 'snapshots'}</strong>{d.oldest_snapshot ? `, the oldest from ${new Date(d.oldest_snapshot).toLocaleDateString()}` : ''}{:else}, which has no snapshots{/if}{/if}{/if}</span></span></label>
								{#if d.volumes.length || d.no_volumes}
									<label class="pick" class:off={!!d.no_volumes}><input type="checkbox" bind:checked={delVolumes} disabled={!!d.no_volumes || busy} onchange={redelete} /><span><strong>Delete its Docker volumes</strong><span class="small muted sub">{#if d.no_volumes}Can't be deleted: {d.no_volumes}{:else}{#each d.volumes as v, i (v.name)}{i ? ', ' : ''}<span class="mono">{v.name}</span> ({v.bytes < 0 ? 'size not known' : bytes(v.bytes)}){/each}{/if}</span></span></label>
								{/if}
							</div>
						{/if}
						{#if plan.action === 'up'}
							<label class="pick"><input type="checkbox" bind:checked={recreate} disabled={busy} onchange={reup} /><span><strong>Recreate every container</strong><span class="small muted sub">For a change Docker doesn’t notice, such as in a config file a container reads from a folder. Everything in the stack stops for a moment.</span></span></label>
						{/if}
						{#if plan.action === 'adopt' && cur.off_pool}
							<div class="stack-col" role="radiogroup" aria-label="Where its files live" style="gap: 8px">
								<label class="pick"><input type="radio" name="after" value="stay" bind:group={after} /><span><strong>Keep its files where they are</strong><span class="small muted sub">Nothing changes. If you stop using Packrat, the stack goes on as it was.</span></span></label>
								<label class="pick"><input type="radio" name="after" value="move" bind:group={after} /><span><strong>Move it to a pool next</strong><span class="small muted sub">Adopts it, then lets you pick the pool and review the move. The files here stay until you delete them.</span></span></label>
							</div>
						{/if}
						{#if plan.commands.length}<pre class="mono code">{plan.commands.join('\n')}</pre>{/if}
						<div class="mono small muted">Same thing from a terminal: <span style="color: var(--tx)">{plan.pkr}</span></div>
						{#if needsName}<label class="typed"><span>Type <span class="mono">{plan.name}</span> to delete {plan.action === 'delete' ? 'it' : 'its old folder'}</span><input class="mono" bind:value={typed} autocomplete="off" autocapitalize="off" spellcheck="false" /></label>{/if}
						<div class="row" style="gap: 8px">
							<button class="btn big" onclick={cancel}>Cancel</button>
							<button class="{plan.action.startsWith('delete') ? 'danger' : 'primary'} big2" disabled={!ready} onclick={apply}>{busy ? 'Working…' : BUTTONS[plan.action]}</button>
						</div>
					</div>
				{/if}
				{#if result}
					<div class="note {result.ok ? 'info' : 'err'}" role="status">
						<strong>{result.ok ? 'Done.' : `Failed: ${result.error}`}</strong>
						{#each result.log ?? [] as l, i (i)}<div class="mono small">{l}</div>{/each}
					</div>
				{/if}
				{#each cur.warnings as w, i (i)}<p class="note warn">{w}</p>{/each}
				{#if cur.config_error}<p class="note err">The compose file can't be read: {cur.config_error}</p>{/if}

				{#if cur.containers.length}
					<div class="tablewrap only-desk">
						<table>
							<thead><tr><th>Container</th>{#if cur.managed && ov.updates}<th>Registry</th>{/if}<th>State</th><th class="num">CPU</th><th class="num">Memory</th><th>Ports</th><th>Image</th><th><span class="sr">Actions</span></th></tr></thead>
							<tbody>
								{#each cur.containers as c (c.id)}
									<tr>
										<td class="mono">{c.name}</td>
										{#if cur.managed && ov.updates}<td class="small" title={c.update_note}>{#if c.update === 'newer'}<span class="tag new">{REG.newer}</span>{:else}<span class="muted">{REG[c.update] ?? 'Not checked yet'}</span>{/if}</td>{/if}
										<td><span class="pill {c.state === 'running' ? 'ok' : 'idle'}" title={c.status}>{c.state}</span></td>
										<td class="num">{c.cpu || '—'}</td>
										<td class="num">{c.memory || '—'}</td>
										<td class="mono small">{#each (c.ports || '—').split(', ') as p, i (i)}{#if i}, {/if}{#if (c.web ?? []).find((w) => p.startsWith(w.port + '→'))}<a href={urlOf(c.web.find((w) => p.startsWith(w.port + '→')))} target="_blank" rel="noopener noreferrer" title="Open in a new tab">{p}</a>{:else}{p}{/if}{/each}</td>
										<td class="mono small">{c.image}</td>
										<td class="acts">{#if showLogs}<a class="link" href={logsHref({ of: [`${cur.name}/${logName(c)}`] })}>Logs</a>{/if}<button class="link" onclick={() => openShell(c)}>Shell</button></td>
									</tr>
								{/each}
							</tbody>
						</table>
					</div>
					<div class="rows only-phone">
						{#each cur.containers as c (c.id)}
							<div class="rowcard">
								<div class="main"><span class="mono">{c.name}</span><span class="sub">{c.image} · {c.cpu || '—'} · {c.memory || '—'}</span>{#if c.update === 'newer'}<span class="tag new">{REG.newer}</span>{/if}</div>
								<span class="pill {c.state === 'running' ? 'ok' : 'idle'}">{c.state}</span>
								{#if showLogs}<a class="btn" href={logsHref({ of: [`${cur.name}/${logName(c)}`] })}>Logs</a>{/if}
							</div>
						{/each}
					</div>
					{#each [...new Set(cur.containers.filter((c) => c.update_note).map((c) => `${c.image}: ${c.update_note}`))] as n (n)}<p class="small muted" style="margin: 0">Can’t be checked · {n}</p>{/each}
				{:else}
					<p class="muted small" style="margin: 0">No containers: this stack hasn't been started{cur.managed ? '' : ', or was taken down'}.</p>
				{/if}
				{#if cur.devices.length}
					<p class="small" style="margin: 0">Devices: {#each cur.devices as d, i (i)}<span class="tag mono">{d.host} → {d.service}{d.gpu ? ' · GPU' : ''}</span> {/each}</p>
				{/if}
			</section>

			{#if term && cur.containers.some((x) => x.name === term.name)}
				<!-- the terminal is large: loaded when a shell is opened (#497) -->
				{#await import('#lib/TerminalCard.svelte')}
					<section class="card"><p class="muted small" style="margin: 0" role="status">Opening the shell…</p></section>
				{:then { default: TerminalCard }}
					<TerminalCard container={term} onclose={() => (term = null)} />
				{:catch}
					<section class="card"><p style="margin: 0" role="alert">The terminal couldn't be loaded. Reload the page, then open the shell again.</p></section>
				{/await}
			{/if}
			<div class="two">
				<ComposeEditor stack={cur} {readOnly} {ago} onsaved={() => load()} onredeploy={() => ask('up', true)} />
				{#if cur.managed}<EnvEditor stack={cur} {readOnly} onsaved={() => load()} onredeploy={() => ask('up', true)} />{/if}
				{#if cur.managed && ov.updates}
					<section class="card" aria-labelledby="upd-h">
						<h2 id="upd-h">Updates</h2>
						<dl class="facts"><dt>Registry</dt><dd>{registryLine(cur)}</dd>
							{#if cur.updated}<dt>{cur.updated.state === 'back' ? 'Went back' : 'Last update'}</dt><dd>{when(cur.updated.at)}{cur.updated.state === 'failed' ? ': didn’t come up' : ''}</dd>{/if}
							{#if cur.updated?.back?.length}<dt>Previous images</dt><dd>Kept until the next update that comes up</dd>{/if}
							{#if cur.updated?.snapshots}<dt>Snapshots</dt><dd>{cur.updated.snapshots === 1 ? 'One, from before the update' : `The latest ${cur.updated.snapshots}, from before updates`}</dd>{/if}</dl>
						{#if cur.updated?.back?.length && !cur.job}<button class="btn" style="margin-top: 14px" disabled={readOnly} onclick={async () => { await ask('rollback'); document.getElementById('st-plan')?.scrollIntoView({ block: 'center' }); }}>Go back to the previous images…</button>{/if}
						<div class="auto">
							<button class="switch" role="switch" aria-checked={!!cur.auto_update} disabled={readOnly || autoBusy} onclick={setAuto}><span class="track" aria-hidden="true"><span></span></span>Update automatically</button>
							<p class="small muted">In the maintenance window{ov.updates.window ? ` (${ov.updates.window})` : ''}, only when there’s a newer image and the stack is running.</p>
							{#if autoErr?.name === cur.name}<p class="note err" role="alert">{autoErr.text}</p>{/if}
							{#if cur.auto_update}
								{#if cur.database}<p class="note warn">{cur.name} has a database. If an automatic update doesn’t come up, Packrat warns you and leaves it as it is, because going back could harm the data.</p>
								{:else if cur.no_back}<p class="note warn">If an update doesn’t come up, Packrat warns you and can’t go back: {cur.no_back}.</p>
								{:else}<p class="note info">If an update doesn’t come up, Packrat goes back to the previous image once, and warns you.</p>{/if}
							{/if}
						</div>
					</section>
				{/if}
				<section class="card" aria-labelledby="sto-h">
					<h2 id="sto-h">Storage used by this stack</h2>
					{#if cur.mounts.length}
						{#each cur.mounts as m, i (i)}
							<div class="mount">
								<div class="row" style="gap: 8px"><span class="mono small host">{m.host}</span><span class="tag">{mode2(m)}</span></div>
								<div class="small {m.snapraid && !m.read_only ? 'warn-t' : 'muted'}">{m.where}{m.snapraid && !m.read_only ? ': written between syncs' : ''} · {m.service}</div>
							</div>
						{/each}
					{:else}
						<p class="muted small">No folders or volumes.</p>
					{/if}
					<p class="small muted" style="margin: 12px 0 0">Packrat warns if a container writes to a SnapRAID pool, since parity only catches up at the next sync.</p>
				</section>
			</div>
			{#if cur.managed && cur.moved_from && !cur.job}
				<section class="card row" aria-label="Old folder" style="gap: 12px">
					<span style="flex: 1 1 320px">Moved from <span class="mono">{cur.moved_from}</span><span class="small muted sub">Those files are as they were before the move. Keep them as long as you like.</span></span>
					<button class="btn" disabled={readOnly} onclick={() => ask('delete-old')}>Delete the old folder…</button>
				</section>
			{/if}
			{#if cur.managed && !cur.job}
				<div class="row" style="gap: 8px; justify-content: flex-end">
					{#if cur.stacks_dir}<a class="btn" href="/docker/move?stack={encodeURIComponent(cur.name)}&folder=1">Move its stacks folder…</a>{/if}
					<a class="btn" href="/docker/move?stack={encodeURIComponent(cur.name)}">{cur.off_pool ? 'Move to a pool…' : 'Move to another folder…'}</a>
					<button class="btn" disabled={readOnly} onclick={() => ask('unmanage')}>Stop managing {cur.name}…</button>
					<button class="btn del" disabled={readOnly} onclick={askDelete}>Delete {cur.name}…</button>
				</div>
			{/if}
		{/if}
	{/if}
</div>

<Modal bind:open={shellOpen} labelledby="sh-h">
	{#if shell}
		<div class="dialog">
			<h2 id="sh-h">Shell in {shell.name}</h2>
			<p>Run this on the NAS (over SSH). {readOnly ? 'In read-only mode the terminal in the browser stays closed.' : shell.state !== 'running' ? 'The container isn’t running, so there’s no shell to open here.' : ''}</p>
			<pre class="mono code">sudo {shell.shell}</pre>
			<p class="small muted">Use <span class="mono">bash</span> instead of <span class="mono">sh</span> if the image has it.</p>
			<div class="row" style="gap: 8px"><button class="btn spacer" onclick={() => copy('sudo ' + shell.shell)}>{copied ? 'Copied' : 'Copy'}</button><button class="primary" onclick={() => (shellOpen = false)}>Close</button></div>
		</div>
	{/if}
</Modal>

<style>
	h1 { margin: 0; font-size: 28px; font-weight: 700; letter-spacing: -0.02em; }
	h2 { margin: 0 0 8px; font-size: 16px; font-weight: 600; }
	h3 { margin: 0; font-size: 15px; font-weight: 600; }
	.stacks { display: grid; gap: 12px; grid-template-columns: repeat(auto-fill, minmax(180px, 1fr)); }
	.stack { display: flex; flex-direction: column; align-items: flex-start; gap: 4px; min-height: 60px; padding: 12px 14px; border-radius: 10px; font: inherit; color: var(--tx); text-align: left; cursor: pointer; background: var(--sf); border: 1px solid var(--bd); margin: 1px; }
	.stack[aria-pressed='true'] { border: 2px solid var(--ac); margin: 0; }
	.name { font-weight: 600; }
	.updates { display: flex; flex-wrap: wrap; align-items: center; gap: 8px 16px; padding: 12px 16px; }
	.updates .what { flex: 1 1 220px; min-width: 0; display: flex; flex-direction: column; gap: 2px; }
	.facts { margin: 0; display: grid; grid-template-columns: minmax(92px, auto) minmax(0, 1fr); gap: 10px 20px; font-size: 13px; line-height: 1.5; }
	.facts dt { color: var(--mu); }
	.facts dd { margin: 0; overflow-wrap: anywhere; }
	.daily { display: inline-flex; align-items: center; gap: 8px; min-height: 40px; cursor: pointer; }
	.daily input { width: 18px; height: 18px; margin: 0; accent-color: var(--ac); }
	.tag.back { align-self: flex-start; background: var(--ws); color: var(--wn); font-weight: 600; }
	.auto { margin-top: 14px; padding-top: 10px; border-top: 1px solid var(--bd); display: flex; flex-direction: column; gap: 8px; }
	.auto p { margin: 0; }
	.switch { display: inline-flex; align-items: center; align-self: flex-start; gap: 10px; min-height: 44px; padding: 0; border: 0; background: transparent; color: var(--tx); font: inherit; font-weight: 500; cursor: pointer; }
	.switch:disabled { opacity: 0.5; cursor: not-allowed; }
	.track { width: 44px; height: 26px; flex: none; box-sizing: border-box; border-radius: 13px; padding: 3px; display: flex; background: var(--pa); }
	.track span { width: 20px; height: 20px; border-radius: 50%; background: var(--code-tx); box-shadow: var(--knob-shadow); }
	.switch[aria-checked='true'] .track { justify-content: flex-end; background: var(--ac); }
	.tag.bad { align-self: flex-start; background: var(--es); color: var(--er); font-weight: 600; }
	.tag.new { align-self: flex-start; background: var(--as); color: var(--at); font-weight: 600; }
	.dot { margin-left: auto; width: 8px; height: 8px; border-radius: 50%; background: var(--pa); }
	.dot.ok { background: var(--ok); }
	.dot.warn { background: var(--wn); }
	.dot.bad { background: var(--er); }
	.detail { display: flex; flex-direction: column; gap: 14px; }
	.big-name { margin: 0; font-size: 22px; font-weight: 500; }
	.path { margin-top: 4px; overflow-wrap: anywhere; }
	.stack-col { display: flex; flex-direction: column; gap: 10px; }
	.acts { white-space: nowrap; text-align: right; }
	.link { border: 0; background: transparent; color: var(--ac); font: inherit; font-size: 13px; cursor: pointer; padding: 6px 8px; min-height: 32px; }
	.sr { position: absolute; width: 1px; height: 1px; overflow: hidden; clip: rect(0 0 0 0); }
	.two { display: grid; gap: 20px; grid-template-columns: repeat(auto-fit, minmax(320px, 1fr)); align-items: start; }
	.mount { padding: 10px 0; border-top: 1px solid var(--bd); display: flex; flex-direction: column; gap: 4px; }
	.mount .host { overflow-wrap: anywhere; }
	.warn-t { color: var(--wn); }
	.note { margin: 0; padding: 10px 12px; border-radius: 8px; font-size: 13px; line-height: 1.45; }
	.note.warn { background: var(--ws); color: var(--wn); }
	.note.info { background: var(--as); color: var(--at); }
	.note.err { background: var(--es); color: var(--er); }
	.code { margin: 0; padding: 12px 14px; border-radius: 8px; background: var(--code); color: var(--code-tx); font-size: 12px; line-height: 1.6; overflow-x: auto; white-space: pre-wrap; word-break: break-word; }
	.compose { max-height: 420px; overflow-y: auto; white-space: pre; word-break: normal; }
	.primary { display: inline-flex; align-items: center; justify-content: center; min-height: 40px; padding: 0 16px; border-radius: 8px; border: 0; background: var(--ac); color: var(--on); font: inherit; font-weight: 600; cursor: pointer; }
	.danger { display: inline-flex; align-items: center; justify-content: center; border-radius: 8px; border: 1px solid var(--er); background: var(--es); color: var(--er); font: inherit; font-weight: 600; cursor: pointer; }
	.danger:disabled, .primary:disabled, .btn:disabled { opacity: 0.5; cursor: not-allowed; }
	.big { min-height: 44px; flex: 1; }
	.big2 { flex: 2; min-height: 44px; }
	.dialog { width: min(520px, calc(100vw - 32px)); box-sizing: border-box; max-height: calc(100vh - 32px); overflow-y: auto; background: var(--popover); color: var(--tx); border: 1px solid var(--bd); border-radius: 14px; padding: 24px; display: flex; flex-direction: column; gap: 14px; box-shadow: var(--dialog-shadow); }
	.dialog h2 { font-size: 20px; font-weight: 700; margin: 0; }
	.dialog p { margin: 0; line-height: 1.5; }
	@media (max-width: 760px) {
		.dialog { width: 100vw; max-height: none; min-height: 100vh; border-radius: 0; }
		.stacks { grid-template-columns: repeat(2, minmax(0, 1fr)); }
	}
	.pick { display: flex; align-items: flex-start; gap: 10px; padding: 10px 12px; border: 1px solid var(--bd); border-radius: 10px; cursor: pointer; }
	.pick:has(input:checked) { border-color: var(--ac); }
	.pick input { width: 18px; height: 18px; margin: 1px 0 0; accent-color: var(--ac); }
	.pick.off { cursor: default; opacity: 0.7; }
	.typed { display: flex; flex-direction: column; gap: 6px; font-size: 13px; }
	.typed input { max-width: 320px; min-height: 40px; box-sizing: border-box; padding: 0 10px; border-radius: 8px; border: 1px solid var(--bd); background: var(--sf); color: var(--tx); font-size: 14px; }
	.del { color: var(--er); }
	.sub { display: block; margin-top: 2px; }
	.stack-err { display: flex; flex-wrap: wrap; align-items: center; gap: 10px; }
	.stack-err span { flex: 1 1 320px; }
	.start-err { margin: 0; padding: 12px 14px; border-radius: 8px; background: var(--es); color: var(--er); font-size: 12px; line-height: 1.5; white-space: pre-wrap; overflow-wrap: anywhere; }
	a.link { display: inline-flex; align-items: center; box-sizing: border-box; text-decoration: none; }
	a.btn { display: inline-flex; align-items: center; text-decoration: none; }
	.primary-link { background: var(--ac); color: var(--on); border-color: var(--ac); font-weight: 600; }
	.open { color: var(--ac); border-color: var(--ac); font-weight: 600; gap: 6px; }
</style>
