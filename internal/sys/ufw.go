package sys

import "slices"

// ufw (Q18 as amended 2026-12-07): when ufw is active, Packrat opens what
// shares and SSH need with its own tagged rules, and removes only those.
//
//	ufw status
//	ufw allow <port> comment 'packrat: <service>'
//	ufw delete allow <port>
//
// Never ufw enable/disable, default policies or anyone else's rules.

// UfwPorts are the ports each service Packrat opens needs, as ufw takes
// them. mountd's is the one Packrat pins on Debian (MountdDropIn).
var UfwPorts = map[string][]string{
	"samba":    {"139/tcp", "445/tcp"},
	"nfs":      {"2049/tcp"},
	"mountd":   {"20048"},
	"rpc-bind": {"111"},
	"ssh":      {"22/tcp"},
	"mdns":     {"5353/udp"}, // Bonjour: Time Machine shares announced to Macs
}

// UfwComment tags a rule Packrat added.
func UfwComment(service string) string { return "packrat: " + service }

// UfwFrom allows a port (PortService) from one network.
func UfwFrom(network, svc string) []string {
	port, _ := FirewallPort(svc)
	return []string{"allow", "from", network, "to", "any", "port", port, "proto", "tcp"}
}

// MountdDropIn pins NFS's mountd to port 20048 (as on EL) so a firewall
// can let NFSv3 clients in; Debian picks a random port otherwise.
const MountdDropIn = "/etc/nfs.conf.d/packrat-mountd.conf"

// MountdRestartCmd makes mountd take the port (try-restart: only if it runs).
var MountdRestartCmd = []string{"systemctl", "try-restart", "nfs-mountd"}

func ufwPort(svc, port string) bool {
	return slices.Contains(UfwPorts[svc], port)
}

// ufwWrite: an allow of a service's port tagged as Packrat's, or the
// delete of one (Packrat deletes only rules it recorded adding).
func ufwWrite(name string, args []string) bool {
	if name != "ufw" {
		return false
	}
	// a port for one network (PortService): Packrat's own rules only
	from, del := args, len(args) > 0 && args[0] == "delete"
	if del {
		from = args[1:]
	}
	if len(from) > 6 && from[1] == "from" {
		svc := "tcp-" + from[6]
		if _, ok := FirewallPort(svc); !ok || !FirewallNetwork(from[2]) {
			return false
		}
		rule := UfwFrom(from[2], svc)
		if !del {
			rule = append(rule, "comment", UfwComment(svc))
		}
		return slices.Equal(from, rule)
	}
	if len(args) == 4 && args[0] == "allow" && args[2] == "comment" {
		for svc := range UfwPorts {
			if args[3] == UfwComment(svc) && ufwPort(svc, args[1]) {
				return true
			}
		}
	}
	if len(args) == 3 && args[0] == "delete" && args[1] == "allow" {
		for svc := range UfwPorts {
			if ufwPort(svc, args[2]) {
				return true
			}
		}
	}
	return false
}
