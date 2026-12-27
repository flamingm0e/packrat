<script>
	// A restic repository's detail, and the form that sets one up or edits
	// it (owner, 2026-12-16, Phase 13; design canvas/restic-restore/Main and
	// ResticPlan): where it is, its password, keys and certificate, set up
	// once and picked by the plans that share it. Keys and passwords are
	// sent once and never come back; a password Packrat makes is shown once.
	// embedded: the form inside a new plan's Where it goes; preset: what a
	// new one starts with (kind, name, path). Phase 14
	// (design canvas/restic-restore/RepoUpkeep): its locks, Unlock (stale
	// locks only) and Check now with Quick or Full.
	import { untrack } from 'svelte';
	import { api } from '#lib/api.js';
	import FolderPicker from '#lib/FolderPicker.svelte';
	import RestoreBrowse from './RestoreBrowse.svelte';
	import { bytes } from '#lib/format.js';

	let { repo = null, editing = undefined, readOnly = true, embedded = false, preset = null, onclose, onsaved, onedit, onstale, when = (t) => t ?? '—' } = $props();

	let remotes = $state([]), picking = $state('');
	let form = $state(null), preview = $state(null), planned = null, planErr = $state(''), planning = $state(false), busy = $state(false), result = $state(null);
	let confirmDelete = $state(false), runMsg = $state('');
	// restore points (Phase 13): the repository's snapshots, by plan;
	// browsing: the one opened in RestoreBrowse
	let points = $state([]), pointsErr = $state(''), pointsLoading = $state(false), tag = $state('All'), browsing = $state('');
	// The page hands over a new repo object at each refresh (20 seconds).
	// Only another repository starts over; for the same one the points are
	// read again behind what's shown, which stays until the answer.
	const openName = $derived(repo && editing === undefined ? repo.name : '');
	let pseq = 0, pointsOf = '', reading = false;
	$effect(() => {
		const r = repo, name = openName;
		if (name !== pointsOf) {
			pointsOf = name; pseq++; reading = false;
			points = []; pointsErr = ''; browsing = ''; tag = 'All'; pointsLoading = !!name;
		}
		if (!r || !name || reading) return;
		const n = pseq;
		reading = true;
		api.resticSnapshots(name).then((x) => { if (n === pseq) { points = x.snapshots; pointsErr = ''; } }).catch((e) => { if (n === pseq) pointsErr = e.message; }).finally(() => { if (n === pseq) reading = pointsLoading = false; });
	});
	// its locks (Phase 14), read when it opens; reviewing: '', 'unlock' or 'check'
	let locks = $state(null), locksErr = $state(''), locksLoading = $state(false), reviewing = $state(''), full = $state(false);
	let lseq = 0;
	function loadLocks() {
		const r = repo, n = ++lseq;
		if (!r) return;
		locksLoading = true; locksErr = '';
		api.resticLocks(r.name).then((x) => { if (n === lseq) locks = x; }).catch((e) => { if (n === lseq) locksErr = e.message; }).finally(() => { if (n === lseq) locksLoading = false; });
	}
	$effect(() => {
		const name = openName;
		locks = null; locksErr = ''; reviewing = ''; full = false;
		if (!name) return;
		untrack(loadLocks);
	});
	const lockList = $derived(locks?.locks ?? []);
	// locks that are there but couldn't be read count too (#374)
	const lockCount = $derived(lockList.length + (locks?.more || 0) + (locks?.unread || 0));
	const cloud = $derived(repo && ['s3', 'b2', 'rclone'].includes(repo.repo.kind));
	const provider = $derived(repo ? ({ s3: 'the S3 storage', b2: 'Backblaze B2', rclone: 'the rclone remote ' + repo.repo.remote, rest: 'the REST server', local: 'the folder' })[repo.repo.kind] : '');
	function lockWho(l) { return `${l.username} on ${l.here ? 'this NAS' : l.hostname}`; }
	function ago(t) {
		const m = Math.max(0, Math.round((Date.now() - new Date(t).getTime()) / 60000));
		return m < 60 ? `${m} min ago` : m < 2880 ? `${Math.round(m / 60)} h ago` : `${Math.round(m / 1440)} days ago`;
	}
	// what a repair by hand starts from (Q34): the same as pkr restic repo show
	const byHand = $derived(repo ? `sudo bash -c '${repo.repo.kind === 'local' ? '' : `set -a; . /etc/packrat/secrets/restic-${repo.name}.env; set +a; `}restic -r ${repoArg(repo.repo)} --password-file /etc/packrat/secrets/restic-${repo.name}.password --cache-dir /var/cache/packrat/restic repair index'` : '');
	const tags = $derived(['All', ...(repo?.plans ?? []), ...(points.some((p) => p.settings) ? ['Settings'] : []), ...(points.some((p) => !p.plan && !p.settings) ? ['Other'] : [])]);
	const shownPoints = $derived(points.filter((p) => tag === 'All' || (tag === 'Other' ? !p.plan && !p.settings : tag === 'Settings' && p.settings ? true : p.plan === tag)));

	// editing: undefined (closed), null (a new repository) or the one to edit
	$effect(() => {
		const r = editing;
		result = null; picking = '';
		if (r === undefined) { form = null; return; }
		form = r
			? { action: 'set', name: r.name, kind: r.repo.kind, path: r.repo.path || '', remote: r.repo.remote || '', endpoint: r.repo.endpoint || '', bucket: r.repo.bucket || '', prefix: r.repo.prefix || '',
				url: r.repo.url || 'https://', cacert: !!r.repo.cacert, appendOnly: !!r.repo.append_only, pem: '', noLogin: false, keyId: '', key: '', region: '', password: '' }
			: { action: 'create', name: '', kind: 'b2', path: '', remote: '', endpoint: 'https://', bucket: '', prefix: '', url: 'https://', cacert: false, appendOnly: false, pem: '', noLogin: false, keyId: '', key: '', region: '', password: '', ...(preset ?? {}) };
		if (r?.repo.kind === 'rclone') untrack(loadRemotes);
	});

	function request() {
		if (confirmDelete && repo) return { action: 'delete', name: repo.name };
		if (!form || !form.name.trim()) return null;
		return {
			action: form.action, name: form.name.trim(),
			repo: { kind: form.kind, path: form.path.trim(), remote: form.kind === 'rclone' ? form.remote : '', endpoint: form.endpoint.trim(), bucket: form.bucket.trim(), prefix: form.prefix.trim(),
				url: form.url.trim(), cacert: form.cacert, append_only: form.appendOnly },
			...(form.kind === 'rest' && form.noLogin ? { no_login: true } : form.keyId || form.key ? { key_id: form.keyId.trim(), key: form.key.trim(), region: form.region.trim() } : {}),
			...(form.password ? { password: form.password } : {}),
			...(form.kind === 'rest' && form.cacert && form.pem.trim() ? { cacert_pem: form.pem } : {})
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
			try { const p = await api.planResticRepo(q); if (n === seq) { preview = p; planned = q; planErr = ''; } }
			catch (e) { if (n === seq) { preview = null; planned = null; planErr = e.message; } }
			if (n === seq) planning = false;
		}, 400);
		return () => clearTimeout(timer);
	});
	async function apply() {
		busy = true; result = null;
		try {
			const r = await api.applyResticRepo({ ...planned, revision: preview.revision });
			result = r;
			if (r.ok) { form = null; preview = null; confirmDelete = false; onsaved?.(planned.action === 'delete' ? '' : planned.name, r); }
		} catch (e) { result = { ok: false, log: [], error: e.message }; }
		busy = false;
	}
	async function check() {
		runMsg = '';
		try { const j = await api.runJob({ task: 'restic-check', pool: repo.name, revision: repo.revision, ...(full ? { full: true } : {}) }); runMsg = `Started job ${j.id}. Follow it on the Jobs page.`; reviewing = ''; }
		catch (e) { runMsg = e.message; onstale?.(); }
	}
	async function unlock() {
		runMsg = '';
		try { const j = await api.runJob({ task: 'restic-unlock', pool: repo.name, revision: repo.revision }); runMsg = `Started job ${j.id}. Follow it on the Jobs page; the locks are read again when you open ${repo.name}.`; reviewing = ''; }
		catch (e) { runMsg = e.message; onstale?.(); }
	}
	async function loadRemotes() {
		if (!remotes.length) { try { remotes = (await api.remotes()).remotes; } catch { remotes = []; } }
		if (!form.remote) form.remote = remotes[0]?.name ?? '';
	}
	async function loadPem(e) {
		const f = e.currentTarget.files?.[0];
		if (f) form.pem = await f.text();
		e.currentTarget.value = '';
	}
	const keyLabels = $derived(form?.kind === 's3' ? ['Access key ID', 'Secret key'] : form?.kind === 'rest' ? ['User name (optional)', 'Password'] : ['Account ID or key ID', 'Application key']);
	// the repository as restic -r takes it (RepoArg in internal/restic)
	function repoArg(r) {
		const tail = (x) => (x ? x.replace(/^\/+|\/+$/g, '') : '');
		switch (r.kind) {
			case 's3': return `s3:${r.endpoint.replace(/\/+$/, '')}/${r.bucket}${tail(r.prefix) ? '/' + tail(r.prefix) : ''}`;
			case 'b2': return `b2:${r.bucket}${tail(r.prefix) ? ':' + tail(r.prefix) : ''}`;
			case 'rclone': return `rclone:${r.remote}:${tail(r.path)}`;
			case 'rest': return `rest:${r.url}`;
		}
		return r.path;
	}
</script>

{#if form}
	<section class={embedded ? 'embedded stack' : 'card stack'} aria-labelledby="rr-h">
		<h2 id="rr-h">{form.action === 'create' ? (embedded ? 'A new repository' : 'New restic repository') : `Edit ${form.name}`}</h2>
		{#if form.action === 'create'}
			<label class="fld">Repository name<input class="mono" bind:value={form.name} placeholder="e.g. b2-main" spellcheck="false" autocomplete="off" />
				<span class="hint">Plans pick it by this name, and can share it: restic stores what they have in common once.</span></label>
		{/if}
		<div class="fld">Where
			<div class="seg" role="group" aria-label="Where">
				<button aria-pressed={form.kind === 'b2'} onclick={() => { form.kind = 'b2'; picking = ''; }}>Backblaze B2</button>
				<button aria-pressed={form.kind === 's3'} onclick={() => { form.kind = 's3'; picking = ''; }}>S3-compatible</button>
				<button aria-pressed={form.kind === 'local'} onclick={() => { form.kind = 'local'; picking = ''; }}>Folder</button>
				<button aria-pressed={form.kind === 'rclone'} onclick={() => { form.kind = 'rclone'; picking = ''; loadRemotes(); }}>rclone remote</button>
				<button aria-pressed={form.kind === 'rest'} onclick={() => { form.kind = 'rest'; picking = ''; }}>REST server</button>
			</div>
		</div>
		{#if form.kind === 'rclone'}
			<div class="fields">
				<label class="fld">Remote<select bind:value={form.remote} onchange={() => (picking = '')}>{#each remotes as r (r.name)}<option value={r.name}>{r.name} ({r.type})</option>{/each}</select></label>
				<label class="fld grow">Folder on the remote<input class="mono" bind:value={form.path} placeholder="restic-nas" spellcheck="false" /></label>
				<button class="btn tall" disabled={!form.remote} onclick={() => (picking = picking === 'remote' ? '' : 'remote')}>Browse…</button>
			</div>
			{#if picking === 'remote' && form.remote}
				{#key form.remote}<FolderPicker remote={form.remote} value={form.path} allowNew action="Keep the repository here" onpick={(p) => { form.path = p; picking = ''; }} oncancel={() => (picking = '')} />{/key}
			{/if}
			<p class="small muted" style="margin: 0">Any remote from <a href="/storage/remotes">Storage › Remotes</a>. rclone carries the repository with the remote's own credentials (no keys to give here).</p>
		{:else if form.kind === 'local'}
			<div class="fields">
				<label class="fld grow">Folder<input class="mono" bind:value={form.path} placeholder="/mnt/backup-disk/restic" spellcheck="false" /></label>
				<button class="btn tall" onclick={() => (picking = picking === 'repo' ? '' : 'repo')}>Browse…</button>
			</div>
			{#if picking === 'repo'}
				<FolderPicker value={form.path} allowNew action="Keep the repository here" onpick={(p) => { form.path = p; picking = ''; }} oncancel={() => (picking = '')} />
			{/if}
			<p class="small muted" style="margin: 0">Best on another disk or pool than the folders it backs up. A new folder is made when the repository is created.</p>
		{:else if form.kind === 'rest'}
			<label class="fld">Server address<input class="mono" bind:value={form.url} placeholder="https://backup.lan:8000/nas/" spellcheck="false" autocomplete="off" />
				<span class="hint">restic's <a href="https://github.com/restic/rest-server" target="_blank" rel="noreferrer">rest-server</a>, or a service that speaks its protocol. The path after the port is the repository; with <span class="mono">--private-repos</span> it starts with the user name.</span></label>
			<div class="fields">
				<label class="fld">{keyLabels[0]}<input class="mono" bind:value={form.keyId} autocomplete="off" disabled={form.noLogin} placeholder={form.noLogin ? '' : form.action === 'set' ? 'saved: type to change' : 'none'} /></label>
				<label class="fld grow">{keyLabels[1]}<input type="password" bind:value={form.key} autocomplete="new-password" disabled={form.noLogin} placeholder={form.noLogin ? '' : form.action === 'set' ? 'saved: type to change' : ''} /></label>
			</div>
			{#if form.action === 'set'}
				<label class="check"><input type="checkbox" bind:checked={form.noLogin} /> No login (the server has none; a saved login is dropped)</label>
				<p class="small muted" style="margin: 0">A saved login is only sent to the server it was given for. On another server, give its login or tick No login.</p>
			{/if}
			<label class="check"><input type="checkbox" bind:checked={form.cacert} disabled={!form.url.startsWith('https://')} /> The server uses its own certificate (self-signed)</label>
			{#if form.cacert}
				<label class="fld">Server certificate (PEM)<textarea class="mono" rows="4" bind:value={form.pem} spellcheck="false"
					placeholder={form.action === 'set' && repo?.repo.cacert ? 'saved: paste or load one to replace it' : '-----BEGIN CERTIFICATE-----'}></textarea>
					<span class="hint">The server's certificate (rest-server's <span class="mono">public_key</span>), not its private key.</span></label>
				<div><label class="btn file">Load from a file…<input type="file" accept=".pem,.crt,.cer,text/plain" onchange={loadPem} /></label></div>
			{/if}
			<label class="check"><input type="checkbox" bind:checked={form.appendOnly} /> The server is append-only (it refuses deletes)</label>
		{:else}
			<div class="fields">
				{#if form.kind === 's3'}<label class="fld grow">Endpoint<input class="mono" bind:value={form.endpoint} placeholder="https://s3.eu-central-1.amazonaws.com" spellcheck="false" /></label>{/if}
				<label class="fld">Bucket<input class="mono" bind:value={form.bucket} spellcheck="false" /></label>
				<label class="fld">Folder in the bucket (optional)<input class="mono" bind:value={form.prefix} placeholder="nas" spellcheck="false" /></label>
			</div>
			<div class="fields">
				<label class="fld">{keyLabels[0]}<input class="mono" bind:value={form.keyId} autocomplete="off" placeholder={form.action === 'set' ? 'saved: type to change' : ''} /></label>
				<label class="fld grow">{keyLabels[1]}<input type="password" bind:value={form.key} autocomplete="new-password" placeholder={form.action === 'set' ? 'saved: type to change' : ''} /></label>
				{#if form.kind === 's3'}<label class="fld">Region (optional)<input class="mono short" bind:value={form.region} placeholder="us-east-1" /></label>{/if}
			</div>
		{/if}
		<label class="fld">Repository password<input type="password" bind:value={form.password} autocomplete="new-password"
			placeholder={form.action === 'create' ? 'empty: Packrat makes one (shown once)' : 'saved: type to change'} />
			<span class="hint">For an existing repository, its password: it's opened as it is. restic encrypts everything with it: without it, nothing can be restored.</span></label>
		{#if planErr}<p class="note err">{planErr}</p>{/if}
		{#if preview}
			{#each preview.warnings ?? [] as w, i (i)}<p class="note warn">{w}</p>{/each}
			{#each preview.notes ?? [] as w, i (i)}<p class="note info">{w}</p>{/each}
			{#if preview.commands.length}<pre class="mono code" class:stale={planning}>{preview.commands.join('\n')}</pre>{/if}
			<div class="mono small muted">Same thing from a terminal: <span style="color: var(--tx)">{preview.pkr}</span>{form.kind === 'rest' && form.keyId && !form.noLogin ? ' --keys' : ''}{form.kind === 'rest' && form.noLogin ? ' --no-login' : ''}</div>
		{/if}
		{#if result && !result.ok}<div class="note err" role="status"><strong>Failed: {result.error}</strong></div>{/if}
		<div class="row" style="gap: 8px">
			<button class="btn big" onclick={() => { form = null; onclose?.(); }}>Cancel</button>
			<button class="primary big2" disabled={readOnly || !preview || planning || busy} onclick={apply}>{busy ? 'Working…' : form.action === 'create' ? 'Set up the repository' : 'Save changes'}</button>
		</div>
		{#if readOnly}<p class="small muted" style="margin: 0">Read-only mode: you can see the plan; saving needs managing mode.</p>{/if}
	</section>
{:else if repo && browsing}
	<RestoreBrowse {repo} snapshots={points} start={browsing} {readOnly} {when} onclose={() => (browsing = '')} />
{:else if repo}
	<section class="card detail" aria-labelledby="rv-h">
		<div class="row" style="align-items: flex-start">
			<div style="min-width: 0"><div class="small muted">restic repository</div><h2 id="rv-h" class="mono big-name">{repo.name}</h2></div>
			{#if lockCount}
				<span class="pill warn spacer">Locked</span>
			{:else}
				<span class="pill {repo.plans.length ? 'ok' : 'idle'} spacer">{repo.plans.length ? 'In use' : 'Not used'}</span>
			{/if}
		</div>
		{#if repo.last_check}
			<div class="result" class:bad={repo.last_check.state === 'failed'}>Checked {when(repo.last_check.finished)}: {(repo.last_check.result || repo.last_check.state).replace(/\.?$/, '.')}{repo.last_prune ? ` Pruned ${when(repo.last_prune)}.` : ''}</div>
			{#if repo.last_check.state === 'failed' && !/exit 11/.test(repo.last_check.result || '')}
				<div class="note warn repair">
					<span>Packrat doesn't repair a repository: <span class="mono">restic repair</span> rebuilds its index or drops broken snapshots, and the right step depends on what the check found. Run it on the NAS (the guide's <strong>Backups › When a check finds problems</strong> has the steps), with Packrat's password, keys and cache, then check again:</span>
					<pre class="code">{byHand}</pre>
				</div>
			{/if}
		{/if}
		<dl class="facts big">
			<dt>Location</dt><dd class="mono">{repoArg(repo.repo)}</dd>
			<dt>Where</dt><dd>{({ local: 'A folder', s3: 'S3-compatible storage', b2: 'Backblaze B2', rclone: 'The rclone remote ' + repo.repo.remote, rest: 'A REST server' })[repo.repo.kind]}{repo.repo.kind === 's3' || repo.repo.kind === 'b2' ? ' · keys kept root-only on the NAS' : ''}{repo.repo.kind === 'rest' ? (repo.repo.cacert ? ' · checked against its own certificate' : '') + (repo.repo.append_only ? ' · append-only' : '') : ''}</dd>
			<dt>Password</dt><dd>Kept in <span class="mono">/etc/packrat/secrets/restic-{repo.name}.password</span> (shown once, when Packrat made it)</dd>
			<dt>Used by</dt><dd>{#if repo.plans.length}{#each repo.plans as p, i (p)}{i ? ', ' : ''}<a class="mono" href="/backups?plan={encodeURIComponent(p)}">{p}</a>{/each}{:else if !repo.settings}No plan{/if}{#if repo.settings}{repo.plans.length ? ', ' : ''}<a href="/backups?settings=1">this NAS's settings</a>{/if}</dd>
			<dt>Upkeep</dt><dd>{repo.repo.append_only ? 'Nothing is removed: the server is append-only' : `One plan at a time; pruned once a day after the last one${repo.last_prune ? ` (last ${when(repo.last_prune)})` : ''}`}{repo.next_check ? `; checked weekly, next ${when(repo.next_check)}` : ''}</dd>
		</dl>
		<div class="points" aria-labelledby="rv-locks">
			<div class="row" style="flex-wrap: wrap; gap: 8px">
				<h3 id="rv-locks">Locks</h3>
				<span class="small muted">{locksLoading ? 'reading…' : locks ? `${lockCount ? `${lockCount} ${lockCount === 1 ? 'lock' : 'locks'}` : 'None'} · read ${when(locks.read)}` : ''}</span>
				<span class="spacer"></span>
				<button class="linkish" disabled={locksLoading} onclick={loadLocks}>Read again</button>
			</div>
			{#if locksErr}<p class="note err">The locks can't be read: {locksErr}</p>{/if}
			{#if locks?.unread}<p class="note warn">{locks.unread === 1 ? "1 lock is there but couldn't be read" : `${locks.unread} locks are there but couldn't be read`}{locks.unread_why ? ` (${locks.unread_why})` : ''}, so who holds {locks.unread === 1 ? 'it' : 'them'} isn't known. Read again in a moment.</p>{/if}
			{#if lockList.length}
				<div class="scroll">
					<table class="tbl">
						<thead><tr><th>Held by</th><th>Process</th><th>Kind</th><th>Last refreshed</th><th>State</th></tr></thead>
						<tbody>
							{#each lockList as l (l.id)}
								<tr><td class="mono small">{lockWho(l)}</td><td class="mono small muted">PID {l.pid}</td><td class="muted">{l.exclusive ? 'Exclusive' : 'Shared'}</td>
									<td class="muted">{when(l.time)} · {ago(l.time)}</td><td><span class="pill {l.stale ? 'warn' : 'idle'}">{l.stale ? 'Stale' : 'Live'}</span></td></tr>
							{/each}
						</tbody>
					</table>
				</div>
			{/if}
			<p class="small muted" style="margin: 0">A running restic refreshes its lock every 5 minutes. A lock is <strong>stale</strong> when its process is gone from this NAS, or when it hasn't been refreshed for 30 minutes. Runs and checks remove stale locks on their own, and say so in their log.</p>
		</div>
		<div class="points">
			<div class="row" style="flex-wrap: wrap; gap: 8px">
				<h3>Restore points</h3>
				<span class="small muted">{pointsLoading ? 'reading…' : `${points.length} ${points.length === 1 ? 'snapshot' : 'snapshots'}`}</span>
				<span class="spacer"></span>
				<div class="chips" role="group" aria-label="Plan">
					{#each tags as t (t)}<button aria-pressed={tag === t} onclick={() => (tag = t)}>{t}</button>{/each}
				</div>
			</div>
			{#if pointsErr}<p class="note err">The repository can't be read: {pointsErr}</p>{/if}
			<div class="scroll">
				<table class="tbl">
					<thead><tr><th>Taken</th><th>Plan</th><th>Snapshot</th><th>Folders</th><th style="text-align: right">Added</th><th><span class="sr">Open</span></th></tr></thead>
					<tbody>
						{#each shownPoints.slice(0, 50) as p (p.full)}
							<tr><td>{when(p.time)}</td><td class="mono small">{p.plan || (p.settings ? `Settings of ${p.host}` : 'Other')}</td><td class="mono small">{p.id}</td><td class="mono small muted">{p.paths.join(', ')}</td>
								<td class="muted" style="text-align: right">{p.added_bytes ? '+' + bytes(p.added_bytes) : ''}</td>
								<td style="text-align: right"><button class="linkish" onclick={() => (browsing = p.id)}>Browse</button></td></tr>
						{:else}
							<tr><td colspan="6" class="muted">{pointsLoading ? '' : 'No snapshots yet.'}</td></tr>
						{/each}
					</tbody>
				</table>
			</div>
			{#if shownPoints.length > 50}<p class="small muted" style="margin: 0">The newest 50: <span class="mono">pkr restic snapshots {repo.name}</span> lists them all.</p>{/if}
			{#if points.some((p) => p.settings)}<p class="small muted" style="margin: 0"><strong>Settings</strong> are a NAS's own settings, with its secrets: they can be browsed, but not downloaded or restored one by one.</p>{/if}
			{#if points.some((p) => !p.plan && !p.settings)}<p class="small muted" style="margin: 0">Snapshots another restic client made here are under <strong>Other</strong>: Packrat can browse and restore them, and never removes them.</p>{/if}
		</div>
		{#if runMsg}<p class="note info" role="status">{runMsg}</p>{/if}
		{#if reviewing === 'unlock'}
			<div class="review" aria-labelledby="rv-unlock">
				<h3 id="rv-unlock">Unlock {repo.name}</h3>
				<p class="small" style="margin: 0">Removes stale locks only. A restic that's still running keeps its lock, so nothing it's doing is broken.</p>
				{#if lockList.length}
					<ul class="locks">
						{#each lockList as l (l.id)}<li><span class="pill {l.stale ? 'warn' : 'idle'}">{l.stale ? 'Removed' : 'Stays'}</span> <span>{lockWho(l)}, PID {l.pid}: {l.stale ? (l.here && Date.now() - new Date(l.time).getTime() < 1800000 ? 'its process is gone' : `not refreshed for ${ago(l.time).replace(' ago', '')}`) : `refreshed ${ago(l.time)}`}.</span></li>{/each}
					</ul>
				{:else}
					<p class="small muted" style="margin: 0">{lockCount ? "The locks couldn't all be read; Unlock removes the stale ones." : 'No locks were there when they were read; Unlock reads them again.'}</p>
				{/if}
				<ul class="small muted bullets"><li>Waits for runs and checks of {repo.name} to finish first.</li><li>Runs as a job: you can leave this page.</li></ul>
				<pre class="code">restic -r {repoArg(repo.repo)} unlock</pre>
				<div class="row" style="gap: 8px; justify-content: flex-end"><button class="btn" onclick={() => (reviewing = '')}>Cancel</button><button class="primary" disabled={readOnly} onclick={unlock}>Unlock</button></div>
				<div class="mono small muted">pkr restic repo unlock {repo.name}</div>
			</div>
		{:else if reviewing === 'check'}
			<div class="review" aria-labelledby="rv-check">
				<h3 id="rv-check">Check {repo.name}</h3>
				<fieldset class="depth">
					<legend class="small">How much to read</legend>
					<label class="check top"><input type="radio" name="depth" checked={!full} onchange={() => (full = false)} /> <span><strong>Quick</strong>: the repository's structure and 5% of the data. The weekly check is this one.</span></label>
					<label class="check top"><input type="radio" name="depth" checked={full} onchange={() => (full = true)} /> <span><strong>Full</strong>: all the data. Finds damage the quick check can miss.</span></label>
				</fieldset>
				<ul class="small muted bullets">
					<li>{full ? (cloud ? `Downloads all the data from ${provider}: it can take hours, and ${provider} may charge for downloads.` : `Reads all the data from ${provider}.`) : `Reads 5% of the data from ${provider}.`}</li>
					<li>Plans on {repo.name} wait while it runs; their backups start after it.</li>
					<li>Runs as a job: you can leave this page.</li>
				</ul>
				<pre class="code">restic -r {repoArg(repo.repo)} check {full ? '--read-data' : '--read-data-subset=5%'}</pre>
				<div class="row" style="gap: 8px; justify-content: flex-end"><button class="btn" onclick={() => (reviewing = '')}>Cancel</button><button class="primary" disabled={readOnly} onclick={check}>{full ? 'Run full check' : 'Check'}</button></div>
				<div class="mono small muted">pkr restic check {repo.name}{full ? ' --full' : ''}</div>
			</div>
		{/if}
		{#if confirmDelete}
			<p class="note warn">Stop using <strong>{repo.name}</strong>? The repository, its snapshots, its password and keys stay where they are.</p>
			{#if planErr}<p class="note err">{planErr}</p>{/if}
			<div class="row" style="gap: 8px">
				<button class="btn big" onclick={() => (confirmDelete = false)}>Keep it</button>
				<button class="primary big2 danger-btn" disabled={readOnly || !preview || busy} onclick={apply}>{busy ? 'Working…' : `Remove ${repo.name}`}</button>
			</div>
		{:else}
			<div class="row" style="gap: 8px">
				<button class="btn danger" disabled={readOnly || repo.plans.length > 0 || repo.settings} title={repo.plans.length ? 'Used by ' + repo.plans.join(', ') + ': delete or move them first' : repo.settings ? "This NAS's settings are backed up to it: pick another repository for them first" : ''} onclick={() => (confirmDelete = true)}>Remove…</button>
				<span class="spacer"></span>
				<button class="btn" onclick={() => onedit?.()}>Edit</button>
				{#if locks?.unlockable !== false && !repo.repo.append_only}
					<button class="btn" aria-pressed={reviewing === 'unlock'} onclick={() => (reviewing = reviewing === 'unlock' ? '' : 'unlock')}>Unlock…</button>
				{/if}
				<button class="primary" aria-pressed={reviewing === 'check'} onclick={() => (reviewing = reviewing === 'check' ? '' : 'check')}>Check now…</button>
			</div>
		{/if}
		<div class="mono small muted">pkr restic repo show {repo.name}</div>
	</section>
{/if}

<style>
	h2 { margin: 0 0 8px; font-size: 16px; font-weight: 600; }
	.stack, .detail { display: flex; flex-direction: column; gap: 14px; }
	.embedded { padding: 16px; border-radius: 12px; background: var(--sb); }
	.fields { display: flex; flex-wrap: wrap; gap: 16px; align-items: flex-end; }
	.fld { display: flex; flex-direction: column; gap: 6px; font-size: 13px; font-weight: 500; }
	.fld.grow { flex: 1 1 260px; }
	.fld input, .fld textarea, .fld select { min-height: 40px; box-sizing: border-box; padding: 0 10px; border-radius: 8px; border: 1px solid var(--bd); background: var(--sf); color: var(--tx); font: inherit; font-size: 14px; }
	.fld textarea { padding: 8px 10px; resize: vertical; }
	.fld input.short { width: 120px; }
	.hint { font-size: 12px; font-weight: 400; color: var(--mu); }
	.tall { min-height: 40px; }
	.file { position: relative; display: inline-flex; align-items: center; cursor: pointer; }
	.file input { position: absolute; inset: 0; width: 100%; height: 100%; opacity: 0; cursor: pointer; }
	.file:focus-within { outline: 2px solid var(--ac); outline-offset: 2px; }
	.check { display: flex; align-items: center; gap: 8px; font-size: 13px; min-height: 32px; }
	.big-name { margin: 0; font-size: 22px; font-weight: 500; }
	.result { padding: 10px 12px; border-radius: 8px; font-size: 13px; line-height: 1.45; color: var(--t2); background: var(--sb); }
	.result.bad { color: var(--er); background: var(--es); }
	dl.facts.big { font-size: 13px; gap: 8px 16px; }
	h3 { margin: 0; font-size: 14px; font-weight: 600; }
	.points { display: flex; flex-direction: column; gap: 10px; border-top: 1px solid var(--bd); padding-top: 14px; }
	.chips { display: flex; flex-wrap: wrap; gap: 6px; }
	.chips button { min-height: 32px; padding: 0 12px; border-radius: 999px; border: 1px solid var(--bd); background: var(--sf); color: var(--t2); font: inherit; font-size: 12px; cursor: pointer; }
	.chips button[aria-pressed='true'] { background: var(--tx); color: var(--bg); border-color: var(--tx); }
	.scroll { overflow-x: auto; }
	.tbl { width: 100%; border-collapse: collapse; font-size: 13px; }
	.tbl th { text-align: left; font-weight: 500; color: var(--mu); padding: 6px 8px; }
	.tbl td { padding: 8px; border-top: 1px solid var(--bd); }
	.linkish { border: 0; background: transparent; color: var(--ac); font: inherit; font-weight: 500; cursor: pointer; padding: 0; min-height: 32px; }
	.sr { position: absolute; width: 1px; height: 1px; overflow: hidden; clip: rect(0 0 0 0); }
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
	.review { display: flex; flex-direction: column; gap: 12px; padding: 16px; border-radius: 12px; border: 1px solid var(--bd); background: var(--sb); }
	.locks { margin: 0; padding: 0; list-style: none; display: flex; flex-direction: column; gap: 8px; font-size: 13px; }
	.locks li { display: flex; gap: 8px; align-items: baseline; }
	.bullets { margin: 0; padding-left: 18px; display: flex; flex-direction: column; gap: 4px; line-height: 1.5; }
	.depth { margin: 0; padding: 0; border: 0; display: flex; flex-direction: column; gap: 8px; }
	.depth legend { padding: 0 0 6px; color: var(--t2); }
	.check.top { align-items: flex-start; line-height: 1.45; }
	.check.top input { margin-top: 3px; accent-color: var(--ac); }
	.repair { display: flex; flex-direction: column; gap: 10px; }
	.repair .code { margin: 0; }
</style>
