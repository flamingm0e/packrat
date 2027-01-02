<script>
	// Docker › Container logs (owner, 2026-12-30; design:
	// docker-logs/Main.dc.html): lines of one or several containers, of any
	// stacks, as they write them.
	import { goto } from '$app/navigation';
	import { page } from '$app/state';
	import { tick, untrack } from 'svelte';
	import { api, containerLinesDownloadURL } from '#lib/api.js';
	import { poll, SLOW_LIMIT } from '#lib/poll.js';
	import { LEVELS, TIMES, around, fromURL, gaps, liveQuery, logName, logsHref, mark, merge, oldest, picked, rowOf, shorten, toCommand, toQuery, trim, when } from '#lib/dockerlogs.js';
	import Modal from '#lib/Modal.svelte';

	const KEEP = 3000; // lines on the page while new ones come
	const BACK = 5000; // ms looked back at each read: containers' lines don't arrive in time order
	let lines = $state.raw([]), waiting = $state.raw([]), src = $state({}), more = $state({}), tz = $state('');
	let stacks = $state(null), listErr = $state(''), error = $state(''), loading = $state(false), older = $state(false);
	let paused = $state(false), openId = $state(''), copied = $state(''), down = $state(false), listOpen = $state(false), find = $state(''), text = $state('');
	let box = $state(), asked = null, typing, mine = 0, byScroll = false;

	const f = $derived(fromURL(page.url.searchParams));
	const on = $derived(stacks ? picked(f.of, stacks) : []);
	const set = (o) => goto(logsHref({ ...f, line: '', ...o }), { replaceState: true, keepFocus: true, noScroll: true });

	const atEnd = () => !box || box.scrollHeight - box.scrollTop - box.clientHeight < 40;
	async function toEnd() { await tick(); if (box) box.scrollTop = box.scrollHeight; }

	// (a read of only the new lines doesn't know what the others said)
	const sources = (r, was = {}) => { src = Object.fromEntries(r.of.map((s) => [s.of, { ...s, unmarked: s.unmarked || was[s.of]?.unmarked, looked: s.looked || was[s.of]?.looked }])); tz = r.time_zone; };
	const tooOld = (e) => (e.status === 404 ? 'The Packrat on this system is from before the log viewer: update it to read its containers’ logs here.' : e.message);

	async function load(q) {
		asked?.abort();
		const n = ++mine;
		lines = []; waiting = []; more = {}; src = {}; error = ''; openId = q.line; paused = false; byScroll = false;
		loading = q.of.length > 0;
		if (!q.of.length) return;
		asked = new AbortController();
		try {
			const r = await api.containerLines({ ...toQuery(q, Date.now()), ...(q.line ? { tail: 2000 } : q.of.length === 1 && q.of[0].includes('/') ? { tail: 300 } : {}) }, asked.signal);
			if (n !== mine) return;
			sources(r);
			more = Object.fromEntries(r.of.map((s) => [s.of, !!s.more]));
			lines = merge([], r.lines);
			if (!q.line) await toEnd();
			else { await tick(); box?.querySelector('.line.on')?.scrollIntoView({ block: 'center' }); }
		} catch (e) {
			if (n === mine) error = tooOld(e);
		} finally {
			if (n === mine) loading = false;
		}
	}
	$effect(() => {
		const q = f;
		untrack(() => { if (text.trim() !== q.search) text = q.search; load(q); });
	});
	$effect(() => () => { mine++; asked?.abort(); clearTimeout(typing); });

	// The list of stacks and containers.
	$effect(() => poll(async (signal) => {
		try {
			const ov = await api.dockerBrief(signal);
			stacks = ov.stacks.filter((s) => s.containers.length);
			listErr = !ov.installed ? 'Docker isn’t installed on this system.' : ov.running ? '' : 'The Docker engine isn’t running.';
		} catch (e) { listErr = e.message; }
	}, () => 15000, () => document.hidden, SLOW_LIMIT));

	// New lines every 2 seconds, from a little before the newest one.
	const ends = $derived(f.time === 'range' && !!f.until);
	$effect(() => {
		if (!f.of.length || ends) return;
		return poll(async (signal) => {
			const n = mine, q = f, newest = (waiting.at(-1) ?? lines.at(-1))?.time;
			try {
				const cutoff = newest ? Date.parse(newest) - BACK : -Infinity;
				const r = await api.containerLines(newest ? liveQuery(q, Date.now(), cutoff) : toQuery(q, Date.now()), signal);
				if (n !== mine) return;
				sources(r, src);
				error = '';
				// A server-side start filter can return older history too.
				const reached = new Set(r.lines.filter((l) => Date.parse(l.time) < cutoff).map((l) => l.of));
				const gap = newest && r.of.some((s) => s.more && !reached.has(s.of));
				r.lines = r.lines.filter((l) => Date.parse(l.time) >= cutoff);
				const have = new Set([...lines, ...waiting].map((l) => l.id)), add = r.lines.filter((l) => !have.has(l.id));
				if (!add.length) return;
				if (paused) {
					const t = trim(merge(waiting, add), KEEP);
					waiting = t.lines;
					if (gap || t.lost.length) missed = true;
					return;
				}
				// more than fit in one answer: start again from the newest
				if (gap) { lines = merge([], r.lines); for (const s of r.of) more[s.of] = true; }
				else append(add);
				await toEnd();
			} catch (e) { if (n === mine) error = tooOld(e); }
		}, () => 2000, () => loading || document.hidden, SLOW_LIMIT);
	});
	let missed = false; // while paused, more came than is kept

	function append(add) {
		const t = trim(merge(lines, add), KEEP);
		lines = t.lines;
		for (const o of t.lost) more[o] = true;
	}
	function pause() { paused = true; missed = false; }
	async function resume() {
		paused = false; byScroll = false; openId = '';
		if (missed) { missed = false; return load({ ...f, line: '' }); }
		const add = waiting;
		waiting = [];
		append(add);
		await toEnd();
	}
	// Scrolling up pauses, and scrolling back to the end goes on.
	function scrolled() {
		if (ends || loading || older) return;
		if (!paused && !atEnd()) { pause(); byScroll = true; }
		else if (paused && byScroll && !openId && atEnd()) resume();
	}

	async function showOlder(of) {
		const n = mine, q = f;
		older = true;
		const height = box.scrollHeight, top = box.scrollTop;
		if (!paused && !ends) { pause(); byScroll = true; }
		try {
			const r = await api.containerLines({ ...toQuery(q, Date.now()), of, before: oldest(lines, of), tail: of.length === 1 ? 300 : 100 });
			if (n !== mine) return;
			lines = merge(lines, r.lines);
			for (const s of r.of) { more[s.of] = !!s.more; if (src[s.of]) src[s.of].looked = s.looked; }
			await tick();
			if (box) box.scrollTop = top + box.scrollHeight - height; // the same lines stay in view
		} catch (e) { if (n === mine) error = e.message; } finally { await tick(); older = false; }
	}

	function pick(names, yes) {
		const next = yes ? [...on, ...names] : on.filter((x) => !names.includes(x));
		set({ of: shorten(next, stacks) });
	}
	function typed() {
		clearTimeout(typing);
		typing = setTimeout(() => set({ search: text.trim() }), 400);
	}
	function toggle(l) {
		if (window.getSelection()?.toString()) return; // text is being selected
		openId = openId === l.id ? '' : l.id;
		if (openId && !paused && !ends) { pause(); byScroll = true; }
		if (openId) tick().then(() => box?.querySelector('.line.on')?.scrollIntoView({ block: 'nearest' }));
		else tick().then(scrolled);
	}
	async function copy(l) {
		try { await navigator.clipboard.writeText(l.text); copied = l.id; setTimeout(() => (copied = ''), 2000); } catch { /* the line is there to select */ }
	}

	const named = $derived(Object.values(src));
	const oneStack = $derived(new Set(named.map((s) => s.of.split('/')[0])).size < 2);
	const names = $derived([...new Set([...on, ...lines.map((l) => l.of)])]);
	const hue = (of) => `var(--log-${(names.indexOf(of) % 6) + 1})`;
	const short = (of) => (oneStack ? of.slice(of.indexOf('/') + 1) : of);
	const widest = $derived(Math.min(24, Math.max(0, ...named.map((s) => short(s.of).length))));
	const title = $derived(!f.of.length ? 'No container picked' : f.of.length === 1 ? f.of[0].split('/').filter(Boolean).at(-1) : `${named.length || on.length || f.of.length} containers`);
	const begins = $derived(gaps(lines, more));
	const withMore = $derived(named.map((s) => s.of).filter((o) => more[o] && lines.some((l) => l.of === o)));
	const running = $derived(named.some((s) => s.state === 'running'));
	const filtered = $derived(f.level !== 'all' || !!f.search);
	const list = (a) => (a.length < 2 ? a.join('') : a.slice(0, -1).join(', ') + ' and ' + a.at(-1));
	const unmarked = $derived(named.filter((s) => s.unmarked).map((s) => short(s.of)));
	const looked = $derived(named.filter((s) => s.looked));
	const stopped = $derived(named.filter((s) => s.stopped && (named.length === 1 || s.exit_code)));
	const failed = $derived(named.filter((s) => s.error));
	const shownStacks = $derived((stacks ?? []).map((s) => {
		const all = s.containers.map((c) => ({ of: s.name + '/' + logName(c), name: logName(c), state: c.state })).filter((c, i, a) => a.findIndex((x) => x.of === c.of) === i);
		return { name: s.name, all: all.map((c) => c.of), full: all.every((c) => on.includes(c.of)), items: all.filter((c) => c.of.toLowerCase().includes(find.trim().toLowerCase())) };
	}).filter((s) => s.items.length));
	const stamp = (t) => { const w = when(t, tz); return (w.includes(' ') ? w : 'Today ' + w) + (/\.\d{1,3}/.exec(t)?.[0] ?? ''); };
	const stoppedAt = (t) => { const w = when(t, tz); return w.includes(' ') ? `on ${w.slice(0, w.lastIndexOf(' '))} at ${w.slice(w.lastIndexOf(' ') + 1)}` : `today at ${w}`; };
	const facts = (l) => [['Time', stamp(l.time)], ['Container', l.of.replace('/', ' › ')], ...(l.fields ?? []).map((x) => [x.name, x.value])];
	const LV = { error: 'Error', warning: 'Warning' };
</script>

<div class="page">
	<header class="row" style="align-items: flex-end">
		<div style="flex: 1 1 280px; min-width: 0">
			<a href="/docker" class="small">← Docker</a>
			<h1>Container logs</h1>
			<p class="muted sub">What your containers write, as they write it. Pick one, several or a whole stack.</p>
		</div>
		<div class="row" style="gap: 8px">
			<button class={paused ? 'primary' : 'btn'} aria-pressed={paused} disabled={!f.of.length || ends} title={ends ? 'These lines have an end: nothing new comes' : ''} onclick={() => (paused ? resume() : pause())}>{paused ? 'Resume' : 'Pause'}</button>
			<button class="btn" disabled={!f.of.length} onclick={() => (down = true)}>Download…</button>
		</div>
	</header>

	<button class="which" aria-expanded={listOpen} onclick={() => (listOpen = !listOpen)}><span class="mono">{title}</span><span class="small">{listOpen ? 'Done' : 'Change'}</span></button>

	<div class="cols">
		<section class="card list" class:open={listOpen} aria-label="Containers">
			<div class="find"><input type="search" aria-label="Find a container" placeholder="Find a container" bind:value={find} /></div>
			{#if listErr}<p class="small muted none">{listErr}</p>{:else if stacks && !shownStacks.length}<p class="small muted none">{find ? 'No container by that name.' : 'There are no stacks with containers.'}</p>{/if}
			{#each shownStacks as s (s.name)}
				<div class="stack">
					<button class="whole" aria-pressed={s.full} onclick={() => pick(s.all, !s.full)}><span class="mono">{s.name}</span><span class="small">{s.full ? 'Clear' : 'Whole stack'}</span></button>
					{#each s.items as c (c.of)}
						{@const yes = on.includes(c.of)}
						<button class="one" class:yes aria-pressed={yes} onclick={() => pick([c.of], !yes)}>
							<span class="tick" aria-hidden="true" style={yes ? `background: ${hue(c.of)}; border-color: ${hue(c.of)}` : ''}>{yes ? '✓' : ''}</span>
							<span class="mono">{c.name}</span>
							{#if c.state !== 'running'}<span class="small muted">{c.state === 'exited' || c.state === 'dead' ? 'Stopped' : c.state[0].toUpperCase() + c.state.slice(1)}</span>{/if}
						</button>
					{/each}
				</div>
			{/each}
		</section>

		<div class="main">
			<section class="filters" aria-label="Filters">
				<div class="levels" role="group" aria-label="Level">
					{#each LEVELS as [k, l] (k)}<button aria-pressed={f.level === k} onclick={() => set({ level: k })}>{l}</button>{/each}
				</div>
				<select aria-label="Time" value={f.time} onchange={(e) => set({ time: e.currentTarget.value, since: '', until: '' })}>
					{#each TIMES as [k, l] (k)}<option value={k}>{l}</option>{/each}
				</select>
				<input type="search" class="text" aria-label="Find text" placeholder="Find text" maxlength="200" bind:value={text} oninput={typed} />
				{#if f.time === 'range'}
					{#if f.since.endsWith('Z')}
						<span class="small muted">{when(f.since, tz)} to {when(f.until, tz)}</span>
					{:else}
						<label class="small">From <input type="datetime-local" value={f.since} onchange={(e) => set({ since: e.currentTarget.value })} /></label>
						<label class="small">To <input type="datetime-local" value={f.until} onchange={(e) => set({ until: e.currentTarget.value })} /></label>
					{/if}
				{/if}
			</section>
			{#if error}<div class="banner err" role="alert">{error}</div>{/if}
			{#if unmarked.length}<p class="note info" role="status">Showing only lines that say they’re {f.level === 'error' ? 'errors' : 'warnings or errors'}. {list(unmarked)} also {unmarked.length === 1 ? 'has' : 'have'} lines that don’t say, and those are left out.</p>{/if}
			{#if filtered && looked.length}<p class="note info" role="status">Only the newest {looked[0].looked.toLocaleString()} lines of {list(looked.map((s) => short(s.of)))} were looked through. Pick a time to look further back.</p>{/if}
			{#each stopped as s (s.of)}<p class="note {s.exit_code ? 'warn' : 'info'}" role="status"><strong>{short(s.of)} isn’t running.</strong> It stopped {stoppedAt(s.stopped)} with exit code {s.exit_code}. {named.length === 1 ? 'These are its last lines.' : ''}</p>{/each}
			{#each failed as s (s.of)}<p class="note warn" role="status"><strong>{short(s.of)}:</strong> {s.error}</p>{/each}

			<section class="log" aria-label="Log lines" aria-busy={loading}>
				<div class="top"><span class="mono name">{title}</span><span>{loading ? 'Looking…' : filtered && lines.length ? `${lines.length.toLocaleString()} ${lines.length === 1 ? 'line' : 'lines'}` : tz ? `Times in ${tz}` : ''}</span>
					<span class="live" class:off={paused || !running}>{!f.of.length || loading || ends || !named.length ? '' : paused ? 'Paused' : running ? '● Live' : 'Not running'}</span></div>
				<!-- svelte-ignore a11y_no_noninteractive_tabindex (so the keyboard can scroll it) -->
				<div class="lines mono" role="region" aria-label="Lines" tabindex="0" bind:this={box} onscroll={scrolled} style="--names: {widest}ch">
					{#if withMore.length}<button class="act" disabled={older} onclick={() => showOlder(withMore)}>{older ? 'Looking…' : '↑ Show older lines'}</button>{/if}
					{#each lines as l (l.id)}
						{@const open = openId === l.id}
						{#if begins[l.id]}<div class="gap">Older lines of {short(l.of)} aren’t shown yet. <button class="act" disabled={older} onclick={() => showOlder([l.of])}>Show them</button></div>{/if}
						<div class="line" class:on={open}>
							<!-- svelte-ignore a11y_click_events_have_key_events, a11y_no_static_element_interactions (the time is the button; this is a bigger target for a mouse, and leaves the text to select) -->
							<div class="head" onclick={() => toggle(l)}>
								<button class="time" aria-expanded={open} title={l.time} onclick={(e) => { e.stopPropagation(); toggle(l); }}>{when(l.time, tz)}</button>
								{#if named.length > 1}<span class="svc" style="color: {hue(l.of)}">{short(l.of)}</span>{/if}
								<span class="msg">{#if LV[l.level]}<span class="lv {l.level}">{LV[l.level]}</span>{/if}{#each mark(rowOf(l), f.search) as p, i (i)}{#if p.hit}<mark>{p.t}</mark>{:else}<span class:mu={p.mu} class:bold={p.bold} style={p.color ? `color: ${p.color}` : ''}>{p.t}</span>{/if}{/each}</span>
							</div>
							{#if open}
								<div class="more">
									<dl>{#each facts(l) as [k, v], i (i)}<div><dt>{k}</dt><dd>{v}</dd></div>{/each}</dl>
									<div class="row" style="gap: 8px">
										<a class="dark" href={logsHref(around(f, l))}>Lines around it</a>
										<button class="dark" onclick={() => copy(l)}>{copied === l.id ? 'Copied' : 'Copy the line'}</button>
									</div>
								</div>
							{/if}
						</div>
					{/each}
					{#if !loading && !lines.length && !error}<p class="empty">{!f.of.length ? 'Pick a container or a whole stack to see its logs.' : filtered || f.time !== 'latest' ? 'No line matches these filters.' : failed.length === named.length && named.length ? '' : 'Nothing written yet.'}</p>{/if}
				</div>
				{#if paused}<div class="wait"><span role="status">Paused. {waiting.length ? `${waiting.length.toLocaleString()} new ${waiting.length === 1 ? 'line is' : 'lines are'} waiting.` : 'New lines wait here.'}</span><button onclick={resume}>↓ Jump to newest</button></div>{/if}
			</section>
			<p class="muted sub">Logs can hold names, addresses and passwords: look through a download before you share it. Same thing from a terminal: <span class="mono" style="color: var(--tx)">{toCommand(f, !!f.of.length && !paused && !ends)}</span></p>
		</div>
	</div>
</div>

<Modal bind:open={down} labelledby="dl-h">
	<div class="card dialog">
		<h2 id="dl-h">Download these lines</h2>
		<p style="margin: 0; line-height: 1.5">A text file with every line these filters match, oldest first: at most the newest 50,000 lines of each container, and 20 MB.</p>
		<p class="note warn">Logs can hold names, addresses and passwords: look through the file before you share it.</p>
		<div class="row" style="gap: 8px; justify-content: flex-end">
			<button class="btn" onclick={() => (down = false)}>Cancel</button>
			<a class="primary link" href={down ? containerLinesDownloadURL(toQuery(f, Date.now())) : '#dl-h'} download onclick={() => (down = false)}>Download</a>
		</div>
	</div>
</Modal>

<style>
	.sub { margin: 6px 0 0; font-size: 13px; line-height: 1.5; overflow-wrap: anywhere; }
	.note { margin: 0; padding: 10px 12px; border-radius: 8px; font-size: 13px; line-height: 1.5; }
	.note.info { background: var(--as); color: var(--at); }
	.note.warn { background: var(--ws); color: var(--wn); }
	.btn, .primary { min-height: 44px; }
	.primary { padding: 0 16px; border-radius: 8px; border: 0; background: var(--ac); color: var(--on); font: inherit; font-weight: 600; cursor: pointer; }
	.primary:disabled, .btn:disabled { opacity: .45; cursor: not-allowed; }
	.link { display: inline-flex; align-items: center; text-decoration: none; }
	.dialog { width: min(480px, 100%); box-sizing: border-box; background: var(--sf); display: flex; flex-direction: column; gap: 12px; }
	select, input { min-height: 44px; box-sizing: border-box; padding: 0 12px; border-radius: 8px; border: 1px solid var(--bd); background: var(--sf); color: var(--tx); font: inherit; }

	.which { display: none; min-height: 44px; padding: 8px 14px; border-radius: 8px; border: 1px solid var(--bd); background: var(--sf); color: var(--tx); font: inherit; font-weight: 500; text-align: left; cursor: pointer; align-items: center; gap: 10px; }
	.which .mono { flex: 1; min-width: 0; overflow-wrap: anywhere; }
	.which .small { color: var(--ac); }
	.cols { display: flex; align-items: flex-start; gap: 18px; min-width: 0; }
	.list { flex: 0 0 250px; box-sizing: border-box; padding: 0; overflow-y: auto; max-height: calc(100dvh - 180px); }
	.find { padding: 12px; }
	.find input { width: 100%; background: var(--bg); font-size: 13px; }
	.none { margin: 0; padding: 4px 14px 16px; }
	.stack { border-top: 1px solid var(--bd); padding: 4px 6px 6px; }
	.whole, .one { width: 100%; min-height: 44px; display: flex; align-items: center; gap: 10px; padding: 0 8px; border: 0; border-radius: 8px; background: transparent; color: var(--tx); font: inherit; text-align: left; cursor: pointer; }
	.whole .mono, .one .mono { flex: 1; min-width: 0; overflow-wrap: anywhere; font-size: 13px; }
	.whole .mono { font-weight: 600; }
	.whole .small { color: var(--ac); font-weight: 500; }
	.one.yes { background: var(--as); }
	.tick { flex: none; width: 18px; height: 18px; box-sizing: border-box; border-radius: 5px; border: 1.5px solid var(--mu); display: grid; place-items: center; font-size: 12px; font-weight: 700; color: var(--code); }

	.main { flex: 1; min-width: 0; display: flex; flex-direction: column; gap: 12px; }
	.filters, .levels { display: flex; flex-wrap: wrap; gap: 10px; align-items: center; }
	.levels { gap: 6px; }
	.levels button { min-height: 44px; padding: 0 14px; border-radius: 8px; border: 1px solid var(--bd); background: var(--sf); color: var(--tx); font: inherit; font-weight: 500; cursor: pointer; }
	.levels button[aria-pressed='true'] { border-color: var(--ac); background: var(--as); color: var(--at); font-weight: 600; }
	select { flex: 1 1 140px; min-width: 0; max-width: 200px; }
	.text { flex: 2 1 180px; min-width: 0; }

	.log { border: 1px solid var(--bd); border-radius: 12px; overflow: hidden; background: var(--code); color: var(--code-tx); display: flex; flex-direction: column; height: max(400px, calc(100dvh - 330px)); }
	.top { flex: none; display: flex; flex-wrap: wrap; align-items: center; gap: 4px 14px; padding: 12px 16px; font-size: 12px; color: var(--code-mu); border-bottom: 1px solid var(--code-bd); }
	.name { font-size: 13px; font-weight: 600; color: var(--code-hi); overflow-wrap: anywhere; }
	.live { margin-left: auto; color: var(--log-3); }
	.live.off { color: var(--log-2); }
	.lines { flex: 1; min-height: 0; overflow-y: auto; padding: 6px 0 8px; font-size: 12px; line-height: 1.6; overflow-anchor: none; }
	.lines:focus-visible { outline: 2px solid var(--log-1); outline-offset: -2px; }
	.act { min-height: 44px; padding: 0 16px; border: 0; background: transparent; color: var(--log-1); font: inherit; font-family: var(--font-sans); font-size: 13px; font-weight: 500; cursor: pointer; }
	.act:disabled { opacity: .6; cursor: default; }
	.gap { margin: 4px 0; padding: 0 16px; border-block: 1px dashed var(--code-bd); color: var(--code-mu); }
	.gap .act { padding: 0 8px; }
	.line.on { background: var(--code-on); }
	.head { display: flex; gap: 14px; padding: 2px 16px; cursor: pointer; }
	.head:hover { background: var(--code-on); }
	.time { flex: none; align-self: flex-start; padding: 0; border: 0; background: none; color: var(--code-mu); font: inherit; cursor: pointer; }
	.svc { flex: none; width: var(--names); font-weight: 600; overflow-wrap: anywhere; }
	.msg { flex: 1; min-width: 0; min-height: 1.6em; white-space: pre-wrap; overflow-wrap: anywhere; }
	.mu { color: var(--code-mu); }
	.bold { font-weight: 700; }
	.lv { font-weight: 600; padding: 1px 6px; margin-right: 8px; border-radius: 4px; }
	.lv.error { background: var(--log-er-bg); color: var(--log-er); }
	.lv.warning { background: var(--log-wn-bg); color: var(--log-wn); }
	mark { background: var(--log-2); color: var(--code); border-radius: 2px; }
	.more { padding: 6px 16px 16px; display: flex; flex-direction: column; gap: 14px; }
	dl { margin: 0; display: grid; grid-template-columns: repeat(auto-fill, minmax(min(190px, 100%), 1fr)); gap: 10px 24px; }
	dl div { min-width: 0; }
	dt { color: var(--code-mu); }
	dd { margin: 2px 0 0; color: var(--code-hi); white-space: pre-wrap; overflow-wrap: anywhere; }
	.dark { min-height: 44px; box-sizing: border-box; display: inline-flex; align-items: center; padding: 0 14px; border-radius: 8px; border: 1px solid var(--code-bd); background: var(--code); color: var(--code-hi); font-family: var(--font-sans); font-size: 13px; font-weight: 500; text-decoration: none; cursor: pointer; }
	.empty { margin: 0; padding: 22px 16px; font-family: var(--font-sans); font-size: 13px; color: var(--code-mu); }
	.wait { flex: none; padding: 10px 16px; border-top: 1px solid var(--code-bd); display: flex; flex-wrap: wrap; align-items: center; gap: 8px 14px; font-size: 13px; }
	.wait span { flex: 1 1 200px; }
	.wait button { min-height: 44px; padding: 0 16px; border-radius: 8px; border: 0; background: var(--log-1); color: var(--code); font: inherit; font-weight: 600; cursor: pointer; }

	@media (max-width: 900px) {
		.which { display: flex; }
		.cols { flex-direction: column; align-items: stretch; }
		.list { display: none; flex: none; max-height: none; }
		.list.open { display: block; }
		.log { height: max(400px, calc(100dvh - 220px)); }
	}
	@media (max-width: 760px) {
		.head { flex-wrap: wrap; gap: 2px 10px; padding: 6px 14px; }
		.svc { width: auto; }
		.svc + .msg { flex-basis: 100%; }
	}
</style>
