<script>
	// Overview › Apps (owner, 2026-12-13; design OverviewApps*.dc.html):
	// tiles for the Docker containers the admin picked and for shortcuts,
	// in groups, each with its app's icon (downloaded from dashboard-icons
	// when picked) or its initials. Nothing is added on its own: a
	// published port isn't always a web page.
	import { api } from './api.js';
	import Modal from './Modal.svelte';

	let list = $state(null), error = $state(''), q = $state(''), edit = $state(false), busy = $state(false), note = $state('');

	async function load() {
		try { list = await api.apps(); error = ''; } catch (e) { error = e.message; }
	}
	$effect(() => { load(); const t = setInterval(load, 30000); return () => clearInterval(t); });

	const apps = $derived(list?.apps ?? []);
	const groupNames = $derived([...new Set(apps.map((a) => a.group))]);
	const groups = $derived.by(() => {
		const s = q.trim().toLowerCase();
		return groupNames.map((g) => ({ name: g, apps: apps.filter((a) => a.group === g && (!s || `${a.name} ${a.description ?? ''} ${a.container ?? ''}`.toLowerCase().includes(s))) })).filter((g) => g.apps.length);
	});
	const initials = (n) => (n ?? '').split(/[\s\-_.]+/).filter(Boolean).map((w) => w[0]).join('').slice(0, 2).toUpperCase() || '?';
	// location.hostname keeps an IPv6 address's brackets: one pair, never two (#279)
	const host = () => { const h = (typeof location !== 'undefined' ? location.hostname : 'localhost').replace(/^\[|\]$/g, ''); return h.includes(':') ? `[${h}]` : h; };
	const urlOf = (a) => a.url || (a.port ? `${a.scheme || 'http'}://${host()}:${a.port}` : '#');
	const shown = (a) => a.url ? a.url.replace(/^https?:\/\//, '').replace(/\/$/, '') : `${host()}:${a.port}`;
	// icons that failed to load fall back to the initials
	let broken = $state({});

	async function act(fn) {
		busy = true; note = '';
		try { await fn(); await load(); } catch (e) { note = e.message; } finally { busy = false; }
	}

	// Edit layout: drag a tile onto another (desktop), or the arrows.
	let dragging = $state(null);
	function ids() { return apps.map((a) => a.id); }
	async function moveTo(id, targetId) {
		if (id === targetId) return;
		const a = apps.find((x) => x.id === id), t = apps.find((x) => x.id === targetId);
		await act(async () => {
			if (a.group !== t.group) await api.setApp({ id, group: t.group });
			const order = ids().filter((x) => x !== id);
			order.splice(order.indexOf(targetId), 0, id);
			await api.orderApps(order);
		});
	}
	async function step(id, d) {
		const g = apps.find((x) => x.id === id).group;
		const same = apps.filter((x) => x.group === g).map((x) => x.id);
		const i = same.indexOf(id), j = i + d;
		if (j < 0 || j >= same.length) return;
		const order = ids(), a = order.indexOf(id), b = order.indexOf(same[j]);
		[order[a], order[b]] = [order[b], order[a]];
		await act(() => api.orderApps(order));
	}
	let renaming = $state(null), renameTo = $state('');
	async function rename() {
		const from = renaming;
		await act(() => api.renameAppGroup(from, renameTo));
		renaming = null;
	}

	// Add from Docker
	let pickOpen = $state(false), cands = $state(null), candErr = $state(''), picked = $state({}), pickGroup = $state(''), showAll = $state(false), pickNotes = $state([]);
	async function openPick() {
		pickOpen = true; cands = null; candErr = ''; picked = {}; pickGroup = ''; pickNotes = [];
		try { cands = ((await api.appCandidates()).containers ?? []).map((c) => ({ ...c, ports: c.ports ?? [] })); } catch (e) { candErr = e.message; }
	}
	const tcp = (c) => c.ports.filter((p) => p.proto === 'tcp');
	const visible = $derived((cands ?? []).filter((c) => showAll || c.ports.length));
	const hiddenCount = $derived((cands ?? []).filter((c) => !c.ports.length).length);
	function toggle(c) {
		if (picked[c.container]) { const { [c.container]: _, ...rest } = picked; picked = rest; return; }
		const p = tcp(c).find((x) => x.web) ?? tcp(c)[0];
		picked = { ...picked, [c.container]: p?.port ?? 0 };
	}
	const nPicked = $derived(Object.keys(picked).length);
	const pickPkr = $derived.by(() => { const [c, p] = Object.entries(picked)[0] ?? []; return c ? `pkr apps add --container ${c} --port ${p}${pickGroup.trim() ? ` --group ${sq(pickGroup.trim())}` : ''}${nPicked > 1 ? `  (and ${nPicked - 1} more)` : ''}` : 'pkr apps add --container NAME --port PORT'; });
	async function addPicked() {
		busy = true; pickNotes = [];
		const notes = [];
		for (const [container, port] of Object.entries(picked)) {
			const c = cands.find((x) => x.container === container);
			const web = tcp(c).find((p) => p.port === port)?.web;
			try {
				const r = await api.addApp({ container, port, scheme: web || undefined, group: pickGroup.trim() || undefined });
				notes.push({ ok: true, text: `${r.app.name}: ${r.icon_note}` });
			} catch (e) { notes.push({ ok: false, text: `${container}: ${e.message}` }); }
		}
		busy = false;
		await load();
		if (notes.every((n) => n.ok)) { pickOpen = false; note = notes.map((n) => n.text).join(' '); } else pickNotes = notes;
	}

	// Add shortcut
	let scOpen = $state(false), sc = $state({}), scErr = $state('');
	// a shortcut can point at one of the reverse proxy's names (owner,
	// 2026-12-14): https://NAME, and a tile name from its first label
	const proxyNames = $derived(list?.proxy_names ?? []);
	const titled = (n) => { const w = n.split('.')[0].replace(/[-_]+/g, ' '); return w.charAt(0).toUpperCase() + w.slice(1); };
	function pickProxy(e, into) {
		const n = e.currentTarget.value;
		if (!n) return;
		into.url = `https://${n}`;
		if ('name' in into && !into.name.trim()) into.name = titled(n);
		e.currentTarget.value = '';
	}
	function openShortcut() { sc = { name: '', url: '', group: 'Shortcuts', description: '', icon: 'auto', iconName: '' }; scErr = ''; scOpen = true; }
	async function addShortcut(e) {
		e.preventDefault();
		busy = true; scErr = '';
		try {
			const r = await api.addApp({ name: sc.name, url: sc.url, group: sc.group, description: sc.description, icon: sc.icon === 'name' ? sc.iconName : sc.icon });
			scOpen = false; note = `${r.app.name}: ${r.icon_note}`;
			await load();
		} catch (err) { scErr = err.message; } finally { busy = false; }
	}

	// Edit a tile
	let edOpen = $state(false), ed = $state(null), edErr = $state(''), edFile = $state(null);
	function openEdit(a) {
		const opens = a.kind === 'shortcut' ? 'url' : a.url ? (a.proxy_names?.some((n) => `https://${n}` === a.url) ? `proxy:${a.url}` : 'custom') : `port:${a.port}`;
		ed = { a, name: a.name, group: a.group, description: a.description ?? '', url: a.url ?? '', opens, scheme: a.scheme || 'http', icon: 'keep', iconName: '' };
		edFile = null; edErr = ''; edOpen = true;
	}
	// the request Save sends, so the pkr command shown matches it (#281)
	function editReq() {
		const a = ed.a, req = { id: a.id };
		if (ed.name !== a.name) req.name = ed.name;
		if (ed.group !== a.group) req.group = ed.group;
		if (ed.description !== (a.description ?? '')) req.description = ed.description;
		if (a.kind === 'shortcut') { if (ed.url !== a.url) req.url = ed.url; }
		else if (ed.opens.startsWith('port:')) {
			const p = Number(ed.opens.slice(5));
			if (p !== a.port) req.port = p;
			if (ed.scheme !== a.scheme) req.scheme = ed.scheme;
			if (a.url) req.url = '';
		} else if (ed.opens.startsWith('proxy:')) { if (ed.opens.slice(6) !== a.url) req.url = ed.opens.slice(6); }
		else if (ed.url !== a.url) req.url = ed.url;
		if (ed.icon === 'auto' || ed.icon === 'letters') req.icon = ed.icon;
		if (ed.icon === 'name') req.icon = ed.iconName;
		return req;
	}
	// a value as the shell takes it: bare when safe, else in single quotes
	const sq = (v) => (/^[A-Za-z0-9._:/@+=-]+$/.test(String(v)) ? String(v) : `'${String(v).replace(/'/g, "'\\''")}'`);
	const flags = (req, order) => order.filter((k) => req[k] !== undefined).map((k) => `--${k} ${req[k] === '' ? '""' : sq(req[k])}`);
	const edPkr = $derived.by(() => {
		if (!ed) return '';
		const parts = [`pkr apps set ${ed.a.id}`, ...flags(editReq(), ['name', 'group', 'description', 'url', 'port', 'scheme', 'icon'])];
		if (ed.icon === 'upload') parts.push('--icon-file FILE');
		return parts.length > 1 ? parts.join(' ') : `${parts[0]}  (nothing changed yet)`;
	});
	const scPkr = $derived(['pkr apps add', sq(sc.name || 'NAME'), ...flags({ url: sc.url || 'URL', group: sc.group && sc.group !== 'Shortcuts' ? sc.group : undefined, description: sc.description || undefined, icon: sc.icon === 'name' ? sc.iconName || undefined : sc.icon === 'letters' ? 'letters' : undefined }, ['url', 'group', 'description', 'icon'])].join(' '));
	async function saveEdit(e) {
		e.preventDefault();
		const a = ed.a, req = editReq();
		busy = true; edErr = '';
		try {
			let r = null;
			if (Object.keys(req).length > 1) r = await api.setApp(req);
			if (ed.icon === 'upload' && edFile) r = await api.uploadAppIcon(a.id, edFile);
			edOpen = false; note = r?.icon_note ? `${r.app.name}: ${r.icon_note}` : '';
			broken = {};
			await load();
		} catch (err) { edErr = err.message; } finally { busy = false; }
	}
	async function removeApp(a) {
		await act(() => api.removeApp(a.id));
		edOpen = false;
	}
</script>

<section class="apps" aria-labelledby="apps-h">
	<div class="appbar">
		<h2 id="apps-h">Apps</h2>
		{#if apps.length}
			<label class="search">
				<svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" aria-hidden="true"><circle cx="11" cy="11" r="7" /><path d="m20 20-3.5-3.5" /></svg>
				<span class="sr">Search apps</span>
				<input type="search" bind:value={q} placeholder="Search apps" />
			</label>
		{/if}
		<div class="acts">
			{#if apps.length}<button class="btn" class:on={edit} aria-pressed={edit} onclick={() => (edit = !edit)}>{edit ? 'Done' : 'Edit layout'}</button>{/if}
			<button class="btn" onclick={openShortcut}>Add shortcut</button>
			{#if list?.docker}<button class="primary" onclick={openPick}>Add from Docker</button>{/if}
		</div>
	</div>

	{#if error}<p class="note err">Can't load the apps: {error}</p>{/if}
	{#if note}<p class="note info" role="status">{note}</p>{/if}
	{#if edit}<p class="note info">Drag a tile onto another to move it there (into its group too), or use the arrows. Remove takes a tile off this page; a container keeps running.</p>{/if}

	{#if list && !apps.length}
		<div class="empty">
			<h3>No apps yet</h3>
			<p class="muted">Pick the containers you open in a browser{list.docker ? ' from your running containers' : ''}, or add a shortcut to anything else. Nothing is added on its own: a port isn't always a web page.</p>
			<div class="row" style="justify-content: center">
				<button class="btn" onclick={openShortcut}>Add shortcut</button>
				{#if list.docker}<button class="primary" onclick={openPick}>Add from Docker</button>{/if}
			</div>
		</div>
	{/if}

	{#each groups as g (g.name)}
		<div class="group">
			<div class="ghead">
				{#if renaming === g.name}
					<form class="row" style="gap: 8px" onsubmit={(e) => { e.preventDefault(); rename(); }}>
						<input class="gname" bind:value={renameTo} aria-label="New name for {g.name}" />
						<button class="btn" disabled={busy || !renameTo.trim()}>Rename</button>
						<button type="button" class="btn" onclick={() => (renaming = null)}>Cancel</button>
					</form>
				{:else}
					<h3>{g.name}</h3>
					{#if edit}<button class="btn small" onclick={() => { renaming = g.name; renameTo = g.name; }}>Rename group</button>{/if}
				{/if}
			</div>
			<div class="tiles" role="list" aria-label="{g.name}">
				{#each g.apps as a, i (a.id)}
					<div class="tile" class:editing={edit} class:off={a.state === 'stopped' || a.state === 'missing'} class:drop={dragging && dragging !== a.id}
						draggable={edit} role="listitem"
						ondragstart={(e) => { dragging = a.id; e.dataTransfer.effectAllowed = 'move'; }}
						ondragend={() => (dragging = null)}
						ondragover={(e) => { if (edit && dragging) e.preventDefault(); }}
						ondrop={(e) => { e.preventDefault(); const d = dragging; dragging = null; if (d) moveTo(d, a.id); }}>
						<a class="open" href={edit ? undefined : urlOf(a)} target="_blank" rel="noopener noreferrer" aria-disabled={edit}>
							{#if a.icon_url && !broken[a.id]}
								<span class="icon img" aria-hidden="true"><img src={a.icon_url} alt="" onerror={() => (broken = { ...broken, [a.id]: true })} /></span>
							{:else}
								<span class="icon letters" class:link={a.kind === 'shortcut'} aria-hidden="true">{initials(a.name)}</span>
							{/if}
							<span class="text">
								<span class="name"><span class="nm">{a.name}</span>{#if a.kind === 'docker' && a.state}<span class="dot {a.state}" title={a.state}></span>{/if}</span>
								<span class="desc">{a.state === 'stopped' ? 'Stopped · start it from Docker' : a.state === 'missing' ? 'Its container is gone' : a.description || (a.kind === 'docker' ? a.container : '')}</span>
								<span class="host mono">{shown(a)}</span>
							</span>
						</a>
						{#if edit}
							<div class="ed">
								<button class="link" onclick={() => openEdit(a)}>Edit</button>
								<span class="arrows">
									<button class="link" aria-label="Move {a.name} earlier" disabled={busy || i === 0} onclick={() => step(a.id, -1)}>←</button>
									<button class="link" aria-label="Move {a.name} later" disabled={busy || i === g.apps.length - 1} onclick={() => step(a.id, 1)}>→</button>
								</span>
							</div>
						{/if}
					</div>
				{/each}
			</div>
		</div>
	{/each}
	{#if apps.length && !groups.length}<p class="muted" style="margin: 0">No app matches “{q}”.</p>{/if}
</section>

<Modal bind:open={pickOpen} labelledby="pick-h">
	<div class="dialog wide">
		<div>
			<h2 id="pick-h">Add apps from Docker</h2>
			<p class="small muted" style="margin-top: 4px">Running containers on this NAS. Tick the ones you open in a browser and pick the port that opens. Ports marked web answered an HTTP request. Each app's icon is downloaded when you add it.</p>
		</div>
		{#if candErr}<p class="note err">{candErr}</p>{/if}
		{#if !cands && !candErr}<p class="muted">Looking at the containers and their ports…</p>{/if}
		{#if cands}
			{#if hiddenCount}<label class="check"><input type="checkbox" bind:checked={showAll} />Also show containers without a published port ({hiddenCount})</label>{/if}
			{#if !visible.length}<p class="muted">No running container publishes a port.</p>{/if}
			<div class="cands">
				{#each visible as c (c.container)}
					<div class="cand" class:sel={picked[c.container]} class:dim={!c.ports.length}>
						<label class="who">
							<input type="checkbox" checked={!!c.added || !!picked[c.container]} disabled={!!c.added || !tcp(c).length} onchange={() => toggle(c)} aria-label="Add {c.container}" />
							{#if c.icon_url}<span class="icon img sm" aria-hidden="true"><img src={c.icon_url} alt="" /></span>{:else}<span class="icon letters sm" aria-hidden="true">{initials(c.name)}</span>{/if}
							<span class="text">
								<span class="name">{c.container} <span class="small muted" style="font-weight: 400">· {c.stack ? `stack ${c.stack}` : 'not in a stack'}</span></span>
								<span class="host mono">{c.image}</span>
							</span>
						</label>
						<div class="ports">
							{#each c.ports as p (p.published)}<span class="port mono" class:web={p.web}>{p.port}/{p.proto}{p.web ? ` ${p.web === 'https' ? 'https' : 'web'}` : ''}</span>{:else}<span class="port mono">none</span>{/each}
						</div>
						<div class="opens">
							{#if c.added}<span class="small ok">On Apps</span>
							{:else if !c.ports.length}<span class="small muted">No published port</span>
							{:else if picked[c.container]}
								<label class="small muted">Opens at
									<select bind:value={picked[c.container]}>
										{#each tcp(c) as p (p.port)}<option value={p.port}>{p.port}{p.web ? ` · ${p.web}` : ''}</option>{/each}
									</select>
								</label>
							{:else if !tcp(c).some((p) => p.web)}<span class="small muted">No port answered HTTP</span>{/if}
						</div>
					</div>
				{/each}
			</div>
		{/if}
		{#if cands}
			<label class="pickgroup">Group<input bind:value={pickGroup} list="app-groups" maxlength="40" placeholder="Uncategorized" /></label>
			<p class="small muted">For every app you ticked: pick a group or type a new one. Left empty, they go in Uncategorized, or where a container's homepage.group label says.</p>
		{/if}
		{#each pickNotes as n, i (i)}<p class="note {n.ok ? 'info' : 'err'}">{n.text}</p>{/each}
		<div class="mono small muted">Same thing from a terminal: <span style="color: var(--tx)">{pickPkr}</span></div>
		<div class="row">
			<span class="small muted" style="flex: 1 1 260px">Icons: <a href="https://github.com/homarr-labs/dashboard-icons" target="_blank" rel="noopener">dashboard-icons</a> (CC BY 4.0).</span>
			<button class="btn" onclick={() => (pickOpen = false)}>Cancel</button>
			<button class="primary" disabled={busy || !nPicked} onclick={addPicked}>{busy ? 'Adding…' : nPicked ? `Add ${nPicked} app${nPicked > 1 ? 's' : ''}` : 'Add apps'}</button>
		</div>
	</div>
</Modal>

<Modal bind:open={scOpen} labelledby="sc-h">
	<form class="dialog" onsubmit={addShortcut}>
		<div>
			<h2 id="sc-h">Add shortcut</h2>
			<p class="small muted" style="margin-top: 4px">A link to anything else: your router, another server, a website.</p>
		</div>
		<div class="two">
			<label>Name<input bind:value={sc.name} required maxlength="60" /></label>
			<label>Group<input bind:value={sc.group} list="app-groups" maxlength="40" /></label>
		</div>
		<label>Address<input class="mono" bind:value={sc.url} required placeholder="https://ha.home.lan:8123" /></label>
		{#if proxyNames.length}
			<label>Or a reverse proxy name
				<select onchange={(e) => pickProxy(e, sc)}>
					<option value="">Pick one to fill in the address…</option>
					{#each proxyNames as n (n)}<option value={n}>https://{n}</option>{/each}
				</select>
			</label>
		{/if}
		<label>Description <span class="small muted" style="font-weight: 400">Optional</span><input bind:value={sc.description} maxlength="120" /></label>
		<fieldset>
			<legend>Icon</legend>
			<div class="seg" role="group" aria-label="Icon">
				<button type="button" aria-pressed={sc.icon === 'auto'} onclick={() => (sc.icon = 'auto')}>Match by name</button>
				<button type="button" aria-pressed={sc.icon === 'name'} onclick={() => (sc.icon = 'name')}>Choose an icon</button>
				<button type="button" aria-pressed={sc.icon === 'letters'} onclick={() => (sc.icon = 'letters')}>Initials ({initials(sc.name)})</button>
			</div>
			{#if sc.icon === 'name'}<input class="mono" bind:value={sc.iconName} placeholder="home-assistant" aria-label="dashboard-icons name" />{/if}
			<span class="small muted">From <a href="https://dashboardicons.com" target="_blank" rel="noopener">dashboard-icons</a>, downloaded now. With no match, or no internet: the initials.</span>
		</fieldset>
		{#if scErr}<p class="note err">{scErr}</p>{/if}
		<div class="mono small muted">Same thing from a terminal: <span style="color: var(--tx)">{scPkr}</span></div>
		<div class="row" style="justify-content: flex-end">
			<button type="button" class="btn" onclick={() => (scOpen = false)}>Cancel</button>
			<button class="primary" disabled={busy}>{busy ? 'Adding…' : 'Add shortcut'}</button>
		</div>
	</form>
</Modal>

<Modal bind:open={edOpen} labelledby="ed-h">
	{#if ed}
		<form class="dialog" onsubmit={saveEdit}>
			<div class="dhead">
				{#if ed.a.icon_url && !broken[ed.a.id]}<span class="icon img" aria-hidden="true"><img src={ed.a.icon_url} alt="" /></span>{:else}<span class="icon letters" aria-hidden="true">{initials(ed.a.name)}</span>{/if}
				<div>
					<h2 id="ed-h">Edit tile: {ed.a.name}</h2>
					<div class="small muted">{ed.a.kind === 'docker' ? `From Docker${ed.a.stack ? ` · stack ${ed.a.stack}` : ''} · container ${ed.a.container}` : 'Shortcut'}</div>
				</div>
			</div>
			<div class="two">
				<label>Name<input bind:value={ed.name} required maxlength="60" /></label>
				<label>Group<input bind:value={ed.group} list="app-groups" required maxlength="40" /></label>
			</div>
			<label>Description<input bind:value={ed.description} maxlength="120" /></label>
			{#if ed.a.kind === 'shortcut'}
				<label>Address<input class="mono" bind:value={ed.url} required /></label>
				{#if proxyNames.length}
					<label>Or a reverse proxy name
						<select onchange={(e) => pickProxy(e, ed)}>
							<option value="">Pick one to fill in the address…</option>
							{#each proxyNames as n (n)}<option value={n}>https://{n}</option>{/each}
						</select>
					</label>
				{/if}
			{:else}
				<fieldset>
					<legend>Opens at</legend>
					{#each ed.a.proxy_names ?? [] as n (n)}
						<label class="opt"><input type="radio" name="opens" value="proxy:https://{n}" bind:group={ed.opens} /><span><span class="mono">https://{n}</span><span class="small muted">Reverse proxy name</span></span></label>
					{/each}
					{#each (ed.a.ports?.length ? ed.a.ports : [ed.a.port]) as p (p)}
						<label class="opt"><input type="radio" name="opens" value="port:{p}" bind:group={ed.opens} /><span><span class="mono">{ed.opens === `port:${p}` ? ed.scheme : 'http'}://{host()}:{p}</span><span class="small muted">Port {p}/tcp</span></span></label>
					{/each}
					<label class="opt"><input type="radio" name="opens" value="custom" bind:group={ed.opens} /><span><span>Another address…</span><span class="small muted">For a name Packrat doesn't manage</span></span></label>
					{#if ed.opens.startsWith('port:')}
						<div class="seg" role="group" aria-label="Scheme">
							<button type="button" aria-pressed={ed.scheme === 'http'} onclick={() => (ed.scheme = 'http')}>http</button>
							<button type="button" aria-pressed={ed.scheme === 'https'} onclick={() => (ed.scheme = 'https')}>https</button>
						</div>
					{/if}
					{#if ed.opens === 'custom'}<input class="mono" bind:value={ed.url} required placeholder="https://jellyfin.example.org" aria-label="Address" />{/if}
				</fieldset>
			{/if}
			<fieldset>
				<legend>Icon</legend>
				<div class="seg wrap" role="group" aria-label="Icon">
					<button type="button" aria-pressed={ed.icon === 'keep'} onclick={() => (ed.icon = 'keep')}>Keep</button>
					<button type="button" aria-pressed={ed.icon === 'auto'} onclick={() => (ed.icon = 'auto')}>Match again</button>
					<button type="button" aria-pressed={ed.icon === 'name'} onclick={() => (ed.icon = 'name')}>Choose another…</button>
					<button type="button" aria-pressed={ed.icon === 'upload'} onclick={() => (ed.icon = 'upload')}>Upload…</button>
					<button type="button" aria-pressed={ed.icon === 'letters'} onclick={() => (ed.icon = 'letters')}>Initials ({initials(ed.name)})</button>
				</div>
				{#if ed.icon === 'name'}<input class="mono" bind:value={ed.iconName} required placeholder="jellyfin" aria-label="dashboard-icons name" />{/if}
				{#if ed.icon === 'upload'}<input type="file" accept="image/png,image/jpeg,image/webp,image/gif" onchange={(e) => (edFile = e.currentTarget.files?.[0] ?? null)} aria-label="Icon picture" />{/if}
				<span class="small muted">{ed.icon === 'upload' ? 'A PNG, JPEG, WebP or GIF up to 512 KB.' : 'Icons come from dashboard-icons and are downloaded once. With no match, or no internet, the initials.'}</span>
			</fieldset>
			{#if edErr}<p class="note err">{edErr}</p>{/if}
			<div class="mono small muted">Same thing from a terminal: <span style="color: var(--tx)">{edPkr}</span></div>
			<div class="row">
				<button type="button" class="btn danger" disabled={busy} onclick={() => removeApp(ed.a)}>Remove from Apps</button>
				<span class="spacer"></span>
				<button type="button" class="btn" onclick={() => (edOpen = false)}>Cancel</button>
				<button class="primary" disabled={busy || (ed.icon === 'upload' && !edFile)}>{busy ? 'Saving…' : 'Save'}</button>
			</div>
		</form>
	{/if}
</Modal>

<datalist id="app-groups">{#each groupNames as g (g)}<option value={g}></option>{/each}</datalist>

<style>
	.apps { display: flex; flex-direction: column; gap: 16px; }
	.appbar { display: flex; flex-wrap: wrap; align-items: center; gap: 8px; }
	.appbar h2 { font-size: 20px; font-weight: 700; margin-right: 8px; }
	.acts { margin-left: auto; display: flex; flex-wrap: wrap; gap: 8px; }
	.search { display: flex; align-items: center; gap: 8px; min-height: 40px; padding: 0 12px; border-radius: 8px; border: 1px solid var(--bd); background: var(--sf); color: var(--mu); }
	.search input { width: 200px; max-width: 50vw; border: 0; outline: 0; background: transparent; color: var(--tx); font: inherit; }
	.sr { position: absolute; width: 1px; height: 1px; overflow: hidden; clip: rect(0 0 0 0); }
	.btn { min-height: 40px; }
	.btn.on { border-color: var(--ac); background: var(--as); color: var(--at); font-weight: 600; }
	.btn.small { min-height: 32px; font-size: 12px; margin-left: auto; }
	.btn.danger { color: var(--er); }
	.primary { display: inline-flex; align-items: center; min-height: 40px; padding: 0 16px; border-radius: 8px; border: 0; background: var(--ac); color: var(--on); font: inherit; font-weight: 600; cursor: pointer; }
	.primary:disabled, .btn:disabled { opacity: 0.5; cursor: not-allowed; }
	.note { margin: 0; padding: 10px 12px; border-radius: 8px; font-size: 13px; line-height: 1.45; }
	.note.info { background: var(--as); color: var(--at); }
	.note.err { background: var(--es); color: var(--er); }
	.ok { color: var(--ok); }
	.empty { display: flex; flex-direction: column; align-items: center; text-align: center; gap: 10px; padding: 40px 20px; border-radius: 14px; border: 1px dashed var(--bd); background: var(--sf); }
	.empty p { margin: 0; max-width: 460px; line-height: 1.5; }
	.group { display: flex; flex-direction: column; gap: 10px; }
	.ghead { display: flex; align-items: center; gap: 10px; min-height: 32px; }
	.gname { min-height: 36px; padding: 0 10px; border-radius: 8px; border: 1px solid var(--bd); background: var(--sf); color: var(--tx); font: inherit; }
	.tiles { display: grid; grid-template-columns: repeat(auto-fill, minmax(240px, 1fr)); gap: 12px; }
	.tile { position: relative; display: flex; align-items: center; border-radius: 12px; background: var(--sf); border: 1px solid var(--bd); min-width: 0; -webkit-backdrop-filter: var(--blur); backdrop-filter: var(--blur); }
	.tile:hover { border-color: var(--ac); }
	.tile.editing { border-style: dashed; cursor: grab; }
	.tile.off { opacity: 0.62; }
	.open { flex: 1; min-width: 0; display: flex; align-items: center; gap: 12px; padding: 12px; color: var(--tx); text-decoration: none; }
	.open:hover { text-decoration: none; }
	.icon { flex: none; width: 44px; height: 44px; border-radius: 11px; display: grid; place-items: center; }
	.icon.img { background: var(--sb); }
	.icon.img img { width: 30px; height: 30px; object-fit: contain; }
	.icon.letters { background: var(--as); color: var(--at); font-weight: 700; font-size: 16px; }
	.icon.letters.link { background: var(--sb); color: var(--t2); }
	.icon.sm { width: 36px; height: 36px; border-radius: 9px; font-size: 13px; }
	.icon.sm img { width: 24px; height: 24px; }
	.text { min-width: 0; display: flex; flex-direction: column; gap: 2px; }
	.name { display: flex; align-items: center; gap: 6px; font-weight: 600; }
	.nm, .desc, .host { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
	.desc { color: var(--mu); font-size: 12px; }
	.host { color: var(--t2); font-size: 11px; }
	.dot { flex: none; width: 7px; height: 7px; border-radius: 50%; background: var(--pa); }
	.dot.running { background: var(--ok); }
	.ed { display: flex; flex-direction: column; align-items: flex-end; gap: 4px; padding: 8px 10px 8px 0; }
	.arrows { display: flex; gap: 2px; }
	.link { border: 0; background: transparent; color: var(--ac); font: inherit; font-size: 12px; padding: 4px 6px; min-height: 28px; cursor: pointer; }
	.link:disabled { color: var(--mu); cursor: default; }
	.dialog { width: min(560px, calc(100vw - 32px)); box-sizing: border-box; max-height: calc(100vh - 32px); overflow-y: auto; background: var(--popover); color: var(--tx); border: 1px solid var(--bd); border-radius: 14px; padding: 24px; display: flex; flex-direction: column; gap: 14px; box-shadow: var(--dialog-shadow); }
	.dialog.wide { width: min(820px, calc(100vw - 32px)); }
	.dialog h2 { font-size: 20px; font-weight: 700; margin: 0; }
	.dialog p { margin: 0; }
	.dialog label:not(.opt):not(.check):not(.who) { display: flex; flex-direction: column; gap: 6px; font-size: 13px; font-weight: 500; }
	.dialog input:not([type='checkbox']):not([type='radio']):not([type='file']), .dialog select { min-height: 44px; padding: 0 12px; border-radius: 8px; border: 1px solid var(--bd); background: var(--sf); color: var(--tx); font: inherit; font-weight: 400; }
	.dialog .opens select { min-height: 36px; }
	.pickgroup { flex: none; max-width: 320px; }
	.two { display: grid; grid-template-columns: repeat(auto-fit, minmax(200px, 1fr)); gap: 14px; }
	fieldset { margin: 0; padding: 0; border: 0; display: flex; flex-direction: column; gap: 8px; min-width: 0; }
	legend { font-size: 13px; font-weight: 500; margin-bottom: 8px; }
	.seg.wrap { flex-wrap: wrap; }
	.opt { display: flex; align-items: center; gap: 12px; min-height: 48px; padding: 6px 12px; border-radius: 10px; border: 1px solid var(--bd); background: var(--sf); cursor: pointer; }
	.opt:has(input:checked) { border-color: var(--ac); }
	.opt > span { display: flex; flex-direction: column; gap: 2px; min-width: 0; overflow-wrap: anywhere; }
	.check { display: flex; align-items: center; gap: 8px; min-height: 40px; font-size: 13px; color: var(--t2); }
	input[type='checkbox'], input[type='radio'] { accent-color: var(--ac); width: 18px; height: 18px; flex: none; }
	/* a long list scrolls inside the dialog; each row keeps its own height
	   (many ports wrap onto more lines) instead of being squeezed so its
	   ports spill over the next row */
	.cands { display: flex; flex-direction: column; border: 1px solid var(--bd); border-radius: 12px; overflow-y: auto; min-height: 0; }
	.cand { flex: none; display: flex; flex-wrap: wrap; align-items: center; gap: 12px; min-height: 60px; padding: 10px 16px; }
	.cand + .cand { border-top: 1px solid var(--bd); }
	.cand.sel { background: var(--as); }
	.cand.dim { opacity: 0.6; }
	.who { flex: 1 1 260px; min-width: 0; display: flex; align-items: center; gap: 12px; cursor: pointer; }
	.ports { flex: 0 1 220px; display: flex; flex-wrap: wrap; gap: 4px; }
	.port { font-size: 11px; padding: 2px 6px; border-radius: 6px; background: var(--sb); color: var(--mu); }
	.port.web { background: var(--os); color: var(--ok); }
	.opens { flex: 0 0 150px; display: flex; justify-content: flex-end; text-align: right; }
	.opens label { display: flex; flex-direction: column; gap: 4px; }
	.row { display: flex; flex-wrap: wrap; gap: 8px; align-items: center; }
	.spacer { flex: 1; }
	@media (max-width: 760px) {
		.dialog, .dialog.wide { width: 100vw; min-height: 100vh; border-radius: 0; }
		.tiles { grid-template-columns: minmax(0, 1fr); }
		.acts { margin-left: 0; width: 100%; }
		.search { flex: 1; }
		.search input { width: 100%; }
		.opens { flex-basis: 100%; justify-content: flex-start; text-align: left; }
	}
</style>
