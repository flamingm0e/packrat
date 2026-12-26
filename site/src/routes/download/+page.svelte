<script>
	import Install from '#lib/Install.svelte';
	let { data } = $props();
	const dl = $derived(data.dl);
	const guide = $derived(`/docs/${data.release.minor}/`);
	const size = (n) => (n >= 1 << 20 ? (n / (1 << 20)).toFixed(1) + ' MiB' : Math.round(n / 1024) + ' KiB');
	const day = (d) => (d ? new Date(d).toLocaleDateString('en-US', { year: 'numeric', month: 'long', day: 'numeric', timeZone: 'UTC' }) : '');
</script>

<svelte:head>
	<title>Download Packrat {dl.version}</title>
	<meta name="description" content="Download Packrat {dl.version} for AlmaLinux 10, Debian 13 and Fedora 45." />
</svelte:head>

<main class="wrap">
	<p class="eyebrow">Download</p>
	<h1>Packrat {dl.version}</h1>
	<p class="lede">Released {day(dl.date)}. Packrat comes as an <code>.rpm</code> for AlmaLinux and Rocky 10 and Fedora 45, and a <code>.deb</code> for Debian 13. Download the one for your system onto the NAS and install it with the package manager.</p>

	<div class="install"><Install systems={dl.systems} /></div>
	<p class="next">Then open the web UI and follow <a href="{guide}setup/">First-run setup</a>. What to install first on a fresh system, and what the package does, is in <a href="{guide}getting-started/">Getting started</a>. After that, Packrat finds and installs its own updates: see <a href="{guide}updates/#packrat-releases">Packrat releases</a>.</p>

	<h2 id="files">Files</h2>
	<div class="table">
		<table>
			<thead><tr><th>File</th><th>For</th><th>Size</th><th>SHA-256</th></tr></thead>
			<tbody>
				{#each dl.files as f (f.name)}
					<tr>
						<td><a href={f.href}>{f.name}</a></td>
						<td>{f.package === 'rpm' ? 'AlmaLinux, Rocky, Fedora' : f.package === 'deb' ? 'Debian' : `The program alone (${f.os}/${f.arch})`}</td>
						<td class="num">{size(f.size)}</td>
						<td><code class="sum">{f.sha256}</code></td>
					</tr>
				{/each}
				<tr><td><a href={dl.manifest}>release.json</a></td><td>The signed list of these files</td><td></td><td></td></tr>
				<tr><td><a href={dl.signature}>release.json.sig</a></td><td>Its signature</td><td></td><td></td></tr>
			</tbody>
		</table>
	</div>

	<h2 id="checking-a-download">Checking a download</h2>
	<p>Each release has a manifest, <code>release.json</code>, listing every file with its size and SHA-256, signed with the Packrat release key. Packrat checks that signature and every file before it installs an update, so a copy changed anywhere along the way is refused.</p>
	<p>To check a package by hand, compare its SHA-256 with the table above, or with <code>release.json</code>:</p>
	<pre class="block"><span class="p">$ </span>sha256sum {dl.files.find((f) => f.package === 'rpm')?.name ?? 'packrat.rpm'}</pre>
	<dl class="key">
		<dt>Release key fingerprint</dt><dd><code>{dl.key.fingerprint}</code></dd>
		<dt>Release public key (ed25519, base64)</dt><dd><code>{dl.key.base64}</code></dd>
	</dl>
	<p class="muted">The fingerprint is the first 8 bytes of the key's SHA-256. The same key is built into every Packrat.</p>

	<h2 id="older-releases">Older releases</h2>
	<p>Every release, with its notes and files, is on the <a href="/releases/">releases page</a>.</p>
</main>

<style>
	main { padding-top: 48px; padding-bottom: 32px; max-width: 980px; }
	h1 { margin: 6px 0 0; font-size: 40px; letter-spacing: -0.02em; }
	.lede { margin: 14px 0 0; font-size: 17px; color: var(--t2); max-width: 720px; }
	.install { margin-top: 26px; max-width: 760px; }
	.next { color: var(--t2); max-width: 760px; }
	h2 { margin: 48px 0 0; font-size: 24px; letter-spacing: -0.01em; }
	p { color: var(--t2); }
	code { font-size: 0.9em; }
	.table { margin-top: 16px; overflow-x: auto; border: 1px solid var(--bd); border-radius: 12px; }
	table { width: 100%; border-collapse: collapse; font-size: 14px; }
	th, td { padding: 9px 14px; text-align: left; border-bottom: 1px solid var(--bd); vertical-align: top; }
	th { background: var(--sf); }
	tr:last-child td { border-bottom: none; }
	.num { white-space: nowrap; }
	.sum { font-size: 12px; word-break: break-all; color: var(--mu); }
	.block { margin: 12px 0 0; padding: 14px 16px; border-radius: 12px; background: var(--code); color: var(--code-tx); overflow-x: auto; font-size: 13.5px; }
	.p { color: var(--code-mu); user-select: none; }
	.key { margin: 18px 0 0; display: grid; grid-template-columns: minmax(0, 1fr); gap: 4px; }
	.key dt { font-weight: 600; margin-top: 8px; }
	.key dd { margin: 0; word-break: break-all; }
	.muted { color: var(--mu); font-size: 14px; }
</style>
