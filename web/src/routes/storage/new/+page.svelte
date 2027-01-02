<script>
	// The pool builder (design: Storage.dc.html mode=create for Engine and
	// Disks, PoolBuilder.dc.html / PhonePoolBuilder.dc.html for Options and
	// Review). Nothing is written until the plan is reviewed and the
	// pool's name typed.
	import { api } from '#lib/api.js';
	import { bytes } from '#lib/format.js';
	import SpindownChoice from '#lib/SpindownChoice.svelte';
	import { LENGTHS } from '#lib/spindown.js';

	let builder = $state(null), pools = $state([]), error = $state(''), mode = $state('read-only');
	let step = $state(1);
	let engine = $state('zfs');
	let sel = $state({}); // disk name → true
	let wipe = $state({}); // disk name → typed serial
	let o = $state({ name: '', mount: '', layout: '', compression: 'lz4', encrypt: false, pass1: '', pass2: '', fs: 'xfs', chunk: '512K', parity: 0, policy: 'epmfs', min_free: '20G', metadata: '', bcomp: 'zstd:1', maintenance: true, alerts: true, disable_old: true, spindown: 0 });
	let touched = $state({ name: false, mount: false, layout: false, parity: false, minFree: false });
	let plan = $state(null), planError = $state(''), planning = $state(false);
	let typed = $state(''), applying = $state(false), result = $state(null);
	// The pool being made, by this page or before it was opened, and its job.
	let making = $state(null), job = $state(null);

	async function load() {
		try {
			const [b, p, a] = await Promise.all([api.builder(), api.pools(), api.authState()]);
			builder = b; pools = p.pools ?? []; mode = a.mode; error = '';
			if (b.creating && !applying && making?.job_id !== b.creating.job_id) follow(b.creating);
			// Drop picks that are no longer usable.
			for (const k of Object.keys(sel)) if (!b.disks.some((d) => d.name === k && d.state !== 'in-use')) delete sel[k];
		} catch (e) {
			error = e.message;
		}
	}
	$effect(() => { load(); });
	let watcher, gone = false;
	$effect(() => () => { gone = true; clearTimeout(watcher); });
	const live = (j) => j.state === 'running' || j.state === 'waiting';
	async function follow(c) {
		making = c;
		clearTimeout(watcher);
		if (c.job_id) {
			job = await api.job(c.job_id).catch(() => job);
			if (job && !live(job)) { load(); return; }
		} else {
			// no job (ZFS, Btrfs): it's over once the builder says so
			const b = await api.builder().catch(() => null);
			if (b && !b.creating) { making = null; builder = b; load(); return; }
			if (b) c = b.creating;
		}
		if (!gone) watcher = setTimeout(() => follow(c), 3000);
	}
	function startOver() {
		making = null; job = null; result = null; plan = null; planned = null;
		sel = {}; wipe = {};
		go(1);
		load();
	}
	$effect(() => {
		const on = (e) => { mode = e.detail; };
		window.addEventListener('packrat:mode', on);
		return () => window.removeEventListener('packrat:mode', on);
	});
	const readOnly = $derived(mode === 'read-only');

	const ENGINES = [
		{ id: 'zfs', name: 'ZFS', blurb: 'Checksums, snapshots, compression and send/receive. Best integrity; disks should match.', tags: ['mirror', 'raidz1/2/3', 'snapshots'] },
		{ id: 'mdadm', name: 'mdadm', blurb: 'Classic Linux software RAID with XFS or ext4 on top. Simple, fast, well understood.', tags: ['RAID 1/5/6/10', 'XFS / ext4'] },
		{ id: 'snapraid', name: 'SnapRAID + mergerfs', blurb: 'Mixed-size disks pooled into one folder tree. Parity on a schedule. Ideal for large, mostly static media.', tags: ['mixed sizes', 'ext4 per disk'] },
		{ id: 'btrfs', name: 'Btrfs', blurb: 'Checksums, snapshots and compression, with mixed-size disks: copies go on different disks. Grow by adding any disk.', tags: ['single / raid1 / raid1c3', 'mixed sizes', 'subvolumes'] }
	];
	const LAYOUTS = {
		zfs: [['mirror', 'mirror', 2], ['raidz1', 'raidz1', 3], ['raidz2', 'raidz2', 4], ['raidz3', 'raidz3', 5]],
		mdadm: [['raid1', 'RAID 1', 2], ['raid5', 'RAID 5', 3], ['raid6', 'RAID 6', 4], ['raid10', 'RAID 10', 4]],
		// Btrfs RAID5/6 are never offered: they can lose data after a crash.
		btrfs: [['single', 'single', 1], ['raid1', 'raid1', 2], ['raid1c3', 'raid1c3', 3]]
	};
	// Default names. An mdadm array is named after its layout (owner,
	// 2026-12-06: "fast" said nothing about a RAID 6 of spinning disks),
	// following the layout until the name is typed: /dev/md/raid6.
	const NAMES = { zfs: 'tank', snapraid: 'media', btrfs: 'vault' };
	const baseName = (eng, layout) => (eng === 'mdadm' ? layout || 'raid1' : NAMES[eng]);
	// Btrfs metadata profiles for each data profile, the default first, with the disks each needs.
	const META = { single: [['raid1', 'raid1 (recommended: the filesystem survives a disk)', 2], ['dup', 'dup (two copies on one disk)', 1], ['single', 'single', 1]], raid1: [['raid1', 'raid1 (same as data)', 2], ['raid1c3', 'raid1c3 (an extra copy of the metadata)', 3]], raid1c3: [['raid1c3', 'raid1c3 (same as data)', 3], ['raid1c4', 'raid1c4', 4]] };
	const metaOpts = $derived(META[o.layout] ?? []);
	const metaDefault = $derived(metaOpts.find((m) => n >= m[2])?.[0] ?? '');
	const meta = $derived(o.metadata && metaOpts.some((m) => m[0] === o.metadata && n >= m[2]) ? o.metadata : metaDefault);

	const usable = $derived(builder?.disks.filter((d) => d.state !== 'in-use') ?? []);
	const inUse = $derived(builder?.disks.filter((d) => d.state === 'in-use') ?? []);
	const picked = $derived(usable.filter((d) => sel[d.name]));
	const olds = $derived(picked.filter((d) => d.state === 'old'));
	const n = $derived(picked.length);
	const sizes = $derived(picked.map((d) => d.size_bytes).sort((a, b) => b - a));

	// Defaults that follow the disks until the operator changes them.
	const freeName = (base) => {
		const taken = (x) => pools.some((p) => p.name.replace(/^md\//, '').toLowerCase() === x.toLowerCase());
		if (!taken(base)) return base;
		for (let i = 2; ; i++) if (!taken(base + i)) return base + i;
	};
	$effect(() => {
		if (!touched.name) o.name = freeName(baseName(engine, o.layout));
	});
	$effect(() => {
		// /mnt/<type> (owner 2026-12-06), or /mnt/<type>-<name> when a pool already uses it (as the server picks)
		if (!touched.mount) {
			const base = '/mnt/' + ({ zfs: 'zfs', mdadm: 'mdadm', btrfs: 'btrfs', snapraid: 'snap' })[engine];
			o.mount = pools.some((p) => p.mountpoint === base || (p.mountpoint ?? '').startsWith(base + '/')) ? `${base}-${o.name}` : base;
		}
	});
	const freeBytes = (v) => parseInt(v) * ({ G: 2 ** 30, T: 2 ** 40, M: 2 ** 20 })[v.slice(-1)];
	// Keep-free: 20G on real disks, 1G on small ones (as the server picks).
	$effect(() => {
		if (n && !touched.minFree) o.min_free = sizes[n - 1] < 400e9 ? '1G' : '20G';
	});
	$effect(() => {
		if (!touched.layout) o.layout = engine === 'zfs' ? (n >= 4 ? 'raidz2' : n === 3 ? 'raidz1' : 'mirror') : engine === 'mdadm' ? (n >= 4 ? 'raid6' : n === 3 ? 'raid5' : 'raid1') : engine === 'btrfs' ? (n >= 2 ? 'raid1' : 'single') : '';
		if (!touched.parity) o.parity = n >= 5 ? 2 : 1;
	});

	const par = $derived(engine === 'snapraid' ? o.parity : engine === 'btrfs' ? ({ single: 0, raid1: 1, raid1c3: 2 })[o.layout] ?? 0 : ({ mirror: n - 1, raidz1: 1, raidz2: 2, raidz3: 3, raid1: n - 1, raid5: 1, raid6: 2, raid10: Math.floor(n / 2) })[o.layout] ?? 0);
	// What each layout gives with the disks picked (design:
	// canvas/desktop-rail/NewPool.dc.html; owner, 2026-12-17): a card per
	// layout with its space, protection, what it survives, and for the one
	// picked its pros and cons.
	const parityOf = (l) => (engine === 'snapraid' ? l : engine === 'btrfs' ? ({ single: 0, raid1: 1, raid1c3: 2 })[l] ?? 0 : ({ mirror: n - 1, raidz1: 1, raidz2: 2, raidz3: 3, raid1: n - 1, raid5: 1, raid6: 2, raid10: Math.floor(n / 2) })[l] ?? 0);
	function usableOf(l) {
		if (!n) return 0;
		const min = sizes[n - 1], p = parityOf(l);
		if (engine === 'snapraid') return sizes.slice(l).reduce((a, b) => a + b, 0);
		if (engine === 'btrfs') { const total = sizes.reduce((a, b) => a + b, 0), c = p + 1; return Math.min(Math.floor(total / c), total - sizes.slice(0, c - 1).reduce((a, b) => a + b, 0)); }
		if (l === 'mirror' || l === 'raid1') return min;
		if (l === 'raid10') return min * Math.floor(n / 2);
		return min * (n - p);
	}
	const NOTES = {
		mirror: ['The fastest reads, and quick rebuilds when a disk is replaced.', 'Only the space of one disk, however many there are.'],
		raidz1: ['The most space that still survives a failed disk.', 'A second failure during a rebuild loses the pool.'],
		raidz2: ['Survives a second failure while a disk is being replaced.', 'Two disks of space go to protection.'],
		raidz3: ['Survives three failed disks: for many large disks.', 'Three disks of space go to protection.'],
		raid1: ['Every disk holds a full copy; quick rebuilds.', 'Only the space of one disk, however many there are.'],
		raid5: ['The most space that still survives a failed disk.', 'A second failure during a rebuild loses the array.'],
		raid6: ['Survives a second failure while a disk is being replaced.', 'Two disks of space go to protection.'],
		raid10: ['Fast, and a rebuild copies just one disk.', 'Half the space; both disks of one pair failing loses the array.'],
		'btrfs:single': ['All of the space, and disks of any size.', 'A failed disk loses the files on it.'],
		'btrfs:raid1': ['Two copies on different disks; mixed sizes count in full.', 'Half the space.'],
		'btrfs:raid1c3': ['Three copies on three disks: survives any two failing.', 'A third of the space.'],
		'snapraid:1': ['Mixed sizes are fine: every data disk counts in full.', 'Parity is as fresh as the last sync; one failed disk at a time.'],
		'snapraid:2': ['Two failed disks can be rebuilt; mixed sizes are fine.', 'The two largest disks go to parity; parity is as fresh as the last sync.']
	};
	const layoutCards = $derived((engine === 'snapraid' ? [[1, '1 parity', 2], [2, '2 parity', 3]] : (LAYOUTS[engine] ?? [])).map(([id, label, min]) => {
		const can = n >= min, p = parityOf(id);
		const on = can && (engine === 'snapraid' ? o.parity === id : o.layout === id);
		const [pros, cons] = NOTES[`${engine}:${id}`] ?? NOTES[id] ?? ['', ''];
		return {
			id, label, min, can, on, pros, cons,
			usable: can ? bytes(usableOf(id)) : '–',
			level: !can ? '–' : p === 0 ? 'None' : p >= 2 && id !== 'raid10' ? 'High' : 'Medium',
			tone: !can ? 'mu' : p === 0 ? 'er' : p >= 2 && id !== 'raid10' ? 'ok' : 'wn',
			survives: !can ? '–' : p === 0 ? 'No disk failing' : id === 'raid10' ? '1 disk per pair' : `${p} ${p === 1 ? 'disk' : 'disks'} failing`
		};
	}));
	function pickLayout(c) {
		if (!c.can) return;
		if (engine === 'snapraid') { o.parity = c.id; touched.parity = true; } else { o.layout = c.id; o.metadata = ''; touched.layout = true; }
	}
	const minNeeded = $derived(engine === 'snapraid' ? o.parity + 1 : (LAYOUTS[engine]?.find((l) => l[0] === o.layout)?.[2] ?? 2));
	const usableBytes = $derived.by(() => {
		if (!n) return 0;
		const min = sizes[n - 1];
		if (engine === 'snapraid') return sizes.slice(o.parity).reduce((a, b) => a + b, 0);
		// Btrfs: each copy on a different disk; mixed sizes count in full unless the largest disks outweigh the rest.
		if (engine === 'btrfs') { const total = sizes.reduce((a, b) => a + b, 0), c = par + 1; return Math.min(Math.floor(total / c), total - sizes.slice(0, c - 1).reduce((a, b) => a + b, 0)); }
		if (o.layout === 'mirror' || o.layout === 'raid1') return min;
		if (o.layout === 'raid10') return min * Math.floor(n / 2);
		return min * (n - par);
	});
	const raw = $derived(sizes.reduce((a, b) => a + b, 0));
	const survives = $derived(!n || n < minNeeded ? '—' : engine === 'btrfs' && par === 0 ? 'None' : o.layout === 'raid10' ? '1 per pair' : engine === 'snapraid' ? `${par} parity` : `Any ${par} ${par === 1 ? 'disk' : 'disks'}`);
	const layoutText = $derived(!n ? '—' : engine === 'btrfs' ? `${o.layout} · ${n} ${n === 1 ? 'disk' : 'disks'} (${[...sizes].map(bytes).join(', ')})` : engine === 'snapraid' ? `${n - o.parity} data + ${o.parity} parity (largest)` : `${LAYOUTS[engine].find((l) => l[0] === o.layout)?.[1] ?? o.layout} · ${n} disks${n ? ' at ' + bytes(sizes[n - 1]) : ''}`);
	const fsText = $derived(engine === 'btrfs' ? `btrfs · data ${o.layout}, metadata ${meta} · ${o.bcomp === 'off' ? 'no compression' : o.bcomp}` : engine === 'zfs' ? `zfs · ${o.compression} · ashift=12` : engine === 'mdadm' ? o.fs : 'ext4 per disk (parity: no reserved blocks) · mergerfs ' + o.policy);
	const growText = $derived(engine === 'btrfs' ? 'Add any disk, any size: Packrat spreads the data onto it (balance)' : engine === 'zfs' ? (o.layout === 'mirror' ? 'Add a disk to the mirror, or another mirror' : 'Add another vdev, or expand the raidz one disk at a time') : engine === 'mdadm' ? 'Add one disk at a time (reshape)' : 'Add any disk, any size, any time');
	const caveat = $derived(engine === 'btrfs' ? 'RAID5/6 aren’t offered: on Btrfs they can lose data after a crash. raid1 keeps two copies on different disks.' : engine === 'zfs' ? 'All disks in a mirror or raidz must be the same size. To grow later, add another group of disks or expand the raidz.' : engine === 'mdadm' ? 'No bit-rot detection on its own. Keep regular backups.' : 'Parity is not real-time: files changed since the last sync are not protected yet.');
	const maintText = $derived(engine === 'zfs' || engine === 'btrfs' ? 'Monthly scrub' : engine === 'mdadm' ? 'Monthly check · alert on degrade' : 'Nightly sync · scrub');

	const wipeOk = $derived(olds.every((d) => (wipe[d.name] ?? '').trim().toLowerCase() === (d.confirm ?? '').toLowerCase()));
	const passOk = $derived(!o.encrypt || (o.pass1.length >= 8 && o.pass1 === o.pass2));
	// ZFS refuses a mirror or raidz whose disks differ by more than 16 MiB.
	const zfsMixed = $derived(engine === 'zfs' && n > 1 && sizes[0] - sizes[n - 1] > 16 * 1024 * 1024);
	const step2ok = $derived(n >= minNeeded && !zfsMixed && !(engine === 'snapraid' && builder?.snapraid) && !(engine === 'btrfs' && builder?.btrfs));

	function body(withSecret = false) {
		const b = { pool: o.name, engine, disks: picked.map((d) => d.name), mount: o.mount, maintenance: o.maintenance, alerts: o.alerts, disable_old_schedule: o.maintenance && o.disable_old };
		if (olds.length) b.wipe = Object.fromEntries(olds.map((d) => [d.name, (wipe[d.name] ?? '').trim()]));
		if (engine === 'zfs') {
			Object.assign(b, { layout: o.layout, compression: o.compression });
			// Plans only need to know it's encrypted; the passphrase itself
			// goes with Apply alone.
			if (o.encrypt) b.passphrase = withSecret ? o.pass1 : 'placeholder';
		}
		if (engine === 'mdadm') Object.assign(b, { layout: o.layout, fs: o.fs, chunk: o.chunk });
		if (engine === 'snapraid') Object.assign(b, { parity: o.parity, policy: o.policy, min_free: o.min_free, spindown_minutes: o.spindown });
		if (engine === 'btrfs') Object.assign(b, { layout: o.layout, metadata: meta, compression: o.bcomp });
		return b;
	}

	// Live plan from the Options step on; only the newest answer counts.
	let timer, seq = 0, planned = null;
	$effect(() => {
		if (step < 3 || !n || !wipeOk) { seq++; plan = null; planned = null; planError = ''; planning = false; return; }
		const b = body();
		const mine = ++seq;
		clearTimeout(timer);
		planning = true;
		timer = setTimeout(async () => {
			try {
				const p = await api.planCreate(b);
				if (mine !== seq) return;
				plan = p; planned = b; planError = '';
			} catch (e) {
				if (mine !== seq) return;
				plan = null; planned = null; planError = e.message;
			}
			planning = false;
		}, 250);
		return () => clearTimeout(timer);
	});

	async function apply() {
		if (!plan || !planned || typed !== plan.name) return;
		applying = true; result = null;
		try {
			result = await api.applyCreate({ ...body(true), revision: plan.revision });
			if (result.ok) { o.pass1 = ''; o.pass2 = ''; }
			if (result.ok && result.plan.job_id) { window.scrollTo?.({ top: 0 }); follow({ pool: result.plan.name, engine: result.plan.engine, job_id: result.plan.job_id }); }
		} catch (e) {
			result = { ok: false, log: [], error: e.message };
			if (e.code === 'plan_changed') {
				const b = body(), mine = ++seq;
				const p = await api.planCreate(b).catch(() => null);
				if (p && mine === seq) { plan = p; planned = b; }
			}
		}
		applying = false;
	}

	function pickEngine(id) {
		engine = id; touched.layout = false; touched.parity = false; plan = null;
		if (!touched.name) o.name = freeName(baseName(id, ''));
	}
	const STEPS = ['Engine', 'Disks', 'Options', 'Review'];
	const engineName = $derived(ENGINES.find((e) => e.id === engine)?.name ?? engine);
	function go(s) { step = s; result = null; typed = ''; window.scrollTo?.({ top: 0 }); }
	const stepLabel = (i) => i === 0 ? `1 · Engine${step > 1 ? ': ' + engineName : ''}` : i === 1 ? `2 · Disks${step > 2 ? ': ' + n : ''}` : `${i + 1} · ${STEPS[i]}`;
	// The server's rule: the largest disks hold parity (stable order).
	const parityNames = $derived(new Set([...picked].sort((a, b) => b.size_bytes - a.size_bytes).slice(0, o.parity).map((d) => d.name)));
	const roleOf = (d) => engine === 'snapraid' ? (parityNames.has(d.name) ? 'Parity' : 'Data') : 'Member';
	// Phones get the commands folded away, as in the phone design.
	const phone = typeof matchMedia === 'function' && matchMedia('(max-width: 760px)').matches;
	const cmdCount = $derived((plan?.text ?? '').split('\n').filter((l) => l && !l.startsWith(' ') && !l.startsWith('~') && !l.startsWith('#')).length);
	const nextLabel = $derived(step === 1 ? 'Continue to disks' : step === 2 ? (n < minNeeded ? `Pick at least ${minNeeded} disks` : zfsMixed ? 'Pick disks of the same size' : 'Continue to options') : !wipeOk ? `Type ${olds.find((d) => (wipe[d.name] ?? '').trim().toLowerCase() !== (d.confirm ?? '').toLowerCase())?.name}'s serial to go on` : !passOk ? 'Enter the passphrase twice' : 'Review the plan');
	const nextOk = $derived(step === 1 ? !!engine : step === 2 ? step2ok : wipeOk && passOk && !!plan && !planError);
</script>

<div class="page">
	<header>
		<p class="small"><a href="/storage">← Storage</a></p>
		<div class="row" style="align-items: flex-end">
			<div style="flex: 1; min-width: 260px">
				<h1>New pool</h1>
				<p class="muted" style="margin: 6px 0 0">Nothing is written until you review the plan and type the pool's name.</p>
			</div>
			<div class="seg" role="group" aria-label="Add storage">
				<button aria-pressed="true">Create new</button>
				<a class="segl" href="/storage/import">Import existing</a>
			</div>
		</div>
	</header>

	{#if error}<div class="banner err" role="alert">Can't reach packratd: {error}</div>{/if}

	{#if making}
		<section class="card form" aria-labelledby="mk-h" role="status">
			<h2 id="mk-h" class="h2" style="margin: 0">{job?.state === 'done' ? `Done: ${making.pool} is created and managed by Packrat.` : job && !live(job) ? `${making.pool} wasn't created` : `Creating ${making.pool}`}</h2>
			{#if job}
			<div class="row" style="gap: 8px"><strong>Job {job.id}: {job.state === 'running' && job.progress_text ? job.progress_text : job.title}</strong><span class="pill {job.state === 'done' ? 'ok' : job.state === 'failed' ? 'err' : 'info'}">{job.state}</span></div>
			{#if job.progress >= 0 && job.state === 'running'}<div class="bar"><span style="flex: 0 0 {job.progress}%"></span></div>{/if}
			<p class="small muted" style="margin: 0">{live(job) ? 'Formatting takes minutes on large disks. It keeps running if you leave this page; it’s on the Jobs page too.' : job.result} <a href="/jobs?job={job.id}">Jobs</a></p>
			{#if job.state === 'done'}<p class="small" style="margin: 0"><a href="/storage">Back to Storage</a>{#if making.engine === 'snapraid'} · <a href="/storage/maintenance">Run the first sync</a>{/if}</p>
			{:else if !live(job)}<div><button class="btn" onclick={startOver}>Start over</button></div>{/if}
		{:else}<p class="small muted" style="margin: 0">This takes a few seconds.</p>{/if}
		</section>
	{:else}
	<ol class="steps" aria-label="Steps">
		{#each STEPS as s, i (s)}
			<li class:on={step === i + 1} class:done={step > i + 1} aria-current={step === i + 1 ? 'step' : undefined}>
				{#if step > i + 1 && !result?.ok}<button onclick={() => go(i + 1)}>{stepLabel(i)} ✓</button>{:else}{stepLabel(i)}{/if}
			</li>
		{/each}
	</ol>

	{#if builder}
		<div class="cols">
			<div class="main">
				{#if step === 1}
					<section aria-labelledby="eng-h">
						<h2 id="eng-h" class="h2">Engine</h2>
						<div class="engines">
							{#each ENGINES as e (e.id)}
								<button class="eng" class:on={engine === e.id} aria-pressed={engine === e.id} disabled={e.off || (e.id === 'snapraid' && !!builder.snapraid) || (e.id === 'btrfs' && !!builder.btrfs)} onclick={() => pickEngine(e.id)}>
									<span class="row" style="gap: 8px; width: 100%"><span class="ename">{e.name}</span><span class="radio" class:on={engine === e.id}></span></span>
									<span class="small muted" style="line-height: 1.45; text-align: left">{e.id === 'snapraid' && builder.snapraid ? builder.snapraid : e.id === 'btrfs' && builder.btrfs ? builder.btrfs : e.blurb}</span>
									<span class="tags">{#each e.tags as t (t)}<span class="tag">{t}</span>{/each}</span>
								</button>
							{/each}
						</div>
					</section>
				{:else if step === 2}
					<section class="card" aria-labelledby="disk-h">
						<div class="row" style="align-items: baseline; margin-bottom: 12px">
							<h2 id="disk-h" class="h2" style="margin: 0">Disks</h2>
							<span class="small muted">{n} of {usable.length} selected · {engineName} needs at least {minNeeded}</span>
						</div>
						{#if !usable.length}
							<p class="note info">No disk can hold a new pool: every disk is in a pool, mounted, or holds the system. Add a blank disk, or free one up.</p>
						{:else}
							<div style="overflow-x: auto">
								<table class="dtable">
									<thead><tr><th style="width: 28px"></th><th>Device</th><th>Model</th><th>Size</th><th>State</th>{#if engine === 'snapraid'}<th>Role</th>{/if}</tr></thead>
									<tbody>
										{#each usable as d (d.name)}
											<tr>
												<td><input type="checkbox" id="pk-{d.name}" bind:checked={sel[d.name]} /></td>
												<td class="mono"><label for="pk-{d.name}">{d.name}</label></td>
												<td class="t2">{d.model || '—'}{d.serial ? ` · ${d.serial}` : ''}</td>
												<td class="mono">{bytes(d.size_bytes)}</td>
												<td>{#if d.state === 'old'}<span class="pill warn" title={d.old}>Old data</span>{:else}<span class="pill ok">Blank</span>{/if}</td>
												{#if engine === 'snapraid'}<td>{#if sel[d.name]}<span class="pill {roleOf(d) === 'Parity' ? 'warn' : 'info'}">{roleOf(d)}</span>{/if}</td>{/if}
											</tr>
										{/each}
									</tbody>
								</table>
							</div>
						{/if}
						{#if inUse.length}
							<details class="inuse">
								<summary class="small muted">{inUse.length} {inUse.length === 1 ? 'disk is' : 'disks are'} in use and never offered</summary>
								{#each inUse as d (d.name)}<div class="small"><span class="mono">{d.name}</span> · {bytes(d.size_bytes)} · <span class="muted">{d.reason}</span></div>{/each}
							</details>
						{/if}
						{#if zfsMixed}<p class="note warn" style="margin-top: 12px">ZFS needs disks of the same size in a mirror or raidz. Pick same-size disks, or use SnapRAID + mergerfs for mixed sizes.</p>{/if}
						{#if olds.length}<p class="note warn" style="margin-top: 12px">Disks with old data are wiped. You'll type each one's serial in the next step.</p>{/if}
					</section>
				{:else if step === 3}
					<section class="card form" aria-labelledby="opt-h">
						<h2 id="opt-h" class="h2" style="margin: 0">Options</h2>
						<div class="fields">
							<label>Pool name
								<input class="mono" bind:value={o.name} oninput={() => (touched.name = true)} autocomplete="off" spellcheck="false" />
								<span class="hint">{engine === 'btrfs' ? 'The filesystem’s label (at most 16 characters); letters, digits, - and _.' : engine === 'mdadm' ? `The array is /dev/md/${o.name}.` : engine === 'snapraid' ? 'At most 12 characters: it names the disks’ filesystems.' : 'Letters, digits, - and _; starts with a letter.'}</span>
							</label>
							<label>Mounted at
								<input class="mono" bind:value={o.mount} oninput={() => (touched.mount = true)} autocomplete="off" spellcheck="false" />
								<span class="hint">{engine === 'btrfs' ? 'Mounted by UUID from /etc/fstab, at boot.' : engine === 'zfs' ? 'The pool’s top dataset; datasets go inside it.' : engine === 'mdadm' ? 'Added to /etc/fstab so it mounts at boot.' : 'Where mergerfs joins the data disks into one folder tree.'}</span>
							</label>
						</div>

						<div class="grp">
							<span class="lbl">{engine === 'snapraid' ? 'Parity' : engine === 'zfs' ? 'Layout' : engine === 'btrfs' ? 'Profile' : 'RAID level'}</span>
							<div class="lcards" role="group" aria-label="Layout">
								{#each layoutCards as c (c.id)}
									<button class="lcard" class:on={c.on} aria-pressed={c.on} disabled={!c.can} onclick={() => pickLayout(c)}>
										<span class="lh"><b>{c.label}</b>{#if !c.can}<span class="hint">Needs at least {c.min} disks</span>{/if}</span>
										<span class="lf">
											<span><span class="hint">Usable</span><b>{c.can ? '≈ ' : ''}{c.usable}</b></span>
											<span><span class="hint">Protection</span><b style="color: var(--{c.tone})">{c.level}</b></span>
											<span><span class="hint">Survives</span><b>{c.survives}</b></span>
										</span>
										{#if c.on}<span class="lp"><span><b style="color: var(--ok)">Pros:</b> {c.pros}</span><span><b style="color: var(--er)">Cons:</b> {c.cons}</span></span>{/if}
									</button>
								{/each}
							</div>
							<span class="hint">{engine === 'btrfs' ? (o.layout === 'single' ? 'One copy: a failed disk loses the files on it. Checksums still find damage; nothing can repair it.' : o.layout === 'raid1' ? `Two copies of everything, on different disks: survives any one disk failing. Mixed sizes count in full (${bytes(usableBytes)} of ${bytes(raw)}).` : 'Three copies, on three different disks: survives any two failing. Mixed sizes count in full.') : engine === 'snapraid' ? `The ${o.parity} largest ${o.parity === 1 ? 'disk holds' : 'disks hold'} parity. Mixed sizes are fine: every data disk counts in full.` : o.layout === 'mirror' || o.layout === 'raid1' ? 'Every disk holds a full copy: survives all but one disk failing.' : o.layout === 'raid10' ? 'Mirrored pairs, striped.' : `Survives any ${par} ${par === 1 ? 'disk' : 'disks'} failing.`}</span>
						</div>

						<div class="fields">
							{#if engine === 'zfs'}
								<label>Compression
									<select bind:value={o.compression}><option value="lz4">lz4 (fast, recommended)</option><option value="zstd">zstd</option><option value="off">off</option></select>
									<span class="hint">Saves space on most data at almost no cost.</span>
								</label>
								<label>Encryption
									<select bind:value={o.encrypt}><option value={false}>None</option><option value={true}>Passphrase (unlock after each restart)</option></select>
									<span class="hint">Set for the whole pool; datasets can add their own.</span>
								</label>
								{#if o.encrypt}
									<label>Passphrase<input type="password" bind:value={o.pass1} autocomplete="new-password" /><span class="hint">At least 8 characters. Packrat never stores it: keep it safe.</span></label>
									<label>Again<input type="password" bind:value={o.pass2} autocomplete="new-password" />{#if o.pass2 && o.pass1 !== o.pass2}<span class="hint" style="color: var(--er)">The passphrases differ.</span>{/if}</label>
								{/if}
							{:else if engine === 'btrfs'}
								<label>Metadata
									<select value={meta} onchange={(e) => (o.metadata = e.currentTarget.value)}>{#each metaOpts as m (m[0])}<option value={m[0]} disabled={n < m[2]}>{m[1]}</option>{/each}</select>
									<span class="hint">File names, folders and checksums. RAID5/6 aren’t offered: on Btrfs they can lose data after a crash.</span>
								</label>
								<label>Compression
									<select bind:value={o.bcomp}><option value="zstd:1">zstd:1 (fast, recommended)</option><option value="zstd:3">zstd:3</option><option value="lzo">lzo</option><option value="off">off</option></select>
									<span class="hint">A mount option: applies to new writes.</span>
								</label>
							{:else if engine === 'mdadm'}
								<label>Filesystem
									<select bind:value={o.fs}><option value="xfs">XFS (recommended)</option><option value="ext4">ext4</option></select>
									<span class="hint">Formats the array once it’s created.</span>
								</label>
								<label>Chunk size
									<select bind:value={o.chunk} disabled={o.layout === 'raid1'}><option value="512K">512K (recommended)</option><option value="256K">256K</option><option value="1M">1M</option></select>
									<span class="hint">RAID 5, 6 and 10 only.</span>
								</label>
							{:else}
								<label>mergerfs create policy
									<select bind:value={o.policy}><option value="epmfs">epmfs (keep folders together, recommended)</option><option value="mfs">mfs (most free space)</option><option value="lfs">lfs (least free space)</option></select>
									<span class="hint">Which data disk new files go to.</span>
								</label>
								<label>Keep free on each disk
									<select bind:value={o.min_free} onchange={() => (touched.minFree = true)}>{#each ['1G', '5G', '20G', '50G', '100G'] as v (v)}<option disabled={sizes.length > 0 && freeBytes(v) * 2 > sizes[n - 1]}>{v}</option>{/each}</select>
									<span class="hint">mergerfs minfreespace.</span>
								</label>
							{/if}
						</div>

						<fieldset class="checks">
							<legend class="lbl">Looking after it</legend>
							<label><input type="checkbox" bind:checked={o.maintenance} /><span>{engine === 'zfs' || engine === 'btrfs' ? 'Scrub monthly' : engine === 'mdadm' ? 'Check monthly' : 'Sync nightly, then scrub'}<span class="hint">{engine === 'btrfs' ? 'Reads every block and repairs it from the other copy. Change the schedule on the Maintenance page.' : engine === 'zfs' ? 'Reads every block and repairs from redundancy. Change the schedule on the Maintenance page.' : engine === 'mdadm' ? 'Reads the array and compares parity.' : 'The sync guard skips a sync when many files were removed.'}</span></span></label>
							{#if o.maintenance && plan?.schedules?.some((e) => !e.inert && !e.disabled_for)}
								<label><input type="checkbox" bind:checked={o.disable_old} /><span>Turn off the old schedules that already cover this pool<span class="hint">{plan.schedules.filter((e) => !e.inert && !e.disabled_for).map((e) => `${e.task} (${e.source})`).join(', ')}. Packrat runs one scheduler per pool: with these left on, its maintenance waits.</span></span></label>
							{/if}
							{#if engine === 'snapraid'}<SpindownChoice bind:minutes={o.spindown} disks={picked.map((d) => d.name)} />{/if}
							<label><input type="checkbox" bind:checked={o.alerts} /><span>Alerts for this pool<span class="hint">{engine === 'btrfs' ? 'A missing disk, device errors, scrub errors.' : engine === 'snapraid' ? 'Sync overdue, guard tripped, scrub errors.' : 'Degraded, failed disk, failed scrub or check.'}</span></span></label>
						</fieldset>
					</section>
				{:else}
					<section class="card form" aria-labelledby="rev-h">
						<h2 id="rev-h" class="h2" style="margin: 0">Review</h2>
						<p class="note err"><strong>Everything on {n} {n === 1 ? 'disk' : 'disks'} is erased:</strong> <span class="mono">{picked.map((d) => d.name).join(', ')}</span>. Their contents can't be recovered afterwards.</p>
						{#if planError}<p class="note err">{planError}</p>{/if}
						{#each plan?.warnings ?? [] as w, i (i)}<p class="note warn">{w}</p>{/each}
						{#each plan?.notes ?? [] as x, i (i)}<p class="note info">{x}</p>{/each}
						{#if plan}
							<details class="cmds" open={!phone}>
								<summary class="small muted">What Packrat will run ({cmdCount} {cmdCount === 1 ? 'command' : 'commands'}), and the files it changes (each backed up first)</summary>
								<pre class="mono code" class:stale={planning}>{plan.text}</pre>
								<div class="mono small muted" style="margin-top: 8px; overflow-wrap: anywhere">Same thing from a terminal: <span style="color: var(--tx)">{plan.pkr}</span></div>
							</details>
						{/if}
						{#if readOnly}
							<p class="note info">Read-only mode: the plan is shown, but nothing is applied. Switch to managing from the banner at the top to create the pool.</p>
						{:else if !result?.ok}
							<label class="confirm"><span>Type <span class="mono">{plan?.name ?? o.name}</span> to create the pool and erase the disks</span>
								<input class="mono" bind:value={typed} autocomplete="off" autocapitalize="none" spellcheck="false" />
							</label>
						{/if}
						{#if result}
							<div class="result" role="status">
								<strong style="color: {result.ok ? 'var(--ok)' : 'var(--er)'}">{result.ok ? `Done: ${result.plan.name} is created and managed by Packrat.` : result.error ?? 'It stopped at a failure.'}</strong>
								{#each result.log as l, i (i)}
									<div class="mono small"><span style="color: {l.error ? 'var(--er)' : 'var(--ok)'}">{l.error ? '✗' : '✓'}</span> {l.op}{#if l.error}<div style="color: var(--er); margin-left: 16px">{l.error}{l.output ? ` · ${l.output}` : ''}</div>{/if}</div>
								{/each}
								{#if result.undone?.length}
									<div class="small muted" style="margin-top: 8px">Undone</div>
									{#each result.undone as l, i (i)}<div class="mono small"><span style="color: {l.error ? 'var(--er)' : 'var(--mu)'}">{l.error ? '✗' : '↶'}</span> {l.op}</div>{/each}
								{/if}
								{#if result.summary}<p class="note {result.ok ? 'info' : 'warn'}" style="margin-top: 8px">{result.summary}</p>{/if}
								{#if result.ok}<p class="small" style="margin: 8px 0 0"><a href="/storage">Back to Storage</a>{#if result.plan.engine === 'zfs'} · <a href="/storage/datasets/{encodeURIComponent(result.plan.record.id)}">Add datasets</a>{/if}{#if result.plan.engine === 'snapraid'} · <a href="/storage/maintenance">Run the first sync</a>{/if}</p>{/if}
							</div>
						{/if}
					</section>
				{/if}

				{#if !result?.ok}
					<div class="actions">
						{#if step > 1}<button class="btn big" onclick={() => go(step - 1)}>{step === 4 ? 'Back to options' : step === 3 ? 'Back to disks' : 'Back to engine'}</button>{/if}
						{#if step < 4}
							<button class="primary big" disabled={!nextOk} onclick={() => go(step + 1)}>{planning && step === 3 && wipeOk && passOk ? 'Checking…' : nextLabel}</button>
						{:else}
							<button class="danger big" disabled={readOnly || !plan || planning || applying || typed !== plan?.name} onclick={apply}>{applying ? 'Working…' : `Create ${plan?.name ?? o.name} and erase ${n} ${n === 1 ? 'disk' : 'disks'}`}</button>
						{/if}
					</div>
					{#if step === 3 && planError}<p class="note err">{planError}</p>{/if}
				{/if}
			</div>

			{#if step > 1}
				<aside class="side">
					<section class="card sum" aria-labelledby="sum-h">
						<h2 id="sum-h" class="h2" style="margin: 0">What you get</h2>
						<div class="row" style="align-items: baseline; gap: 8px"><span class="big-num">{n >= minNeeded ? bytes(usableBytes) : '—'}</span><span class="muted">usable of {bytes(raw)}</span></div>
						<div class="bar" aria-label="Usable versus redundancy"><span style="flex: 0 0 {raw && n >= minNeeded ? Math.round((usableBytes / raw) * 100) : 0}%"></span></div>
						<dl>
							<dt>Survives</dt><dd>{survives}</dd>
							<dt>Layout</dt><dd>{layoutText}</dd>
							<dt>Filesystem</dt><dd>{fsText}</dd>
							<dt>Grow later</dt><dd>{growText}</dd>
							<dt>Maintenance</dt><dd>{o.maintenance ? maintText : 'Off'}</dd>
							{#if engine === 'snapraid'}<dt>Spin-down</dt><dd>{o.spindown ? `after ${LENGTHS(o.spindown)} idle` : 'never'}</dd>{/if}
						</dl>
						{#if step === 2}<p class="note warn">{caveat}</p>{/if}
					</section>
					{#if step >= 3 && n}
						<section class="card sum" aria-labelledby="dk-h">
							<h2 id="dk-h" class="h2" style="margin: 0 0 4px">Disks</h2>
							{#each picked as d (d.name)}
								<div class="drow">
									<div class="row" style="gap: 8px">
										<span class="mono">{d.name}</span>
										<span class="small muted">{d.model || 'disk'} · {bytes(d.size_bytes)}</span>
										<span class="pill {roleOf(d) === 'Parity' ? 'warn' : 'info'}" style="margin-left: auto">{roleOf(d)}</span>
									</div>
									{#if d.state === 'old'}
										<div class="oldbox">
											<span><strong>Has old data:</strong> {d.old}. Not mounted, in no pool.</span>
											{#if step === 3}
												<label><span>Type its serial (<span class="mono">{d.confirm}</span>) to wipe it</span>
													<input class="mono" bind:value={wipe[d.name]} autocomplete="off" autocapitalize="none" spellcheck="false" />
												</label>
											{:else}<span>Wiped first (serial typed).</span>{/if}
										</div>
									{/if}
								</div>
							{/each}
							<p class="small muted" style="margin: 6px 0 0">Disks are named by their <span class="mono">/dev/disk/by-id</span> link in every command. Disks in a pool, mounted, or holding the system are never offered.</p>
						</section>
					{/if}
				</aside>
			{/if}
		</div>
	{/if}
	{/if}
</div>

<style>
	/* A fixed height with the label centered: a fallback font (the ✓) can't
	   make one pill taller than the others or push its text off center. */
	.steps { list-style: none; margin: 0; padding: 0; display: flex; flex-wrap: wrap; align-items: center; gap: 8px; font-size: 13px; }
	.steps li { display: inline-flex; align-items: center; box-sizing: border-box; height: 30px; padding: 0 12px; border-radius: 999px; background: var(--sb); color: var(--mu); line-height: 1; white-space: nowrap; }
	.steps li.on { background: var(--tx); color: var(--bg); }
	.steps li.done { color: var(--t2); padding: 0; }
	.steps li.done button { display: inline-flex; align-items: center; height: 100%; padding: 0 12px; border: 0; border-radius: 999px; background: transparent; color: inherit; font: inherit; line-height: 1; cursor: pointer; }
	.cols { display: flex; flex-wrap: wrap; gap: 24px; align-items: flex-start; }
	.main { flex: 3 1 520px; min-width: 0; display: flex; flex-direction: column; gap: 16px; }
	.side { flex: 2 1 320px; min-width: 0; display: flex; flex-direction: column; gap: 16px; }
	.h2 { margin: 0 0 12px; font-size: 16px; font-weight: 600; }
	.engines { display: grid; grid-template-columns: repeat(auto-fit, minmax(220px, 1fr)); gap: 12px; }
	.eng { display: flex; flex-direction: column; align-items: flex-start; gap: 10px; padding: 16px; border-radius: 12px; border: 1px solid var(--bd); background: var(--sf); color: var(--tx); font: inherit; cursor: pointer; margin: 1px; }
	.eng.on { border: 2px solid var(--ac); margin: 0; }
	.eng:disabled { opacity: 0.55; cursor: not-allowed; }
	.ename { font-size: 16px; font-weight: 600; }
	.radio { margin-left: auto; width: 16px; height: 16px; border-radius: 50%; border: 2px solid var(--pa); box-sizing: border-box; }
	.radio.on { border: 5px solid var(--ac); }
	.tags { display: flex; flex-wrap: wrap; gap: 4px; }
	.tag { font-size: 11px; padding: 3px 7px; border-radius: 4px; background: var(--sb); color: var(--t2); }
	.dtable { width: 100%; border-collapse: collapse; font-size: 13px; }
	.dtable th { text-align: left; color: var(--mu); font-size: 12px; font-weight: 500; padding: 8px; }
	.dtable td { padding: 8px; border-top: 1px solid var(--bd); }
	.dtable input { width: 18px; height: 18px; accent-color: var(--ac); }
	.t2 { color: var(--t2); }
	.inuse { margin-top: 12px; display: flex; flex-direction: column; gap: 4px; }
	.inuse summary { cursor: pointer; min-height: 28px; }
	.form { display: flex; flex-direction: column; gap: 16px; }
	.fields { display: grid; grid-template-columns: repeat(auto-fit, minmax(220px, 1fr)); gap: 14px; }
	.fields label, .confirm { display: flex; flex-direction: column; gap: 6px; font-size: 13px; font-weight: 500; }
	.fields input, .fields select, .confirm input, .oldbox input { min-height: 40px; box-sizing: border-box; padding: 0 10px; border-radius: 8px; border: 1px solid var(--bd); background: var(--sf); color: var(--tx); font: inherit; font-size: 14px; }
	.confirm { max-width: 380px; }
	.grp { display: flex; flex-direction: column; gap: 8px; }
	.lbl { font-size: 13px; font-weight: 500; }
	.hint { font-size: 12px; font-weight: 400; color: var(--mu); }
	.lcards { display: flex; flex-direction: column; gap: 8px; }
	.lcard { display: flex; flex-direction: column; gap: 8px; padding: 12px 16px; border: 1px solid var(--bd); border-radius: 12px; background: var(--sf); color: var(--tx); font: inherit; text-align: left; cursor: pointer; }
	.lcard.on { border-color: var(--ac); box-shadow: inset 0 0 0 1px var(--ac); background: var(--as); }
	.lcard:disabled { cursor: not-allowed; opacity: 0.6; }
	.lcard:focus-visible { outline: 2px solid var(--ac); outline-offset: 2px; }
	.lh { display: flex; justify-content: space-between; align-items: baseline; gap: 12px; font-size: 15px; }
	.lf { display: grid; grid-template-columns: repeat(3, minmax(0, 1fr)); gap: 12px; }
	.lf > span { display: flex; flex-direction: column; gap: 2px; }
	.lp { display: flex; flex-direction: column; gap: 4px; padding-top: 8px; border-top: 1px solid var(--bd); font-size: 13px; color: var(--t2); }
	.seg button:disabled { cursor: not-allowed; opacity: 0.5; }
	.segl { display: inline-flex; align-items: center; min-height: 32px; padding: 0 12px; color: var(--mu); text-decoration: none; font-size: 13px; }
	.checks { margin: 0; padding: 0; border: 0; display: flex; flex-direction: column; gap: 4px; }
	.checks legend { margin-bottom: 6px; }
	.checks label { display: flex; align-items: flex-start; gap: 10px; padding: 4px 0; font-size: 13px; cursor: pointer; }
	.checks input { width: 18px; height: 18px; margin: 1px 0 0; flex: none; accent-color: var(--ac); }
	.checks label > span { display: flex; flex-direction: column; }
	.note { margin: 0; padding: 12px; border-radius: 8px; font-size: 13px; line-height: 1.45; }
	.note.warn { background: var(--ws); color: var(--wn); }
	.note.info { background: var(--as); color: var(--at); }
	.note.err { background: var(--es); color: var(--er); }
	.code { margin: 0; padding: 12px 14px; border-radius: 8px; background: var(--code); color: var(--code-tx); font-size: 12px; line-height: 1.6; overflow-x: auto; white-space: pre-wrap; word-break: break-word; }
	.code.stale { opacity: 0.6; }
	.cmds summary { cursor: pointer; min-height: 28px; margin-bottom: 6px; }
	.result { display: flex; flex-direction: column; gap: 4px; padding: 12px; border-radius: 8px; border: 1px solid var(--bd); }
	.actions { display: flex; gap: 8px; flex-wrap: wrap; }
	.big { flex: 1; min-height: 44px; }
	.primary, .danger { flex: 2; min-height: 44px; border-radius: 8px; border: 0; font: inherit; font-weight: 600; cursor: pointer; }
	.primary { background: var(--ac); color: var(--on); }
	.danger { background: var(--er); color: var(--bg); }
	.primary:disabled, .danger:disabled { opacity: 0.55; cursor: not-allowed; }
	.sum { display: flex; flex-direction: column; gap: 10px; }
	.big-num { font-size: 28px; font-weight: 700; letter-spacing: -0.02em; }
	.bar { height: 10px; border-radius: 6px; display: flex; background: repeating-linear-gradient(45deg, var(--bd) 0 6px, var(--sb) 6px 12px); }
	.bar span { background: var(--ac); border-radius: 6px 0 0 6px; }
	dl { margin: 0; display: grid; grid-template-columns: max-content minmax(0, 1fr); gap: 6px 14px; font-size: 13px; }
	dt { color: var(--mu); }
	dd { margin: 0; }
	.drow { padding: 8px 0; border-top: 1px solid var(--bd); display: flex; flex-direction: column; gap: 6px; }
	.oldbox { padding: 10px 12px; border-radius: 8px; background: var(--ws); color: var(--wn); font-size: 12px; line-height: 1.45; display: flex; flex-direction: column; gap: 8px; }
	.oldbox label { display: flex; flex-direction: column; gap: 4px; font-weight: 500; }
	.oldbox input { min-height: 36px; border-color: var(--wn); font-size: 13px; }
	@media (max-width: 760px) {
		.main { order: 2; }
		.side { order: 1; }
	}
</style>
