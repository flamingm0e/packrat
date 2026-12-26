package sys

import "regexp"

var sessionID = regexp.MustCompile(`^[0-9a-z]{1,16}$`)

// Who is connected (the Overview's network panel; owner approval
// 2026-12-05): established TCP connections, Samba's sessions and shares,
// and logind's sessions (user and remote host). All read-only.
func clientsRead(name string, args []string) bool {
	switch name {
	case "ss":
		return len(args) == 3 && args[0] == "-Htn" && args[1] == "state" && args[2] == "established"
	case "smbstatus":
		return len(args) == 1 && args[0] == "--json"
	case "loginctl":
		if len(args) == 2 && args[0] == "list-sessions" && args[1] == "--json=short" {
			return true
		}
		return len(args) == 6 && args[0] == "show-session" && sessionID.MatchString(args[1]) &&
			args[2] == "-p" && args[3] == "Name" && args[4] == "-p" && args[5] == "RemoteHost"
	}
	return false
}
