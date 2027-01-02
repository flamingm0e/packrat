<script>
	// New share (design: ShareNew.dc.html): name and place (a new ZFS
	// dataset or a folder), SMB / NFS, who can access it, and the plan. The
	// folder is picked from the pools (#113, ShareFolderPicker.dc.html):
	// a pool card, then its folders; share one or make a new one there.
	// rsync comes with SSH/SFTP (owner decision 2026-12-04).
	import { onMount } from 'svelte';
	import { goto } from '$app/navigation';
	import { api } from '#lib/api.js';
	import { bytes } from '#lib/format.js';
	import { singleDisks } from '#lib/singledisks.js';
	import { newIn, parents, unitsOf } from '#lib/stackplace.js';

	let pools = $state([]), acc = $state({ users: [], groups: [] }), host = $state('nas'), lan = $state(''), mode = $state('read-only'), error = $state('');
	let name = $state(''), where = $state('dataset'), pool = $state(''), preset = $state('general');
	// what the new dataset goes inside: '' is the pool itself, else one of its datasets
	let inside = $state(''), datasets = $state({}), dsErr = $state('');
	// the folder picker: the pool, the folder looked at, its folders
	let fpool = $state(''), fdir = $state(''), fmode = $state('new'), newFolder = $state(''), sub = $state([]), subErr = $state(''), subLoading = $state(false);
	let sharedAt = $state({}); // full path → share name, from the listings seen
	let on = $state({ smb: true, nfs: false, rsync: false, webdav: false }), access = $state({});
	let plan = $state(null), planErr = $state(''), planning = $state(false), busy = $state(false), result = $state(null);

	onMount(async () => {
		try {
			const [p, a, s, st] = await Promise.all([api.pools(), api.accounts(), api.shares(), api.authState()]);
			pools = p.pools.filter((x) => x.imported && x.mountpoint);
			// mounted rclone remotes are places to share too (#115)
			const rm = await api.remotes().catch(() => null);
			for (const m of rm?.mounts ?? []) if (m.active) pools.push({ name: m.remote, engine: 'rclone', mountpoint: m.at, size_bytes: 0, used_bytes: 0, imported: true });
			// disks mounted on their own, after the pools (owner, 2026-12-22)
			for (const d of await singleDisks(pools)) pools.push({ ...d, no: d.fat ? 'exFAT and FAT keep no permissions, so they can\'t be shared' : d.ro ? 'Mounted read-only: mount it read-write to share it' : '' });
			acc = a; host = (s.host || 'nas').split('.')[0]; lan = s.lan; mode = st.mode;
			const z = pools.find((x) => x.engine === 'zfs');
			pool = z?.name ?? '';
			if (!z) where = 'folder';
			const first = pools.find((x) => !['zfs', 'disk'].includes(x.engine)) ?? pools.find((x) => !x.no);
			if (first) { fpool = first.name; fdir = first.mountpoint; }
			// ?folder=/mnt/vault/photos: share that folder (a Btrfs subvolume's Share it…)
			const want = new URLSearchParams(location.search).get('folder');
			const owner = want && pools.find((x) => !x.no && want === x.mountpoint || want.startsWith(x.mountpoint.replace(/\/$/, '') + '/'));
			if (owner) { where = 'folder'; fpool = owner.name; fdir = want; fmode = 'use'; if (!name) name = want.split('/').pop(); }
			const fam = a.groups.find((g) => g.managed);
			if (fam) access = { ['@' + fam.name]: 'rw' };
		} catch (e) { error = e.message; }
	});
	$effect(() => {
		const f = (e) => { mode = e.detail; };
		window.addEventListener('packrat:mode', f);
		return () => window.removeEventListener('packrat:mode', f);
	});

	// the datasets of the picked pool, to make the new one inside
	const zpool = $derived(pools.find((p) => p.engine === 'zfs' && p.name === pool));
	$effect(() => {
		const p = zpool;
		inside = ''; dsErr = '';
		if (!p) return;
		let stale = false;
		api.datasets(p.name)
			.then((r) => { if (!stale) datasets = { [p.name]: unitsOf(p, 'dataset', r) }; })
			.catch((e) => { if (!stale) dsErr = e.message; });
		return () => { stale = true; };
	});
	const inPool = $derived(datasets[pool] ?? []);
	const newDataset = $derived(zpool ? newIn(zpool, inPool, inside, name || '…') : null);

	// the folders inside fdir (the pool's mount point at first)
	let fseq = 0;
	$effect(() => {
		const d = fdir;
		if (!d) return;
		const n = ++fseq;
		subLoading = true;
		api.folders(d)
			.then((r) => {
				if (n !== fseq) return;
				sub = r.folders; subErr = '';
				const m = { ...sharedAt };
				for (const f of r.folders) if (f.shared_as) m[join(d, f.name)] = f.shared_as;
				sharedAt = m;
			})
			.catch((e) => { if (n === fseq) { sub = []; subErr = e.message; } })
			.finally(() => { if (n === fseq) subLoading = false; });
	});
	const join = (a, b) => a.replace(/\/$/, '') + '/' + b;
	const fp = $derived(pools.find((p) => p.name === fpool));
	const crumbs = $derived.by(() => {
		if (!fp) return [];
		const rest = fdir.slice(fp.mountpoint.length).split('/').filter(Boolean);
		return [{ label: fp.mountpoint, to: fp.mountpoint }, ...rest.map((n, i) => ({ label: n, to: join(fp.mountpoint, rest.slice(0, i + 1).join('/')) }))];
	});
	const folderName = $derived((newFolder || name).trim());
	const folder = $derived(!fdir ? '' : fmode === 'new' ? (folderName ? join(fdir, folderName) : '') : fdir);
	const sharedHere = $derived(fmode === 'use' ? (sharedAt[fdir] ?? '') : '');
	const usedPct = (p) => Math.round((p.used_bytes / Math.max(p.size_bytes, 1)) * 100);
	const engineName = (e) => ({ zfs: 'ZFS', btrfs: 'Btrfs', mdadm: 'mdadm', snapraid: 'SnapRAID + mergerfs', mergerfs: 'mergerfs', rclone: 'rclone', disk: 'Single disk' })[e] ?? e;

	const readOnly = $derived(mode === 'read-only');
	const zfsPools = $derived(pools.filter((p) => p.engine === 'zfs'));
	const who = $derived([
		{ key: 'everyone', label: 'everyone', kind: 'all users' },
		// SMB guests (owner decision 2026-12-05): anyone on the network, no password
		{ key: 'guest', label: 'Guests (no password)', kind: 'anyone on the network, over SMB' },
		...acc.groups.filter((g) => g.managed).map((g) => ({ key: '@' + g.name, label: g.name, kind: `group · ${g.members.length} ${g.members.length === 1 ? 'member' : 'members'}` })),
		...acc.users.filter((u) => u.managed).map((u) => ({ key: u.name, label: u.name, kind: u.service ? 'service account' : 'user' }))
	]);
	const PRESETS = [['general', 'General files'], ['media', 'Photos & media'], ['db', 'Databases & apps'], ['backup', 'Backups']];
	const lv = (k) => access[k] ?? 'none';
	function setLevel(k, v) { const a = { ...access }; if (v === 'none') delete a[k]; else a[k] = v; access = a; }

	function request() {
		if (!name) return null;
		const q = { action: 'create', name, smb: on.smb, nfs: on.nfs, rsync: on.rsync, webdav: on.webdav, access: { ...access } };
		if (where === 'dataset') { if (!newDataset) return null; q.dataset = newDataset.id; q.preset = preset; }
		else { if (!folder) return null; q.path = folder; }
		return q;
	}
	let timer, seq = 0, planned = null;
	$effect(() => {
		const q = request();
		clearTimeout(timer);
		if (!q) { seq++; plan = null; planned = null; planErr = ''; planning = false; return; }
		const n = ++seq;
		planning = true;
		timer = setTimeout(async () => {
			try { const p = await api.planShare(q); if (n === seq) { plan = p; planned = q; planErr = ''; } }
			catch (e) { if (n === seq) { plan = null; planned = null; planErr = e.message; } }
			if (n === seq) planning = false;
		}, 300);
		return () => clearTimeout(timer);
	});
	async function create() {
		busy = true; result = null;
		try {
			const r = await api.applyShare({ ...planned, revision: plan.revision });
			result = r;
			if (r.ok) await goto(`/shares?share=${encodeURIComponent(name)}`);
		} catch (e) { result = { ok: false, log: [], error: e.message }; }
		busy = false;
	}
	const path = $derived(where === 'dataset' ? newDataset?.path ?? '…' : folder || '…');
	const connect = $derived({
		smb: `\\\\${host}\\${name || '…'}  ·  smb://${host}.local/${name || '…'}`,
		nfs: `mount -t nfs4 ${host}:${path} /mnt/${name || '…'}`,
		rsync: `rsync -av USER@${host}.local: ./${name || '…'}/`,
		webdav: `https://${host}.local:${location.port || 443}/dav/${name || '…'}/`
	});
</script>

<div class="page narrow">
	<header>
		<a href="/shares" class="small">← Shares</a>
		<h1>New share</h1>
		<p class="muted" style="margin: 6px 0 0">A folder other devices can reach: over SMB (Windows, macOS, phones), NFS (Linux) or rsync over SSH.</p>
	</header>
	{#if error}<div class="banner err" role="alert">{error}</div>{/if}
	{#if readOnly}<p class="note info">Read-only mode: you can fill this in and see the plan; switch to managing to create the share.</p>{/if}

	<section aria-labelledby="w-h" class="card stack">
		<h2 id="w-h">1 · Name and place</h2>
		<label class="fl">Share name (how clients see it)
			<input class="mono" bind:value={name} oninput={(e) => (name = e.currentTarget.value.replace(/[^A-Za-z0-9_.-]/g, ''))} spellcheck="false" autocomplete="off" placeholder="e.g. family" />
		</label>
		<div role="radiogroup" aria-label="Where the files live" class="wheres">
			<button role="radio" aria-checked={where === 'dataset'} disabled={!zfsPools.length} onclick={() => (where = 'dataset')}>
				<span><strong>A new ZFS dataset</strong> <span class="rec">Recommended</span></span>
				<span class="small muted">Its own quota, snapshots and settings, separate from other shares.{zfsPools.length ? '' : ' (No ZFS pool.)'}</span>
			</button>
			<button role="radio" aria-checked={where === 'folder'} onclick={() => (where = 'folder')}>
				<span><strong>A folder in a pool or on a single disk</strong></span>
				<span class="small muted">Any pool, or a disk mounted on its own: pick an existing folder or make a new one. For SnapRAID and mdadm pools, or files already there.</span>
			</button>
		</div>
		{#if where === 'dataset'}
			<div class="row" style="gap: 12px; align-items: flex-end">
				<label class="fl">Pool
					<select bind:value={pool}>{#each zfsPools as p (p.name)}<option value={p.name}>{p.name} (ZFS · {bytes(p.size_bytes - p.used_bytes)} free)</option>{/each}</select>
				</label>
				<label class="fl">Inside
					<select class="mono" bind:value={inside}>{#each zpool ? parents(zpool, inPool) : [] as p (p.id)}<option value={p.id}>{p.label}</option>{/each}</select>
				</label>
				<label class="fl">Tuned for
					<select bind:value={preset}>{#each PRESETS as [k, l] (k)}<option value={k}>{l}</option>{/each}</select>
				</label>
				<div class="mono small muted" style="padding-bottom: 10px">→ new dataset <strong style="color: var(--tx)">{newDataset?.id ?? '…'}</strong> at {path}</div>
			</div>
			{#if dsErr}<p class="note err">The datasets in {pool} can't be listed: {dsErr}</p>{/if}
		{:else}
			<div class="fl" style="gap: 8px">
				<strong style="font-size: 13px; color: var(--tx)">Pool or disk</strong>
				<div role="radiogroup" aria-label="Pool or disk" class="poolcards">
					{#each pools as p (p.name)}
						<button role="radio" aria-checked={p.name === fpool} disabled={!!p.no} id="pool-{p.name}" onclick={() => { fpool = p.name; fdir = p.mountpoint; }}>
							<span class="row" style="gap: 8px"><strong class="mono" style="font-weight: 500">{p.name}</strong><span class="tag">{engineName(p.engine)}</span></span>
							<span class="mono small" style="color: var(--t2)">{p.mountpoint}</span>
							{#if p.engine === 'rclone'}<span class="small muted">rclone remote, mounted</span>{:else if p.no}<span class="small muted">{p.no}</span>{:else}{#if p.engine === 'disk'}<span class="small" style="color: var(--wn)">No redundancy</span>{/if}<span class="small muted">{bytes(p.size_bytes - p.used_bytes)} free of {bytes(p.size_bytes)}</span>
							<span class="bar thin"><i style="width: {usedPct(p)}%"></i></span>{/if}
						</button>
					{/each}
				</div>
				<span class="small">Only pools and disks mounted on their own are offered, never system folders. A SnapRAID pool is offered as its mergerfs folder, not the disks underneath.</span>
			</div>
			{#if fp}
				<div class="browser">
					<div class="crumbs">
						{#each crumbs as c, i (c.to)}{#if i}<span class="muted">/</span>{/if}<button class="mono linkish" onclick={() => (fdir = c.to)}>{c.label}</button>{/each}
						<span class="small muted" style="margin-left: auto">{subLoading ? 'Loading…' : sub.length ? `Folders only · ${sub.length} here` : 'Folders only · none here yet'}</span>
					</div>
					{#if subErr}<p class="note err" style="margin: 8px">{subErr}</p>{/if}
					{#each sub as f (f.name)}
						<button class="folder" onclick={() => (fdir = join(fdir, f.name))}>
							<span class="muted" aria-hidden="true">▸</span>
							<span class="mono" style="flex: 1">{f.name}</span>
							{#if f.shared_as}<span class="pill warn">shared as {f.shared_as}</span>{/if}
							<span class="small muted" style="min-width: 80px; text-align: right">{f.items < 0 ? '' : `${f.items} ${f.items === 1 ? 'item' : 'items'}`}</span>
						</button>
					{/each}
					<div class="row" style="gap: 10px; padding: 12px 14px; border-top: 1px solid var(--bd)">
						<div class="seg" role="group" aria-label="Use or create">
							<button aria-pressed={fmode === 'use'} onclick={() => (fmode = 'use')}>Share this folder</button>
							<button aria-pressed={fmode === 'new'} onclick={() => (fmode = 'new')}>New folder here</button>
						</div>
						{#if fmode === 'new'}<input class="mono newname" aria-label="New folder name" bind:value={newFolder} placeholder={name || 'folder name'} spellcheck="false" />{/if}
					</div>
				</div>
				<div class="result">The share will be <strong class="mono">{folder || '…'}</strong> <span class="small">{fmode === 'new' ? '(new folder, created with the share)' : '(existing folder: nothing in it changes)'}</span></div>
				{#if fmode === 'use' && fdir === fp.mountpoint && fp.engine !== 'disk'}<p class="note warn">Sharing a whole pool gives access to everything on it, including folders shared on their own.</p>{/if}
				{#if sharedHere}<p class="note warn">This folder is already shared as {sharedHere}. Sharing it again gives it a second name with its own access list.</p>{/if}
			{/if}
		{/if}
	</section>

	<section aria-labelledby="p-h" class="card stack">
		<h2 id="p-h">2 · How devices reach it</h2>
		{#each [['smb', 'SMB', 'Windows, macOS, phones, media players'], ['nfs', 'NFS', `Linux machines on your network (${lan || 'your subnet'}, read-write)`], ['rsync', 'rsync over SSH', 'Copies to or from another machine, such as a backup box, with an SSH key per user'], ['webdav', 'WebDAV', 'Files over HTTPS: phone file apps, Finder and Explorer from outside, sync tools; a WebDAV password per device']] as [k, title, d] (k)}
			<div class="proto">
				<label class="check"><input type="checkbox" bind:checked={on[k]} /><span class="col"><strong>{title}</strong><span class="small muted">{d}</span></span></label>
				<span class="mono small muted">{connect[k]}</span>
			</div>
		{/each}
		<p class="small muted" style="margin: 0">Settings per protocol (encryption, NFS clients) are on the share's page after it's created. rsync keys and WebDAV passwords are added on the Users page.</p>
	</section>

	<section aria-labelledby="a-h" class="card stack">
		<h2 id="a-h">3 · Who can access it</h2>
		<div class="tablewrap"><table>
			<thead><tr><th>User or group</th><th>Access</th></tr></thead>
			<tbody>
				{#each who as w (w.key)}
					<tr>
						<td>{w.label} <span class="small muted">{w.kind}</span></td>
						<td><div class="seg" role="group" aria-label="Access for {w.label}">
							{#each [['none', 'None'], ['r', 'Read'], ['rw', 'Read-write']] as [v, l] (v)}<button aria-pressed={lv(w.key) === v} onclick={() => setLevel(w.key, v)}>{l}</button>{/each}
						</div></td>
					</tr>
				{/each}
			</tbody>
		</table></div>
		{#if who.length === 1}<p class="small muted" style="margin: 0">Packrat doesn't manage any users yet: <a href="/users">add or adopt them</a> first, or give everyone access.</p>{/if}
		<p class="small muted" style="margin: 0">NFS has no passwords: it trusts client addresses and user IDs. Users here get the same UID everywhere, so their files match on NFS clients.</p>
	</section>

	<section aria-labelledby="r-h" class="card stack">
		<h2 id="r-h">What Packrat will run</h2>
		{#if planErr}<p class="note err">{planErr}</p>{/if}
		{#each plan?.warnings ?? [] as w, i (i)}<p class="note warn">{w}</p>{/each}
		{#each plan?.notes ?? [] as w, i (i)}<p class="note info">{w}</p>{/each}
		{#if plan?.inside?.length}<div class="note warn">{#each plan.inside as w, i (i)}<div>{w}</div>{/each}</div>{/if}
		{#if plan}
			<pre class="mono code" class:stale={planning}>{[...plan.commands, ...plan.files.flatMap((f) => [`~ ${f.path}${f.backup ? `   (backup: ${f.backup})` : ''}`, ...f.diff.map((l) => '  ' + l)])].join('\n')}</pre>
			<div class="mono small muted">Same thing from a terminal: <span style="color: var(--tx)">{plan.pkr}</span></div>
		{:else if !planErr}<p class="small muted" style="margin: 0">Give the share a name{where === 'folder' ? ' and pick a folder' : ''} to see the plan.</p>{/if}
		{#if result && !result.ok}
			<div class="note err" role="status"><strong>Failed: {result.error}</strong>{#each result.log ?? [] as l, i (i)}<div class="mono small">{l}</div>{/each}</div>
		{/if}
		<div class="row" style="gap: 8px">
			<a class="btn big" href="/shares">Cancel</a>
			<button class="primary big2" disabled={readOnly || !plan || planning || busy} onclick={create}>{busy ? 'Working…' : `Create share ${name}`}</button>
		</div>
	</section>
</div>

<style>
	.narrow { max-width: 980px; }
	h1 { margin: 6px 0 0; font-size: 28px; font-weight: 700; letter-spacing: -0.02em; }
	h2 { margin: 0; font-size: 16px; font-weight: 600; }
	.stack { display: flex; flex-direction: column; gap: 14px; }
	.fl { display: flex; flex-direction: column; gap: 6px; font-size: 12px; color: var(--mu); }
	.fl input, .fl select { min-height: 40px; box-sizing: border-box; padding: 0 10px; border-radius: 8px; border: 1px solid var(--bd); background: var(--sf); color: var(--tx); font-size: 13px; }
	.wheres { display: grid; grid-template-columns: repeat(auto-fit, minmax(260px, 1fr)); gap: 12px; }
	.wheres button { display: flex; flex-direction: column; align-items: flex-start; gap: 6px; padding: 14px 16px; border-radius: 10px; font: inherit; text-align: left; cursor: pointer; color: var(--tx); background: var(--sf); border: 1px solid var(--bd); margin: 1px; }
	.wheres button[aria-checked='true'] { border: 2px solid var(--ac); margin: 0; }
	.wheres button:disabled, .poolcards button:disabled { opacity: 0.5; cursor: not-allowed; }
	.poolcards { display: grid; grid-template-columns: repeat(auto-fit, minmax(200px, 1fr)); gap: 10px; }
	.poolcards button { display: flex; flex-direction: column; align-items: flex-start; gap: 6px; padding: 12px 14px; border-radius: 10px; font: inherit; text-align: left; cursor: pointer; color: var(--tx); background: var(--sf); border: 1px solid var(--bd); margin: 1px; }
	.poolcards button[aria-checked='true'] { border: 2px solid var(--ac); background: var(--as); margin: 0; }
	.poolcards .bar { width: 100%; }
	.browser { border: 1px solid var(--bd); border-radius: 10px; overflow: hidden; }
	.crumbs { display: flex; flex-wrap: wrap; align-items: center; gap: 4px; padding: 10px 14px; background: var(--sb); font-size: 13px; }
	.folder { width: 100%; display: flex; align-items: center; gap: 10px; min-height: 42px; padding: 0 14px; border: 0; border-top: 1px solid var(--bd); background: var(--sf); color: var(--tx); font: inherit; font-size: 13px; cursor: pointer; text-align: left; }
	.folder:hover { background: var(--sb); }
	.linkish { min-height: 32px; padding: 0 2px; border: 0; background: transparent; color: var(--ac); font: inherit; font-size: 13px; cursor: pointer; }
	.newname { min-height: 36px; padding: 0 10px; border-radius: 8px; border: 1px solid var(--bd); background: var(--sf); color: var(--tx); font-size: 13px; width: 200px; }
	.result { display: flex; flex-wrap: wrap; align-items: baseline; gap: 8px; padding: 12px 14px; border-radius: 8px; background: var(--as); color: var(--at); font-size: 13px; }
	.rec { font-size: 11px; font-weight: 500; padding: 2px 8px; border-radius: 999px; background: var(--as); color: var(--at); margin-left: 6px; }
	.proto { display: flex; flex-wrap: wrap; align-items: center; gap: 8px 16px; padding: 10px 0; border-top: 1px solid var(--bd); }
	.proto .check { flex: 1 1 320px; }
	.check { display: flex; align-items: center; gap: 10px; }
	.check input { width: 16px; height: 16px; }
	.col { display: flex; flex-direction: column; gap: 2px; }
	.note { margin: 0; padding: 10px 12px; border-radius: 8px; font-size: 13px; line-height: 1.45; }
	.note.warn { background: var(--ws); color: var(--wn); }
	.note.info { background: var(--as); color: var(--at); }
	.note.err { background: var(--es); color: var(--er); }
	.code { margin: 0; padding: 12px 14px; border-radius: 8px; background: var(--code); color: var(--code-tx); font-size: 12px; line-height: 1.6; overflow-x: auto; white-space: pre-wrap; word-break: break-word; }
	.code.stale { opacity: 0.6; }
	.primary { min-height: 40px; padding: 0 16px; border-radius: 8px; border: 0; background: var(--ac); color: var(--on); font: inherit; font-weight: 600; cursor: pointer; }
	.primary:disabled { opacity: 0.5; cursor: not-allowed; }
	.big { min-height: 44px; flex: 1; display: inline-flex; align-items: center; justify-content: center; text-decoration: none; }
	.big2 { flex: 2; min-height: 44px; }
</style>
