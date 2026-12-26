package jobs

import (
	"context"
	"fmt"
	"sort"
	"time"

	"packrat/internal/config"
	"packrat/internal/tz"
)

// Overview is GET /api/v1/maintenance: what runs now, what's next, every
// managed pool's schedule, and the history.
type Overview struct {
	Managing bool `json:"managing"`
	// TimeZone is the NAS's zone: schedules run in it, and the UI shows
	// times in it.
	TimeZone string         `json:"time_zone"`
	Now      []*Job         `json:"now"`
	Next     []Upcoming     `json:"next"`
	Pools    []PoolSchedule `json:"pools"`
	SMART    SMARTView      `json:"smart"`
	History  []*Job         `json:"history"`
}

// Upcoming is one scheduled run in the next 7 days.
type Upcoming struct {
	At    time.Time `json:"at"`
	Title string    `json:"title"`
	Pool  string    `json:"pool,omitempty"`
}

// PoolSchedule is one managed pool's maintenance.
type PoolSchedule struct {
	ID           string     `json:"id"`
	PoolID       string     `json:"pool_id"` // the live pool's inventory ID (an mdadm array's can differ)
	Name         string     `json:"name"`
	Engine       string     `json:"engine"`
	Maintenance  string     `json:"maintenance"` // packrat, waiting, read-only, off
	Layout       string     `json:"layout"`
	Disks        []string   `json:"disks"`
	GuardRemoved int        `json:"guard_removed"` // SnapRAID sync guard (0: any removal skips the sync)
	Tasks        []TaskView `json:"tasks"`
}

// TaskView is a schedule with its last and next run.
type TaskView struct {
	config.Schedule
	Describe string     `json:"describe"`
	Last     *Job       `json:"last,omitempty"` // without its log
	Next     *time.Time `json:"next,omitempty"`
}

// SMARTView is the SMART self-test schedule for every maintained disk.
type SMARTView struct {
	Short TaskView `json:"short"`
	Long  TaskView `json:"long"`
	Disks int      `json:"disks"`
}

func brief(j *Job) *Job {
	if j == nil {
		return nil
	}
	c := *j
	c.Log, c.Params = nil, nil
	return &c
}

// Overview builds the maintenance page.
func (r *Runner) Overview(ctx context.Context) (*Overview, error) {
	ts, inv, m, err := r.targets(ctx, true)
	if err != nil {
		return nil, err
	}
	now := r.now()
	ov := &Overview{Managing: r.Managing != nil && r.Managing(), TimeZone: TimeZone(), Now: []*Job{}, Next: []Upcoming{}, Pools: []PoolSchedule{}, History: []*Job{}}
	active, err := r.Store.Active()
	if err != nil {
		return nil, err
	}
	for _, j := range active {
		ov.Now = append(ov.Now, brief(j))
	}
	hist, err := r.Store.History(50)
	if err != nil {
		return nil, err
	}
	for _, j := range hist {
		ov.History = append(ov.History, brief(j))
	}
	week := now.AddDate(0, 0, 7)
	upcoming := func(sc config.Schedule, title, pool string) *time.Time {
		var first *time.Time
		for t, ok := sc.Next(now); ok && t.Before(week); t, ok = sc.Next(t) {
			ov.Next = append(ov.Next, Upcoming{At: t, Title: title, Pool: pool})
			if first == nil {
				tt := t
				first = &tt
			}
		}
		if first == nil {
			if t, ok := sc.Next(now); ok {
				first = &t
			}
		}
		return first
	}
	smartDisks := map[string]bool{}
	for _, t := range ts {
		ps := PoolSchedule{ID: t.record.ID, PoolID: t.pool.ID, Name: t.record.Name, Engine: t.record.Engine, Maintenance: t.record.Maintenance,
			Layout: t.pool.Layout, Disks: poolDisks(t.pool), GuardRemoved: t.tasks.Guard()}
		for _, sc := range t.tasks.Tasks {
			tv := TaskView{Schedule: sc, Describe: sc.Describe()}
			last, _ := r.Store.LastFinished(t.record.ID, sc.Task)
			tv.Last = brief(last)
			if sc.Enabled && t.record.Maintenance == "packrat" {
				title := taskTitle[sc.Task] + " · " + t.record.Name
				if sc.Task == "sync" {
					for _, o := range t.tasks.Tasks {
						if o.Task == "scrub" && o.Enabled && o.Freq == "after-sync" {
							title = fmt.Sprintf("Sync + scrub %d%% · %s", o.Percent, t.record.Name)
						}
					}
				}
				tv.Next = upcoming(sc, title, t.record.ID)
			}
			ps.Tasks = append(ps.Tasks, tv)
		}
		if t.record.Maintenance == "packrat" {
			for _, d := range ps.Disks {
				if _, err := r.newSMARTJob(inv, d, "short"); err == nil {
					smartDisks[d] = true // only disks that have SMART
				}
			}
		}
		ov.Pools = append(ov.Pools, ps)
	}
	ov.SMART = SMARTView{Short: TaskView{Schedule: m.SMART.Short, Describe: m.SMART.Short.Describe()},
		Long: TaskView{Schedule: m.SMART.Long, Describe: m.SMART.Long.Describe()}, Disks: len(smartDisks)}
	if len(smartDisks) > 0 {
		if m.SMART.Short.Enabled {
			ov.SMART.Short.Next = upcoming(m.SMART.Short, "SMART short test · all disks", "")
		}
		if m.SMART.Long.Enabled {
			ov.SMART.Long.Next = upcoming(m.SMART.Long, "SMART long test · all disks", "")
		}
	}
	sort.SliceStable(ov.Next, func(i, k int) bool { return ov.Next[i].At.Before(ov.Next[k].At) })
	return ov, nil
}

// ScheduleChange edits one task's schedule (or the SMART tests, Pool
// empty and Task smart-short / smart-long), or a pool's guard limit.
type ScheduleChange struct {
	Pool         string           `json:"pool,omitempty"`
	Task         string           `json:"task"`
	Schedule     *config.Schedule `json:"schedule,omitempty"`
	GuardRemoved *int             `json:"guard_removed,omitempty"`
}

// SetSchedule saves a schedule change to maintenance.toml.
func (r *Runner) SetSchedule(ctx context.Context, c ScheduleChange) (*Overview, error) {
	m, err := r.Config.Maintenance()
	if err != nil {
		return nil, err
	}
	switch {
	case c.Pool == "" && (c.Task == "smart-short" || c.Task == "smart-long"):
		if c.Schedule == nil || c.Schedule.Freq == "after-sync" {
			return nil, inputErr("give a schedule")
		}
		sc := *c.Schedule
		sc.Task = ""
		if err := sc.Valid(); err != nil {
			return nil, inputErr("%v", err)
		}
		if c.Task == "smart-short" {
			m.SMART.Short = sc
		} else {
			m.SMART.Long = sc
		}
	default:
		ts, _, _, err := r.targets(ctx, true)
		if err != nil {
			return nil, err
		}
		var tg *target
		for i := range ts {
			if ts[i].record.ID == c.Pool || ts[i].record.Name == c.Pool {
				tg = &ts[i]
			}
		}
		if tg == nil {
			return nil, inputErr("%s is not a pool Packrat manages", c.Pool)
		}
		pm := tg.tasks
		if c.GuardRemoved != nil {
			if tg.record.Engine != "snapraid" || *c.GuardRemoved < 0 {
				return nil, inputErr("the sync guard is for SnapRAID pools, with a limit of 0 or more")
			}
			g := *c.GuardRemoved
			pm.GuardRemoved = &g
		}
		if c.Schedule != nil {
			found := false
			for i := range pm.Tasks {
				if pm.Tasks[i].Task == c.Task {
					sc := *c.Schedule
					sc.Task = c.Task
					if (pm.Tasks[i].Freq == "after-sync") != (sc.Freq == "after-sync") {
						return nil, inputErr("the scrub of a SnapRAID pool runs after each sync; change its percent or age")
					}
					if err := sc.Valid(); err != nil {
						return nil, inputErr("%v", err)
					}
					pm.Tasks[i], found = sc, true
				}
			}
			if !found {
				return nil, inputErr("%s has no %q task", tg.record.Name, c.Task)
			}
		}
		done := false
		for i := range m.Pools {
			if m.Pools[i].ID == pm.ID {
				m.Pools[i], done = pm, true
			}
		}
		if !done {
			m.Pools = append(m.Pools, pm)
		}
	}
	if err := r.Config.SaveMaintenance(m); err != nil {
		return nil, inputErr("%v", err)
	}
	return r.Overview(ctx)
}

// TimeZone returns the system's IANA zone name (from /etc/localtime), or
// UTC.
func TimeZone() string { return tz.Name() }
