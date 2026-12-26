package monitor

import "sort"

// Branch is a process and everything under it, added up.
type Branch struct {
	Count int     `json:"count"` // with the process itself
	CPU   float64 `json:"cpu_pct"`
	GPU   float64 `json:"gpu_pct,omitempty"`
	Mem   int64   `json:"mem"`
	Read  float64 `json:"read_bps"`
	Write float64 `json:"write_bps"`
}

// tree orders every process with its parent above it, the busiest branch
// first (by CPU, or by memory).
func tree(all []Proc, by string) []Proc {
	here := make(map[int]bool, len(all))
	for _, p := range all {
		here[p.PID] = true
	}
	kids := map[int][]int{} // parent PID → indexes; 0: the roots
	for i, p := range all {
		parent := p.PPID
		if !here[parent] || parent == p.PID {
			parent = 0
		}
		kids[parent] = append(kids[parent], i)
	}
	sums := make([]Branch, len(all))
	uses := make([]gpuUse, len(all))
	var add func(i int)
	add = func(i int) {
		p := all[i]
		b, u := Branch{Count: 1, CPU: p.CPU, Mem: p.Mem, Read: p.Read, Write: p.Write}, gpuUse{}
		u.add(p.gpu)
		for _, k := range kids[p.PID] {
			add(k)
			s := sums[k]
			b.Count += s.Count
			b.CPU += s.CPU
			b.Mem += s.Mem
			b.Read += s.Read
			b.Write += s.Write
			u.add(uses[k])
		}
		sums[i], uses[i] = b, u
	}
	out := make([]Proc, 0, len(all))
	var walk func(parent, depth int)
	walk = func(parent, depth int) {
		ks := kids[parent]
		sort.SliceStable(ks, func(a, b int) bool {
			x, y := sums[ks[a]], sums[ks[b]]
			// To the tenth, as shown: rows with the same figure keep still.
			if cx, cy := round1(x.CPU), round1(y.CPU); by != "mem" && cx != cy {
				return cx > cy
			}
			if x.Mem != y.Mem {
				return x.Mem > y.Mem
			}
			return all[ks[a]].PID < all[ks[b]].PID
		})
		for _, i := range ks {
			p := all[i]
			p.CPU, p.Depth = round1(p.CPU), depth
			if len(kids[p.PID]) > 0 {
				b := sums[i]
				b.CPU, b.GPU = round1(b.CPU), uses[i].busiest()
				p.Branch = &b
			}
			out = append(out, p)
			walk(p.PID, depth+1)
		}
	}
	for _, i := range kids[0] {
		add(i)
	}
	walk(0, 0)
	return out
}
