package main

import (
	"fmt"

	"packrat/internal/kernelguard"
)

func cmdKernel(c *client, out *printer, check bool) error {
	var r kernelguard.Report
	var body []byte
	var err error
	if check {
		body, err = c.postRaw("/api/v1/system/kernel/check", struct{}{}, &r)
	} else {
		body, err = c.get("/api/v1/system/kernel", &r)
	}
	if err != nil || out.raw(body) {
		return err
	}
	if !r.Applies {
		fmt.Println(r.Message)
		return nil
	}
	rows := [][]string{{"KERNEL", "", "ZFS MODULE", "NOTE"}}
	for _, k := range r.Kernels {
		tag := ""
		switch {
		case k.Running && k.Default:
			tag = "running, default"
		case k.Running:
			tag = "running"
		case k.Default:
			tag = "default"
		}
		mod := map[string]string{"ok": "ok " + k.ZFSVersion, "missing": "missing", "wrong-kernel": "built for another kernel", "wrong-version": "wrong version", "unverified": "unverified"}[k.ZFS]
		rows = append(rows, []string{k.Version, tag, mod, k.Note})
	}
	out.table(rows)
	fmt.Printf("\nZFS tools %s · %s: %s\n", r.Userland, r.State, r.Message)
	for i, a := range r.Actions {
		if i == 0 {
			fmt.Println("\nWhat Packrat changed")
		}
		if i == 5 {
			break
		}
		fmt.Printf("  %s  %s\n", a.At.Local().Format("2 Jan 15:04"), a.What)
	}
	return nil
}
