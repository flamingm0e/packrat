<script>
	// Import existing storage, and adopt pools that are already running
	// (design: Storage.dc.html mode=import, StorageAdopt.dc.html).
	import { api } from '#lib/api.js';
	import { page } from '$app/state';
	import { bytes, engineLabel, notMounted } from '#lib/format.js';
	import Unlock from '#lib/Unlock.svelte';
	import SpindownChoice from '#lib/SpindownChoice.svelte';

	let scan = $state(null), disks = $state([]), error = $state(''), mode = $state('read-only');
	let sel = $state(''); // pool ID
	let opts = $state({}); // per pool ID
	let plan = $state(null), planError = $state(''), planning = $state(false);
	let applying = $state(false), result = $state(null), dryNote = $state('');
	let probing = $state(false), imported = $state(null); // pool after a ZFS import (to unlock)
	// A managed pool that isn't running is brought back with Import; Stop
	// managing stays one click away.
	let stopInstead = $state(false);

	async function load(follow = '', probe = false) {
		try {
			const [sc, d, a] = await Promise.all([probe ? api.probeDisks() : api.imports(), api.disks(), api.authState()]);
			scan = sc; disks = d.disks; mode = a.mode; error = '';
			// After an import the pool may have a new ID (md/fast → md127):
			// stay on it by its managed record.
			const next = follow && sc.candidates.find((c) => c.managed?.id === follow || c.pool.id === follow);
			if (next) sel = next.pool.id;
			else if (!sel || !sc.candidates.some((c) => c.pool.id === sel)) {
				const asked = page.url.searchParams.get('pool'); // Mount… on Storage
				sel = (sc.candidates.find((c) => c.pool.id === asked) ?? sc.candidates.find((c) => c.action) ?? sc.candidates[0])?.pool.id ?? '';
			}
		} catch (e) {
			error = e.message;
		}
	}
	$effect(() => { load(); });
	async function probe() {
		probing = true;
		await load('', true);
		probing = false;
		const s = scan?.candidates.find((c) => c.snapraid);
		if (s) pick(s.pool.id);
	}

	const cand = $derived(scan?.candidates.find((c) => c.pool.id === sel));
	const back = $derived(!!cand?.managed && ['import', 'mount', 'merge'].includes(cand.action)); // managed, not running, not mounted, or recorded twice
	const action = $derived(cand ? (cand.managed ? (back && !stopInstead ? cand.action : 'unmanage') : cand.action) : '');
	// a running array Packrat can mount: adopting offers it, ticked (Q36)
	const mountable = $derived(!!cand && notMounted(cand.pool) && ['adopt', 'mount'].includes(action));
	$effect(() => { sel; stopInstead = false; });
	const importable = $derived(scan?.candidates.filter((c) => c.action === 'import').length ?? 0);
	const adoptable = $derived(scan?.candidates.filter((c) => c.action === 'adopt').length ?? 0);

	function defaults(c) {
		const o = { alerts: true, maintenance: true, disable_old_schedule: c.schedules.some((e) => !e.inert && !e.disabled_for) };
		if (c.action === 'import' && c.pool.engine === 'zfs') Object.assign(o, { as: c.pool.name, read_only: true, force: /another system|last accessed/i.test(c.pool.status ?? ''), upgrade: false, load_keys: true });
		if (c.snapraid) {
			const src = c.snapraid.sources[0];
			// Map by hand starts from what the probe saw: content → data (by
			// its name in the content file), parity files → parity levels.
			const map = {};
			for (const m of c.pool.members) {
				const f = c.snapraid.filesystems.find((x) => x.disk === m.disk);
				if (f && (m.role === 'data' || m.role === 'parity')) map[f.partition] = m.group;
			}
			Object.assign(o, { as: 'media', mount: '/mnt/media', policy: 'epmfs', min_free: '', diff: true, read_only: false, spindown_minutes: 0,
				source: src.kind, config_on: src.on ?? '', config: '', config_name: '', map });
		}
		if (c.action === 'mount') Object.assign(o, { mount: `/mnt/${c.managed.name}`, read_only: false, persist: true });
		if (c.action === 'adopt' && c.pool.engine === 'mdadm') Object.assign(o, { as: c.pool.name, ...(notMounted(c.pool) ? { mount_now: true, mount: '', read_only: false, persist: true } : {}) });
		if (c.action === 'import' && c.pool.engine === 'btrfs') Object.assign(o, { mount: `/mnt/${c.pool.name}`, read_only: false, persist: true });
		if (c.action === 'import' && c.pool.engine === 'mdadm') {
			const n = c.pool.name.replace(/^md\//, '');
			Object.assign(o, { as: n, mount: `/srv/${n}`, read_only: false, fsck: true, persist: true });
		}
		return o;
	}
	$effect(() => { if (cand && !opts[sel]) opts[sel] = defaults(cand); });
	const o = $derived(opts[sel] ?? {});
	const mountDefault = $derived(`/mnt/${o.as || cand?.pool.name}`); // follows the name until it's typed over

	// Live plan: re-planned whenever the pool or an option changes. Only
	// the newest request counts (an older, slower answer is dropped), and
	// Apply sends exactly the options and revision of the plan on screen.
	let timer, seq = 0, planned = null;
	$effect(() => {
		if (!cand || !action || (action !== 'unmanage' && !opts[sel])) { seq++; plan = null; planned = null; planning = false; return; }
		const b = body();
		const mine = ++seq;
		clearTimeout(timer);
		planning = true;
		timer = setTimeout(async () => {
			try {
				const p = await api.planImport(b);
				if (mine !== seq) return;
				plan = p; planned = b; planError = '';
			} catch (e) {
				if (mine !== seq) return;
				plan = null; planned = null; planError = e.message;
			}
			planning = false;
		}, 200);
		return () => clearTimeout(timer);
	});
	function pick(id) {
		sel = id; result = null; dryNote = ''; imported = null;
	}
	const sourceKey = (s) => s.kind + (s.on ?? '');
	function pickSource(s) { o.source = s.kind; o.config_on = s.on ?? ''; }
	async function upload(e) {
		const file = e.currentTarget.files?.[0];
		if (!file) return;
		o.config = await file.text();
		o.config_name = file.name;
	}
	const roleOf = (part) => {
		const r = o.map?.[part] ?? '';
		return r === '' ? '' : /parity$/.test(r) ? r : 'data';
	};
	function setRole(part, kind, label) {
		if (kind === '') delete o.map[part];
		else o.map[part] = kind === 'data' ? (/parity$/.test(o.map[part] ?? '') || !o.map[part] ? (label || part) : o.map[part]) : kind;
	}

	function body() {
		const b = { action, pool: action === 'unmanage' ? cand.managed.id : cand.pool.id, ...(action === 'unmanage' ? {} : $state.snapshot(opts[sel])) };
		if (cand.pool.engine === 'zfs' && b.as === cand.pool.name) delete b.as;
		if (action === 'adopt') {
			if (cand.pool.engine !== 'mdadm' || !b.as || b.as === cand.pool.name) delete b.as;
			if (mountable && b.mount_now) b.mount ||= mountDefault;
			else for (const k of ['mount', 'read_only', 'persist']) delete b[k];
		}
		delete b.mount_now;
		if (action === 'mount' || action === 'merge') for (const k of ['alerts', 'maintenance', 'disable_old_schedule']) delete b[k];
		if (cand.snapraid) {
			if (b.source !== 'manual') delete b.map;
			if (b.source !== 'upload') { delete b.config; delete b.config_name; }
			if (b.source !== 'found') delete b.config_on;
		} else {
			for (const k of ['source', 'config_on', 'config', 'config_name', 'map', 'policy', 'min_free', 'diff']) delete b[k];
		}
		return b;
	}
	async function dryRun() {
		const b = body(), mine = ++seq;
		try {
			const p = await api.planImport(b);
			if (mine === seq) { plan = p; planned = b; dryNote = 'Dry run: this is the plan. Nothing was changed.'; }
		} catch (e) { planError = e.message; }
	}
	async function apply() {
		if (!plan || !planned) return;
		applying = true; result = null;
		try {
			result = await api.applyImport({ ...planned, revision: plan.revision });
			if (result.ok) await load(result.plan.action === 'unmanage' ? result.plan.pool : result.plan.record.id);
			if (result.ok && result.plan.engine === 'zfs' && result.plan.action === 'import') {
				const p = await api.pool(result.plan.record.id).catch(() => null);
				if (p?.locked?.length) imported = p;
			}
		} catch (e) {
			result = { ok: false, log: [], error: e.message };
			if (e.code === 'plan_changed') {
				// Show the new plan to review; nothing was run.
				const b = body(), mine = ++seq;
				const p = await api.planImport(b).catch(() => null);
				if (p && mine === seq) { plan = p; planned = b; }
			}
		}
		applying = false;
	}

	const diskOf = (name) => disks.find((d) => d.name === name);
	const statusOf = (c) => c.managed ? (c.action === 'import' ? ['Managed · not running', 'warn'] : c.action === 'mount' ? ['Managed · not mounted', 'warn'] : c.action === 'merge' ? ['Managed · recorded twice', 'info'] : ['Managed by Packrat', 'ok'])
		: c.action === 'adopt' ? (notMounted(c.pool) ? ['Running · not mounted', 'warn'] : ['Running · not managed', 'info'])
		: c.snapraid ? (c.snapraid.sources[0].kind === 'found' ? ['Config found', 'warn'] : c.pool.layout.includes('no content') ? ['Unknown layout', 'idle'] : ['Found on disks', 'warn'])
		: c.pool.engine === 'zfs' ? [`Exported · ${c.pool.state}`, c.pool.state === 'ONLINE' ? 'ok' : 'warn']
		: c.pool.engine === 'btrfs' ? ['Not mounted', 'ok']
		: ['Not assembled', 'ok'];
	function desc(c) {
		const p = c.pool, bits = [p.layout || `${p.members.length} disks`];
		if (p.size_bytes) bits.push(c.snapraid ? bytes(p.size_bytes) : `${bytes(p.used_bytes)} used of ${bytes(p.size_bytes)}`);
		if (p.mountpoint) bits.push(`mounted at ${p.mountpoint}`);
		if (c.managed) bits.push(`${c.managed.how} ${c.managed.since.slice(0, 10)}`);
		if (c.snapraid?.content_time) bits.push(`last sync ${new Date(c.snapraid.content_time).toLocaleDateString()}`);
		return bits.join(' · ');
	}
	const roleClass = (r) => (/parity/i.test(r) ? 'warn' : 'info');
	const kicker = $derived(!cand ? '' : cand.managed ? `${engineLabel(cand.pool.engine)} · managed by Packrat`
		: cand.action === 'adopt' ? `${engineLabel(cand.pool.engine)} · already running on this system`
		: cand.snapraid ? 'SnapRAID array · found from content and parity files'
		: cand.pool.engine === 'zfs' ? 'ZFS pool · found by zpool import'
		: cand.pool.engine === 'btrfs' ? 'Btrfs filesystem · found by its label on attached disks' : 'mdadm array · found from disk superblocks');
	const summary = $derived(!cand ? '' : action === 'merge' ? 'The Btrfs filesystem on this array was adopted as a pool of its own. It\'s one pool now: this removes the second record and keeps its scrub schedule and snapshot plans. Nothing is done to the array or your files.'
		: action === 'mount' ? 'Packrat already looks after this array. Mounting it keeps its settings, and nothing is formatted.'
		: back && action === 'import' ? 'Packrat manages this pool, but it isn\'t running on this system: it didn\'t come up at boot, or it was exported. Importing brings it back with its settings: alerts, maintenance, and the old schedules Packrat turned off.'
		: cand.managed ? 'Packrat looks after this pool. Stopping changes nothing on the disks: the pool stays as it is, and the old schedules Packrat turned off come back.'
		: mountable ? 'This array is already running. Packrat starts watching it, alerting on problems and, if you choose, running its maintenance. Nothing is formatted.'
		: cand.action === 'adopt' ? 'This pool is already running. Adopting it changes nothing on the disks: Packrat starts watching it, alerting on problems and, if you choose, running its maintenance.'
		: cand.snapraid ? 'Each data disk keeps its own filesystem. Packrat mounts them, pools them with mergerfs, and takes over the sync and scrub schedule.'
		: cand.pool.engine === 'zfs' ? 'Datasets, snapshots and properties come across exactly as they are.'
		: cand.pool.engine === 'btrfs' ? 'Mounted by its UUID with all its devices. Subvolumes and snapshots come across exactly as they are.'
		: 'The array is assembled from its own member disks only, under a stable name.');
	const verb = $derived(action === 'adopt' ? 'Adopt' : action === 'unmanage' ? 'Stop managing' : action === 'mount' ? 'Mount' : action === 'merge' ? 'Merge' : 'Import');
	const cta = $derived(!cand ? '' : action === 'adopt' ? `Adopt${mountable && o.mount_now ? ' and mount' : ''} ${o.as || cand.pool.name}`
		: action === 'merge' ? 'Remove the second record'
		: action === 'mount' ? `Mount ${cand.managed.name}${o.read_only ? ' read-only' : ''}`
		: action === 'unmanage' ? `Stop managing ${cand.managed.name}`
		: cand.pool.engine === 'mdadm' ? `Assemble${o.mount ? ' and mount' : ''} ${o.as || cand.pool.name}`
		: cand.pool.engine === 'btrfs' ? `Mount ${cand.pool.name}${o.read_only ? ' read-only' : ''}`
		: cand.snapraid ? `Import ${o.as || cand.pool.name}${o.read_only ? ' read-only' : ''}`
		: `Import ${o.as || cand.pool.name}${o.read_only ? ' read-only' : ''}`);
	const schedLabel = (e) => {
		if (e.disabled_for) return ['disabled by Packrat', 'idle'];
		if (e.inert) return ['never runs: script missing', 'idle'];
		if (action === 'unmanage') return ['active', 'idle'];
		if (o.maintenance && o.disable_old_schedule) return ['→ disabled', 'warn'];
		return ['stays', 'idle'];
	};
	const readOnly = $derived(mode === 'read-only');
	$effect(() => {
		const on = (e) => { mode = e.detail; };
		window.addEventListener('packrat:mode', on);
		return () => window.removeEventListener('packrat:mode', on);
	});

	const diskSize = (name) => disks.find((d) => d.name === name)?.size_bytes;
	const ago = (t) => { const s = Math.max(0, (Date.now() - new Date(t)) / 1000); return s < 90 ? 'just now' : `${Math.round(s / 60)} min ago`; };
</script>

<div class="page">
	<header>
		<p class="small"><a href="/storage">← Storage</a></p>
		<div class="row" style="align-items: flex-end">
			<div style="flex: 1; min-width: 260px">
				<h1>Import existing storage</h1>
				<p class="muted" style="margin: 6px 0 0">Bring ZFS pools, mdadm arrays, SnapRAID + mergerfs setups and Btrfs filesystems under Packrat's care, without formatting.</p>
			</div>
			<div class="seg" role="group" aria-label="Mode">
				<a class="segl" href="/storage/new">Create new</a>
				<button aria-pressed="true">Import existing</button>
			</div>
		</div>
	</header>

	{#if error}<div class="banner err" role="alert">Can't reach packratd: {error}</div>{/if}

	{#if scan}
		<div class="card scanbar">
			<svg width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="var(--ac)" stroke-width="2" stroke-linecap="round" aria-hidden="true" style="flex: none"><circle cx="11" cy="11" r="7" /><path d="M21 21l-4.3-4.3" /></svg>
			<span style="flex: 1; min-width: 240px; color: var(--t2)">Scanned {ago(scan.scanned_at)} and found <strong>{importable} {importable === 1 ? 'array' : 'arrays'}</strong> that can be imported as they are, and <strong>{adoptable} running {adoptable === 1 ? 'pool' : 'pools'}</strong> that Packrat can adopt. Nothing is written until you press Import or Adopt.</span>
			<button class="btn" onclick={() => load()}>Scan again</button>
		</div>

		{#if scan.unmounted > 0 || scan.probe}
			<div class="card scanbar">
				<svg width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="var(--ac)" stroke-width="2" stroke-linecap="round" aria-hidden="true" style="flex: none"><rect x="3" y="5" width="18" height="14" rx="2" /><path d="M7 15h.01M11 15h6" /></svg>
				<span style="flex: 1; min-width: 240px; color: var(--t2)">
					{#if scan.probe}
						Looked into <strong>{scan.probe.filesystems.length} unmounted {scan.probe.filesystems.length === 1 ? 'disk' : 'disks'}</strong> {ago(scan.probe.at)}{scan.probe.skipped?.length ? ` (${scan.probe.skipped.length} skipped: ${scan.probe.skipped.join('; ')})` : ''}.
					{:else}
						<strong>{scan.unmounted} unmounted {scan.unmounted === 1 ? 'disk' : 'disks'}</strong> could hold a SnapRAID array. Looking mounts each one read-only for a moment (nothing is written) and wakes the disks.
					{/if}
				</span>
				<button class="btn" onclick={probe} disabled={probing}>{probing ? 'Looking…' : scan.probe ? 'Look again' : 'Look on disks'}</button>
			</div>
		{/if}

		<div class="cols">
			<div role="group" aria-label="Detected pools" class="list">
				{#each scan.candidates as c (c.pool.id)}
					{@const st = statusOf(c)}
					<div class="cand" class:on={c.pool.id === sel}>
						<button class="pick" aria-pressed={c.pool.id === sel} onclick={() => pick(c.pool.id)}>
							<span class="row" style="gap: 8px; width: 100%">
								<span class="mono" style="font-weight: 500; font-size: 15px">{c.pool.name}</span>
								<span class="tag">{engineLabel(c.pool.engine)}</span>
								<span class="pill {st[1]}">{st[0]}</span>
							</span>
							<span class="small muted" style="line-height: 1.4">{desc(c)}</span>
						</button>
						<div class="disks" role="group" aria-label="Disks in {c.pool.name}">
							{#each c.pool.members as m, i (i)}
								{#if m.disk}<a class="sq" class:parity={/parity/.test(m.role)} href="/storage/disks/{m.disk}" title="{m.disk} · {m.role}: open disk details" aria-label="{m.disk} · {m.role}: open disk details"></a>
								{:else}<span class="sq" class:parity={/parity/.test(m.role)} title="{m.device} · {m.role}"></span>{/if}
							{/each}
						</div>
					</div>
				{/each}
			</div>

			{#if cand}
				<section class="card panel" aria-labelledby="imp-h">
					<div>
						<div class="small muted">{kicker}</div>
						<h2 id="imp-h" class="ph">{verb} <span class="mono" style="font-weight: 500">{cand.managed?.name ?? cand.pool.name}</span></h2>
						<p class="lead">{summary}</p>
					</div>

					{#if cand.snapraid && action === 'import'}
						<div class="row" style="gap: 12px">
							<span style="font-size: 13px; font-weight: 500">Configuration from</span>
							<div class="seg" role="group" aria-label="SnapRAID configuration source">
								{#each cand.snapraid.sources as s (sourceKey(s))}
									<button aria-pressed={o.source === s.kind && (o.config_on ?? '') === (s.on ?? '')} onclick={() => pickSource(s)}>{s.label}</button>
								{/each}
							</div>
						</div>
						{#if o.source === 'upload'}
							<div class="upload">
								<label class="btn filebtn">Choose snapraid.conf…<input type="file" accept=".conf,text/plain" onchange={upload} /></label>
								<span class="small muted">{o.config_name ? `${o.config_name} · ${o.config.split('\n').length} lines` : 'or paste it below'}</span>
								<textarea class="mono" rows="5" bind:value={o.config} placeholder="parity /mnt/parity/1/snapraid.parity&#10;data d1 /mnt/disks/d1/&#10;…" spellcheck="false" aria-label="snapraid.conf"></textarea>
							</div>
						{/if}
					{/if}

					{#if cand.snapraid && o.source === 'manual'}
						<div class="tablewrap">
							<table>
								<thead><tr><th>Disk</th><th>Size</th><th>Role</th><th>Found</th></tr></thead>
								<tbody>
									{#each cand.snapraid.filesystems as f (f.partition)}
										<tr>
											<td class="mono"><a href="/storage/disks/{f.disk}">{f.partition}</a>{#if f.label}<div class="small muted">{f.label}</div>{/if}</td>
											<td class="mono">{bytes(f.size_bytes)}</td>
											<td>
												<div class="row" style="gap: 6px; flex-wrap: nowrap">
													<select value={roleOf(f.partition)} onchange={(e) => setRole(f.partition, e.currentTarget.value, f.label)} aria-label="Role of {f.partition}">
														<option value="">Not in the array</option>
														<option value="data">Data</option>
														{#each [1, 2, 3, 4, 5, 6] as l (l)}<option value={l === 1 ? 'parity' : `${l}-parity`}>{l === 1 ? 'Parity' : `${l}-parity`}</option>{/each}
													</select>
													{#if roleOf(f.partition) === 'data'}<input class="mono name" bind:value={o.map[f.partition]} aria-label="Data disk name for {f.partition}" spellcheck="false" />{/if}
												</div>
											</td>
											<td class="small" style="color: var(--mu)">{[f.config ? 'snapraid.conf' : '', f.content_file, ...(f.parity_files ?? []), f.error ? `error: ${f.error}` : ''].filter(Boolean).join(', ') || 'no SnapRAID files'}</td>
										</tr>
									{/each}
								</tbody>
							</table>
						</div>
					{:else}
					<div class="tablewrap">
						<table>
							<thead><tr><th>Disk</th><th>Size</th><th>{cand.pool.engine === 'zfs' ? 'vdev' : cand.snapraid ? 'Role in snapraid.conf' : 'Role'}</th><th>Found</th></tr></thead>
							<tbody>
								{#each cand.pool.members as m, i (i)}
									<tr>
										<td class="mono">{#if m.disk}<a href="/storage/disks/{m.disk}">{m.disk}</a>{:else}{m.device}{/if}</td>
										<td class="mono">{m.disk ? bytes(diskOf(m.disk)?.size_bytes) : '–'}</td>
										<td><span class="pill {roleClass(m.role)}">{m.group ? `${m.role} · ${m.group}` : m.role}</span></td>
										<td style="color: {m.disk ? 'var(--ok)' : 'var(--wn)'}">{!m.disk ? 'missing' : cand.snapraid ? m.state : action === 'import' ? (cand.pool.engine === 'zfs' ? 'label ✓' : 'superblock ✓') : (m.state || 'present')}</td>
									</tr>
								{/each}
							</tbody>
						</table>
					</div>
					{/if}

					{#if mountable}<p class="note warn"><strong>Not mounted:</strong> its files can't be seen until it is. The array holds {cand.pool.filesystem.type === 'btrfs' ? 'a Btrfs' : cand.pool.filesystem.type === 'xfs' ? 'an XFS' : 'an ext4'} filesystem.</p>{/if}
					{#if action === 'adopt' && cand.pool.engine === 'mdadm'}
						<div class="fields">
							<label>Name in Packrat
								<input class="mono" bind:value={o.as} spellcheck="false" />
								<span class="hint">The array itself isn't renamed: Linux still calls it {cand.pool.device || cand.pool.name}.</span>
							</label>
						</div>
					{/if}
					{#if mountable}
						<fieldset class="mounting">
							<legend>Mounting</legend>
							<div class="checks">
								{#if action === 'adopt'}<label><input type="checkbox" bind:checked={o.mount_now} /><span><span>Mount it now</span><span class="hint">Without this, Packrat looks after the array, but its files stay out of reach.</span></span></label>{/if}
							</div>
							{#if action === 'mount' || o.mount_now}
								<div class="fields">
									<label>Mount point
										<input class="mono" value={o.mount || mountDefault} oninput={(e) => (o.mount = e.currentTarget.value)} spellcheck="false" />
										<span class="hint">An empty folder under /mnt, /srv or /media. Packrat makes it if it isn't there.</span>
									</label>
								</div>
								<div class="checks">
									<label><input type="checkbox" bind:checked={o.persist} /><span><span>Mount it at boot</span><span class="hint">Adds an /etc/fstab line by UUID. A missing array never stops the NAS from starting, and Docker waits for it.</span></span></label>
									<label><input type="checkbox" bind:checked={o.read_only} /><span><span>Mount read-only first</span><span class="hint">Browse and check your files before anything can be written.</span></span></label>
								</div>
							{/if}
						</fieldset>
					{/if}

					{#if action === 'import' && cand.snapraid}
						<div class="fields">
							<label>Pool name<input class="mono" bind:value={o.as} spellcheck="false" /></label>
							<label>Pooled mount point<input class="mono" bind:value={o.mount} spellcheck="false" /></label>
							<label>mergerfs create policy<input class="mono" bind:value={o.policy} spellcheck="false" /></label>
							<label>Keep free per disk<input class="mono" bind:value={o.min_free} placeholder="automatic" spellcheck="false" /><span class="hint">Empty: 20G, or 1G when a data disk is under 400 GB (as pkr picks). The plan shows the value.</span></label>
						</div>
					{:else if action === 'import' && cand.pool.engine === 'btrfs'}
						<div class="fields">
							<label>Mount point
								<input class="mono" bind:value={o.mount} spellcheck="false" />
							</label>
						</div>
					{:else if action === 'import'}
						<div class="fields">
							<label>{cand.pool.engine === 'zfs' ? 'Pool name (rename on import)' : 'Array name'}
								<input class="mono" bind:value={o.as} spellcheck="false" />
							</label>
							{#if cand.pool.engine === 'mdadm'}
								<label>Mount point (empty: don't mount)
									<input class="mono" bind:value={o.mount} spellcheck="false" />
								</label>
							{/if}
						</div>
					{/if}

					{#if action !== 'unmanage'}
						<div class="checks">
							{#if action === 'import' && cand.pool.engine === 'zfs'}
								<label><input type="checkbox" bind:checked={o.read_only} /><span><span>Import read-only first</span><span class="hint">Browse and check your files, then switch to read-write from the pool page.</span></span></label>
								<label><input type="checkbox" bind:checked={o.force} /><span><span>Force import</span><span class="hint">Needed when the pool was last used by another host and not exported.</span></span></label>
								<label><input type="checkbox" bind:checked={o.upgrade} disabled={o.read_only} /><span><span>Upgrade pool features</span><span class="hint">Off is safer: an upgraded pool may not import on the old system again.</span></span></label>
								<label><input type="checkbox" bind:checked={o.load_keys} /><span><span>Ask for keys for encrypted datasets</span><span class="hint">Keys in key files load right away; for passphrases Packrat asks after the import.</span></span></label>
							{/if}
							{#if action === 'import' && cand.snapraid}
								<label><input type="checkbox" bind:checked={o.diff} /><span><span>Run snapraid diff before the first sync</span><span class="hint">Shows what changed since the last sync, so you can spot missing or deleted files first.</span></span></label>
								<label><input type="checkbox" bind:checked={o.read_only} /><span><span>Mount data disks read-only first</span><span class="hint">Parity disks are always mounted read-only until the first sync.</span></span></label>
								<SpindownChoice bind:minutes={o.spindown_minutes} disks={cand.pool.members.map((m) => m.disk)} />
							{/if}
							{#if action === 'import' && cand.pool.engine === 'btrfs'}
								<label><input type="checkbox" bind:checked={o.read_only} /><span><span>Mount read-only first</span><span class="hint">Browse and check your files, then remount it read-write.</span></span></label>
								<label><input type="checkbox" bind:checked={o.persist} /><span><span>Mount it at boot</span><span class="hint">Adds an /etc/fstab line by UUID (nofail: a missing disk never blocks booting).</span></span></label>
							{/if}
							{#if action === 'import' && cand.pool.engine === 'mdadm'}
								<label><input type="checkbox" bind:checked={o.fsck} /><span><span>Check the filesystem before mounting</span><span class="hint">Read-only fsck -n. Nothing is changed.</span></span></label>
								<label><input type="checkbox" bind:checked={o.read_only} /><span><span>Mount read-only first</span><span class="hint">Switch to read-write from the pool page.</span></span></label>
								<label><input type="checkbox" bind:checked={o.persist} /><span><span>Remember this array at boot</span><span class="hint">Adds it to mdadm.conf and fstab (nofail) and rebuilds the initramfs.</span></span></label>
							{/if}
							{#if !cand.managed}
							<label><input type="checkbox" bind:checked={o.alerts} /><span><span>Alert me about this pool</span><span class="hint">Degraded disks, errors, low space, scrub and sync results.</span></span></label>
							<label><input type="checkbox" bind:checked={o.maintenance} /><span><span>Let Packrat run maintenance</span><span class="hint">Scrubs, checks or syncs on Packrat's schedule, with the same disks-in-use rules as every other job.</span></span></label>
							{#if cand.schedules.some((e) => !e.disabled_for)}
								<label><input type="checkbox" bind:checked={o.disable_old_schedule} disabled={!o.maintenance} /><span><span>Disable the old schedule when Packrat takes over</span><span class="hint">Comments out the cron lines below or turns off the timers (a backup is kept). Packrat never runs a second scheduler next to them.</span></span></label>
							{/if}
							{/if}
						</div>
					{/if}

					{#if cand.schedules.length && !['mount', 'merge'].includes(action)}
						<div class="sched">
							<div class="row" style="gap: 8px">
								<svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" aria-hidden="true"><circle cx="12" cy="12" r="9" /><path d="M12 7v5l3 2" /></svg>
								<span style="font-size: 13px; font-weight: 600">Existing schedules for this pool</span>
							</div>
							{#each cand.schedules as e, i (i)}
								{@const l = schedLabel(e)}
								<div class="srow">
									<span class="mono line">{e.text}</span>
									<span class="small muted">{e.task}{e.pool ? '' : ' · every pool'} · {e.source}</span>
									<span class="pill {l[1]}">{l[0]}</span>
								</div>
							{/each}
						</div>
					{/if}

					{#if planError}<p class="note err">{planError}</p>{/if}
					{#each plan?.warnings ?? [] as w, i (i)}<p class="note warn">{w}</p>{/each}
					{#each plan?.notes ?? [] as n, i (i)}<p class="note info">{n}</p>{/each}

					{#if plan}
						<div>
							<div class="small muted" style="margin-bottom: 6px">{plan.runs_commands ? 'What Packrat will run' : 'What Packrat will change'}</div>
							<pre class="mono code" class:stale={planning}>{plan.text}</pre>
							<div class="mono small muted" style="margin-top: 8px; overflow-wrap: anywhere">Same thing from a terminal: <span style="color: var(--tx)">{plan.pkr}</span></div>
						</div>
					{/if}

					{#if readOnly}
						<p class="note info">Read-only mode: plans are shown, but nothing is applied. Switch to managing from the banner at the top to {verb.toLowerCase()} this pool.</p>
					{/if}
					{#if dryNote}<p class="note info" role="status">{dryNote}</p>{/if}

					{#if result}
						<div class="result" role="status">
							<strong style="color: {result.ok ? 'var(--ok)' : 'var(--er)'}">{result.ok ? 'Done.' : result.error ?? 'It stopped at a failure.'}</strong>
							{#each result.log as l, i (i)}
								<div class="mono small"><span style="color: {l.error ? 'var(--er)' : 'var(--ok)'}">{l.error ? '✗' : '✓'}</span> {l.op}{#if l.error}<div style="color: var(--er); margin-left: 16px">{l.error}{l.output ? ` · ${l.output}` : ''}</div>{:else if l.output}<pre class="code out">{l.output}</pre>{/if}</div>
							{/each}
							{#if result.undone?.length}
								<div class="small muted" style="margin-top: 8px">Undone</div>
								{#each result.undone as l, i (i)}
									<div class="mono small"><span style="color: {l.error ? 'var(--er)' : 'var(--mu)'}">{l.error ? '✗' : '↶'}</span> {l.op}{#if l.error}<div style="color: var(--er); margin-left: 16px">{l.error}</div>{/if}</div>
								{/each}
							{/if}
							{#if result.summary}<p class="note {result.ok ? 'info' : 'warn'}" style="margin-top: 8px">{result.summary}</p>{/if}
						</div>
					{/if}

					{#if imported}<Unlock pool={imported} ondone={() => { imported = null; load(); }} />{/if}

					<div class="actions">
						{#if back}<button class="btn big" onclick={() => (stopInstead = !stopInstead)}>{stopInstead ? (cand.action === 'mount' ? 'Mount instead' : cand.action === 'merge' ? 'Merge instead' : 'Import instead') : 'Stop managing instead'}</button>{/if}
						{#if plan?.runs_commands}<button class="btn big" onclick={dryRun}>Dry run</button>{/if}
						<button class="primary big" disabled={readOnly || !plan || applying || planning} onclick={apply}>{applying ? 'Working…' : cta}</button>
					</div>
				</section>
			{/if}
		</div>
	{/if}
</div>

<style>
	.scanbar { display: flex; flex-wrap: wrap; align-items: center; gap: 12px; padding: 14px 16px; }
	.cols { display: flex; flex-wrap: wrap; gap: 24px; align-items: flex-start; }
	.list { flex: 2 1 300px; min-width: 0; display: flex; flex-direction: column; gap: 10px; }
	.cand { display: flex; flex-direction: column; gap: 8px; padding: 14px 16px; border-radius: 12px; background: var(--sf); border: 1px solid var(--bd); margin: 1px; -webkit-backdrop-filter: var(--blur); backdrop-filter: var(--blur); }
	.cand.on { border: 2px solid var(--ac); margin: 0; }
	.pick { display: flex; flex-direction: column; align-items: flex-start; gap: 8px; width: 100%; padding: 0; border: 0; background: transparent; color: inherit; font: inherit; text-align: left; cursor: pointer; min-height: 44px; }
	.panel { flex: 3 1 460px; min-width: 0; padding: 20px; display: flex; flex-direction: column; gap: 16px; }
	.ph { margin: 4px 0; font-size: 20px; font-weight: 600; }
	.lead { margin: 0; color: var(--t2); font-size: 13px; line-height: 1.5; }
	.fields { display: grid; grid-template-columns: repeat(auto-fit, minmax(180px, 1fr)); gap: 12px; }
	.fields label { display: flex; flex-direction: column; gap: 6px; font-size: 12px; color: var(--mu); }
	.fields input { min-height: 40px; box-sizing: border-box; padding: 0 10px; border-radius: 8px; border: 1px solid var(--bd); background: var(--sf); color: var(--tx); font-size: 13px; }
	.mounting { margin: 0; padding: 12px 16px; border: 1px solid var(--bd); border-radius: 10px; display: flex; flex-direction: column; gap: 8px; min-width: 0; }
	.mounting legend { padding: 0 6px; font-size: 13px; font-weight: 600; }
	.checks { display: flex; flex-direction: column; gap: 4px; }
	.checks label { display: flex; align-items: flex-start; gap: 10px; padding: 6px 0; cursor: pointer; }
	.checks input { width: 18px; height: 18px; margin: 1px 0 0; flex: none; accent-color: var(--ac); }
	.checks label > span { display: flex; flex-direction: column; }
	.hint { font-size: 12px; color: var(--mu); margin-top: 2px; }
	.sched { display: flex; flex-direction: column; gap: 8px; padding: 14px; border-radius: 10px; border: 1px solid var(--bd); background: var(--sb); }
	.srow { display: flex; flex-wrap: wrap; align-items: baseline; gap: 4px 10px; padding-top: 8px; border-top: 1px solid var(--bd); }
	.srow .line { font-size: 12px; flex: 1 1 260px; overflow-wrap: anywhere; }
	.note { margin: 0; padding: 12px; border-radius: 8px; font-size: 13px; line-height: 1.45; }
	.note.warn { background: var(--ws); color: var(--wn); }
	.note.info { background: var(--as); color: var(--at); }
	.note.err { background: var(--es); color: var(--er); }
	.code { margin: 0; padding: 12px 14px; border-radius: 8px; background: var(--code); color: var(--code-tx); font-size: 12px; line-height: 1.6; overflow-x: auto; white-space: pre; }
	.code.stale { opacity: 0.6; }
	.code.out { margin: 6px 0 4px 16px; max-height: 320px; overflow: auto; }
	.result { display: flex; flex-direction: column; gap: 4px; padding: 12px; border-radius: 8px; border: 1px solid var(--bd); }
	.actions { display: flex; gap: 8px; flex-wrap: wrap; }
	.big { flex: 1; min-height: 44px; }
	.primary { flex: 2; min-height: 44px; border-radius: 8px; border: 0; background: var(--ac); color: var(--on); font: inherit; font-weight: 600; cursor: pointer; }
	.primary:disabled { opacity: 0.5; cursor: not-allowed; }
	.seg button:disabled { cursor: not-allowed; opacity: 0.6; }
	.segl { display: inline-flex; align-items: center; min-height: 32px; padding: 0 12px; color: var(--mu); text-decoration: none; font-size: 13px; }
	.upload { display: flex; flex-wrap: wrap; align-items: center; gap: 10px; }
	.upload textarea { flex: 1 1 100%; box-sizing: border-box; padding: 10px; border-radius: 8px; border: 1px solid var(--bd); background: var(--sf); color: var(--tx); font-size: 12px; }
	.filebtn { position: relative; overflow: hidden; cursor: pointer; }
	.filebtn input { position: absolute; inset: 0; opacity: 0; cursor: pointer; }
	select, .name { min-height: 36px; box-sizing: border-box; padding: 0 8px; border-radius: 8px; border: 1px solid var(--bd); background: var(--sf); color: var(--tx); font: inherit; font-size: 13px; }
	.name { width: 90px; }
	@media (max-width: 760px) {
		.panel { padding: 16px; }
	}
</style>
