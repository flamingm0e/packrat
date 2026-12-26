import { sveltekit } from '@sveltejs/kit/vite';
import adapter from '@sveltejs/adapter-static';
import { defineConfig } from 'vite';

// The public site, packrat.jmf.tech (owner, 2026-12-15): the user guide
// built from ../docs, the download page and the releases, prerendered to
// static files for a Garage bucket served as a website. Every page is a
// folder with an index.html, which is what the bucket serves for a path
// ending in /.
export default defineConfig({
	plugins: [
		sveltekit({
			adapter: adapter({ pages: 'build', assets: 'build', strict: true }),
			prerender: {
				// The release files are uploaded beside the site, not built by it.
				handleHttpError: ({ path, message }) => {
					if (path.startsWith('/releases/v')) return;
					throw new Error(message);
				},
				handleMissingId: 'fail'
			}
		})
	],
	server: { fs: { allow: ['..'] } }
});
