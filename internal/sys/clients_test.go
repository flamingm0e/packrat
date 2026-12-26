package sys

import "testing"

func TestClientShapes(t *testing.T) {
	for _, c := range [][]string{{"ss", "-Htn", "state", "established"}, {"smbstatus", "--json"}, {"loginctl", "list-sessions", "--json=short"}, {"loginctl", "show-session", "46", "-p", "Name", "-p", "RemoteHost"}} {
		if err := Allowed(c[0], c[1:]); err != nil {
			t.Errorf("%v: %v", c, err)
		}
	}
	for _, c := range [][]string{{"ss", "-K", "dst", "10.0.0.1"}, {"ss", "-tnp"}, {"smbstatus", "-L"}, {"loginctl", "terminate-session", "46"}, {"loginctl", "show-session", "../x", "-p", "Name", "-p", "RemoteHost"}, {"who"}} {
		if Allowed(c[0], c[1:]) == nil || AllowedWrite(c[0], c[1:]) == nil {
			t.Errorf("%v should be refused", c)
		}
	}
}
