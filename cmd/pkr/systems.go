package main

import (
	"fmt"
	"strings"
	"time"

	"packrat/internal/api"
	"packrat/internal/systems"
)

// Linked systems (owner, 2026-12-14): pkr systems [list] | code | link |
// set | remove | allow | revoke, and --system NAME on any command, which
// sends it to a linked system through this NAS.

type sysFlags struct {
	code, access, fingerprint *string
	color                     *int
	watchOnly, yes            *bool
}

func accessWord(a string) string {
	if a == systems.Watch {
		return "watch only"
	}
	return "full control"
}

func sysAgo(t *time.Time) string {
	if t == nil {
		return "never"
	}
	return ago(*t)
}

func sysState(l systems.Link) string {
	switch l.State {
	case "ok":
		if l.Alerts > 0 {
			return fmt.Sprintf("%d alert%s", l.Alerts, map[bool]string{true: "s"}[l.Alerts > 1])
		}
		return "ok"
	case "revoked":
		return "revoked there"
	case "cert_changed":
		return "certificate changed"
	case "unknown":
		return "not checked yet"
	}
	return "not answering"
}

func cmdSystems(c *client, out *printer) error {
	var v api.SystemsView
	body, err := c.get("/api/v1/systems", &v)
	if err != nil || out.raw(body) {
		return err
	}
	fmt.Printf("This NAS: %s (certificate %s)\n", v.Name, shortFP(v.Fingerprint))
	fmt.Println("\nSystems this NAS can open:")
	if len(v.Links) == 0 {
		fmt.Println("  none. Link one: make a code on it (pkr systems code), then pkr systems link ADDRESS --code CODE here.")
	} else {
		rows := [][]string{{"  NAME", "ADDRESS", "OVER", "ACCESS", "STATUS", "LAST CONTACT"}}
		for _, l := range v.Links {
			rows = append(rows, []string{"  " + l.Name, strings.TrimPrefix(l.URL, "https://"), orDash(l.How), accessWord(l.Access), sysState(l.Link), sysAgo(l.LastContact)})
		}
		out.table(rows)
	}
	fmt.Println("\nSystems that can open this NAS:")
	if len(v.Peers) == 0 {
		fmt.Println("  none.")
	} else {
		rows := [][]string{{"  NAME", "ACCESS", "AT MOST", "LINKED", "LAST USED"}}
		for _, p := range v.Peers {
			last := sysAgo(p.LastUsed)
			if p.LastAddr != "" {
				last += " from " + p.LastAddr
			}
			rows = append(rows, []string{"  " + p.Name, accessWord(p.Access), accessWord(p.Cap), p.LinkedAt.Local().Format("Jan 2"), last})
		}
		out.table(rows)
	}
	if v.Code != nil {
		fmt.Printf("\nA link code is waiting until %s (%s at most).\n", v.Code.Expires.Local().Format("3:04 PM"), accessWord(v.Code.Cap))
	}
	return nil
}

func shortFP(fp string) string {
	if len(fp) > 23 {
		return fp[:11] + "…" + fp[len(fp)-11:]
	}
	return fp
}

func cmdSystemCode(c *client, out *printer, f sysFlags) error {
	cap := systems.Full
	if *f.watchOnly {
		cap = systems.Watch
	}
	var code systems.Code
	body, err := c.postRaw("/api/v1/systems/code", api.SystemName{Access: cap}, &code)
	if err != nil || out.raw(body) {
		return err
	}
	fmt.Printf("Link code: %s\n", code.Code)
	fmt.Printf("It works once, until %s, for %s at most.\n", code.Expires.Local().Format("3:04 PM"), accessWord(code.Cap))
	fmt.Printf("\nThis NAS's fingerprint (the other system shows it before linking; check it matches):\n  SHA256 %s\n", code.Fingerprint)
	addr := "https://THIS-NAS:8484"
	var v api.SystemsView
	if _, err := c.get("/api/v1/systems", &v); err == nil && v.URL != "" {
		addr = v.URL
	}
	fmt.Printf("\nOn the other system: System › Systems › Link another system, with this NAS's own address\n(%s, or its IP address with port %s; not a reverse proxy's name), or\n", addr, orDash(v.Port))
	fmt.Println("  sudo pkr systems link " + addr + " --code " + code.Code)
	return nil
}

func cmdSystemLink(c *client, out *printer, addr string, f sysFlags) error {
	if addr == "" || *f.code == "" {
		return fmt.Errorf("usage: pkr systems link ADDRESS --code CODE [--watch-only] [--color 1-6] [--fingerprint SHA256] [--yes]")
	}
	want := strings.ToUpper(strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(*f.fingerprint, "SHA256"), "sha256")))
	// --json prints one result and asks nothing (#332): it needs the
	// fingerprint to check, or --yes, before anything is sent
	if out.json && want == "" && !*f.yes {
		return fmt.Errorf("with --json, give --fingerprint SHA256 (the one the other system shows beside its code), or --yes, to link without asking")
	}
	var p systems.Preview
	if err := c.post("/api/v1/systems/check", api.SystemCheck{URL: addr, Code: *f.code}, &p); err != nil {
		return err
	}
	if !out.json {
		fmt.Printf("Link %s?\n  System       %s\n  Address      %s\n  Reached over %s\n  Fingerprint  SHA256 %s\n  At most      %s\n", p.Name, orDash(p.About), p.URL, orDash(p.How), p.Fingerprint, accessWord(p.Cap))
	}
	switch {
	case want != "":
		if want != p.Fingerprint {
			return fmt.Errorf("%s's fingerprint is %s, not the %s given: not linked", p.Name, p.Fingerprint, want)
		}
	case !*f.yes:
		fmt.Printf("\nIs that the fingerprint %s shows beside its code? [y/N] ", p.Name)
		if a := strings.ToLower(strings.TrimSpace(readLine())); a != "y" && a != "yes" {
			return errNotConfirmed
		}
	}
	access := systems.Full
	if *f.watchOnly {
		access = systems.Watch
	}
	var l systems.Link
	body, err := c.postRaw("/api/v1/systems/link", systems.LinkRequest{URL: p.URL, Code: *f.code, Fingerprint: p.Fingerprint, Access: access, Color: *f.color}, &l)
	if err != nil || out.raw(body) {
		return err
	}
	fmt.Printf("Linked %s (%s). Open it on the desktop, or run any command there with pkr --system %s ….\n", l.Name, accessWord(l.Access), l.Name)
	return nil
}

func cmdLinkSet(c *client, out *printer, name string, f sysFlags) error {
	if name == "" || (*f.access == "" && *f.color == 0) {
		return fmt.Errorf("usage: pkr systems set NAME [--access full|watch] [--color 1-6]")
	}
	var l systems.Link
	body, err := c.postRaw("/api/v1/systems/set", systems.SetRequest{Name: name, Access: *f.access, Color: *f.color}, &l)
	if err != nil || out.raw(body) {
		return err
	}
	msg := fmt.Sprintf("%s: %s, color %d.", l.Name, accessWord(l.Access), l.Color)
	if *f.access == systems.Full && l.Access == systems.Watch {
		msg += fmt.Sprintf(" %s allows this NAS to watch only: change that on %s (pkr systems allow %s full there).", l.Name, l.Name, c.selfName())
	}
	fmt.Println(msg)
	return nil
}

// selfName is this NAS's name, for messages.
func (c *client) selfName() string {
	var v api.SystemsView
	if _, err := c.get("/api/v1/systems", &v); err == nil {
		return v.Name
	}
	return "THIS-NAS"
}

func cmdSystemRemove(c *client, out *printer, name string) error {
	if name == "" {
		return fmt.Errorf("usage: pkr systems remove NAME")
	}
	var res struct {
		Warning string   `json:"warning"`
		Off     []string `json:"plans_off"`
		Set     bool     `json:"settings_off"`
	}
	body, err := c.postRaw("/api/v1/systems/remove", api.SystemName{Name: name}, &res)
	if err != nil || out.raw(body) {
		return err
	}
	fmt.Printf("Removed the link to %s.\n", name)
	if res.Warning != "" {
		fmt.Println(res.Warning)
	}
	if len(res.Off) > 0 {
		fmt.Printf("Turned off the replication plans that sent copies there: %s.\n", strings.Join(res.Off, ", "))
	}
	if res.Set {
		fmt.Println("This NAS's settings aren't backed up there any more. The copies there stay, and so does their password here.")
	}
	return nil
}

func cmdSystemAllow(c *client, out *printer, name, access string) error {
	if name == "" || (access != systems.Full && access != systems.Watch) {
		return fmt.Errorf("usage: pkr systems allow NAME full|watch")
	}
	body, err := c.postRaw("/api/v1/systems/peers/set", api.SystemName{Name: name, Access: access}, nil)
	if err != nil || out.raw(body) {
		return err
	}
	if access == systems.Watch {
		fmt.Printf("%s can now only watch this NAS.\n", name)
	} else {
		fmt.Printf("%s may have full control again: it asks for it on its side (pkr systems set %s --access full there).\n", name, c.selfName())
	}
	return nil
}

func cmdSystemRevoke(c *client, out *printer, name string) error {
	if name == "" {
		return fmt.Errorf("usage: pkr systems revoke NAME")
	}
	body, err := c.postRaw("/api/v1/systems/peers/revoke", api.SystemName{Name: name}, nil)
	if err != nil || out.raw(body) {
		return err
	}
	fmt.Printf("Revoked %s's link: it can no longer open this NAS.\n", name)
	return nil
}
