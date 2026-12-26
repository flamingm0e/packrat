<script>
	// Every release in the feed (releases/feed.json, the list packratd
	// reads), read in the browser so a release shows here as soon as it
	// is published.
	import { Marked } from 'marked';

	let rels = $state(null);
	let failed = $state(false);

	const marked = new Marked({ gfm: true });
	marked.use({
		renderer: {
			html: () => ''
		}
	});

	$effect(() => {
		fetch('/releases/feed.json')
			.then((r) => (r.ok ? r.json() : Promise.reject()))
			.then((list) => {
				rels = list
					.filter((r) => !r.draft)
					.map((r) => ({
						tag: r.tag_name,
						beta: r.prerelease,
						date: r.published_at,
						notes: marked.parse(r.body || ''),
						files: r.assets.filter((a) => !a.name.startsWith('release.json'))
					}));
			})
			.catch(() => (failed = true));
	});
	const day = (d) => new Date(d).toLocaleDateString('en-US', { year: 'numeric', month: 'long', day: 'numeric', timeZone: 'UTC' });
	const size = (n) => (n / (1 << 20)).toFixed(1) + ' MiB';
</script>

<svelte:head>
	<title>Packrat releases</title>
	<meta name="description" content="Every Packrat release, with its notes and files." />
</svelte:head>

<main class="wrap">
	<p class="eyebrow">Releases</p>
	<h1>What's new in Packrat</h1>
	<p class="lede">Every release, newest first. <strong>Stable</strong> releases are what Packrat installs by default; <strong>Beta</strong> ones go only to systems on the Beta channel. Each one is signed: see <a href="/download/#checking-a-download">Checking a download</a>.</p>

	{#if failed}
		<p class="state">The release list couldn't load. Try again in a moment.</p>
	{:else if !rels}
		<p class="state">Loading the releases…</p>
	{:else}
		{#each rels as r (r.tag)}
			<section class="rel" id={r.tag} aria-labelledby="h-{r.tag}">
				<div class="head">
					<h2 id="h-{r.tag}">Packrat {r.tag}</h2>
					<span class="chip" class:beta={r.beta}>{r.beta ? 'Beta' : 'Stable'}</span>
					<span class="date">{day(r.date)}</span>
				</div>
				<div class="notes">{@html r.notes}</div>
				<details>
					<summary>Files ({r.files.length})</summary>
					<ul>{#each r.files as f (f.name)}<li><a href={f.browser_download_url}>{f.name}</a> <span>{size(f.size)}</span></li>{/each}</ul>
				</details>
			</section>
		{/each}
	{/if}
</main>

<style>
	main { padding-top: 48px; padding-bottom: 32px; max-width: 900px; }
	h1 { margin: 6px 0 0; font-size: 40px; letter-spacing: -0.02em; }
	.lede { margin: 14px 0 0; font-size: 17px; color: var(--t2); }
	.state { margin-top: 40px; color: var(--mu); }
	.rel { margin-top: 40px; padding-top: 32px; border-top: 1px solid var(--bd); }
	.head { display: flex; flex-wrap: wrap; align-items: center; gap: 8px 14px; }
	h2 { margin: 0; font-size: 26px; letter-spacing: -0.01em; }
	.chip.beta { background: var(--ws); color: var(--wn); }
	.date { color: var(--mu); font-size: 14px; }
	.notes { color: var(--t2); }
	.notes :global(li + li) { margin-top: 8px; }
	.notes :global(strong) { color: var(--tx); }
	.notes :global(code) { font-size: 0.88em; padding: 1px 5px; border-radius: 5px; background: var(--inline-code); color: var(--tx); }
	details { margin-top: 14px; }
	summary { cursor: pointer; color: var(--t2); min-height: 32px; }
	details ul { list-style: none; margin: 8px 0 0; padding: 0; display: flex; flex-direction: column; gap: 4px; font-size: 14px; }
	details li span { color: var(--mu); }
</style>
