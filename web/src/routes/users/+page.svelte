<script>
	// NAS users and groups (design: Users.dc.html). Packrat's records are the
	// source of truth; it writes the Linux account and the Samba password.
	// Accounts already on the system can be adopted as they are. Every
	// change is a plan first; apply sends the reviewed plan's revision.
	import { onMount } from 'svelte';
	import { api } from '#lib/api.js';
	import WebDAVPasswords from '#lib/WebDAVPasswords.svelte';
	import UserSpace from '#lib/UserSpace.svelte';
	import { bytes } from '#lib/format.js';

	let ov = $state({ users: [], groups: [], samba: false }), error = $state(''), mode = $state('read-only');
	let sel = $state({ kind: 'user', name: '' }), panel = $state('view'); // view | newuser | newgroup | delete
	let plan = $state(null), planErr = $state(''), planning = $state(false), busy = $state(false), result = $state(null);
	let davCount = $state(0); // WebDAV passwords of the user shown
	let space = $state({}); // user → { used, limits } (ZFS shares)
	let form = $state(blank());
	let adoptPick = $state([]);
	let shareList = $state([]);

	function blank() {
		return { name: '', fullName: '', service: false, id: '', groups: [], members: [], smb: false, newPassword: false, pass: '', pass2: '', confirm: '',
			sftp: false, rsync: false, keyName: '', key: '', use: 'sftp', share: '', readOnly: false };
	}

	async function load() {
		try {
			const [r, a, sh] = await Promise.all([api.accounts(), api.authState(), api.shares().catch(() => ({ shares: [] }))]);
			ov = r; mode = a.mode; error = ''; shareList = sh.shares;
			api.quotaTotals().then((t) => (space = t)).catch(() => (space = {}));
			const all = sel.kind === 'user' ? r.users : r.groups;
			if (!all.some((x) => x.name === sel.name)) sel = { kind: 'user', name: (r.users.find((u) => u.managed) ?? r.users[0])?.name ?? '' };
			adoptPick = adoptPick.filter((n) => r.users.some((u) => u.name === n && !u.managed));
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
	const managedUsers = $derived(ov.users.filter((u) => u.managed));
	const foundUsers = $derived(ov.users.filter((u) => !u.managed));
	const managedGroups = $derived(ov.groups.filter((g) => g.managed));
	const curUser = $derived(sel.kind === 'user' ? ov.users.find((u) => u.name === sel.name) : null);
	const curGroup = $derived(sel.kind === 'group' ? ov.groups.find((g) => g.name === sel.name) : null);
	const mine = (list) => list.filter((n) => managedGroups.some((g) => g.name === n));

	// The edit form starts from the selected account.
	function reset() {
		const f = blank();
		if (curUser) Object.assign(f, { fullName: curUser.full_name, service: curUser.service, groups: mine(curUser.groups), smb: curUser.smb, sftp: curUser.sftp, rsync: curUser.rsync });
		if (curGroup) f.members = curGroup.members.filter((m) => managedUsers.some((u) => u.name === m));
		form = f; result = null;
	}
	function pick(kind, name) { sel = { kind, name }; panel = 'view'; reset(); }
	function open(p) {
		panel = p; result = null;
		form = blank();
	}
	function addKey() {
		reset(); panel = 'addkey';
		form.share = shareList.find((s) => s.rsync?.on)?.name ?? shareList[0]?.name ?? '';
	}
	function removeKey(name) { reset(); form.keyName = name; panel = 'removekey'; }
	const toggle = (list, v) => (list.includes(v) ? list.filter((x) => x !== v) : [...list, v]);
	const same = (a, b) => a.length === b.length && a.every((x) => b.includes(x));

	// Live plan for what is on screen.
	function request() {
		if (panel === 'newuser') {
			if (!form.name) return null;
			const q = { kind: 'user', action: 'create', name: form.name.trim(), full_name: form.fullName, service: form.service, groups: form.groups, smb: form.smb };
			if (form.id) q.id = Number(form.id);
			return q;
		}
		if (panel === 'newgroup') {
			if (!form.name) return null;
			const q = { kind: 'group', action: 'create', name: form.name.trim(), members: form.members };
			if (form.id) q.id = Number(form.id);
			return q;
		}
		if (panel === 'delete') return { kind: sel.kind, action: 'delete', name: sel.name };
		if (panel === 'unmanage') return { kind: sel.kind, action: 'unmanage', name: sel.name };
		if (panel === 'adopt') return adoptPick.length ? { kind: 'user', action: 'adopt', names: [...adoptPick] } : null;
		if (panel === 'adoptgroup') return { kind: 'group', action: 'adopt', name: sel.name };
		if (panel === 'addkey') {
			if (!form.keyName.trim() || !form.key.trim()) return null;
			const k = { name: form.keyName.trim(), key: form.key.trim(), use: form.use };
			if (form.use === 'rsync') Object.assign(k, { share: form.share, read_only: form.readOnly });
			return { kind: 'user', action: 'set', name: sel.name, add_key: k };
		}
		if (panel === 'removekey') return { kind: 'user', action: 'set', name: sel.name, remove_key: form.keyName };
		if (curUser?.managed && curUser.state === 'ok') {
			const q = { kind: 'user', action: 'set', name: sel.name };
			if (form.fullName.trim() !== curUser.full_name) q.full_name = form.fullName;
			if (!same(form.groups, mine(curUser.groups))) q.groups = form.groups;
			if (form.smb !== curUser.smb) q.smb = form.smb;
			if (form.service !== curUser.service) q.service = form.service;
			if (form.sftp !== curUser.sftp) q.sftp = form.sftp;
			if (form.rsync !== curUser.rsync) q.rsync = form.rsync;
			if (form.newPassword && form.smb) q.new_password = true;
			return Object.keys(q).length > 3 ? q : null;
		}
		if (curGroup?.managed && curGroup.state === 'ok') {
			const have = curGroup.members.filter((m) => managedUsers.some((u) => u.name === m));
			return same(form.members, have) ? null : { kind: 'group', action: 'set', name: sel.name, members: form.members };
		}
		return null;
	}
	let timer, seq = 0, planned = null;
	$effect(() => {
		const q = request();
		clearTimeout(timer);
		if (!q) { seq++; plan = null; planned = null; planErr = ''; planning = false; return; }
		const n = ++seq;
		planning = true;
		timer = setTimeout(async () => {
			try { const p = await api.planAccount(q); if (n === seq) { plan = p; planned = q; planErr = ''; } }
			catch (e) { if (n === seq) { plan = null; planned = null; planErr = e.message; } }
			if (n === seq) planning = false;
		}, 250);
		return () => clearTimeout(timer);
	});

	const passOk = $derived(!plan?.needs_password || (form.pass.length >= 8 && form.pass === form.pass2));
	const typedOk = $derived(!(panel === 'delete' && sel.kind === 'user') || form.confirm === sel.name);
	const canApply = $derived(!readOnly && plan && planned && !planning && !busy && passOk && typedOk);

	async function apply() {
		busy = true; result = null;
		const q = { ...planned, revision: plan.revision };
		if (plan.needs_password) q.password = form.pass;
		if (panel === 'delete') q.confirm = form.confirm;
		try {
			const r = await api.applyAccount(q);
			if (r.ok) {
				if (panel === 'newuser' || panel === 'newgroup') sel = { kind: q.kind, name: q.name };
				if (panel === 'adopt') { sel = { kind: 'user', name: q.names[0] }; adoptPick = []; }
				panel = 'view'; plan = null;
				await load();
			}
			result = r;
		} catch (e) { result = { ok: false, log: [], error: e.message }; }
		busy = false;
	}
	function cancel() { panel = 'view'; plan = null; reset(); }

	const applyLabel = $derived.by(() => {
		if (busy) return 'Working…';
		switch (panel) {
			case 'newuser': return `Create ${form.name || 'user'}`;
			case 'newgroup': return `Create group ${form.name || ''}`.trim();
			case 'delete': return `Delete ${sel.name}`;
			case 'unmanage': return `Stop managing ${sel.name}`;
			case 'adopt': return `Adopt ${adoptPick.length} ${adoptPick.length === 1 ? 'user' : 'users'}`;
			case 'adoptgroup': return `Adopt ${sel.name}`;
			case 'addkey': return 'Add key';
			case 'removekey': return `Remove ${form.keyName}`;
		}
		return 'Save changes';
	});
	const initial = (n) => (n?.[0] ?? '?').toUpperCase();
	const role = (u) => (u.service ? 'Service account' : 'Person') + ` · UID ${u.uid}` + (u.adopted ? ' · adopted' : '');
	const stateNote = { missing: 'Missing on this system', changed: 'UID changed outside Packrat' };
	const signIns = (u) => [u.smb && 'SMB', u.sftp && 'SFTP', u.rsync && 'rsync', u.webdav > 0 && 'WebDAV'].filter(Boolean);
	const allows = (k) => (k.use === 'sftp' ? 'SFTP' : `rsync in ${k.share}${k.ro || k.read_only ? ', read-only' : ''}`);
	const short = (fp) => (fp ? fp.slice(0, 17) + '…' : '');
</script>

<div class="page">
	<header class="row" style="align-items: center">
		<div style="flex: 1 1 400px">
			<h1>Users &amp; groups</h1>
			<p class="muted" style="margin: 6px 0 0">One account works for SMB, NFS (by UID), SFTP, rsync and WebDAV.</p>
		</div>
		<div class="row" style="gap: 8px">
			<button class="btn" disabled={readOnly} title={readOnly ? 'Read-only mode: switch to managing to add groups' : ''} onclick={() => open('newgroup')}>New group</button>
			<button class="primary" disabled={readOnly} title={readOnly ? 'Read-only mode: switch to managing to add users' : ''} onclick={() => open('newuser')}>New user</button>
		</div>
	</header>

	{#if error}<div class="banner err" role="alert">{error}</div>{/if}
	{#if readOnly}<p class="note info">Read-only mode: you can look around and see every plan; switch to managing to change users and groups.</p>{/if}
	{#if !ov.samba && ov.users.length}<p class="note warn">Samba isn't installed, so users can't get SMB access yet.</p>{/if}

	<div class="cols">
		<section aria-labelledby="ul-h" class="card list">
			<h2 id="ul-h">Users</h2>
			{#if managedUsers.length}
				<div class="tablewrap"><table>
					<thead><tr><th>User</th><th>Groups</th><th>Signs in with</th><th>Space</th></tr></thead>
					<tbody>
						{#each managedUsers as u (u.name)}
							<tr class:on={sel.kind === 'user' && sel.name === u.name}>
								<td>
									<button class="who" aria-pressed={sel.kind === 'user' && sel.name === u.name} onclick={() => pick('user', u.name)}>
										<span class="avatar" class:svc={u.service}>{initial(u.name)}</span>
										<span class="col"><strong>{u.name}</strong><span class="mono small muted">uid {u.uid}{u.service ? ' · service' : ''}</span></span>
									</button>
								</td>
								<td style="color: var(--t2)">{u.groups.length ? u.groups.join(', ') : '—'}{#if u.state !== 'ok'} <span class="pill warn">{stateNote[u.state]}</span>{/if}</td>
								<td>{#each signIns(u) as s (s)}<span class="pill ok">{s}</span> {:else}<span class="pill">None</span>{/each}</td>
								<td class="small" style="color: var(--t2); white-space: nowrap">{space[u.name]?.used ? bytes(space[u.name].used) : '—'}{space[u.name]?.limits ? ` · ${space[u.name].limits} ${space[u.name].limits === 1 ? 'limit' : 'limits'}` : ''}</td>
							</tr>
						{/each}
					</tbody>
				</table></div>
			{:else}
				<p class="small muted">Packrat doesn't manage any users yet. Create one, or adopt the accounts already on this system below.</p>
			{/if}

			<h2 style="margin-top: 20px">Groups</h2>
			<div class="row" style="gap: 8px">
				{#each managedGroups as g (g.name)}
					<button class="gchip" aria-pressed={sel.kind === 'group' && sel.name === g.name} onclick={() => pick('group', g.name)}><strong>{g.name}</strong> <span class="muted">{g.members.length} {g.members.length === 1 ? 'member' : 'members'}</span></button>
				{:else}<p class="small muted" style="margin: 0">No groups yet.</p>{/each}
			</div>

			{#if foundUsers.length || ov.groups.some((g) => !g.managed)}
				<h2 style="margin-top: 20px">Found on this system</h2>
				<p class="small muted" style="margin: 0 0 8px">Accounts made before Packrat. Packrat shows them but doesn't change them until you adopt them; they keep their UID, home, files and passwords.</p>
				{#each foundUsers as u (u.name)}
					<div class="found">
						<input type="checkbox" aria-label="Adopt {u.name}" checked={adoptPick.includes(u.name)} onchange={() => { adoptPick = toggle(adoptPick, u.name); if (panel !== 'adopt' && adoptPick.length) panel = 'adopt'; }} />
						<button class="who" aria-pressed={sel.kind === 'user' && sel.name === u.name} onclick={() => pick('user', u.name)}>
							<span class="avatar svc">{initial(u.name)}</span>
							<span class="col"><strong>{u.name}</strong><span class="mono small muted">uid {u.uid} · {u.home}{u.smb ? ' · Samba password' : ''}</span></span>
						</button>
					</div>
				{/each}
				{#each ov.groups.filter((g) => !g.managed) as g (g.name)}
					<div class="found">
						<span style="width: 16px"></span>
						<button class="who" aria-pressed={sel.kind === 'group' && sel.name === g.name} onclick={() => pick('group', g.name)}>
							<span class="col"><strong>group {g.name}</strong><span class="mono small muted">gid {g.gid} · {g.members.length ? g.members.join(', ') : 'no members'}</span></span>
						</button>
					</div>
				{/each}
				{#if foundUsers.length}
					<button class="btn" style="margin-top: 10px" disabled={!adoptPick.length} onclick={() => (panel = 'adopt')}>Adopt {adoptPick.length || ''} {adoptPick.length === 1 ? 'user' : 'users'}</button>
				{/if}
			{/if}
		</section>

		<aside aria-labelledby="ud-h" class="card detail">
			{#if panel === 'newuser'}
				<h2 id="ud-h">New user</h2>
				<div class="fields">
					<label>Name<input class="mono" bind:value={form.name} spellcheck="false" autocomplete="off" placeholder="e.g. sam" /></label>
					<label>Full name (optional)<input bind:value={form.fullName} autocomplete="off" /></label>
				</div>
				<div class="seg" role="group" aria-label="Kind">
					<button aria-pressed={!form.service} onclick={() => (form.service = false)}>Person</button>
					<button aria-pressed={form.service} onclick={() => (form.service = true)}>Service account</button>
				</div>
				<label class="fl">UID <span class="small">empty: the next free one ({form.service ? ov.next_service_uid : ov.next_uid}). Use the same number as on your other computers for NFS.</span>
					<input class="mono" inputmode="numeric" bind:value={form.id} placeholder={String(form.service ? ov.next_service_uid : ov.next_uid)} />
				</label>
				{#if managedGroups.length}
					<div>
						<h3>Groups</h3>
						<div class="row" style="gap: 6px">{#each managedGroups as g (g.name)}<button class="chip" aria-pressed={form.groups.includes(g.name)} onclick={() => (form.groups = toggle(form.groups, g.name))}>{g.name}</button>{/each}</div>
					</div>
				{/if}
				<label class="check"><input type="checkbox" bind:checked={form.smb} disabled={!ov.samba} /> SMB access (a Samba password)</label>
			{:else if panel === 'newgroup'}
				<h2 id="ud-h">New group</h2>
				<div class="fields">
					<label>Name<input class="mono" bind:value={form.name} spellcheck="false" autocomplete="off" placeholder="e.g. family" /></label>
					<label>GID (empty: {ov.next_gid})<input class="mono" inputmode="numeric" bind:value={form.id} placeholder={String(ov.next_gid)} /></label>
				</div>
				{#if managedUsers.length}
					<div>
						<h3>Members</h3>
						<div class="row" style="gap: 6px">{#each managedUsers as u (u.name)}<button class="chip" aria-pressed={form.members.includes(u.name)} onclick={() => (form.members = toggle(form.members, u.name))}>{u.name}</button>{/each}</div>
					</div>
				{/if}
			{:else if panel === 'adopt'}
				<h2 id="ud-h">Adopt {adoptPick.length} {adoptPick.length === 1 ? 'user' : 'users'}</h2>
				<p class="lead">Packrat records {adoptPick.join(', ') || 'the ticked accounts'} in its own settings and manages {adoptPick.length === 1 ? 'it' : 'them'} from then on.</p>
			{:else if curUser}
				<div class="head">
					<span class="avatar lg" class:svc={curUser.service}>{initial(curUser.name)}</span>
					<div><h2 id="ud-h" style="margin: 0">{curUser.name}</h2><div class="small muted">{curUser.managed ? role(curUser) : `Found on this system · UID ${curUser.uid}`}</div></div>
				</div>
				{#if curUser.state !== 'ok'}<p class="note warn">{stateNote[curUser.state]}.</p>{/if}
				{#if !curUser.managed}
					<dl>
						<dt>Full name</dt><dd>{curUser.full_name || '—'}</dd>
						<dt>Home</dt><dd class="mono">{curUser.home}</dd>
						<dt>Groups</dt><dd>{curUser.groups.join(', ') || '—'}</dd>
						<dt>SMB</dt><dd>{curUser.smb ? 'Has a Samba password' : 'No Samba password'}</dd>
					</dl>
					{#if panel === 'view'}<button class="btn" onclick={() => { adoptPick = [curUser.name]; panel = 'adopt'; }}>Adopt {curUser.name}…</button>{/if}
				{:else if panel === 'view'}
					<div class="fields">
						<label>Full name<input bind:value={form.fullName} disabled={readOnly || curUser.state !== 'ok'} autocomplete="off" /></label>
					</div>
					<div class="seg" role="group" aria-label="Kind">
						<button aria-pressed={!form.service} disabled={readOnly} onclick={() => (form.service = false)}>Person</button>
						<button aria-pressed={form.service} disabled={readOnly} onclick={() => (form.service = true)}>Service account</button>
					</div>
					<section aria-labelledby="ug-h">
						<h3 id="ug-h">Groups</h3>
						{#if managedGroups.length}
							<div class="row" style="gap: 6px">{#each managedGroups as g (g.name)}<button class="chip" aria-pressed={form.groups.includes(g.name)} disabled={readOnly} onclick={() => (form.groups = toggle(form.groups, g.name))}>{g.name}</button>{/each}</div>
						{:else}<p class="small muted" style="margin: 0">No Packrat groups yet.</p>{/if}
						{#if curUser.groups.some((g) => !managedGroups.some((m) => m.name === g))}<p class="small muted">Also in {curUser.groups.filter((g) => !managedGroups.some((m) => m.name === g)).join(', ')} (not managed by Packrat; left alone).</p>{/if}
					</section>
					<section aria-labelledby="us-h">
						<h3 id="us-h">Can sign in with</h3>
						<label class="check"><input type="checkbox" bind:checked={form.smb} disabled={readOnly || !ov.samba} /> SMB <span class="small muted">with an SMB password</span></label>
						{#if form.smb && curUser.smb}<label class="check sub"><input type="checkbox" bind:checked={form.newPassword} disabled={readOnly} /> Give a new SMB password</label>{/if}
						<label class="check"><input type="checkbox" bind:checked={form.sftp} disabled={readOnly} /> SFTP <span class="small muted">with an SSH key</span></label>
						<label class="check"><input type="checkbox" bind:checked={form.rsync} disabled={readOnly} /> rsync over SSH <span class="small muted">with a key for one share</span></label>
						<label class="check"><input type="checkbox" checked={davCount > 0} disabled /> WebDAV <span class="small muted">with a WebDAV password, one per device (below)</span></label>
					</section>
					<section aria-labelledby="uk-h">
						<div class="row" style="align-items: center; margin-bottom: 8px">
							<h3 id="uk-h" style="margin: 0; flex: 1">SSH keys</h3>
							<button class="btn" disabled={readOnly} onclick={addKey}>Add key</button>
						</div>
						{#each curUser.keys as k (k.name)}
							<div class="key">
								<span class="col" style="flex: 1; min-width: 0">
									<span><strong class="mono">{k.name}</strong> <span class="small muted">{k.type.replace('ssh-', '')} · {allows(k)}{k.added ? ` · added ${k.added}` : ''}</span></span>
									<span class="mono small muted" title={k.fingerprint}>{short(k.fingerprint)}</span>
									{#if !k.works}<span class="small" style="color: var(--wn)">Off: {k.why}</span>{/if}
								</span>
								<button class="btn" disabled={readOnly} aria-label="Remove the key {k.name}" onclick={() => removeKey(k.name)}>Remove</button>
							</div>
						{:else}<p class="small muted" style="margin: 0">No keys. SFTP and rsync sign in with keys only.</p>{/each}
					</section>
					<UserSpace user={curUser.name} {readOnly} onchange={() => api.quotaTotals().then((t) => (space = t)).catch(() => (space = {}))} />
					<WebDAVPasswords user={curUser.name} {readOnly} bind:count={davCount} />
					<div class="row" style="gap: 8px">
						<button class="btn" disabled={readOnly} onclick={() => (panel = 'unmanage')}>Stop managing…</button>
						{#if curUser.state === 'ok'}<button class="btn danger spacer" disabled={readOnly} onclick={() => (panel = 'delete')}>Delete…</button>{/if}
					</div>
				{:else if panel === 'delete'}
					<p class="lead"><strong style="color: var(--er)">Delete the account {curUser.name}?</strong> They can no longer sign in to anything. Their files stay, owned by UID {curUser.uid}.</p>
					<label class="fl"><span>Type <span class="mono">{curUser.name}</span> to confirm</span><input class="mono danger-in" bind:value={form.confirm} spellcheck="false" autocomplete="off" aria-label="Type the user name to confirm" /></label>
				{:else if panel === 'addkey'}
					<h3 style="margin: 0">Add an SSH key for {curUser.name}</h3>
					<div class="fields">
						<label>Name<input class="mono" bind:value={form.keyName} spellcheck="false" autocomplete="off" placeholder="e.g. laptop" /></label>
					</div>
					<label class="fl">Public key <span class="small">the line from the .pub file, such as ~/.ssh/id_ed25519.pub</span>
						<textarea class="mono" rows="3" bind:value={form.key} spellcheck="false" placeholder="ssh-ed25519 AAAA… you@laptop"></textarea>
					</label>
					<div class="seg" role="group" aria-label="What the key allows">
						<button aria-pressed={form.use === 'sftp'} onclick={() => (form.use = 'sftp')}>SFTP</button>
						<button aria-pressed={form.use === 'rsync'} onclick={() => (form.use = 'rsync')}>rsync in one share</button>
					</div>
					{#if form.use === 'rsync'}
						<label class="fl">Share
							<select bind:value={form.share}>{#each shareList as s (s.name)}<option value={s.name}>{s.name}{s.rsync?.on ? '' : ' (rsync off)'}</option>{/each}</select>
						</label>
						<label class="check"><input type="checkbox" bind:checked={form.readOnly} /> Read-only <span class="small muted">(always, if {curUser.name} can only read the share)</span></label>
					{/if}
					<p class="small muted" style="margin: 0">Each key only allows {form.use === 'sftp' ? 'SFTP: no shell, no forwarding' : 'rsync inside that share: no shell, no other folders'}. Packrat adds the limits itself.</p>
				{:else if panel === 'removekey'}
					<p class="lead">Remove the key <strong class="mono">{form.keyName}</strong>? Whoever holds it can no longer sign in as {curUser.name}.</p>
				{:else if panel === 'unmanage'}
					<p class="lead">Packrat forgets {curUser.name}. The account, its files and its passwords stay exactly as they are, and it shows up under “Found on this system” again.</p>
				{/if}
			{:else if curGroup}
				<h2 id="ud-h">Group {curGroup.name}</h2>
				<div class="small muted">GID {curGroup.gid}{curGroup.adopted ? ' · adopted' : ''}{curGroup.managed ? '' : ' · found on this system'}</div>
				{#if curGroup.state !== 'ok'}<p class="note warn">{stateNote[curGroup.state] ?? curGroup.state}.</p>{/if}
				{#if !curGroup.managed}
					<p class="small">Members: {curGroup.members.join(', ') || 'none'}</p>
					{#if panel === 'view'}<button class="btn" onclick={() => (panel = 'adoptgroup')}>Adopt group {curGroup.name}…</button>{/if}
				{:else if panel === 'view'}
					<section aria-labelledby="gm-h">
						<h3 id="gm-h">Members</h3>
						{#if managedUsers.length}
							<div class="row" style="gap: 6px">{#each managedUsers as u (u.name)}<button class="chip" aria-pressed={form.members.includes(u.name)} disabled={readOnly} onclick={() => (form.members = toggle(form.members, u.name))}>{u.name}</button>{/each}</div>
						{:else}<p class="small muted" style="margin: 0">No Packrat users yet.</p>{/if}
						{#if curGroup.members.some((m) => !managedUsers.some((u) => u.name === m))}<p class="small muted">Also {curGroup.members.filter((m) => !managedUsers.some((u) => u.name === m)).join(', ')} (not managed by Packrat; left alone).</p>{/if}
					</section>
					<div class="row" style="gap: 8px">
						<button class="btn" disabled={readOnly} onclick={() => (panel = 'unmanage')}>Stop managing…</button>
						{#if curGroup.state === 'ok'}<button class="btn danger spacer" disabled={readOnly} onclick={() => (panel = 'delete')}>Delete…</button>{/if}
					</div>
				{:else if panel === 'delete'}
					<p class="lead"><strong style="color: var(--er)">Delete the group {curGroup.name}?</strong> Members lose what the group gave them. Files owned by the group stay.</p>
				{:else if panel === 'unmanage'}
					<p class="lead">Packrat forgets the group {curGroup.name}. The group and its members stay as they are.</p>
				{/if}
			{:else}
				<h2 id="ud-h">No user selected</h2>
				<p class="small muted">Pick a user or a group, or create one.</p>
			{/if}

			{#if plan?.needs_password}
				<div class="fields">
					<label>SMB password (8+ characters)<input type="password" autocomplete="new-password" bind:value={form.pass} /></label>
					<label>Repeat it<input type="password" autocomplete="new-password" bind:value={form.pass2} /></label>
				</div>
				{#if form.pass2 && form.pass !== form.pass2}<p class="note err">The passwords don't match.</p>{/if}
			{/if}
			{#if planErr}<p class="note err">{planErr}</p>{/if}
			{#each plan?.warnings ?? [] as w, i (i)}<p class="note warn">{w}</p>{/each}
			{#each plan?.notes ?? [] as w, i (i)}<p class="note info">{w}</p>{/each}
			{#if plan}
				<div>
					<div class="small muted" style="margin-bottom: 6px">What Packrat will {plan.commands.length ? 'run' : 'record'}</div>
					<pre class="mono code" class:stale={planning}>{[...plan.commands, ...(plan.files ?? []).flatMap((f) => [`~ ${f.path}`, ...f.diff.map((l) => '  ' + l)]), ...(plan.commands.length || plan.files?.length ? plan.records.map((r) => '# record ' + r) : plan.records)].join('\n')}</pre>
					<div class="mono small muted" style="margin-top: 8px">Same thing from a terminal: <span style="color: var(--tx)">{plan.pkr}</span></div>
				</div>
			{/if}
			{#if result}
				<div class="note {result.ok ? 'info' : 'err'}" role="status">
					<strong>{result.ok ? 'Done.' : `Failed: ${result.error}`}</strong>
					{#each result.log ?? [] as l, i (i)}<div class="mono small">{l}</div>{/each}
				</div>
			{/if}
			{#if panel !== 'view' || plan}
				<div class="row" style="gap: 8px">
					<button class="btn big" onclick={cancel}>{panel === 'delete' ? 'Keep it' : 'Cancel'}</button>
					<button class="primary big2" class:danger-btn={panel === 'delete'} disabled={!canApply} onclick={apply}>{applyLabel}</button>
				</div>
			{/if}
		</aside>
	</div>
</div>

<style>
	h1 { margin: 0; font-size: 28px; font-weight: 700; letter-spacing: -0.02em; }
	h2 { margin: 0 0 8px; font-size: 16px; font-weight: 600; }
	h3 { margin: 0 0 8px; font-size: 14px; font-weight: 600; }
	.cols { display: flex; flex-wrap: wrap; gap: 20px; align-items: flex-start; }
	.list { flex: 3 1 520px; min-width: 0; }
	.detail { flex: 2 1 340px; min-width: 0; display: flex; flex-direction: column; gap: 16px; }
	tr.on { background: var(--as); box-shadow: inset 3px 0 0 var(--ac); }
	.who { display: flex; align-items: center; gap: 10px; min-height: 44px; padding: 0; border: 0; background: transparent; color: var(--tx); font: inherit; text-align: left; cursor: pointer; }
	.col { display: flex; flex-direction: column; }
	.avatar { width: 32px; height: 32px; flex: none; border-radius: 50%; display: grid; place-items: center; font-size: 12px; font-weight: 600; background: var(--as); color: var(--at); }
	.avatar.svc { background: var(--sb); color: var(--mu); }
	.head { display: flex; align-items: center; gap: 12px; }
	.detail .seg { align-self: flex-start; }
	.avatar.lg { width: 44px; height: 44px; font-size: 16px; font-weight: 700; }
	.pill { font-size: 12px; font-weight: 500; padding: 3px 8px; border-radius: 999px; color: var(--mu); background: var(--sb); }
	.pill.ok { color: var(--ok); background: var(--os); }
	.pill.warn { color: var(--wn); background: var(--ws); }
	.gchip { padding: 8px 12px; border-radius: 8px; border: 1px solid transparent; background: var(--sb); color: var(--tx); font: inherit; font-size: 13px; cursor: pointer; }
	.gchip[aria-pressed='true'] { border-color: var(--ac); background: var(--as); }
	.gchip strong { font-weight: 600; }
	.found { display: flex; align-items: center; gap: 10px; border-top: 1px solid var(--bd); }
	.found input { width: 16px; height: 16px; }
	.fields { display: grid; grid-template-columns: repeat(auto-fit, minmax(180px, 1fr)); gap: 12px; }
	.fields label, .fl { display: flex; flex-direction: column; gap: 6px; font-size: 12px; color: var(--mu); }
	.fields input, .fl > input { min-height: 40px; box-sizing: border-box; padding: 0 10px; border-radius: 8px; border: 1px solid var(--bd); background: var(--sf); color: var(--tx); font-size: 13px; }
		.check { display: flex; align-items: center; gap: 8px; min-height: 36px; font-size: 13px; }
	.check.sub { padding-left: 24px; }
	.key { display: flex; align-items: center; gap: 12px; padding: 10px 0; border-top: 1px solid var(--bd); }
	.fl textarea, .fl select { box-sizing: border-box; padding: 8px 10px; border-radius: 8px; border: 1px solid var(--bd); background: var(--sf); color: var(--tx); font-size: 12px; }
	.fl select { min-height: 40px; font-size: 13px; }
	.chip { min-height: 34px; padding: 0 12px; border-radius: 999px; border: 1px solid var(--bd); background: var(--sf); color: var(--t2); font: inherit; font-size: 13px; cursor: pointer; }
	.chip[aria-pressed='true'] { background: var(--as); color: var(--at); border-color: var(--ac); }
	dl { display: grid; grid-template-columns: auto 1fr; gap: 6px 16px; margin: 0; font-size: 13px; }
	dt { color: var(--mu); }
	dd { margin: 0; }
	.lead { margin: 0; color: var(--t2); line-height: 1.5; }
	.danger-in { border-color: var(--er) !important; min-height: 44px !important; font-size: 14px !important; }
	.note { margin: 0; padding: 10px 12px; border-radius: 8px; font-size: 13px; line-height: 1.45; }
	.note.warn { background: var(--ws); color: var(--wn); }
	.note.info { background: var(--as); color: var(--at); }
	.note.err { background: var(--es); color: var(--er); }
	.code { margin: 0; padding: 12px 14px; border-radius: 8px; background: var(--code); color: var(--code-tx); font-size: 12px; line-height: 1.6; overflow-x: auto; white-space: pre-wrap; word-break: break-word; }
	.code.stale { opacity: 0.6; }
	.primary { min-height: 40px; padding: 0 16px; border-radius: 8px; border: 0; background: var(--ac); color: var(--on); font: inherit; font-weight: 600; cursor: pointer; }
	.primary:disabled, .btn:disabled, .chip:disabled { opacity: 0.5; cursor: not-allowed; }
	.danger { color: var(--er); }
	.danger-btn { background: var(--es); color: var(--er); border: 1px solid var(--er); }
	.big { min-height: 44px; flex: 1; }
	.big2 { flex: 2; min-height: 44px; }
</style>
