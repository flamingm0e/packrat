// Package logalerts raises alerts from the system's log (Phase 23, part 2):
// disk errors, filesystem damage, programs ended for memory and services
// that failed. It reads what the kernel wrote, and what systemd wrote about
// its units, from where it stopped, and keeps one alert per disk,
// filesystem, program or service.
//
// Log lines have no fixed form, so the list is short and each rule is
// tested against recorded lines. The level alone isn't enough: Btrfs
// reports damaged data as a warning.
package logalerts

import (
	"regexp"
	"strconv"
	"strings"

	"packrat/internal/syslogs"
)

// The events, as in the routing table.
const (
	DiskErrors  = "log_disk"
	Filesystem  = "log_filesystem"
	OutOfMemory = "log_memory"
	Service     = "log_service"
)

// What went wrong, of an event.
const (
	read     = "read"
	write    = "write"
	offline  = "offline"
	reset    = "reset"    // counts only when it keeps happening
	damage   = "damage"   // a filesystem's
	readonly = "readonly" // it went read-only, or stopped
	ended    = "ended"    // a program, for memory
	killed   = "killed"   // the line about it that follows: not another one
	failed   = "failed"   // a service
)

// hit is what a line says.
type hit struct {
	event, kind string
	// dev is the device it names: sde, sde1, dm-0; ata3, 0:0:3:0 or
	// mpt3sas_cm0 for a link or controller.
	dev string
	// also: another disk it names (Btrfs: the member with the errors)
	also    string
	fs      string // ext4, xfs, btrfs
	program string
	pid     int
	where   string // the control group of a program ended for memory
	unit    string
}

var (
	// The block layer: "critical medium error, dev sde, sector 4660 op
	// 0x0:(READ) flags …". Older kernels put blk_update_request: before it.
	blockError = regexp.MustCompile(`^(?:blk_update_request: |print_req_error: )?(critical medium|critical target|I/O|timeout|device offline|recoverable transport|critical nexus|protection|device resource|critical zone resource) error, dev ([a-z]+[a-z0-9]*), sector \d+(?: op 0x[0-9a-f]+:\((\w+)\))?`)
	// Buffer I/O error on dev sde1, logical block 16385, lost sync page write
	bufferError = regexp.MustCompile(`^Buffer I/O error on dev(?:ice)? ([a-z]+[a-z0-9]*), logical block \d+(.*)`)

	// Links and controllers. A disk that wakes up, or is plugged in, resets
	// once ("Power-on or device reset occurred"), so that line isn't here.
	ataReset  = regexp.MustCompile(`^(ata\d+)(?:\.\d+)?: hard resetting (?:link|port)`)
	scsiAbort = regexp.MustCompile(`^(?:sd|scsi) (\d+:\d+:\d+:\d+): (?:\[(sd[a-z]+)\] )?(?:tag#\d+ )?(?:attempting (?:task abort|device reset|target reset|host reset)|Attempting (?:task abort|device reset|target reset|host reset))`)
	sasReset  = regexp.MustCompile(`^(mpt[23]sas(?:_cm)?\d+): sending diag reset`)
	nvmeReset = regexp.MustCompile(`^nvme (nvme\d+): (?:I/O (?:tag )?\d+ .*timeout, reset controller|controller is down; will reset|Device not ready; aborting reset)`)

	ext4Line = regexp.MustCompile(`^EXT4-fs (?:error|warning)? ?\((?:device )?([^)\s]+)\):? ?(.*)`)
	ext4Bad  = regexp.MustCompile(`^(?:warning: mounting fs with errors|error count since last fsck|initial error at time|last error at time|Delayed block allocation failed|previous I/O error to superblock|failed to convert unwritten extents|I/O error while writing superblock)`)
	ext4Stop = regexp.MustCompile(`Remounting filesystem read-only|shut down requested|Detected aborted journal`)
	jbdAbort = regexp.MustCompile(`^Aborting journal on device ([^\s]+?)(?:-\d+)?\.`)
	jbdError = regexp.MustCompile(`^JBD2: (?:I/O error|Error -?\d+ detected|Detected IO errors) .*?\b(?:for|on|on device) ([a-z]+[a-z0-9-]*?)(?:-\d+)?\.?$`)

	xfsLine = regexp.MustCompile(`^XFS \(([^)\s]+)\): (.*)`)
	xfsBad  = regexp.MustCompile(`^(?:Metadata (?:corruption|CRC error) detected|Internal error|Corruption (?:detected|of in-memory data)|Unmount and run xfs_repair|metadata I/O error|Corruption warning)`)
	xfsStop = regexp.MustCompile(`(?i)filesystem has been shut down|shutting down filesystem|log I/O error`)

	btrfsLine = regexp.MustCompile(`^BTRFS:? ?(info|warning|error|critical)? ?\(device ([^)\s:]+)[^)]*\):? ?(.*)`)
	btrfsBad  = regexp.MustCompile(`csum failed|checksum error at|unable to fixup|^bdev \S+ errs: |parent transid verify failed|bad tree block|corrupt (?:leaf|node)|checksum verify failed|level verify failed|[Tt]ransaction aborted|unrecoverable`)
	btrfsStop = regexp.MustCompile(`forced readonly|remounting read-only`)
	btrfsDev  = regexp.MustCompile(`(?:^bdev|on dev|on mirror \d+ dev) (?:/dev/)?([a-z]+[a-z0-9]*)`)

	// oom-kill:constraint=CONSTRAINT_MEMCG,…,task_memcg=/system.slice/x.service,task=python3,pid=3490,uid=0
	oomKill = regexp.MustCompile(`^oom-kill:.*?,task_memcg=(.*?),task=(.*),pid=(\d+),uid=\d+`)
	// Memory cgroup out of memory: Killed process 3490 (python3) total-vm:…
	oomKilled = regexp.MustCompile(`[Oo]ut of memory(?: \([^)]*\))?: Killed process (\d+) \(`)

	unitFailed = regexp.MustCompile(`^\S+\.service: Failed with result '([a-z-]+)'`)
)

// A disk, as the kernel names it, without its partition.
var diskOf = regexp.MustCompile(`^(sd[a-z]{1,4}|vd[a-z]{1,3}|xvd[a-z]{1,2}|nvme\d+n\d+|mmcblk\d+)(?:p?\d+)?$`)

// parent is the disk a device is, or is a partition of; "" when it's none.
func parent(dev string) string {
	if m := diskOf.FindStringSubmatch(dev); m != nil {
		return m[1]
	}
	return ""
}

// match is what a line means for the alerts, if anything.
func match(l syslogs.Line) (hit, bool) {
	switch {
	// the kernel's own lines: not those a program sent through it
	case l.Kernel && l.Service == "kernel":
		msg := strings.TrimSpace(l.Message)
		for _, f := range []func(string) (hit, bool){matchDisk, matchFilesystem, matchMemory} {
			if h, ok := f(msg); ok {
				return h, true
			}
		}
	case !l.Kernel && l.PID == 1 && strings.HasSuffix(l.Unit, ".service"):
		if unitFailed.MatchString(l.Message) && !covers(l.Unit) {
			return hit{event: Service, kind: failed, unit: l.Unit}, true
		}
	}
	return hit{}, false
}

// covers: a service another alert already speaks for. Packrat's jobs have
// theirs, and so do the Pangolin tunnel and the WireGuard connections.
func covers(unit string) bool {
	return strings.HasPrefix(unit, "packrat-") && unit != "packrat-beszel-agent.service" || strings.HasPrefix(unit, "wg-quick@")
}

func matchDisk(msg string) (hit, bool) {
	h := hit{event: DiskErrors}
	if m := blockError.FindStringSubmatch(msg); m != nil {
		// a disk that can't discard says so with an error: nothing's lost
		if parent(m[2]) == "" || m[3] == "DISCARD" || m[3] == "WRITE_ZEROES" || m[3] == "SECURE_ERASE" {
			return hit{}, false
		}
		h.dev, h.kind = parent(m[2]), read
		switch {
		case m[1] == "device offline":
			h.kind = offline
		case m[3] != "READ" && m[3] != "":
			h.kind = write
		}
		return h, true
	}
	if m := bufferError.FindStringSubmatch(msg); m != nil {
		if h.dev, h.kind = parent(m[1]), read; strings.Contains(m[2], "write") {
			h.kind = write
		}
		return h, h.dev != ""
	}
	h.kind = reset
	for _, r := range []*regexp.Regexp{ataReset, scsiAbort, sasReset, nvmeReset} {
		if m := r.FindStringSubmatch(msg); m != nil {
			if h.dev = m[1]; r == scsiAbort && m[2] != "" {
				h.dev = m[2]
			}
			return h, true
		}
	}
	return hit{}, false
}

func matchFilesystem(msg string) (hit, bool) {
	h := hit{event: Filesystem, kind: damage}
	if m := ext4Line.FindStringSubmatch(msg); m != nil {
		h.dev, h.fs = m[1], "ext4"
		switch {
		case ext4Stop.MatchString(m[2]):
			h.kind = readonly
		case strings.HasPrefix(msg, "EXT4-fs error"), ext4Bad.MatchString(m[2]):
		default:
			return hit{}, false
		}
		return h, true
	}
	for _, r := range []*regexp.Regexp{jbdAbort, jbdError} {
		if m := r.FindStringSubmatch(msg); m != nil {
			if h.dev, h.fs = m[1], "ext4"; r == jbdAbort {
				h.kind = readonly
			}
			return h, true
		}
	}
	if m := xfsLine.FindStringSubmatch(msg); m != nil {
		h.dev, h.fs = m[1], "XFS"
		if xfsStop.MatchString(m[2]) {
			h.kind = readonly
			return h, true
		}
		return h, xfsBad.MatchString(m[2])
	}
	if m := btrfsLine.FindStringSubmatch(msg); m != nil {
		h.dev, h.fs = m[2], "Btrfs"
		if d := btrfsDev.FindStringSubmatch(m[3]); d != nil {
			h.also = parent(d[1])
		}
		if btrfsStop.MatchString(m[3]) {
			h.kind = readonly
			return h, true
		}
		// info: the counters it read when it was mounted, not a new error
		return h, m[1] != "info" && btrfsBad.MatchString(m[3])
	}
	return hit{}, false
}

func matchMemory(msg string) (hit, bool) {
	if m := oomKill.FindStringSubmatch(msg); m != nil {
		pid, _ := strconv.Atoi(m[3])
		return hit{event: OutOfMemory, kind: ended, where: m[1], program: m[2], pid: pid}, true
	}
	if m := oomKilled.FindStringSubmatch(msg); m != nil {
		pid, _ := strconv.Atoi(m[1])
		return hit{event: OutOfMemory, kind: killed, pid: pid}, true
	}
	return hit{}, false
}

var (
	dockerGroup  = regexp.MustCompile(`/(?:docker-|docker/)([0-9a-f]{64})(?:\.scope)?(?:/|$)`)
	serviceGroup = regexp.MustCompile(`/([^/]+\.service)(?:/|$)`)
)

// container is the Docker container a control group belongs to, by its ID;
// service the systemd service.
func container(group string) string {
	if m := dockerGroup.FindStringSubmatch(group); m != nil {
		return m[1]
	}
	return ""
}

func service(group string) string {
	for _, m := range serviceGroup.FindAllStringSubmatch(group, -1) {
		if !strings.HasPrefix(m[1], "user@") {
			return m[1]
		}
	}
	return ""
}
