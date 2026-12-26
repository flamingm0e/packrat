// The downloads for the release the site is built for.
import { release, releaseKey } from './content.js';

const at = (name) => `/releases/${release.version}/${name}`;
const find = (pkg) => release.files.find((f) => f.package === pkg);

export function downloads() {
	const rpm = find('rpm'), deb = find('deb');
	const systems = [];
	if (rpm) {
		for (const name of ['AlmaLinux 10', 'Fedora 45']) {
			systems.push({ name, file: rpm.name, lines: [`curl -fLO https://packrat.jmf.tech${at(rpm.name)}`, `sudo dnf install ./${rpm.name}`] });
		}
	}
	if (deb) systems.splice(1, 0, { name: 'Debian 13', file: deb.name, lines: [`curl -fLO https://packrat.jmf.tech${at(deb.name)}`, `sudo apt install ./${deb.name}`] });
	return {
		version: release.version,
		date: release.date,
		systems,
		files: release.files.map((f) => ({ ...f, href: at(f.name) })),
		manifest: at('release.json'),
		signature: at('release.json.sig'),
		key: releaseKey
	};
}
