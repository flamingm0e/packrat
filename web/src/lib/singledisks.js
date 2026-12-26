// Disks mounted on their own, for the folder pickers (owner, 2026-12-22):
// after the pools, in the same shape. Only under /mnt, /srv or /media, as
// GET /api/v1/files/folders has it; Docker's own disk is never one.
import { api } from './api.js';

export async function singleDisks(pools) {
	const [pl, ds] = await Promise.all([api.filesPlaces().catch(() => null), api.disks().catch(() => null)]);
	return rows(pl?.disks ?? [], ds?.disks ?? [], pools);
}

// rows: places are Files' mounted disks; disks give their space. A disk
// with a pool's name goes by its mount point.
//   fat: exFAT or FAT, which keep no owners or permissions
//   ro:  mounted read-only
export function rows(places, disks, pools) {
	const parts = disks.flatMap((d) => d.partitions ?? []);
	return places.filter((d) => /^\/(mnt|srv|media)\//.test(d.root)).map((d) => {
		const f = parts.find((x) => x.mountpoints?.includes(d.root));
		return {
			name: pools.some((x) => x.name === d.name) ? d.root : d.name, engine: 'disk', mountpoint: d.root,
			size_bytes: f?.fs_size_bytes ?? 0, used_bytes: f?.fs_used_bytes ?? 0, imported: true,
			fat: ['exfat', 'vfat'].includes(d.engine), ro: !!d.mount_read_only
		};
	});
}
