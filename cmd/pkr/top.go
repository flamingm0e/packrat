package main

import (
	"fmt"
	"slices"
	"strings"

	"packrat/internal/monitor"
)

func rate(b float64) string {
	switch {
	case b >= 1<<30:
		return fmt.Sprintf("%.1f GiB/s", b/(1<<30))
	case b >= 1<<20:
		return fmt.Sprintf("%.0f MiB/s", b/(1<<20))
	case b >= 1<<10:
		return fmt.Sprintf("%.0f KiB/s", b/(1<<10))
	case b > 0:
		return fmt.Sprintf("%.0f B/s", b)
	}
	return "0"
}

// cmdTop prints the system monitor.
func cmdTop(c *client, out *printer, rng string, flat, asTree bool, sortBy string) error {
	switch rng {
	case "", "live", "1h", "24h", "7d":
	default:
		return fmt.Errorf("--range is 1h, 24h or 7d (or live, the default)")
	}
	if sortBy != "" && sortBy != "cpu" && sortBy != "mem" {
		return fmt.Errorf("--sort is cpu (the default) or mem")
	}
	q := "?range=" + rng
	switch {
	case asTree:
		q += "&tree=1"
	case flat:
		q += "&group=0"
	}
	if sortBy != "" {
		q += "&sort=" + sortBy
	}
	var s monitor.Snapshot
	body, err := c.get("/api/v1/monitor"+q, &s)
	if err != nil || out.raw(body) {
		return err
	}
	cpu := s.CPU
	head := fmt.Sprintf("CPU %.0f%%  (user %.0f%% · system %.0f%% · iowait %.0f%%)  load %.2f %.2f %.2f on %d threads", cpu.Now.User+cpu.Now.System+cpu.Now.IOWait, cpu.Now.User, cpu.Now.System, cpu.Now.IOWait, cpu.Load[0], cpu.Load[1], cpu.Load[2], cpu.Threads)
	if cpu.TempC > 0 {
		head += fmt.Sprintf(" · %.0f °C", cpu.TempC)
	}
	fmt.Println(head)
	if cpu.Model != "" {
		fmt.Printf("    %s\n", cpu.Model)
	}
	if len(cpu.PerThread) > 0 {
		var b strings.Builder
		for i, v := range cpu.PerThread {
			fmt.Fprintf(&b, "T%d %3.0f%%  ", i, v)
			if i%6 == 5 {
				b.WriteString("\n    ")
			}
		}
		fmt.Println("    " + strings.TrimRight(b.String(), " \n"))
	}
	if rng != "" && rng != "live" && len(cpu.Points) > 0 {
		var hi, sum float64
		for _, p := range cpu.Points {
			t := p.User + p.System + p.IOWait
			sum += t
			hi = max(hi, t)
		}
		fmt.Printf("    last %s: average %.0f%%, highest %.0f%%\n", rng, sum/float64(len(cpu.Points)), hi)
	}
	m := s.Memory
	fmt.Printf("Memory %s of %s: apps %s · ZFS ARC %s · cache %s · free %s · swap %s of %s\n",
		bytes(m.Total-m.Free), bytes(m.Total), bytes(m.Apps), bytes(m.ARC), bytes(m.Cache), bytes(m.Free), bytes(m.SwapUsed), bytes(m.SwapTotal))
	for _, g := range s.GPUs {
		line := fmt.Sprintf("GPU %.0f%%  %s", g.Busy, g.Name)
		if g.TempC > 0 {
			line += fmt.Sprintf(" · %.0f °C", g.TempC)
		}
		if g.MemTotal > 0 {
			line += fmt.Sprintf(" · memory %s of %s", bytes(g.MemUsed), bytes(g.MemTotal))
		} else if g.MemUsed > 0 {
			line += fmt.Sprintf(" · memory %s", bytes(g.MemUsed))
		}
		fmt.Println(line)
		var es []string
		for _, e := range g.Engines {
			es = append(es, fmt.Sprintf("%s %.0f%%", e.Name, e.Busy))
		}
		if len(es) > 0 {
			fmt.Println("    " + strings.Join(es, "  "))
		}
	}
	if s.Note != "" {
		fmt.Println("\n" + s.Note)
	}
	if len(s.IO) > 0 {
		rows := [][]string{{"", "READ/DOWN", "WRITE/UP", "BUSY"}}
		for _, io := range s.IO {
			name := io.Name
			if io.About != "" {
				name += " (" + io.About + ")"
			}
			rows = append(rows, []string{name, rate(io.Read), rate(io.Write), fmt.Sprintf("%.0f%%", io.Busy)})
		}
		fmt.Println()
		out.table(rows)
	}
	head2 := "WHAT IT IS"
	rows := [][]string{{"NAME", head2, "PROCS", "CPU", "MEMORY", "DISK"}}
	single, gpu := flat || asTree, len(s.GPUs) > 0
	if gpu {
		rows[0] = slices.Insert(rows[0], 4, "GPU")
	}
	if single {
		rows[0][2] = "PID"
	}
	for _, p := range s.Procs {
		// The kernel's threads are one line: hundreds, nearly always idle.
		if asTree && p.PPID == 2 {
			continue
		}
		if asTree && p.PID == 2 && p.Branch != nil {
			b := p.Branch
			p.Name += fmt.Sprintf(" (+%d)", b.Count-1)
			p.CPU, p.Mem, p.Read, p.Write = b.CPU, b.Mem, b.Read, b.Write
		}
		n := fmt.Sprint(p.Count)
		if single {
			n = fmt.Sprint(p.PID)
		}
		mem := bytes(p.Mem)
		if p.MemARC {
			mem += " ARC"
		}
		disk := "-"
		if p.Read+p.Write > 0 {
			disk = rate(p.Read) + " r · " + rate(p.Write) + " w"
		}
		row := []string{strings.Repeat("  ", p.Depth) + p.Name, dash(p.What), n, fmt.Sprintf("%.1f%%", p.CPU), mem, disk}
		if gpu {
			use := "-"
			if p.GPU > 0 {
				use = fmt.Sprintf("%.1f%%", p.GPU)
			}
			row = slices.Insert(row, 4, use)
		}
		rows = append(rows, row)
	}
	fmt.Println()
	out.table(rows)
	return nil
}
