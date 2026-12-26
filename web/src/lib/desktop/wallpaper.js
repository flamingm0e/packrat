// The person's own wallpaper picture, kept on the NAS with the rest of
// their desktop (owner, 2026-12-14; /api/v1/me/desktop/wallpaper). The
// preview's builds kept it in this browser's IndexedDB: such a picture is
// copied to the NAS once.
import { api } from '#lib/api.js';

const DB = 'packrat-desktop', STORE = 'files';
const key = (user) => `wallpaper:${user}`;
export const MAX_BYTES = 25 * 1024 * 1024; // what we accept to read
const MAX_SIDE = 3840; // larger pictures are scaled down to this
const KEEP = ['image/jpeg', 'image/png', 'image/webp']; // what the NAS takes

function db() {
	return new Promise((resolve, reject) => {
		const r = indexedDB.open(DB, 1);
		r.onupgradeneeded = () => r.result.createObjectStore(STORE);
		r.onsuccess = () => resolve(r.result);
		r.onerror = () => reject(r.error);
	});
}
async function run(mode, fn) {
	const d = await db();
	return new Promise((resolve, reject) => {
		const t = d.transaction(STORE, mode), q = fn(t.objectStore(STORE));
		t.oncomplete = () => { d.close(); resolve(q?.result); };
		t.onerror = () => { d.close(); reject(t.error); };
	});
}
// The preview's picture in this browser, if any; drop it once it's copied.
export const legacyPicture = (user) => run('readonly', (s) => s.get(key(user))).catch(() => null);
export const dropLegacyPicture = (user) => run('readwrite', (s) => s.delete(key(user))).catch(() => {});

/** The picture on the NAS (yours, else the default desktop's), or null. */
export async function getPicture() {
	try {
		const r = await fetch(api.myWallpaperUrl, { cache: 'no-cache' });
		return r.ok ? await r.blob() : null;
	} catch { return null; }
}
export const removePicture = () => api.removeMyWallpaper();

/** Scale a picture down if it's huge, as JPEG, PNG or WebP. Throws a
 * message a person can act on. */
export async function prepare(file) {
	if (!file?.type?.startsWith('image/')) throw new Error("That isn't a picture. Use a JPEG, PNG, WebP or GIF.");
	if (file.size > MAX_BYTES) throw new Error('That picture is over 25 MB. Pick a smaller one.');
	let bmp;
	try { bmp = await createImageBitmap(file); } catch { throw new Error("This browser can't read that picture."); }
	let blob = file;
	const scale = Math.min(1, MAX_SIDE / Math.max(bmp.width, bmp.height));
	if (scale < 1 || file.size > 4 * 1024 * 1024 || !KEEP.includes(file.type)) {
		const c = document.createElement('canvas');
		c.width = Math.round(bmp.width * scale);
		c.height = Math.round(bmp.height * scale);
		c.getContext('2d').drawImage(bmp, 0, 0, c.width, c.height);
		blob = await new Promise((r) => c.toBlob(r, 'image/webp', 0.9)) ?? await new Promise((r) => c.toBlob(r, 'image/jpeg', 0.9));
	}
	bmp.close?.();
	return blob;
}

/** Prepare a picture and keep it on the NAS. Returns what was sent. */
export async function savePicture(file) {
	const blob = await prepare(file);
	try { await api.uploadMyWallpaper(blob); } catch (e) { throw new Error(`The NAS didn't keep the picture: ${e.message}`); }
	return blob;
}
