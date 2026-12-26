#!/usr/bin/env python3
"""Move the versions of SnapRAID and mergerfs Packrat is tested with to
upstream's newest releases, everywhere they're named (owner 2026-12-06,
option 2; Debian too, 2026-12-07): the platform constants, the
dev VMs' provisioning and the docs. Both the EL10 RPM and the Debian 13
.deb must be on the release. For mergerfs it also records the newest
Fedora release the version has an RPM for (MergerfsFedora, Phase 9). Then: make ci, try them on the dev VM
(make vm-reset; the docs' commands), and commit.

    make bump-tools          # or: dev/tools/bump.py [--dry-run]
"""
import json, re, sys, urllib.request
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
DRY = "--dry-run" in sys.argv
TOOLS = {
    # key: (GitHub repo, the EL10 RPM's name pattern, the Debian 13 .deb's, constant in platform/tools.go, provisioning var)
    "snapraid": ("amadvance/snapraid", r"^snapraid-([0-9.]+)-1\.x86_64\.rpm$", r"^snapraid_([0-9.]+)-1_amd64\.deb$", "SnapRAIDVersion", "SNAPRAID_VERSION"),
    "mergerfs": ("trapexit/mergerfs", r"^mergerfs-([0-9.]+)-1\.el10\.x86_64\.rpm$", r"^mergerfs_([0-9.]+)\.debian-trixie_amd64\.deb$", "MergerfsVersion", "MERGERFS_VERSION"),
}

def latest(repo, pattern, deb):
    req = urllib.request.Request(f"https://api.github.com/repos/{repo}/releases/latest",
                                 headers={"Accept": "application/vnd.github+json", "User-Agent": "packrat-bump"})
    rel = json.load(urllib.request.urlopen(req, timeout=20))
    names = [a["name"] for a in rel["assets"]]
    rpm = [m.group(1) for n in names if (m := re.match(pattern, n))]
    if not rpm:
        sys.exit(f"{repo}: no EL10 RPM in release {rel['tag_name']}")
    if not any((m := re.match(deb, n)) and m.group(1) == rpm[0] for n in names):
        sys.exit(f"{repo}: no Debian 13 .deb for {rpm[0]} in release {rel['tag_name']}")
    return rpm[0], names

def edit(path, changes):
    p = ROOT / path
    s = old = p.read_text()
    for pat, rep in changes:
        s, n = re.subn(pat, rep, s)
        if n == 0:
            sys.exit(f"{path}: nothing matched {pat!r}: the script needs updating")
    if s != old:
        print(f"  {path}")
        if not DRY:
            p.write_text(s)

platform = (ROOT / "internal/platform/tools.go").read_text()
for key, (repo, pattern, deb, const, var) in TOOLS.items():
    cur = re.search(rf'{const}\s*=\s*"([0-9.]+)"', platform).group(1)
    new, names = latest(repo, pattern, deb)
    if key == "mergerfs":
        fc = [int(m.group(1)) for n in names if (m := re.match(rf"^mergerfs-{re.escape(new)}-1\.fc([0-9]+)\.x86_64\.rpm$", n))]
        if not fc:
            sys.exit(f"{repo}: no Fedora RPM for {new}")
        print(f"mergerfs: newest Fedora RPM fc{max(fc)}")
        edit("internal/platform/tools.go", [(r"(MergerfsFedora\s*=\s*)[0-9]+", rf"\g<1>{max(fc)}")])
    if new == cur:
        print(f"{key}: {cur} is upstream's newest")
        continue
    print(f"{key}: {cur} → {new}")
    q = re.escape(cur)
    edit("internal/platform/tools.go", [(rf'({const}\s*=\s*")[0-9.]+(")', rf"\g<1>{new}\2")])
    edit("dev/vm/files/guest-provision.sh", [(rf'({var}="\$\{{{var}:-)[0-9.]+(\}}")', rf"\g<1>{new}\2")])
    name = {"snapraid": "SnapRAID", "mergerfs": "mergerfs"}[key]
    url_old = {"snapraid": f"download/v{cur}/snapraid-{cur}-1", "mergerfs": f"download/{cur}/mergerfs-{cur}-1"}[key]
    url_new = {"snapraid": f"download/v{new}/snapraid-{new}-1", "mergerfs": f"download/{new}/mergerfs-{new}-1"}[key]
    deb_old = {"snapraid": f"download/v{cur}/snapraid_{cur}-1", "mergerfs": f"download/{cur}/mergerfs_{cur}.debian"}[key]
    deb_new = {"snapraid": f"download/v{new}/snapraid_{new}-1", "mergerfs": f"download/{new}/mergerfs_{new}.debian"}[key]
    file_old = {"snapraid": f"snapraid_{cur}-1_amd64", "mergerfs": f"mergerfs_{cur}.debian"}[key]
    file_new = {"snapraid": f"snapraid_{new}-1_amd64", "mergerfs": f"mergerfs_{new}.debian"}[key]
    edit("docs/getting-started.md", [(re.escape(url_old), url_new), (re.escape(deb_old), deb_new), (re.escape(file_old), file_new), (rf"{name} {q}\b", f"{name} {new}")])
    edit("docs/cli.md", [(rf"{name} {q}\b", f"{name} {new}")])
if DRY:
    print("(dry run: nothing written)")
