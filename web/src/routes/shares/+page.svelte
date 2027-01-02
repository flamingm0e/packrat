<script>
	// Shares (design: Shares.dc.html): the list, a share's SMB and NFS tabs
	// with their settings and connect strings, and who can access it.
	// Every change is a plan first; apply sends the reviewed revision.
	import { page } from '$app/state';
	import { onMount } from 'svelte';
	import LogLink from '#lib/LogLink.svelte';
	import InsideAccess from '#lib/InsideAccess.svelte';
	import { api } from '#lib/api.js';
	import { bytes } from '#lib/format.js';
	// found in Samba's registry or an /etc/exports.d file (Cockpit File Sharing)
	const elsewhere = (f) => /registry|exports\.d/.test(f.where ?? '');

	let ov = $state({ shares: [], found: [], services: {}, host: '' }), acc = $state({ users: [], groups: [] });
	let error = $state(''), mode = $state('read-only'), sel = $state(''), tab = $state('smb'), confirmDelete = $state(false), unmanage = $state(false);
	let form = $state(null), plan = $state(null), planErr = $state(''), planning = $state(false), busy = $state(false), result = $state(null);

	async function load() {
		try {
			const [r, a, s] = await Promise.all([api.shares(), api.accounts(), api.authState()]);
			ov = r; acc = a; mode = s.mode; error = '';
			const want = page.url.searchParams.get('share');
			if (!r.shares.some((x) => x.name === sel)) sel = (want && r.shares.some((x) => x.name === want) ? want : r.shares[0]?.name) ?? '';
			reset();
		} catch (e) { error = e.message; }
	}
	onMount(load);
	$effect(() => {
		const on = (e) => { mode = e.detail; };
		window.addEventListener('packrat:mode', on);
		return () => window.removeEventListener('packrat:mode', on);
	});

	const readOnly = $derived(mode === 'read-only');
	const cur = $derived(ov.shares.find((s) => s.name === sel));
	const who = $derived([
		{ key: 'everyone', label: 'everyone', kind: 'all users' },
		// SMB guests (owner decision 2026-12-05): anyone on the network, no password
		{ key: 'guest', label: 'Guests (no password)', kind: 'anyone on the network, over SMB' },
		...acc.groups.filter((g) => g.managed).map((g) => ({ key: '@' + g.name, label: g.name, kind: `group · ${g.members.length} ${g.members.length === 1 ? 'member' : 'members'}` })),
		...acc.users.filter((u) => u.managed).map((u) => ({ key: u.name, label: u.name, kind: u.service ? 'service account' : 'user' }))
	]);

	function reset() {
		const s = ov.shares.find((x) => x.name === sel);
		form = s ? {
			access: { ...s.access }, smbOn: s.smb.on, nfsOn: s.nfs.on, rsyncOn: s.rsync.on, webdavOn: s.webdav, encryption: s.smb.encryption, macos: s.smb.macos,
			tm: s.smb.time_machine, tmLimit: s.smb.tm_limit ?? '',
			clients: s.nfs.clients.map((c) => ({ host: c.host, rw: c.rw })), newHost: ''
		} : null;
		confirmDelete = false; unmanage = false; result = null;
	}
	function pick(name) { sel = name; reset(); }
	// each user's space in the share, with their limit (ZFS; UsersQuotas.dc.html)
	let space = $state(null);
	$effect(() => { const n = sel; space = null; if (n) api.shareSpace(n).then((v) => { if (sel === n) space = v; }).catch(() => {}); });
	const useOf = (k) => space?.users?.find((u) => u.user === k);
	const usePct = (u) => (u.limit ? Math.min(100, Math.round((u.used * 100) / u.limit)) : 0);
	const lvl = (k) => form?.access[k] ?? 'none';
	function setLevel(k, v) { const a = { ...form.access }; if (v === 'none') delete a[k]; else a[k] = v; form.access = a; }
	const sameAccess = (a, b) => { const k = (m) => Object.entries(m).filter(([, v]) => v === 'r' || v === 'rw').sort().join(); return k(a) === k(b); };
	const sameClients = (a, b) => a.length === b.length && a.every((c, i) => c.host === b[i].host && c.rw === b[i].rw);

	function request() {
		if (unmanage) return { action: 'unmanage' };
		if (!cur || !form) return null;
		if (confirmDelete) return { action: 'delete', name: sel };
		const q = { action: 'set', name: sel };
		if (!sameAccess(form.access, cur.access)) q.access = { everyone: 'none', ...form.access };
		if (form.smbOn !== cur.smb.on) q.smb = form.smbOn;
		if (form.nfsOn !== cur.nfs.on) q.nfs = form.nfsOn;
		if (form.rsyncOn !== cur.rsync.on) q.rsync = form.rsyncOn;
		if (form.webdavOn !== cur.webdav) q.webdav = form.webdavOn;
		if (form.encryption !== cur.smb.encryption) q.encryption = form.encryption;
		if (form.macos !== cur.smb.macos) q.macos = form.macos;
		// Time Machine (Phase 10; SharesTimeMachine.dc.html)
		if (form.tm !== cur.smb.time_machine) q.time_machine = form.tm;
		const lim = (v) => v.toUpperCase().replace(/\s+/g, '').replace(/B$/, '');
		if (form.tm && lim(form.tmLimit) !== lim(cur.smb.tm_limit ?? '')) q.tm_limit = form.tmLimit.trim() || 'none';
		if (!sameClients(form.clients, cur.nfs.clients)) q.nfs_clients = form.clients;
		return Object.keys(q).length > 2 ? q : null;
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
	const canApply = $derived(!readOnly && plan && planned && !planning && !busy);
	async function apply() {
		busy = true; result = null;
		try {
			const r = await api.applyShare({ ...planned, revision: plan.revision });
			if (r.ok) { plan = null; unmanage = false; await load(); }
			result = r;
		} catch (e) { result = { ok: false, log: [], error: e.message }; }
		busy = false;
	}
	function addClient() {
		const h = form.newHost.trim();
		if (h && !form.clients.some((c) => c.host === h)) form.clients = [...form.clients, { host: h, rw: false }];
		form.newHost = '';
	}

	const TABS = [['smb', 'SMB'], ['nfs', 'NFS'], ['rsync', 'rsync'], ['webdav', 'WebDAV']];
	const TITLE = { smb: 'SMB', nfs: 'NFS', rsync: 'rsync over SSH', webdav: 'WebDAV' };
	const desc = {
		smb: 'Windows, macOS, phones and most media players. Users sign in with their SMB password.',
		nfs: 'Linux machines and media players on your network. NFS has no passwords: it trusts client addresses and user IDs.',
		rsync: 'Copy to or from the share with rsync, for example from a backup box. Each user signs in with an SSH key that only allows rsync inside this share.',
		webdav: 'Files over HTTPS: phone and tablet file apps, Finder and Windows Explorer from outside the house, and sync tools. Users sign in with a WebDAV password.'
	};
	const onKey = { smb: 'smbOn', nfs: 'nfsOn', rsync: 'rsyncOn', webdav: 'webdavOn' };
	const protos = (s) => [s.smb.on && 'SMB', s.nfs.on && 'NFS', s.rsync?.on && 'rsync', s.webdav && 'WebDAV'].filter(Boolean).join(' ') || 'off';
	// Packrat writes it; or it's not there yet (or holds only comments); or an
	// existing file (hand-written, or the distribution's sample) that Packrat
	// takes over, with a backup, at the first share
	const confState = (v) => (v.managed ? 'written by Packrat' : v.existing ? 'existing file (Packrat takes it over, with a backup, at the first share)' : 'none yet (Packrat writes it with the first share)');
	const svc = (k) => ov.services?.[k] ?? {};
	const levelText = { r: 'Read', rw: 'Read-write' };
</script>

<div class="page">
	<header class="row" style="align-items: center">
		<h1 style="flex: 1">Shares</h1>
		<a class="primary" href="/shares/new" aria-disabled={readOnly} class:off={readOnly} title={readOnly ? 'Read-only mode: you can still see the plan' : ''}>New share</a>
	</header>

	{#if error}<div class="banner err" role="alert">{error}</div>{/if}
	{#if ov.found.some((f) => !f.special)}
		<div class="note info row" role="status" style="gap: 12px">
			<span style="flex: 1">{svc('smb').managed || svc('nfs').managed ? 'Packrat keeps' : 'Samba and NFS on this system already serve'} <strong>{ov.found.filter((f) => !f.special).length} {ov.found.filter((f) => !f.special).length === 1 ? 'share' : 'shares'}</strong> {svc('smb').managed || svc('nfs').managed ? 'from before, as they were written' : ov.found.some((f) => elsewhere(f)) ? 'from smb.conf, Samba\'s registry and /etc/exports(.d) (Cockpit File Sharing keeps shares in the last two)' : 'from smb.conf and /etc/exports'}: {ov.found.filter((f) => !f.special).map((f) => f.name).join(', ')}. Packrat shows them but doesn't change them until you adopt them.</span>
			<a class="btn" href="/shares/adopt">Review and adopt…</a>
		</div>
	{/if}

	{#if !ov.shares.length}
		<section class="card" aria-labelledby="none-h">
			<h2 id="none-h">No shares yet</h2>
			<p class="muted">A share is a folder other devices can reach over SMB or NFS. <a href="/shares/new">Create the first one</a>{ov.found.some((f) => !f.special) ? ', or adopt the ones this system already serves' : ''}.</p>
		</section>
	{:else}
		<div class="cols">
			<nav aria-label="Shares" class="card list">
				{#each ov.shares as s (s.name)}
					<button class="item" aria-current={s.name === sel ? 'page' : undefined} onclick={() => pick(s.name)}>
						<span class="col"><span class="mono">{s.name}</span><span class="small muted">{s.source || s.path}</span></span>
						<span class="small muted spacer">{protos(s)}</span>
					</button>
				{/each}
			</nav>

			{#if cur && form}
				<div class="detail">
					<div class="row" style="align-items: flex-end">
						<div style="min-width: 0; flex: 1">
							<div class="mono small muted">{cur.path}{cur.dataset ? ' · dataset' : ''}</div>
							<h2 class="mono big-name">{cur.name}</h2>
						</div>
						<div class="row" style="gap: 24px">
							<div><div class="small muted">On</div><div class="figure">{cur.source || '—'}</div></div>
							<div><div class="small muted">Filesystem</div><div class="figure">{cur.fstype || '—'}</div></div>
						</div>
					</div>

					<section aria-label="Access protocols" class="card tabs">
						<div role="tablist" aria-label="Protocols" class="tablist">
							{#each TABS as [k, label] (k)}
								<button role="tab" aria-selected={tab === k} onclick={() => (tab = k)}>{label}<span class="dot" class:on={form[onKey[k]]}></span></button>
							{/each}
						</div>
						<div role="tabpanel" class="panel">
							<div class="half">
								<div class="row" style="gap: 12px">
									<h3 style="margin: 0; font-size: 18px">{TITLE[tab]}</h3>
									<button class="switch" aria-pressed={form[onKey[tab]]} aria-label="Enable {TITLE[tab]} for this share" disabled={readOnly}
										onclick={() => (form[onKey[tab]] = !form[onKey[tab]])}><span></span></button>
								</div>
								<p class="lead">{desc[tab]}</p>
								<div class="mono code">{cur.connect[tab].replace('    ', '\n')}</div>
								{#if tab === 'smb' || tab === 'nfs'}<p style="margin: 8px 0 0"><LogLink service={tab}>{tab === 'smb' ? 'Samba’s log' : 'The NFS server’s log'}</LogLink></p>{/if}
								{#if tab === 'smb' && cur.smb.as_written && !cur.smb.custom}<p class="small muted">Adopted as it was written. Changing a setting here lets Packrat write the section, keeping options it doesn't know.</p>{/if}
							</div>
							<dl class="half">
								{#if tab === 'smb'}
									<dt>Encryption</dt>
									<dd><select bind:value={form.encryption} disabled={readOnly || cur.smb.custom}>
										<option value="desired">Desired (when the device supports it)</option>
										<option value="required">Required</option>
										<option value="off">Off</option>
										{#if cur.smb.encryption === 'default'}<option value="default">Samba's default (as adopted)</option>{/if}
									</select></dd>
									<dt>macOS extras</dt>
									<dd><label class="check"><input type="checkbox" bind:checked={form.macos} disabled={readOnly || cur.smb.custom || form.tm} /> <span class="mono">vfs_fruit · streams_xattr</span>{form.tm ? ' (needed by Time Machine)' : ''}</label></dd>
									<dt>Time Machine</dt>
									<dd class="tm">
										<label class="check"><input type="checkbox" bind:checked={form.tm} disabled={readOnly || cur.smb.custom} onchange={() => { if (form.tm) form.macos = true; }} /> Macs can back up here</label>
										{#if form.tm}
											<label class="tmlimit">Size limit <input class="mono" placeholder="1T" bind:value={form.tmLimit} disabled={readOnly} aria-label="Time Machine size limit" /> <span class="small muted">1T, 500G; empty: the pool's free space</span></label>
											<span class="small" style="color: var(--t2); line-height: 1.5">The disk size Macs see, shared by every Mac backing up here. On the Mac: Time Machine › Add Backup Disk…, sign in with the SMB password, and turn on Encrypt backup.</span>
										{/if}
									</dd>
									{#if cur.smb.time_machine || form.tm}
										<dt>Announced</dt>
										<dd class="small">{ov.services.avahi?.active ? 'To Macs with Avahi (Bonjour): avahi-daemon running' : cur.smb.time_machine ? 'No: Avahi isn’t running, so Macs need the address (smb://…)' : 'Not yet: saving installs and starts Avahi, which tells Macs (Bonjour) that this share takes backups'}</dd>
									{/if}
									<dt>Protocol</dt><dd class="mono">SMB 2.1 or newer (all shares)</dd>
									{#if cur.smb.extra.length}<dt>Kept as written</dt><dd class="mono">{cur.smb.extra.join('\n')}</dd>{/if}
								{:else if tab === 'webdav'}
									<dt>Served by</dt><dd>Packrat itself, on the web UI's port: nothing to install</dd>
									<dt>Access</dt><dd class="small">As in <strong>Who can access</strong>: read or read-write per user, the same as SMB and Files. Files are made as the user who signs in.</dd>
									<dt>Signs in with</dt><dd class="small">The user's name and one of their <a href="/users">WebDAV passwords</a> (Users)</dd>
									<dt>Certificate</dt><dd class="small">Packrat's own. Windows Explorer won't open WebDAV with a certificate it doesn't trust: give it a name on the <a href="/network?show=px">reverse proxy</a>, or install Packrat's certificate on the PC.</dd>
								{:else if tab === 'rsync'}
									<dt>Keys</dt>
									<dd>
										{#each cur.rsync.keys as k (k.user + k.key)}
											<div class="small"><strong>{k.user}</strong> · <span class="mono">{k.key}</span> · {k.ro ? 'read-only' : 'read-write'}{#if !k.works} <span style="color: var(--wn)">(off: {k.why})</span>{/if}</div>
										{:else}<span class="small muted">No rsync keys yet. Add one on <a href="/users">Users</a>: SSH keys › Add key › rsync in one share.</span>{/each}
									</dd>
									<dt>Limited by</dt><dd class="mono">rrsync {cur.path}</dd>
									<dt>Access</dt><dd class="small">A key is read-only when its user can only read the share, or when it was added read-only.</dd>
								{:else}
									<dt>Version</dt><dd class="mono">NFSv4 (and v3)</dd>
									<dt>Clients</dt>
									<dd>
										{#each form.clients as c, i (c.host)}
											<div class="client">
												<span class="mono host">{c.host}</span>
												<div class="seg" role="group" aria-label="Access for {c.host}">
													<button aria-pressed={!c.rw} disabled={readOnly} onclick={() => (form.clients[i].rw = false)}>Read</button>
													<button aria-pressed={c.rw} disabled={readOnly} onclick={() => (form.clients[i].rw = true)}>Read-write</button>
												</div>
												<button class="x" aria-label="Remove {c.host}" disabled={readOnly} onclick={() => (form.clients = form.clients.filter((_, j) => j !== i))}>×</button>
											</div>
										{/each}
										<div class="client"><input class="mono" placeholder="192.168.1.0/24 or a host" bind:value={form.newHost} disabled={readOnly} onkeydown={(e) => e.key === 'Enter' && addClient()} /><button class="btn" disabled={readOnly || !form.newHost.trim()} onclick={addClient}>Add</button></div>
									</dd>
									<dt>Squash</dt><dd class="mono">root_squash</dd>
									<dt>Writes</dt><dd class="mono">sync</dd>
								{/if}
							</dl>
						</div>
					</section>

					<section aria-labelledby="perm-h" class="card">
						<h3 id="perm-h">Who can access</h3>
						{#if cur.smb.custom}
							<p class="note info">This share was adopted with Samba settings Packrat can't show as users and groups, so its section is kept exactly as written: <span class="mono">{cur.smb.who}</span>.</p>
							<pre class="mono code">{cur.smb.lines.map((l) => l.trim()).join('\n')}</pre>
						{:else}
						<p class="small muted" style="margin: 0 0 8px">Sets the SMB lists and the folder's permissions, which NFS follows too.</p>
						{#each who as w (w.key)}
							<div class="whorow">
								<span style="flex: 1">{w.label} <span class="small muted">{w.kind}</span></span>
								{#if useOf(w.key)}
									{@const u = useOf(w.key)}
									<span class="use"><span class="ubar"><span class:warn={usePct(u) >= 90} style="width: {u.limit ? usePct(u) : (u.used ? 2 : 0)}%"></span></span><span class="small" style="color: var(--t2)">{bytes(u.used)}{u.limit ? ` of ${bytes(u.limit)}` : ' · no limit'}</span></span>
								{/if}
								<div class="seg" role="group" aria-label="Access for {w.label}">
									{#each ['none', 'r', 'rw'] as v (v)}<button aria-pressed={lvl(w.key) === v} disabled={readOnly} onclick={() => setLevel(w.key, v)}>{v === 'none' ? 'None' : levelText[v]}</button>{/each}
								</div>
							</div>
						{/each}
						{#if space?.users?.length}<p class="small muted" style="margin: 8px 0 0">Limits are set per user on the <a href="/users">Users</a> page. Other accounts (apps, root) take {bytes(space.others)}.</p>{/if}
						{#if form.access.guest === 'r' || form.access.guest === 'rw'}<p class="note warn">Anyone who can reach the NAS can {form.access.guest === 'rw' ? 'read and change' : 'read'} these files over SMB without a password, and every signed-in user gets at least that too. Files guests make belong to nobody.</p>{/if}
						{#each Object.keys(form.access).filter((k) => !who.some((w) => w.key === k)) as k (k)}
							<div class="whorow"><span style="flex: 1">{k.replace(/^@/, '')} <span class="small muted">{k.startsWith('@') ? 'group' : 'user'} · not managed by Packrat</span></span><span class="pill">{levelText[form.access[k]]}</span><button class="btn" disabled={readOnly} onclick={() => setLevel(k, 'none')}>Remove</button></div>
						{/each}
						{#if cur.fstype !== 'fuse.rclone'}{#key cur.name}<InsideAccess name={cur.name} {readOnly} dirty={!sameAccess(form.access, cur.access)} />{/key}{/if}
						{/if}
					</section>

					{#if !plan && !confirmDelete}
						<div class="row"><button class="btn danger spacer" disabled={readOnly} onclick={() => (confirmDelete = true)}>Stop sharing…</button></div>
					{/if}
					{#if confirmDelete}<p class="note warn">Stop sharing <strong>{cur.name}</strong>? Clients can no longer reach it. {cur.dataset ? `The dataset ${cur.dataset}` : `The folder ${cur.path}`} and its files stay.</p>{/if}
					{#if planErr}<p class="note err">{planErr}</p>{/if}
					{#if plan && !unmanage}
						{#each plan.warnings ?? [] as w, i (i)}{#if !confirmDelete}<p class="note warn">{w}</p>{/if}{/each}
						{#each plan.notes ?? [] as w, i (i)}<p class="note info">{w}</p>{/each}
						{#if plan.inside?.length}<div class="note warn">{#each plan.inside as w, i (i)}<div>{w}</div>{/each}</div>{/if}
						<div>
							<div class="small muted" style="margin-bottom: 6px">What Packrat will run</div>
							<pre class="mono code" class:stale={planning}>{[...plan.commands, ...plan.files.flatMap((f) => [`~ ${f.path}${f.backup ? `   (backup: ${f.backup})` : ''}`, ...f.diff.map((l) => '  ' + l)])].join('\n')}</pre>
							<div class="mono small muted" style="margin-top: 8px">Same thing from a terminal: <span style="color: var(--tx)">{plan.pkr}</span></div>
						</div>
					{/if}
					{#if result}
						<div class="note {result.ok ? 'info' : 'err'}" role="status">
							<strong>{result.ok ? 'Done.' : `Failed: ${result.error}`}</strong>
							{#each result.log ?? [] as l, i (i)}<div class="mono small">{l}</div>{/each}
						</div>
					{/if}
					{#if (plan && !unmanage) || confirmDelete}
						<div class="row" style="gap: 8px">
							<button class="btn big" onclick={reset}>{confirmDelete ? 'Keep sharing' : 'Cancel'}</button>
							<button class="primary big2" class:danger-btn={confirmDelete} disabled={!canApply} onclick={apply}>{busy ? 'Working…' : confirmDelete ? `Stop sharing ${cur.name}` : 'Save changes'}</button>
						</div>
					{/if}
				</div>
			{/if}
		</div>
	{/if}

	{#if (svc('smb').managed || svc('nfs').managed) && !unmanage}
		<div class="row"><button class="btn spacer" disabled={readOnly} onclick={() => { unmanage = true; confirmDelete = false; result = null; }}>Stop managing shares…</button></div>
	{/if}
	{#if unmanage}
		<section class="card stack" aria-labelledby="um-h">
			<h2 id="um-h">Stop managing shares?</h2>
			<p class="lead">Packrat puts back the hand-written <span class="mono">smb.conf</span> and <span class="mono">/etc/exports</span> it backed up, and forgets its shares. Folders, datasets, files and permissions stay.</p>
			{#if planErr}<p class="note err">{planErr}</p>{/if}
			{#each plan?.warnings ?? [] as w, i (i)}<p class="note warn">{w}</p>{/each}
			{#each plan?.notes ?? [] as w, i (i)}<p class="note info">{w}</p>{/each}
			{#if plan}<pre class="mono code" class:stale={planning}>{[...plan.files.flatMap((f) => [`~ ${f.path}${f.backup ? `   (from ${f.backup})` : ''}`, ...f.diff.map((l) => '  ' + l)]), ...plan.commands].join('\n')}</pre>
				<div class="mono small muted">Same thing from a terminal: <span style="color: var(--tx)">{plan.pkr}</span></div>{/if}
			{#if result && !result.ok}<div class="note err" role="status"><strong>Failed: {result.error}</strong></div>{/if}
			<div class="row" style="gap: 8px">
				<button class="btn big" onclick={reset}>Keep managing</button>
				<button class="primary big2 danger-btn" disabled={!canApply} onclick={apply}>{busy ? 'Working…' : 'Stop managing shares'}</button>
			</div>
		</section>
	{/if}

	<p class="small muted">SMB: {svc('smb').installed ? (svc('smb').active ? 'running' : 'installed, not running') : 'not installed yet'} · <span class="mono">{svc('smb').config}</span> {confState(svc('smb'))}
		&nbsp;·&nbsp; NFS: {svc('nfs').installed ? (svc('nfs').active ? 'running' : 'installed, not running') : 'not installed yet'} · <span class="mono">{svc('nfs').config}</span> {confState(svc('nfs'))}</p>
</div>

<style>
	h1 { margin: 0; font-size: 28px; font-weight: 700; letter-spacing: -0.02em; }
	h2 { margin: 0 0 8px; font-size: 16px; font-weight: 600; }
	h3 { margin: 0 0 8px; font-size: 15px; font-weight: 600; }
	.cols { display: flex; flex-wrap: wrap; gap: 24px; align-items: flex-start; }
	.list { flex: 1 1 240px; min-width: 0; padding: 8px; display: flex; flex-direction: column; gap: 2px; }
	.item { display: flex; align-items: center; gap: 8px; min-height: 48px; padding: 6px 10px; border: 0; border-radius: 8px; font: inherit; color: var(--tx); background: transparent; cursor: pointer; text-align: left; }
	.item[aria-current='page'] { background: var(--as); box-shadow: inset 3px 0 0 var(--ac); }
	.col { display: flex; flex-direction: column; gap: 2px; min-width: 0; }
	.detail { flex: 4 1 600px; min-width: 0; display: flex; flex-direction: column; gap: 16px; }
	.big-name { margin: 6px 0 0; font-size: 26px; font-weight: 500; }
	.figure { font-size: 20px; font-weight: 700; }
	.tabs { padding: 0; overflow: hidden; }
	.tablist { display: flex; flex-wrap: wrap; gap: 4px; padding: 8px 8px 0; border-bottom: 1px solid var(--bd); background: var(--sb); }
	.tablist button { display: flex; align-items: center; gap: 8px; min-height: 44px; padding: 0 16px; border: 0; border-radius: 8px 8px 0 0; font: inherit; cursor: pointer; background: transparent; color: var(--mu); }
	.tablist button[aria-selected='true'] { background: var(--sf); color: var(--tx); font-weight: 600; box-shadow: inset 0 -2px 0 var(--ac); }
	.dot { width: 7px; height: 7px; border-radius: 50%; background: var(--pa); }
	.dot.on { background: var(--ok); }
	.panel { padding: 24px; display: flex; flex-wrap: wrap; gap: 24px; }
	.half { flex: 1 1 300px; min-width: 0; display: flex; flex-direction: column; gap: 12px; }
	dl.half { display: grid; grid-template-columns: max-content minmax(0, 1fr); gap: 0; margin: 0; font-size: 13px; align-content: start; }
	dt { padding: 10px 12px 10px 0; color: var(--mu); border-top: 1px solid var(--bd); }
	dd { margin: 0; padding: 8px 0; border-top: 1px solid var(--bd); white-space: pre-wrap; min-width: 0; }
	.seg button { white-space: nowrap; }
	dd select, .client input { min-height: 34px; padding: 0 8px; border-radius: 8px; border: 1px solid var(--bd); background: var(--sf); color: var(--tx); font: inherit; font-size: 13px; }
	.client { display: flex; align-items: center; gap: 8px; padding: 3px 0; }
	.client .host { flex: 1; min-width: 0; overflow: hidden; text-overflow: ellipsis; }
	.client input { flex: 1; min-width: 0; }
	.x { min-width: 32px; min-height: 32px; border: 0; background: transparent; color: var(--mu); font-size: 18px; cursor: pointer; }
	.switch { width: 44px; height: 26px; flex: none; border-radius: 13px; border: 0; padding: 3px; cursor: pointer; display: flex; justify-content: flex-start; background: var(--pa); }
	.switch[aria-pressed='true'] { justify-content: flex-end; background: var(--ac); }
	.switch span { width: 20px; height: 20px; border-radius: 50%; background: var(--code-tx); box-shadow: var(--knob-shadow); }
	.switch:disabled { opacity: 0.5; cursor: not-allowed; }
	.lead { margin: 0; color: var(--t2); line-height: 1.5; }
	.whorow { display: flex; align-items: center; gap: 10px; padding: 8px 0; border-top: 1px solid var(--bd); flex-wrap: wrap; }
	.use { display: flex; flex-direction: column; gap: 4px; width: 200px; }
	.ubar { display: block; height: 6px; border-radius: 999px; background: var(--sb); overflow: hidden; }
	.ubar > span { display: block; height: 100%; border-radius: 999px; background: var(--ac); }
	.ubar > span.warn { background: var(--wn); }
	.pill { font-size: 12px; padding: 3px 8px; border-radius: 999px; background: var(--sb); color: var(--t2); }
	.check { display: flex; align-items: center; gap: 8px; }
	.tm { display: flex; flex-direction: column; gap: 10px; }
	.tmlimit { display: flex; align-items: center; gap: 8px; flex-wrap: wrap; font-weight: 500; }
	.tmlimit input { width: 90px; min-height: 40px; padding: 0 10px; border-radius: 8px; border: 1px solid var(--bd); background: var(--bg); color: var(--tx); font-size: 13px; }
	.note { margin: 0; padding: 10px 12px; border-radius: 8px; font-size: 13px; line-height: 1.45; }
	.note.warn { background: var(--ws); color: var(--wn); }
	.note.info { background: var(--as); color: var(--at); }
	.note.err { background: var(--es); color: var(--er); }
	.code { margin: 0; padding: 12px 14px; border-radius: 8px; background: var(--code); color: var(--code-tx); font-size: 12px; line-height: 1.6; overflow-x: auto; white-space: pre-wrap; word-break: break-word; }
	.code.stale { opacity: 0.6; }
	.primary { display: inline-flex; align-items: center; min-height: 40px; padding: 0 16px; border-radius: 8px; border: 0; background: var(--ac); color: var(--on); font: inherit; font-weight: 600; cursor: pointer; text-decoration: none; }
	.primary:hover { text-decoration: none; }
	.primary.off { opacity: 0.85; }
	.primary:disabled, .btn:disabled, .seg button:disabled { opacity: 0.5; cursor: not-allowed; }
	.danger { color: var(--er); }
	.danger-btn { background: var(--es); color: var(--er); border: 1px solid var(--er); }
	.big { min-height: 44px; flex: 1; }
	.big2 { flex: 2; min-height: 44px; justify-content: center; }
	.stack { display: flex; flex-direction: column; gap: 12px; }
</style>
