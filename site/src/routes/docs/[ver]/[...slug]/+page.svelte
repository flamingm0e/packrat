<script>
	import { SITE } from '#lib/nav.js';
	import { goto } from '$app/navigation';

	let { data } = $props();
	const base = $derived(`/docs/${data.ver}/`);
	let versions = $state([]);
	let content;

	// The versions published, from /docs/versions.json (written by
	// `make publish-site`), so an older guide offers the newer ones too.
	$effect(() => {
		fetch('/docs/versions.json')
			.then((r) => (r.ok ? r.json() : []))
			.then((v) => (versions = Array.isArray(v) ? v : []))
			.catch(() => {});
	});
	const choices = $derived.by(() => {
		const list = versions.length ? versions : [{ v: data.shows, latest: true }];
		return list.some((x) => x.v === data.shows) ? list : [{ v: data.shows }, ...list];
	});
	const picked = $derived(data.ver === 'latest' ? (choices.find((x) => x.latest)?.v ?? data.shows) : data.ver);
	function pick(e) {
		goto(`/docs/${e.currentTarget.value}/${data.slug ? data.slug + '/' : ''}`);
	}

	// Copy a code block: its commands (the lines after "$ ") when it has
	// any, else all of it.
	$effect(() => {
		data.html;
		const click = async (e) => {
			const b = e.target.closest('button.copy');
			if (!b) return;
			const text = b.closest('.code').querySelector('code').textContent;
			const cmds = text.split('\n').filter((l) => l.startsWith('$ ')).map((l) => l.slice(2));
			try {
				await navigator.clipboard.writeText(cmds.length ? cmds.join('\n') : text.replace(/\n$/, ''));
				b.textContent = 'Copied';
			} catch {
				b.textContent = "Couldn't copy";
			}
			setTimeout(() => (b.textContent = 'Copy'), 1600);
		};
		content.addEventListener('click', click);
		return () => content.removeEventListener('click', click);
	});
</script>

<svelte:head>
	<title>{data.slug ? `${data.name} · ` : ''}Packrat user guide</title>
	{#if data.about}<meta name="description" content={data.about} />{/if}
	<link rel="canonical" href="{SITE}/docs/latest/{data.slug ? data.slug + '/' : ''}" />
</svelte:head>

<div class="layout">
	<nav aria-label="Guide" class="side">
		<details class="phone-fold">
			<summary>Guide pages</summary>
			{@render list()}
		</details>
		<div class="desk-list">{@render list()}</div>
	</nav>

	<main>
		<div class="top">
			<div class="crumbs"><a href={base}>Guide</a>{#if data.group}{' › '}{data.group}{/if}</div>
			<label class="ver">Version
				<select value={picked} onchange={pick}>
					{#each choices as c (c.v)}<option value={c.v}>{c.v}{c.latest ? ' (latest)' : ''}</option>{/each}
				</select>
			</label>
		</div>
		{#if data.toc.length}
			<details class="phone-fold toc-fold">
				<summary>On this page</summary>
				{@render toc()}
			</details>
		{/if}
		<article class="doc" bind:this={content}>{@html data.html}</article>

		<nav aria-label="Previous and next page" class="pager">
			{#if data.prev}<a href="{base}{data.prev.slug ? data.prev.slug + '/' : ''}"><span>Previous</span>‹ {data.prev.name}</a>{:else}<span></span>{/if}
			{#if data.next}<a class="next" href="{base}{data.next.slug}/"><span>Next</span>{data.next.name} ›</a>{/if}
		</nav>
		<p class="shows">This guide describes Packrat {data.shows}. For another version, pick it from <strong>Version</strong> at the top of the page.</p>
	</main>

	{#if data.toc.length}
		<aside aria-label="On this page" class="toc">
			<div class="toc-title">On this page</div>
			{@render toc()}
		</aside>
	{/if}
</div>

{#snippet list()}
	<a class="contents" href={base} aria-current={data.slug === '' ? 'page' : undefined}>Contents</a>
	{#each data.groups as g (g.name)}
		<div class="group">
			<div class="group-name">{g.name}</div>
			{#each g.pages as p (p.slug)}<a href="{base}{p.slug}/" aria-current={p.slug === data.slug ? 'page' : undefined}>{p.name}</a>{/each}
		</div>
	{/each}
{/snippet}

{#snippet toc()}
	<ul>
		{#each data.toc as t (t.id)}<li class:sub={t.depth === 3}><a href="#{t.id}">{t.text}</a></li>{/each}
	</ul>
{/snippet}

<style>
	.layout { max-width: 1360px; margin: 0 auto; padding: 0 28px; display: flex; flex-wrap: wrap; gap: 48px; align-items: flex-start; }
	.side { flex: 0 0 240px; position: sticky; top: 69px; max-height: calc(100vh - 69px); overflow-y: auto; padding: 28px 0 32px; font-size: 14px; }
	.side a { display: block; padding: 5px 10px; margin-left: -10px; border-radius: 8px; color: var(--t2); }
	.side a:hover { text-decoration: none; color: var(--tx); background: var(--sf); }
	.side a[aria-current='page'] { color: var(--at); background: var(--as); font-weight: 600; }
	.contents { margin-bottom: 14px; font-weight: 500; }
	.group { margin-bottom: 20px; }
	.group-name { font-size: 12px; font-weight: 600; letter-spacing: 0.08em; text-transform: uppercase; color: var(--mu); margin-bottom: 4px; }
	.phone-fold { display: none; }

	main { flex: 999 1 560px; min-width: 0; max-width: 800px; padding: 28px 0 40px; }
	.top { display: flex; flex-wrap: wrap; align-items: center; gap: 10px 16px; justify-content: space-between; }
	.crumbs { font-size: 13px; color: var(--mu); }
	.crumbs a { color: var(--mu); }
	.ver { display: flex; align-items: center; gap: 8px; font-size: 13px; color: var(--mu); }
	.ver select { height: 36px; padding: 0 8px; border-radius: 9px; border: 1px solid var(--bd); background: var(--pop); color: var(--tx); font: inherit; font-size: 14px; }

	.toc { flex: 0 0 210px; position: sticky; top: 69px; max-height: calc(100vh - 69px); overflow-y: auto; padding: 36px 0; font-size: 13px; }
	.toc-title { font-weight: 600; margin-bottom: 8px; }
	.toc ul, .toc-fold ul { list-style: none; margin: 0; padding: 0; }
	.toc li a { display: block; padding: 3px 0 3px 12px; border-left: 2px solid var(--bd); color: var(--mu); }
	.toc li.sub a { padding-left: 24px; }
	.toc li a:hover { color: var(--tx); border-color: var(--ac); text-decoration: none; }

	.pager { margin-top: 52px; display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 16px; }
	.pager a { padding: 14px 18px; border-radius: 12px; border: 1px solid var(--bd); font-weight: 600; }
	.pager a:hover { border-color: var(--ac); text-decoration: none; }
	.pager a span { display: block; font-size: 13px; font-weight: 400; color: var(--mu); }
	.pager .next { text-align: right; grid-column: 2; }
	.shows { margin: 24px 0 0; font-size: 13px; color: var(--mu); }

	@media (max-width: 1180px) { .toc { display: none; } .toc-fold { display: block; } }
	@media (max-width: 860px) {
		.layout { padding: 0 16px; gap: 0; }
		.side { flex: 1 1 100%; position: static; max-height: none; padding: 12px 0 0; }
		.desk-list { display: none; }
		.side .phone-fold { display: block; }
		main { padding-top: 16px; }
		.pager { grid-template-columns: 1fr; }
		.pager .next { grid-column: 1; text-align: left; }
	}
	.phone-fold summary { display: flex; align-items: center; min-height: 48px; padding: 0 14px; border: 1px solid var(--bd); border-radius: 11px; background: var(--card); color: var(--t2); font-size: 14px; cursor: pointer; }
	.phone-fold[open] summary { margin-bottom: 8px; }
	.toc-fold { margin-top: 14px; }
	.toc-fold ul { padding: 4px 0 8px; font-size: 14px; }
	.toc-fold li a { display: block; padding: 6px 14px; color: var(--t2); }
	.toc-fold li.sub a { padding-left: 28px; }

	/* The guide's Markdown. */
	.doc { color: var(--t2); overflow-wrap: break-word; }
	.doc :global(h1) { margin: 10px 0 0; font-size: 40px; line-height: 1.15; letter-spacing: -0.02em; color: var(--tx); }
	.doc :global(h1 + p) { font-size: 17px; }
	.doc :global(h2) { margin: 44px 0 0; font-size: 26px; line-height: 1.25; letter-spacing: -0.01em; color: var(--tx); }
	.doc :global(h3) { margin: 30px 0 0; font-size: 19px; line-height: 1.3; color: var(--tx); }
	.doc :global(h4) { margin: 24px 0 0; font-size: 16px; color: var(--tx); }
	.doc :global(.anchor) { float: left; margin-left: -22px; width: 22px; color: var(--mu); opacity: 0; font-weight: 500; }
	.doc :global(h2:hover .anchor), .doc :global(h3:hover .anchor) { opacity: 1; text-decoration: none; }
	.doc :global(p), .doc :global(ul), .doc :global(ol) { margin: 12px 0 0; }
	.doc :global(li + li) { margin-top: 4px; }
	.doc :global(strong) { color: var(--tx); }
	.doc :global(:not(pre) > code) { padding: 1px 5px; border-radius: 5px; background: var(--inline-code); font-size: 0.88em; color: var(--tx); }
	.doc :global(blockquote) { margin: 18px 0 0; padding: 14px 18px; border-radius: 12px; background: var(--as); color: var(--tx); }
	.doc :global(blockquote > :first-child) { margin-top: 0; }
	.doc :global(.shot) { display: block; margin: 20px 0 0; }
	.doc :global(.shot img) { display: block; max-width: 100%; height: auto; border-radius: 12px; border: 1px solid var(--bd); }
	.doc :global(.code) { margin: 18px 0 0; border-radius: 12px; border: 1px solid var(--bd); background: var(--code); overflow: hidden; }
	.doc :global(.code-bar) { display: flex; align-items: center; gap: 8px; padding: 6px 8px 6px 16px; border-bottom: 1px solid var(--code-bd); font: 12px 'JetBrains Mono', monospace; color: var(--code-mu); }
	.doc :global(.code-bar span) { flex: 1; }
	.doc :global(.copy) { min-height: 32px; padding: 0 12px; border-radius: 8px; border: 1px solid var(--code-bd); background: transparent; color: var(--code-tx); font: 13px Inter, system-ui, sans-serif; }
	.doc :global(pre) { margin: 0; padding: 14px 16px; overflow-x: auto; font-size: 13px; line-height: 1.6; color: var(--code-tx); }
	.doc :global(.table) { margin: 18px 0 0; overflow-x: auto; border: 1px solid var(--bd); border-radius: 12px; }
	.doc :global(table) { width: 100%; border-collapse: collapse; font-size: 14px; }
	.doc :global(th), .doc :global(td) { padding: 9px 14px; text-align: left; vertical-align: top; border-bottom: 1px solid var(--bd); }
	.doc :global(th) { color: var(--tx); background: var(--sf); font-weight: 600; }
	.doc :global(tr:last-child td) { border-bottom: none; }
	.doc :global(hr) { border: none; border-top: 1px solid var(--bd); margin: 32px 0; }
	@media (max-width: 640px) {
		.doc :global(h1) { font-size: 32px; }
		.doc :global(h2) { font-size: 22px; }
		.doc :global(.copy) { min-height: 40px; }
	}
</style>
