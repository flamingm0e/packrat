<script>
	// First-run setup (design: Setup.dc.html; scope by owner decision
	// 2026-12-04): welcome (setup code, host name, time zone), admin
	// account (+TOTP), network (shown, not changed yet), existing storage,
	// services, alerts, review. Finishing either starts managing and
	// applies everything, or stays read-only and keeps the rest as a plan.
	import { onMount } from 'svelte';
	import { goto } from '$app/navigation';
	import { api } from '#lib/api.js';
	import { bytes, engineLabel } from '#lib/format.js';
	import { applyDefault, applyFonts } from '#lib/theme.js';
	import { tabTitle } from '#lib/title.js';
	import Mark from '#lib/Mark.svelte';
	import Restore from '#lib/Restore.svelte';
	import { page } from '$app/state';

	const STEPS = [
		['Welcome', 'Let’s set up this NAS', 'Packrat found this hardware. Name the machine and pick your time zone; you can change both later with pkr system set.'],
		['Admin account', 'Create your admin account', 'This account signs in to the web UI. Your Linux login and sudo stay as they are.'],
		['Network', 'Check the network', 'These are the network ports Packrat found. Change addresses and bonds later on the Network page.'],
		['Storage', 'Existing storage found', 'Packrat can take over each pool or array as it is, without formatting anything.'],
		['Services', 'Turn on what you need', 'Turn on the file services you want running now. Shares turn them on anyway when they need them.'],
		['Alerts', 'Stay informed', 'Choose where Packrat tells you about problems: failing disks, degraded pools, failed scrubs.'],
		['Review', 'Review and finish', 'Nothing has changed yet. Finishing applies these settings.']
	];
	const HOST = /^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)*$/;
	const DRAFT = 'packrat-setup';

	let auth = $state(null), step = $state(0), error = $state(''), busy = $state(false);
	let code = $state(''), view = $state(null);
	// Restore from a backup (Phase 18 part 2): instead of the steps. An admin
	// opens it from System (?restore); isNew: the welcome step was answered.
	let restoring = $state(false), isNew = $state(false), rstep = $state('connect');
	const fromSystem = $derived(!!auth?.user && restoring);
	let f = $state({ host: '', tz: '', user: 'admin', pw: '', pw2: '' });
	let adminDone = $state(false), mfa = $state(false), totp = $state(null), totpCode = $state(''), totpOn = $state(false);
	let scan = $state(null), scanErr = $state(''), picks = $state({}), ro = $state(true);
	let svc = $state({ smb: false, nfs: false });
	let alertKind = $state('ntfy'), ntfy = $state(''), mail = $state({ smtp_host: '', security: 'starttls', username: '', password: '', from: '', to: '' });
	let tested = $state(''), testing = $state(false);
	let plans = $state(null), planning = $state(false), typed = $state(''), done = $state(null), forced = $state(false);

	const loggedIn = $derived(!!auth?.user);
	const managing = $derived(auth?.mode === 'managing');
	const short = $derived((f.host || view?.hostname || 'nas').split('.')[0]);

	// The draft survives a reload (never the passwords).
	function save() {
		try {
			sessionStorage.setItem(DRAFT, JSON.stringify({ step, host: f.host, tz: f.tz, user: f.user, picks, ro, svc, alertKind, ntfy,
				mail: { ...mail, password: '' } }));
		} catch {}
	}
	function restore() {
		try {
			const d = JSON.parse(sessionStorage.getItem(DRAFT) || 'null');
			if (!d) return false;
			Object.assign(f, { host: d.host || f.host, tz: d.tz || f.tz, user: d.user || f.user });
			picks = d.picks ?? {}; ro = d.ro ?? true; svc = d.svc ?? svc; alertKind = d.alertKind ?? 'ntfy'; ntfy = d.ntfy ?? ''; mail = { ...mail, ...(d.mail ?? {}) };
			return d.step ?? 0;
		} catch { return false; }
	}

	onMount(async () => {
		try {
			auth = await api.authState();
			applyDefault(auth.theme); applyFonts(auth.fonts);
			if (auth.setup === 'code') {
				// a restore opened before a reload goes on
				try { await api.recovery(); restoring = true; } catch {}
				return;
			}
			if (auth.user && page.url.searchParams.has('restore')) { restoring = true; return; }
			if (auth.setup !== 'wizard') {
				// its admin login is back already, but the result page is still open
				try { await api.recovery(); restoring = !auth.user; } catch {}
				if (restoring) return;
			}
			if (!auth.user) return goto('/login');
			adminDone = true;
			await loadView();
			const s = restore();
			step = Math.max(2, typeof s === 'number' ? s : 2);
			if (step === 3) loadScan();
			if (step === 6) makePlans();
		} catch (e) { error = e.message; }
	});

	function useView(v) {
		view = v;
		f.host ||= v.hostname;
		f.tz ||= v.time_zone;
		for (const s of v.services) if (s.running && s.name in svc) svc[s.name] = true;
		if (!ntfy) ntfy = `https://ntfy.sh/${(v.hostname || 'nas').split('.')[0]}-${Math.random().toString(36).slice(2, 8)}`;
	}
	async function openRestore() {
		busy = true; error = '';
		try { await api.recoveryBegin(code); restoring = true; } catch (e) { error = e.message; }
		busy = false;
	}
	async function restoreBack() {
		if (!fromSystem) { try { await api.recoveryFinish(); } catch {} }
		if (fromSystem) return goto('/system');
		restoring = false; rstep = 'connect';
	}
	async function loadView() { useView(await api.system()); }

	async function loadScan() {
		scanErr = '';
		try {
			scan = await api.imports();
			for (const c of offered(scan)) if (!(c.pool.id in picks)) picks[c.pool.id] = takeable(c) ? 'take' : 'leave';
		} catch (e) { scanErr = e.message; }
	}
	// Pools Packrat doesn't manage yet. SnapRAID needs choices only the
	// Import page asks, unless a snapraid.conf was found on a disk.
	const offered = (sc) => (sc?.candidates ?? []).filter((c) => !c.managed && c.action);
	const takeable = (c) => !c.snapraid || c.snapraid.sources[0]?.kind === 'found';
	function opts(c) {
		const o = { action: c.action, pool: c.pool.id, alerts: true, maintenance: true, disable_old_schedule: c.schedules.some((e) => !e.inert && !e.disabled_for) };
		if (c.action === 'import' && c.pool.engine === 'zfs') Object.assign(o, { read_only: ro, force: /another system|last accessed/i.test(c.pool.status ?? ''), load_keys: true });
		if (c.action === 'import' && c.pool.engine === 'mdadm') {
			const n = c.pool.name.replace(/^md\//, '');
			Object.assign(o, { as: n, mount: `/srv/${n}`, read_only: ro, fsck: true, persist: true });
		}
		if (c.snapraid) Object.assign(o, { as: 'media', mount: '/mnt/media', policy: 'epmfs', min_free: '20G', diff: true, source: 'found', config_on: c.snapraid.sources[0].on });
		return o;
	}
	function statusOf(c) {
		if (c.action === 'adopt') return ['Running · not managed', 'info'];
		if (c.snapraid) return c.snapraid.sources[0]?.kind === 'found' ? ['Config found', 'warn'] : ['Found on disks', 'warn'];
		if (c.pool.engine === 'zfs') return [`Exported · ${c.pool.state}`, c.pool.state === 'ONLINE' ? 'ok' : 'warn'];
		return ['Not assembled', 'ok'];
	}
	function desc(c) {
		const p = c.pool, bits = [p.layout || `${p.members.length} disks`];
		if (p.size_bytes) bits.push(c.snapraid ? bytes(p.size_bytes) : `${bytes(p.used_bytes)} used of ${bytes(p.size_bytes)}`);
		if (p.mountpoint) bits.push(`mounted at ${p.mountpoint}`);
		return bits.join(' · ');
	}
	function what(c) {
		if (c.action === 'adopt') return 'Recorded as it is: nothing runs. Packrat takes over alerts and maintenance.';
		if (c.snapraid) return `Mount the data disks, pool them with mergerfs at /mnt/media`;
		if (c.pool.engine === 'zfs') return `zpool import${ro ? ' -o readonly=on' : ''} ${c.pool.name}`;
		return `mdadm --assemble ${c.pool.name} · mount${ro ? ' read-only' : ''} at /srv/${c.pool.name.replace(/^md\//, '')}`;
	}

	function channel() {
		if (alertKind === 'ntfy') return { kind: 'ntfy', enabled: true, url: ntfy.trim() };
		if (alertKind === 'email') {
			const [host, port] = mail.smtp_host.trim().split(':');
			return { kind: 'email', enabled: true, smtp_host: host, ...(port ? { smtp_port: +port } : {}), security: mail.security, username: mail.username.trim(),
				...(mail.password ? { password: mail.password } : {}), from: mail.from.trim(), to: mail.to.split(',').map((s) => s.trim()).filter(Boolean) };
		}
		return null;
	}
	// Tests the destination as typed without saving it: only Finish saves
	// the alerts, and only the final choice (#36).
	async function sendTest() {
		testing = true; tested = '';
		try {
			const d = (await api.testDraft(channel())).deliveries?.[0];
			tested = d?.status === 'sent' ? 'Sent. Check that it arrived.' : `Failed: ${d?.error || 'not delivered'}`;
		} catch (e) { tested = `Failed: ${e.message}`; }
		testing = false;
	}

	const sysReq = $derived({ hostname: f.host.trim(), time_zone: f.tz.trim(), start: Object.keys(svc).filter((k) => svc[k]) });
	async function makePlans() {
		planning = true; plans = null; error = '';
		try {
			forced = !!(await api.mode()).forced_read_only;
			const system = await api.planSystem(sysReq);
			const imports = [];
			for (const c of offered(scan ?? (scan = await api.imports())).filter((c) => picks[c.pool.id] === 'take')) {
				const o = opts(c);
				try { imports.push({ c, o, plan: await api.planImport(o) }); }
				catch (e) { imports.push({ c, o, error: e.message }); }
			}
			plans = { system, imports };
		} catch (e) { error = e.message; }
		planning = false;
	}
	// A pool that couldn't be planned stays on the review until it is
	// planned or explicitly skipped (#37).
	async function replan(i) {
		i.retrying = true;
		try { i.plan = await api.planImport(i.o); i.error = ''; i.skip = false; }
		catch (e) { i.error = e.message; }
		i.retrying = false;
	}
	const unplanned = $derived(plans ? plans.imports.filter((i) => i.error && !i.skip) : []);
	const pkrLines = $derived(!plans ? [] : [
		plans.system.commands.length ? plans.system.pkr : '',
		...plans.imports.filter((i) => i.plan).map((i) => i.plan.pkr),
		channel() ? (alertKind === 'ntfy' ? `pkr notify set ntfy --url ${ntfy.trim()}` : `pkr notify set email --smtp ${mail.smtp_host.trim()} --from ${mail.from.trim()} --to ${mail.to.trim()}${mail.username.trim() ? ` --user ${mail.username.trim()}` : ''}`) : ''
	].filter(Boolean));
	const runText = $derived(!plans ? '' : [...plans.system.commands, ...plans.imports.flatMap((i) => i.plan ? [`# ${i.plan.action} ${i.plan.name}`, ...(i.plan.text ? i.plan.text.split('\n') : [])] : [`# ${i.c.pool.name}: ${i.error}`])].join('\n'));

	async function next() {
		error = '';
		busy = true;
		try {
			if (step === 0) {
				if (!view) {
					useView(await api.setupBegin(code));
					return;
				}
				if (!HOST.test(f.host.trim())) throw new Error('Hostname: lowercase letters, digits and hyphens, such as vault or vault-01.');
				if (view.time_zones.length && !view.time_zones.includes(f.tz.trim())) throw new Error(`Time zone ${f.tz} is not known. Pick one from the list, such as Europe/Berlin.`);
				step = 1;
			} else if (step === 1) {
				if (!adminDone) {
					if (f.pw.length < 8) throw new Error('The password needs at least 8 characters.');
					if (f.pw !== f.pw2) throw new Error('The passwords don’t match.');
					await api.setupAdmin(code, f.user.trim(), f.pw);
					f.pw = f.pw2 = '';
					adminDone = true;
					auth = await api.authState();
					if (mfa) { totp = await api.meTOTPBegin(); return; }
				} else if (mfa && !totpOn) {
					if (!totp) { totp = await api.meTOTPBegin(); return; }
					await api.meTOTPEnable(totp.secret, totpCode.replace(/\s/g, ''));
					totpOn = true;
				}
				step = 2;
			} else if (step === 2) {
				step = 3;
				loadScan();
			} else if (step === 5) {
				const c = channel();
				if (c?.kind === 'ntfy' && !/^https?:\/\/[^/]+\/[^/\s]+$/.test(c.url)) throw new Error('ntfy: enter the server and topic, such as https://ntfy.sh/my-nas-alerts.');
				if (c?.kind === 'email' && (!c.smtp_host || !c.from || !c.to.length)) throw new Error('Email: enter the SMTP server, the from address and at least one to address.');
				step = 6;
				makePlans();
			} else {
				step += 1;
			}
		} catch (e) {
			error = e.message;
		} finally {
			busy = false;
			save();
		}
	}
	function back() { error = ''; if (step > 0) step -= 1; save(); }
	function go(i) {
		if (i < step && !(i <= 1 && !view)) { error = ''; step = i; save(); }
	}

	async function saveAlerts(log) {
		const c = channel();
		if (!c) return;
		// Send test used the saved password or token when none was typed;
		// saving must keep it too ("••••" means keep, an empty field clears).
		if (c.kind === 'email' && !c.password) c.password = '••••';
		if (c.kind === 'ntfy') c.token = '••••';
		try { await api.saveChannel(c); log.push(`Alerts go to ${c.kind === 'ntfy' ? c.url : c.to.join(', ')}.`); }
		catch (e) { log.push(`Alerts not saved: ${e.message}`); }
	}
	async function finish(manage) {
		if (unplanned.length) return;
		busy = true; error = '';
		const log = [], failed = [];
		const skipped = plans.imports.filter((i) => i.error).map((i) => `${i.c.pool.name} was skipped: it couldn’t be planned (${i.error}). Take it over later under Storage › Import or adopt.`);
		try {
			if (manage && !managing) {
				const r = await api.setMode('managing', 'MANAGE');
				auth = { ...auth, mode: r.mode };
				log.push('Packrat now manages this NAS.');
			}
			if (manage) {
				if (plans.system.commands.length) {
					const r = await api.applySystem({ ...sysReq, revision: plans.system.revision });
					log.push(...r.log);
					if (!r.ok) failed.push(`System settings: ${r.error}`);
				}
				for (const i of plans.imports.filter((i) => i.plan)) {
					try {
						const r = await api.applyImport({ ...i.o, revision: i.plan.revision });
						log.push(...r.log.map((l) => l.op + (l.error ? ` (failed: ${l.error})` : '')));
						if (!r.ok) failed.push(`${i.c.pool.name}: ${r.summary || 'failed'}`);
					} catch (e) { failed.push(`${i.c.pool.name}: ${e.message}`); }
				}
			}
			await saveAlerts(log);
			await api.setupFinish();
			sessionStorage.removeItem(DRAFT);
			done = { manage, log, failed, skipped, pending: manage ? [] : pkrLines.filter((l) => !l.startsWith('pkr notify')) };
		} catch (e) {
			error = e.message;
		}
		busy = false;
	}
	async function skip() {
		try { await api.setupFinish(); sessionStorage.removeItem(DRAFT); goto('/'); } catch (e) { error = e.message; }
	}

	const speed = (p) => !p.speed_mbps ? '' : p.speed_mbps >= 1000 ? `${p.speed_mbps / 1000} GbE` : `${p.speed_mbps} Mb/s`;
	const hw = $derived(!view ? [] : [
		['CPU', view.hardware.cpu || `${view.hardware.cpus} threads`],
		['Memory', bytes(view.hardware.mem_bytes)],
		['Disks', `${view.hardware.disks} found`],
		['Network', `${view.network.ports.length} ${view.network.ports.length === 1 ? 'port' : 'ports'}${view.network.ports.some((p) => p.speed_mbps) ? ` · up to ${speed(view.network.ports.reduce((a, p) => (p.speed_mbps > a.speed_mbps ? p : a)))}` : ''}`],
		['System', view.hardware.os || '—']
	]);
	const taking = $derived(offered(scan).filter((c) => picks[c.pool.id] === 'take'));
	const review = $derived([
		['Hostname', `${f.host} · ${f.tz}`],
		['Admin', `${f.user}${totpOn ? ' · two-factor login on' : ''}`],
		['Network', view?.network.ports.filter((p) => p.default).map((p) => `${p.name} · ${p.addresses?.[0] ?? 'no address'}${p.dhcp ? ' (DHCP)' : ''}`).join(', ') || 'unchanged'],
		['Storage', taking.length ? taking.map((c) => `${c.action === 'adopt' ? 'Adopt' : 'Import'} ${c.pool.name}`).join(', ') + (taking.some((c) => c.action === 'import') && ro ? ' · read-only first' : '') : 'Nothing taken over'],
		['Services', [...Object.keys(svc).filter((k) => svc[k]).map((k) => k.toUpperCase()), 'SSH'].join(' · ')],
		['Alerts', alertKind === 'ntfy' ? `ntfy · ${ntfy}` : alertKind === 'email' ? `Email · ${mail.to}` : 'Not now']
	]);
	const nextLabel = $derived(step === 0 && !view ? 'Check code' : step === 1 && !adminDone ? 'Create account' : step === 1 && mfa && !totpOn ? (totp ? 'Turn on two-factor login' : 'Next') : 'Next');
</script>

<svelte:head><title>{tabTitle(view?.hostname ?? auth?.hostname, 'First-run setup')}</title></svelte:head>

<div class="screen">
	<header class="top">
		<Mark size={44} />
		<span class="word">Packrat</span>
		<span class="muted small">{fromSystem ? 'Restore settings' : 'First-run setup'}</span>
		{#if loggedIn && !done && !restoring}<button class="link" onclick={skip}>Skip setup</button>{/if}
	</header>

	{#if restoring}
		<section aria-labelledby="step-h" class="card main alone">
			<Restore signedIn={fromSystem} bind:step={rstep} fresh={page.url.searchParams.get('restore') === 'new'} onback={restoreBack} onopen={() => goto(fromSystem ? '/' : '/login')} />
		</section>
	{:else}
	<div class="cols">
		<nav aria-label="Setup steps" class="steps">
			<ol>
				{#each STEPS as [label], i (label)}
					<li><button class:cur={i === step} class:past={i < step || done} aria-current={i === step ? 'step' : undefined} onclick={() => go(i)}>
						<span class="badge">{i < step || done ? '✓' : i + 1}</span><span>{label}</span>
					</button></li>
				{/each}
			</ol>
		</nav>

		<section aria-labelledby="step-h" class="card main">
			<div>
				<div class="small muted kick">Step {step + 1} of 7</div>
				<h1 id="step-h">{done ? 'Setup is done' : step === 0 && view && !isNew ? 'Welcome' : STEPS[step][1]}</h1>
				<p class="lede">{step === 0 && view && !isNew ? 'Is this a new NAS, or one you had before?' : done ? (done.manage ? 'Packrat manages this NAS now.' : 'Packrat stays in read-only mode: it watches but doesn’t change anything yet.') : STEPS[step][2]}</p>
			</div>

			{#if error}<div class="banner err" role="alert">{error}</div>{/if}

			{#if done}
				<div class="ok-box" role="status">
					<span>{short} is ready.{done.failed.length ? ' Some steps failed; see below.' : done.skipped.length ? ' Some storage was skipped; see below.' : ''}</span>
					<button class="primary ok" onclick={() => goto('/')}>Open dashboard</button>
				</div>
				<p class="note info">If the system disk fails, users, shares, plans, keys and passwords go with it. <a href="/backups?settings=setup">Back up this NAS's settings</a> to a restic repository, now or later.</p>
				{#each done.failed as x, i (i)}<p class="note err">{x}</p>{/each}
				{#each done.skipped as x, i (i)}<p class="note warn">{x}</p>{/each}
				{#if done.log.length}<pre class="code mono">{done.log.join('\n')}</pre>{/if}
				{#if done.pending.length}
					<div>
						<h2>Still to do</h2>
						<p class="muted small">Switch to managing (the banner at the top), then run these, or use the Storage pages:</p>
						<pre class="code mono">{done.pending.join('\n')}</pre>
					</div>
				{/if}
			{:else if step === 0}
				{#if !view}
					<div class="col">
						<p class="note info">For safety, setup needs the one-time code from the NAS, so nobody else on your network can claim it. On the NAS, run <span class="mono">sudo pkr setup code</span>, or find it in the log: <span class="mono">journalctl -u packratd</span>.</p>
						<label class="fld">Setup code
							<input class="mono codein" bind:value={code} autocomplete="off" spellcheck="false" placeholder="XXXX-XXXX" onkeydown={(e) => e.key === 'Enter' && next()} />
						</label>
						<p class="small muted">Prefer the terminal? <span class="mono">sudo pkr admin init</span> creates the admin account instead, and you can skip this wizard.</p>
					</div>
				{:else if !isNew}
					<div class="ways">
						<button onclick={() => (isNew = true)}><strong>Set up as new</strong><span>Name it, create your admin account, and take over the storage that’s here.</span></button>
						<button disabled={busy} onclick={openRestore}><strong>Restore from a backup</strong><span>Bring back users, shares, plans and passwords from a settings backup. Have your recovery sheet ready.</span></button>
					</div>
				{:else}
					<div class="hw">
						{#each hw as [k, v] (k)}<div class="tile"><div class="small muted">{k}</div><div class="hv">{v}</div></div>{/each}
					</div>
					<div class="fields">
						<label class="fld">Hostname
							<input class="mono" bind:value={f.host} spellcheck="false" autocomplete="off" />
							<span class="hint">Reachable as {short}.local</span>
						</label>
						<label class="fld">Time zone
							<input class="mono" bind:value={f.tz} list="zones" spellcheck="false" autocomplete="off" />
							<datalist id="zones">{#each view.time_zones as z (z)}<option value={z}></option>{/each}</datalist>
							<span class="hint">Scheduled scrubs and quiet hours use it</span>
						</label>
					</div>
				{/if}
			{:else if step === 1}
				{#if !adminDone}
					<div class="fields">
						<label class="fld">Username<input class="mono" bind:value={f.user} autocomplete="username" spellcheck="false" /></label>
						<label class="fld">Password<input type="password" bind:value={f.pw} autocomplete="new-password" /><span class="hint">At least 8 characters</span></label>
						<label class="fld">Confirm password<input type="password" bind:value={f.pw2} autocomplete="new-password" /></label>
					</div>
				{:else}
					<p class="note ok">The admin account <strong class="mono">{auth?.user ?? f.user}</strong> exists, and you are logged in.</p>
				{/if}
				{#if !totpOn}
					<label class="check"><input type="checkbox" bind:checked={mfa} disabled={!!totp} />Require a one-time code (TOTP) when signing in to the web UI</label>
				{:else}
					<p class="note ok">Two-factor login is on.</p>
				{/if}
				{#if totp && !totpOn}
					<div class="col">
						<p class="small">Add this to your authenticator app (most apps can also open the link as a QR code):</p>
						<div class="kv"><span class="muted small">Secret</span><span class="mono sel">{totp.secret}</span></div>
						<div class="kv"><span class="muted small">Link</span><span class="mono sel small">{totp.url}</span></div>
						<label class="fld">The 6-digit code it shows<input class="mono codein" bind:value={totpCode} inputmode="numeric" autocomplete="one-time-code" /></label>
					</div>
				{/if}
				<p class="note">Packrat signs in to the system on its own; this account doesn't change Linux logins, sudo or SSH. Change the password later with <span class="mono">sudo pkr admin passwd</span>.</p>
			{:else if step === 2}
				<div class="col">
					{#each view?.network.ports ?? [] as p (p.name)}
						<div class="rowbox">
							<span class="mono nm">{p.name}</span>
							<span class="grow t2">{[speed(p), p.driver, p.bond && 'bond', p.mac].filter(Boolean).join(' · ')}{#if p.addresses?.length}<br /><span class="mono small">{p.addresses.join(', ')}{p.dhcp ? ' · from DHCP' : ' · fixed'}{p.default ? ' · default route' : ''}</span>{/if}</span>
							<span class="pill {p.link === 'up' ? 'ok' : 'idle'}">{p.link === 'up' ? 'Link up' : 'No link'}</span>
						</div>
					{:else}<p class="muted">No network ports found.</p>{/each}
					{#if view?.network.gateway || view?.network.dns?.length}<p class="small muted">Gateway <span class="mono">{view.network.gateway || '—'}</span> · DNS <span class="mono">{view.network.dns?.join(', ') || '—'}</span></p>{/if}
					<p class="note info">A fixed address makes the NAS easy to find. Set one on the Network page after setup, or reserve this address for the NAS in your router’s DHCP settings.</p>
				</div>
			{:else if step === 3}
				<div class="col">
					{#if scanErr}<p class="note err">{scanErr}</p>{/if}
					{#if !scan && !scanErr}<p class="muted">Looking for pools and arrays…</p>{/if}
					{#each offered(scan) as c (c.pool.id)}
						{@const [st, cls] = statusOf(c)}
						<div class="rowbox wrap">
							<div class="grow">
								<div class="row" style="gap: 8px; flex-wrap: wrap"><strong>{c.pool.name}</strong><span class="tag">{engineLabel(c.pool.engine)}</span><span class="pill {cls}">{st}</span></div>
								<div class="small muted" style="margin-top: 4px">{desc(c)}</div>
								<div class="mono small t2" style="margin-top: 4px">{takeable(c) ? what(c) : 'Choose how to import it under Storage › Import after setup.'}</div>
							</div>
							<div class="seg" role="group" aria-label="What to do with {c.pool.name}">
								<button aria-pressed={picks[c.pool.id] === 'take'} disabled={!takeable(c)} onclick={() => (picks[c.pool.id] = 'take')}>{c.action === 'adopt' ? 'Adopt' : 'Import'}</button>
								<button aria-pressed={picks[c.pool.id] !== 'take'} onclick={() => (picks[c.pool.id] = 'leave')}>Leave alone</button>
							</div>
						</div>
					{/each}
					{#if scan && !offered(scan).length}<p class="note">No pools or arrays to take over{scan.candidates.some((c) => c.managed) ? ': Packrat already manages the ones it found' : ''}. Set up new ones later under Storage.</p>{/if}
					{#if scan?.unmounted}<p class="small muted">{scan.unmounted} unmounted {scan.unmounted === 1 ? 'disk' : 'disks'} could hold a SnapRAID array: look for it under Storage › Import after setup.</p>{/if}
					{#if offered(scan).some((c) => c.action === 'import' && !c.snapraid)}
						<label class="check"><input type="checkbox" bind:checked={ro} />Import read-only first, and switch to read-write after I've checked my files</label>
					{/if}
				</div>
			{:else if step === 4}
				<div class="svcs">
					{#each view?.services ?? [] as s (s.name)}
						<div class="rowbox">
							<div class="grow">
								<div style="font-weight: 600">{s.label}</div>
								<div class="small muted">{s.name === 'smb' ? 'Windows, macOS, phones and TVs' : s.name === 'nfs' ? 'Linux machines and media players' : 'Keys only, turned on per user under Users'}</div>
							</div>
							{#if s.can_start && !s.running}
								<button class="switch" aria-pressed={svc[s.name]} aria-label={s.label} onclick={() => (svc[s.name] = !svc[s.name])}><span></span></button>
							{:else}
								<span class="pill {s.running ? 'ok' : 'idle'}">{s.running ? 'Running' : s.installed ? 'Stopped' : 'Not installed'}</span>
							{/if}
						</div>
					{/each}
				</div>
				<p class="note">Services you leave off stay as they are. When firewalld runs, a share’s plan opens the firewall for what it needs.</p>
			{:else if step === 5}
				<div class="seg" role="group" aria-label="Where alerts go" style="align-self: flex-start">
					{#each [['ntfy', 'ntfy (phone)'], ['email', 'Email'], ['none', 'Not now']] as [k, l] (k)}
						<button aria-pressed={alertKind === k} onclick={() => { alertKind = k; tested = ''; }}>{l}</button>
					{/each}
				</div>
				{#if alertKind === 'ntfy'}
					<label class="fld">ntfy server and topic<input class="mono" bind:value={ntfy} spellcheck="false" />
						<span class="hint">Install the ntfy app and subscribe to this topic. Anyone who knows the topic can read the alerts, so keep it hard to guess.</span></label>
				{:else if alertKind === 'email'}
					<div class="fields">
						<label class="fld">SMTP server<input class="mono" bind:value={mail.smtp_host} placeholder="smtp.example.net:587" spellcheck="false" /></label>
						<label class="fld">Security
							<select bind:value={mail.security}><option value="starttls">STARTTLS</option><option value="tls">TLS</option><option value="none">None</option></select></label>
						<label class="fld">User name (optional)<input bind:value={mail.username} autocomplete="off" /></label>
						<label class="fld">Password<input type="password" bind:value={mail.password} autocomplete="new-password" /></label>
						<label class="fld">From<input bind:value={mail.from} placeholder="nas@example.net" /></label>
						<label class="fld">To<input bind:value={mail.to} placeholder="you@example.net" /><span class="hint">Several: separate with commas</span></label>
					</div>
				{:else}
					<p class="note">Set up alerts later under Notifications. Until then Packrat shows problems only on its own pages.</p>
				{/if}
				{#if alertKind !== 'none'}
					<div class="row" style="gap: 12px; flex-wrap: wrap">
						<button class="btn" onclick={sendTest} disabled={testing}>{testing ? 'Sending…' : 'Send a test'}</button>
						{#if tested}<span class="small" class:muted={!tested.startsWith('Failed')} style={tested.startsWith('Failed') ? 'color: var(--er)' : ''}>{tested}</span>{/if}
					</div>
					<p class="small muted">Critical alerts, warnings and job results go here; change the routing later under Notifications.</p>
				{/if}
			{:else if step === 6}
				<dl class="review">
					{#each review as [k, v] (k)}<dt>{k}</dt><dd>{v}</dd>{/each}
				</dl>
				{#if planning}<p class="muted">Working out the plan…</p>{/if}
				{#if plans}
					{#each [...plans.system.warnings ?? [], ...plans.imports.flatMap((i) => i.plan?.warnings ?? [])] as w, i (i)}<p class="note warn">{w}</p>{/each}
					{#each plans.imports.filter((i) => i.error) as i (i.c.pool.id)}
						<div class={i.skip ? 'note warn' : 'note err'} role="alert">
							<strong>{i.c.pool.name} couldn’t be planned:</strong> {i.error}
							{#if i.skip}Setup finishes without it; you can take it over later under Storage › Import or adopt.{/if}
							<div style="display: flex; gap: 8px; margin-top: 8px">
								<button class="btn" disabled={i.retrying} onclick={() => replan(i)}>{i.retrying ? 'Trying…' : 'Try again'}</button>
								{#if !i.skip}<button class="btn" onclick={() => (i.skip = true)}>Skip it</button>{/if}
							</div>
						</div>
					{/each}
					{#each plans.system.notes ?? [] as n, i (i)}<p class="note info">{n}</p>{/each}
					{#if runText}
						<div>
							<div class="small muted" style="margin-bottom: 6px">What Packrat will run</div>
							<pre class="code mono">{runText}</pre>
						</div>
					{:else}
						<p class="note">Nothing runs on the system: the settings above are already in place.</p>
					{/if}
					{#if pkrLines.length}<div class="mono small muted">Same thing from a terminal:{#each pkrLines as l (l)}<div style="color: var(--tx)">{l}</div>{/each}</div>{/if}
					{#if unplanned.length}<p class="note">Try {unplanned.map((i) => i.c.pool.name).join(', ')} again or skip {unplanned.length === 1 ? 'it' : 'them'} to finish.</p>{/if}
					<div class="finish">
						<div class="choice">
							<h2>Finish and start managing</h2>
							<p class="small muted">Packrat applies everything above, then runs scheduled scrubs, syncs and SMART tests, and writes config files when you change shares. Every change still shows its commands first.</p>
							{#if forced}
								<p class="note warn">packratd was started with <span class="mono">-read-only</span> (the installer does this), so it can't manage yet. Finish in read-only mode; later, restart packratd without the flag and switch to managing.</p>
							{:else if !managing}
								<label class="fld">Type MANAGE to confirm<input class="mono" bind:value={typed} autocomplete="off" /></label>
							{/if}
							<button class="primary" disabled={busy || forced || unplanned.length > 0 || (!managing && typed !== 'MANAGE')} onclick={() => finish(true)}>{busy ? 'Working…' : 'Finish and start managing'}</button>
						</div>
						{#if !managing}
							<div class="choice">
								<h2>Finish in read-only mode</h2>
								<p class="small muted">Packrat only watches: it saves the alerts and changes nothing else. The rest stays a plan you can apply later.</p>
								<button class="btn" disabled={busy || unplanned.length > 0} onclick={() => finish(false)}>Finish in read-only mode</button>
							</div>
						{/if}
					</div>
				{/if}
			{/if}

			{#if !done}
				<div class="nav">
					<button class="btn" onclick={back} disabled={step === 0 || (step === 2 && !view) || busy}>Back</button>
					<span class="small muted" style="margin-left: auto; align-self: center">{step + 1} / 7</span>
					{#if step < 6 && !(step === 0 && view && !isNew)}<button class="primary" onclick={next} disabled={busy}>{busy ? 'Working…' : nextLabel}</button>{/if}
				</div>
			{/if}
		</section>
	</div>
	{/if}
</div>

<style>
	.screen { position: relative; z-index: 1; min-height: 100vh; box-sizing: border-box; padding: 32px 24px 48px; display: flex; flex-direction: column; align-items: center; gap: 24px; }
	.top { width: 100%; max-width: 1080px; min-height: 36px; display: flex; align-items: center; gap: 10px; }
	.word { font-weight: 700; font-size: 20px; }
	.link { margin-left: auto; min-height: 36px; padding: 0 12px; border-radius: 8px; border: 1px solid var(--bd); background: var(--sf); color: var(--t2); font: inherit; font-size: 13px; cursor: pointer; }
	.cols { width: 100%; max-width: 1080px; display: flex; flex-wrap: wrap; gap: 24px; align-items: flex-start; }
	.main.alone { flex: none; width: 100%; max-width: 860px; box-sizing: border-box; gap: 14px; }
	.ways { display: flex; flex-wrap: wrap; gap: 12px; }
	.ways button { flex: 1 1 240px; min-width: 0; display: flex; flex-direction: column; gap: 6px; padding: 18px; border-radius: 10px; border: 1px solid var(--bd); background: var(--sf); color: var(--tx); font: inherit; text-align: left; cursor: pointer; }
	.ways button:hover { border-color: var(--ac); }
	.ways strong { font-size: 15px; }
	.ways span { font-size: 13px; line-height: 1.5; color: var(--mu); }
	.steps { flex: 1 1 220px; min-width: 0; }
	.steps ol { list-style: none; margin: 0; padding: 0; display: flex; flex-direction: column; gap: 4px; }
	.steps button { width: 100%; display: flex; align-items: center; gap: 12px; min-height: 44px; padding: 0 12px; border: 0; border-radius: 8px; font: inherit; text-align: left; cursor: pointer; background: transparent; color: var(--mu); }
	.steps button.past { color: var(--tx); }
	.steps button.cur { background: var(--as); color: var(--at); font-weight: 600; }
	.badge { width: 24px; height: 24px; flex: none; border-radius: 50%; display: grid; place-items: center; font-size: 12px; font-weight: 600; background: var(--sb); color: var(--mu); }
	.past .badge { background: var(--os); color: var(--ok); }
	.cur .badge { background: var(--ac); color: var(--on); }
	.main { flex: 4 1 560px; min-width: 0; padding: 28px; display: flex; flex-direction: column; gap: 20px; }
	h1 { margin: 6px 0; font-size: 26px; font-weight: 700; letter-spacing: -0.02em; }
	h2 { margin: 0 0 6px; font-size: 15px; font-weight: 600; }
	.kick { font-weight: 500; }
	.lede { margin: 0; color: var(--t2); line-height: 1.5; }
	.col { display: flex; flex-direction: column; gap: 10px; }
	.hw { display: grid; grid-template-columns: repeat(auto-fit, minmax(150px, 1fr)); gap: 10px; }
	.tile { padding: 12px; border-radius: 10px; background: var(--sb); }
	.hv { font-weight: 600; margin-top: 2px; }
	.fields { display: grid; grid-template-columns: repeat(auto-fit, minmax(240px, 1fr)); gap: 14px; }
	.fld { display: flex; flex-direction: column; gap: 6px; font-size: 13px; font-weight: 500; }
	.fld input, .fld select { min-height: 44px; box-sizing: border-box; padding: 0 12px; border-radius: 8px; border: 1px solid var(--bd); background: var(--sf); color: var(--tx); font: inherit; font-weight: 400; }
	.codein { font-size: 18px; letter-spacing: 0.12em; max-width: 260px; }
	.hint { font-size: 12px; color: var(--mu); font-weight: 400; line-height: 1.4; }
	.check { display: flex; align-items: center; gap: 10px; min-height: 44px; }
	.check input { width: 18px; height: 18px; accent-color: var(--ac); }
	.kv { display: flex; gap: 12px; align-items: baseline; }
	.kv > span:first-child { width: 48px; flex: none; }
	.sel { user-select: all; word-break: break-all; }
	.rowbox { display: flex; align-items: center; gap: 12px 16px; padding: 12px 14px; border-radius: 10px; border: 1px solid var(--bd); }
	.rowbox.wrap { flex-wrap: wrap; }
	.nm { font-weight: 500; width: 64px; flex: none; }
	.grow { flex: 1 1 300px; min-width: 0; }
	.t2 { color: var(--t2); }
	.svcs { display: grid; grid-template-columns: repeat(auto-fit, minmax(240px, 1fr)); gap: 10px; }
	.svcs .grow { flex-basis: auto; }
	.switch { width: 44px; height: 26px; flex: none; border-radius: 13px; border: 0; padding: 3px; cursor: pointer; display: flex; justify-content: flex-start; background: var(--pa); }
	.switch[aria-pressed='true'] { justify-content: flex-end; background: var(--ac); }
	.switch span { width: 20px; height: 20px; border-radius: 50%; background: var(--code-tx); box-shadow: var(--knob-shadow); }
	.seg button:disabled { opacity: 0.5; cursor: not-allowed; }
	.note { margin: 0; padding: 12px; border-radius: 8px; background: var(--sb); color: var(--t2); font-size: 13px; line-height: 1.45; }
	.note.info { background: var(--as); color: var(--at); }
	.note.warn { background: var(--ws); color: var(--wn); }
	.note.err { background: var(--es); color: var(--er); }
	.note.ok { background: var(--os); color: var(--ok); }
	.review { margin: 0; display: grid; grid-template-columns: minmax(120px, auto) 1fr; font-size: 13px; }
	.review dt { padding: 10px 12px 10px 0; color: var(--mu); border-top: 1px solid var(--bd); }
	.review dd { margin: 0; padding: 10px 0; border-top: 1px solid var(--bd); word-break: break-word; }
	.code { margin: 0; padding: 12px 14px; border-radius: 8px; background: var(--code); color: var(--code-tx); font-size: 12px; line-height: 1.6; white-space: pre-wrap; word-break: break-word; max-height: 320px; overflow-y: auto; }
	.finish { display: grid; grid-template-columns: repeat(auto-fit, minmax(260px, 1fr)); gap: 12px; }
	.choice { display: flex; flex-direction: column; gap: 10px; padding: 16px; border-radius: 10px; border: 1px solid var(--bd); }
	.choice p { margin: 0; line-height: 1.45; }
	.choice button { margin-top: auto; }
	.ok-box { padding: 16px; border-radius: 10px; background: var(--os); color: var(--ok); display: flex; flex-wrap: wrap; gap: 12px; align-items: center; }
	.ok-box span { flex: 1; min-width: 220px; font-weight: 500; }
	.nav { display: flex; gap: 8px; padding-top: 8px; border-top: 1px solid var(--bd); flex-wrap: wrap; }
	.nav .btn { min-height: 44px; padding: 0 18px; }
	.primary { min-height: 44px; padding: 0 20px; border-radius: 8px; border: 0; background: var(--ac); color: var(--on); font: inherit; font-weight: 600; cursor: pointer; }
	.primary.ok { background: var(--ok); color: var(--on); }
	.primary:disabled, .btn:disabled { opacity: 0.5; cursor: not-allowed; }
	@media (max-width: 760px) {
		.screen { padding: 16px 12px 32px; }
		.steps { display: none; }
		.main { padding: 20px 16px; }
	}
</style>
