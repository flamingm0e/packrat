package sys

import "slices"

// NoBMC says the machine certainly has no management chip (BMC, reached
// over IPMI): its SMBIOS tables can be read and don't list one, ACPI
// doesn't either, and no driver found one. When the tables can't be read
// it's false: not known.
func NoBMC(r Runner) bool {
	there := func(p string) bool { _, err := r.ModTime(p); return err == nil }
	const dmi = "/sys/firmware/dmi/entries/"
	if !there(dmi + "1-0") { // the system's own entry, which every table has
		return false
	}
	for _, p := range []string{dmi + "38-0", "/sys/firmware/acpi/tables/SPMI", "/sys/bus/acpi/devices/IPI0001:00", "/dev/ipmi0"} {
		if there(p) {
			return false
		}
	}
	return true
}

// OpenIPMIOffCmd turns off the service of Debian's openipmi package.
var OpenIPMIOffCmd = []string{"systemctl", "disable", "openipmi"}

// LedmonNeedsIPMIOff says installing Debian's ledmon should turn openipmi's
// service off (OpenIPMIOffCmd): ledmon depends on openipmi, whose service
// fails at every boot on a machine without a BMC and leaves systemd
// "degraded" (owner, 2026-12-22). One that's here before the install is the
// user's and stays as it is. Ask before installing; the install doesn't
// start the service, so there's no failed state to reset.
func LedmonNeedsIPMIOff(r Runner) bool {
	_, err := r.ModTime("/etc/init.d/openipmi")
	return err != nil && NoBMC(r)
}

func openIPMIOff(name string, args []string) bool {
	return name == OpenIPMIOffCmd[0] && slices.Equal(args, OpenIPMIOffCmd[1:])
}
