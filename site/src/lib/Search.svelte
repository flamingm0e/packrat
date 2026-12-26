<script>
	// Search the guide of one version: its search.json, built with the
	// site, matched in the browser (every word, in a page's name, a
	// heading or the start of its text).
	import { goto } from '$app/navigation';

	let { ver, onclose } = $props();
	let q = $state('');
	let index = $state(null);
	let failed = $state(false);
	let at = $state(0);
	let input;
	let dialog;

	$effect(() => {
		dialog.showModal();
		input.focus();
		fetch(`/docs/${ver}/search.json`)
			.then((r) => (r.ok ? r.json() : Promise.reject()))
			.then((j) => (index = j))
			.catch(() => (failed = true));
	});

	const hits = $derived.by(() => {
		const words = q.toLowerCase().split(/\s+/).filter(Boolean);
		if (!index || !words.length) return [];
		const out = [];
		for (const e of index) {
			const name = e.p.toLowerCase(), head = e.h.toLowerCase(), text = e.t.toLowerCase();
			if (!words.every((w) => name.includes(w) || head.includes(w) || text.includes(w))) continue;
			let score = 0;
			for (const w of words) score += (name.includes(w) ? 4 : 0) + (head.includes(w) ? 3 : 0) + (text.includes(w) ? 1 : 0);
			if (!e.h) score += 1;
			out.push({ ...e, score, href: `/docs/${ver}/${e.s ? e.s + '/' : ''}${e.id ? '#' + e.id : ''}` });
		}
		return out.sort((a, b) => b.score - a.score).slice(0, 12);
	});
	$effect(() => {
		q;
		at = 0;
	});

	function key(e) {
		if (e.key === 'ArrowDown') { e.preventDefault(); at = Math.min(at + 1, hits.length - 1); }
		else if (e.key === 'ArrowUp') { e.preventDefault(); at = Math.max(at - 1, 0); }
		else if (e.key === 'Enter' && hits[at]) { e.preventDefault(); open(hits[at].href); }
	}
	function open(href) {
		onclose();
		goto(href);
	}
	function snippet(t) {
		const w = q.toLowerCase().split(/\s+/).find((x) => x && t.toLowerCase().includes(x));
		const i = w ? Math.max(0, t.toLowerCase().indexOf(w) - 40) : 0;
		return (i ? '…' : '') + t.slice(i, i + 140) + (t.length > i + 140 ? '…' : '');
	}
</script>

<dialog bind:this={dialog} onclose={onclose} aria-label="Search the guide" onclick={(e) => e.target === dialog && dialog.close()}>
	<div class="box">
		<div class="field">
			<svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" aria-hidden="true"><circle cx="11" cy="11" r="7" /><path d="m20 20-3.5-3.5" /></svg>
			<input bind:this={input} bind:value={q} onkeydown={key} placeholder="Search the guide for {ver}" aria-label="Search the guide" role="combobox" aria-expanded={hits.length > 0} aria-controls="hits" aria-activedescendant={hits.length ? `hit-${at}` : undefined} autocomplete="off" />
			<button class="close" onclick={() => dialog.close()}>Close</button>
		</div>
		<ul id="hits" role="listbox" aria-label="Results">
			{#each hits as h, i (h.href)}
				<li id="hit-{i}" role="option" aria-selected={i === at}>
					<a href={h.href} onclick={(e) => { e.preventDefault(); open(h.href); }} onmouseenter={() => (at = i)}>
						<span class="where">{h.p}{#if h.h}<span>{' › '}{h.h}</span>{/if}</span>
						<span class="text">{snippet(h.t)}</span>
					</a>
				</li>
			{/each}
		</ul>
		{#if failed}<p class="none">The search couldn't load. Try again in a moment.</p>
		{:else if !index && q}<p class="none">Loading…</p>
		{:else if q && !hits.length}<p class="none">Nothing in the guide matches “{q}”.</p>
		{:else if !q}<p class="none">Type a word or two: a page, a command, a setting.</p>{/if}
	</div>
</dialog>

<style>
	dialog { width: min(640px, calc(100vw - 24px)); margin: 10vh auto auto; padding: 0; border: 1px solid var(--bd); border-radius: 14px; background: var(--pop); color: var(--tx); box-shadow: var(--shadow); }
	dialog::backdrop { background: var(--scrim); }
	.field { display: flex; align-items: center; gap: 10px; padding: 0 8px 0 16px; border-bottom: 1px solid var(--bd); color: var(--mu); }
	input { flex: 1; min-width: 0; height: 56px; border: none; background: transparent; color: var(--tx); font: inherit; font-size: 16px; outline: none; }
	.close { height: 36px; padding: 0 12px; border-radius: 8px; border: 1px solid var(--bd); background: transparent; color: var(--t2); font-size: 13px; }
	ul { list-style: none; margin: 0; padding: 6px; max-height: 60vh; overflow-y: auto; }
	li a { display: block; padding: 10px 12px; border-radius: 9px; color: var(--tx); }
	li a:hover { text-decoration: none; }
	li[aria-selected='true'] a { background: var(--as); }
	.where { display: block; font-weight: 600; font-size: 14px; }
	.where span { font-weight: 500; color: var(--t2); }
	.text { display: block; font-size: 13px; color: var(--mu); }
	.none { margin: 0; padding: 18px 18px 20px; color: var(--mu); font-size: 14px; }
</style>
