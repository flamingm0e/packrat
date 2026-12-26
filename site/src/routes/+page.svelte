<script>
	import Install from '#lib/Install.svelte';
	let { data } = $props();
	const guide = $derived(`/docs/${data.release.minor}/`);
	const short = $derived(data.release.version.replace(/^v/, ''));
</script>

<svelte:head>
	<title>Packrat: run your NAS with the tools you already trust</title>
	<meta name="description" content="Packrat runs your NAS with the tools you already trust: ZFS, mdadm, SnapRAID + mergerfs and Btrfs, from a web UI and the pkr command line." />
</svelte:head>

<div class="glow" aria-hidden="true"></div>
<main class="wrap">
	<section class="hero">
		<div class="pitch">
			<p class="eyebrow accent">User guide · Packrat {data.release.minor.replace(/^v/, '')}</p>
			<h1>Run your NAS with the tools you already trust.</h1>
			<p class="lede">Packrat looks after ZFS pools, mdadm arrays, SnapRAID + mergerfs and Btrfs side by side, from a web UI and from the <code>pkr</code> command line. Nothing changes until you've seen exactly what it will run.</p>
			<div class="ctas">
				<a class="btn primary" href="{guide}getting-started/">Get started</a>
				<a class="btn" href="/download/">Download {short}</a>
			</div>
			<div class="install"><Install systems={data.dl.systems} /></div>
		</div>
		<figure>
			<img src="{guide}images/overview.png" alt="The Overview page in the Aurora theme" width="1440" height="900" />
			<figcaption>The Overview page, in the Aurora theme</figcaption>
		</figure>
	</section>

	<section class="principles" aria-labelledby="p">
		<h2 id="p" class="eyebrow">What you'll notice</h2>
		<div>
			<h3>Nothing changes by surprise</h3>
			<p>A fresh install starts read-only. Every change shows the commands and file edits first, and <code>--dry-run</code> shows the same plan from <code>pkr</code>.</p>
		</div>
		<div>
			<h3>Standard tools</h3>
			<p>Packrat drives zpool, mdadm, snapraid, mergerfs, systemd and cron. A Packrat box still makes sense to anyone who knows Linux.</p>
		</div>
		<div>
			<h3>The UI and pkr are equals</h3>
			<p>Both use the same API, so anything you can click you can also script.</p>
		</div>
	</section>

	<section aria-labelledby="g">
		<div class="g-head">
			<h2 id="g">Browse the guide</h2>
			<span>{data.pages} pages, updated with every release</span>
		</div>
		<div class="groups">
			{#each data.groups as g (g.name)}
				<div class="card">
					<h3>{g.name}</h3>
					<p>{g.about}</p>
					<ul>{#each g.pages as p (p.slug)}<li><a href="{guide}{p.slug}/">{p.name}</a></li>{/each}</ul>
				</div>
			{/each}
		</div>
	</section>
</main>

<style>
	.glow { position: absolute; top: -260px; left: 50%; width: 1100px; max-width: 100vw; height: 620px; transform: translateX(-50%); background: var(--glow); pointer-events: none; z-index: -1; }
	main { position: relative; padding-top: 64px; padding-bottom: 56px; }
	.hero { display: flex; flex-wrap: wrap; gap: 56px; align-items: center; }
	.pitch { flex: 1 1 460px; min-width: 0; }
	.accent { color: var(--link); margin-bottom: 14px; }
	h1 { margin: 0; font-size: 52px; line-height: 1.08; font-weight: 700; letter-spacing: -0.02em; }
	.lede { margin: 20px 0 0; font-size: 18px; color: var(--t2); max-width: 560px; }
	.lede code { font-size: 16px; color: var(--at); }
	.ctas { display: flex; flex-wrap: wrap; gap: 12px; margin-top: 28px; }
	.install { margin-top: 26px; max-width: 580px; }
	figure { flex: 1 1 520px; min-width: 0; margin: 0; }
	figure img { display: block; width: 100%; height: auto; border-radius: 14px; border: 1px solid var(--bd2); box-shadow: var(--shadow); }
	figcaption { margin-top: 10px; font-size: 13px; color: var(--mu); }
	.principles { margin-top: 80px; display: grid; grid-template-columns: repeat(auto-fit, minmax(260px, 1fr)); gap: 16px; }
	.principles h2 { grid-column: 1 / -1; margin-bottom: 4px; }
	.principles > div { padding: 20px; border-radius: 14px; border: 1px solid var(--bd); background: var(--sf); }
	h3 { margin: 0 0 6px; font-size: 16px; }
	.principles p { margin: 0; color: var(--t2); font-size: 14px; }
	.g-head { margin-top: 72px; margin-bottom: 20px; display: flex; flex-wrap: wrap; align-items: baseline; gap: 6px 16px; }
	.g-head h2 { margin: 0; font-size: 28px; letter-spacing: -0.01em; }
	.g-head span { color: var(--mu); font-size: 14px; }
	.groups { display: grid; grid-template-columns: repeat(auto-fit, minmax(270px, 1fr)); gap: 16px; }
	.card { padding: 22px; border-radius: 14px; border: 1px solid var(--bd); background: var(--card); }
	.card h3 { font-size: 17px; margin-bottom: 4px; }
	.card p { margin: 0 0 14px; color: var(--mu); font-size: 14px; }
	.card ul { list-style: none; margin: 0; padding: 0; display: flex; flex-direction: column; gap: 7px; font-size: 14px; }
	@media (max-width: 640px) {
		main { padding-top: 36px; }
		h1 { font-size: 36px; }
		.lede { font-size: 16px; }
		.hero { gap: 36px; }
	}
</style>
