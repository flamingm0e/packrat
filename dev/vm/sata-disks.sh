#!/usr/bin/env bash
# Put the dev VM's pool and blank disks on SATA, for testing
# spin-down (Phase 22): Packrat spins down SATA disks only, and the
# dev VM's are SCSI. They keep their WWNs, so the pools come up as before.
# The virtual disks take the standby command but don't sleep: see
# scenarios/sleeping-disks.sh. Run it with the VM shut down.
#   sata-disks.sh        SATA
#   sata-disks.sh undo   as it was
set -euo pipefail
. "$(dirname "$0")/lib.sh"
need python3
vm_exists || die "$VM_NAME does not exist"
vm_running && die "shut $VM_NAME down first"
kept="$IMAGE_DIR/$VM_NAME-before-sata.xml"
if [ "${1:-}" = undo ]; then
  [ -f "$kept" ] || die "no $kept: nothing to undo"
  vsh define "$kept" && rm "$kept"
  say "$VM_NAME has its SCSI disks back"
  exit
fi
[ -f "$kept" ] && die "$VM_NAME is on SATA already (sata-disks.sh undo puts it back)"
vsh dumpxml --inactive "$VM_NAME" >"$kept"
new="$(mktemp)"; trap 'rm -f "$new"' EXIT
python3 - "$kept" "$new" <<'PY'
import re, sys
s, n, override = open(sys.argv[1]).read(), 0, []
s = re.sub(r"    <controller type='sata'[^>]*(?:/>|[^/]>.*?</controller>)\n", "", s, flags=re.S)
def sata(m):
    global n
    d = m.group(0)
    if not re.search(r"<serial>PRDEV-(d\d|parity\d|zfs\d|md\d|docker|new\d)<", d):
        return d
    wwn, alias = re.search(r"<wwn>(\w+)</wwn>", d), f"ua-sata{n}"
    d = d.replace(wwn.group(0), f"<alias name='{alias}'/>").replace("bus='scsi'", "bus='sata'")
    d = re.sub(r"<address type='drive'[^>]*/>", f"<address type='drive' controller='{n // 6}' bus='0' target='0' unit='{n % 6}'/>", d)
    # libvirt takes no WWN for SATA disks; QEMU does
    override.append(f"<qemu:device alias='{alias}'><qemu:frontend><qemu:property name='wwn' type='unsigned' value='{int(wwn.group(1), 16)}'/></qemu:frontend></qemu:device>")
    n += 1
    return d
s = re.sub(r"    <disk type=.*?</disk>\n", sata, s, flags=re.S)
s = s.replace("  </devices>", "".join(f"    <controller type='sata' index='{i}'/>\n" for i in range((n + 5) // 6)) + "  </devices>")
s = s.replace("</domain>", "  <qemu:override>" + "".join(override) + "</qemu:override>\n</domain>")
if "xmlns:qemu" not in s:
    s = s.replace("<domain ", "<domain xmlns:qemu='http://libvirt.org/schemas/domain/qemu/1.0' ", 1)
open(sys.argv[2], "w").write(s)
PY
vsh define "$new" || { rm "$kept"; die "libvirt refused it: nothing changed"; }
say "$VM_NAME's pool disks are on SATA (sata-disks.sh undo puts them back)"
