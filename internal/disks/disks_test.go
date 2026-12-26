package disks

import (
	"context"
	"os"
	"strings"
	"testing"

	"packrat/internal/sys"
)

func TestParseLsblkVM(t *testing.T) {
	data, err := os.ReadFile("testdata/vm-lsblk.json")
	if err != nil {
		t.Fatal(err)
	}
	disks, err := ParseLsblk(data)
	if err != nil {
		t.Fatal(err)
	}
	// 13 scsi disks + vda; zvols (zd*) are not disks.
	if len(disks) != 14 {
		t.Fatalf("got %d disks", len(disks))
	}
	for _, d := range disks {
		if d.Name == "zd0" || d.Name == "zd16" {
			t.Errorf("zvol %s listed as a disk", d.Name)
		}
	}
	sda, ok := Find(disks, "sda")
	if !ok {
		t.Fatal("sda missing")
	}
	if sda.ByID != "/dev/disk/by-id/wwn-0x5000dec0de000001" {
		t.Errorf("by-id should prefer WWN, got %q", sda.ByID)
	}
	if len(sda.Partitions) != 1 || sda.Partitions[0].ByID != "/dev/disk/by-id/wwn-0x5000dec0de000001-part1" {
		t.Errorf("partition by-id: %+v", sda.Partitions)
	}
	if got := sda.Partitions[0].Mountpoints; len(got) != 1 || got[0] != "/mnt/data/disk1" {
		t.Errorf("mountpoints: %v", got)
	}
	vda, _ := Find(disks, "vda")
	if !vda.System {
		t.Error("vda holds /boot/efi and should be the system disk")
	}
	if _, ok := Find(disks, "/dev/disk/by-id/wwn-0x5000dec0de000021"); !ok {
		t.Error("Find by by-id failed")
	}
	if _, ok := Find(disks, "PRDEV-zfs1"); !ok {
		t.Error("Find by serial failed")
	}
}

func TestParseSMART(t *testing.T) {
	read := func(f string) *SMART {
		t.Helper()
		b, err := os.ReadFile("testdata/" + f)
		if err != nil {
			t.Fatal(err)
		}
		s, err := ParseSMART(b)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}

	if s := read("vm-smartctl-unavailable.json"); s.Available || s.Health != "unknown" {
		t.Errorf("virtual disk: %+v", s)
	}

	s := read("synthetic-smartctl-ata-watch.json")
	if !s.Available || s.Passed == nil || !*s.Passed {
		t.Fatalf("ata: %+v", s)
	}
	if s.Health != "watch" {
		t.Errorf("8 pending sectors should be 'watch', got %q", s.Health)
	}
	if *s.TemperatureC != 41 || *s.PowerOnHours != 31482 {
		t.Errorf("temp/hours: %d/%d", *s.TemperatureC, *s.PowerOnHours)
	}
	status := map[int]string{}
	for _, a := range s.Attributes {
		status[a.ID] = a.Status
	}
	if status[197] != "watch" || status[199] != "note" || status[5] != "ok" {
		t.Errorf("attribute statuses: %v", status)
	}
	if len(s.SelfTests) != 2 || !s.SelfTests[0].Passed {
		t.Errorf("self tests: %+v", s.SelfTests)
	}

	if s := read("synthetic-smartctl-standby.json"); !s.Standby || s.Available {
		t.Errorf("standby: %+v", s)
	}

	n := read("synthetic-smartctl-nvme.json")
	if !n.Available || *n.TemperatureC != 38 || *n.PercentageUsed != 4 || n.Health != "ok" {
		t.Errorf("nvme: %+v", n)
	}
}

func TestReadSMARTUsesStandbyAndHandlesExitCodes(t *testing.T) {
	f := &sys.Fake{Dir: "testdata",
		Commands: map[string]string{"smartctl -x --json -n standby,0 /dev/sdb": "vm-smartctl-unavailable.json"},
		Exit:     map[string]int{"smartctl -x --json -n standby,0 /dev/sdb": 4},
	}
	s := ReadSMART(context.Background(), f, "/dev/sdb")
	if s.Error != "" || s.Available {
		t.Errorf("exit 4 with valid JSON should parse cleanly: %+v", s)
	}
	missing := &sys.Fake{Missing: map[string]bool{"smartctl": true}}
	if s := ReadSMART(context.Background(), missing, "/dev/sdb"); s.Error == "" || s.Health != "unknown" {
		t.Errorf("missing smartctl: %+v", s)
	}
}

// Issue #9: NVMe disks have an EUI, not a WWN, so their by-id link is
// lsblk's nvme-eui.… one; whole-disk filesystems take the disk's link.
func TestByIDForNVMeAndWholeDisk(t *testing.T) {
	data, err := os.ReadFile("../inventory/testdata/nas/lsblk.json")
	if err != nil {
		t.Fatal(err)
	}
	ds, err := ParseLsblk(data)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range ds {
		if d.Name == "nvme0n1" {
			if d.ByID != "/dev/disk/by-id/nvme-eui.aaaa000000000001" {
				t.Errorf("nvme0n1 by-id = %s", d.ByID)
			}
			if len(d.Partitions) == 0 || d.Partitions[0].ByID != "/dev/disk/by-id/nvme-eui.aaaa000000000001-part1" {
				t.Errorf("nvme0n1 partitions = %+v", d.Partitions)
			}
		}
		if strings.HasPrefix(d.ByID, "/dev/disk/by-id/wwn-eui") {
			t.Errorf("%s: made-up link %s", d.Name, d.ByID)
		}
	}
	whole := []byte(`{"blockdevices":[{"name":"sdz","path":"/dev/sdz","type":"disk","size":1000,"wwn":"0x5000aaaa000000ff","fstype":"ext4","uuid":"u1"}]}`)
	ds, err = ParseLsblk(whole)
	if err != nil || len(ds) != 1 || len(ds[0].Partitions) != 1 || ds[0].Partitions[0].ByID != "/dev/disk/by-id/wwn-0x5000aaaa000000ff" {
		t.Errorf("whole-disk filesystem = %+v %v", ds, err)
	}
}

// An attribute that failed only in the past means watch, not failing (#49).
func TestSMARTFailedInThePast(t *testing.T) {
	j := `{"smart_support":{"available":true,"enabled":true},"smart_status":{"passed":true},"ata_smart_attributes":{"table":[{"id":190,"name":"Airflow_Temperature_Cel","value":60,"worst":40,"thresh":45,"when_failed":"past","raw":{"value":40,"string":"40"}}]}}`
	s, err := ParseSMART([]byte(j))
	if err != nil || s.Health != "watch" {
		t.Fatalf("past: %+v %v", s, err)
	}
	s, _ = ParseSMART([]byte(strings.Replace(j, `"past"`, `"now"`, 1)))
	if s.Health != "failing" {
		t.Errorf("now: %+v", s)
	}
}

// What is built on a disk (LVM, LUKS) and its partition table are read
// from lsblk, so the pool builder can tell a busy or once-partitioned disk
// from a blank one (#83, #86).
func TestHoldersAndPTType(t *testing.T) {
	ds, err := ParseLsblk([]byte(`{"blockdevices":[
	 {"name":"sdm","type":"disk","size":4000,"pttype":"gpt","mountpoints":[null],"children":[
	   {"name":"sdm1","type":"part","size":1000,"fstype":"ext4","mountpoints":[null]},
	   {"name":"sdm2","type":"part","size":3000,"fstype":"LVM2_member","mountpoints":[null],"children":[
	     {"name":"vg-data","type":"lvm","size":3000,"fstype":"xfs","mountpoints":["/data"]}]}]},
	 {"name":"sdn","type":"disk","size":4000,"fstype":"crypto_LUKS","mountpoints":[null],"children":[
	   {"name":"media","type":"crypt","size":4000,"fstype":"ext4","mountpoints":["/home/media"]}]},
	 {"name":"sdo","type":"disk","size":4000,"pttype":"dos","mountpoints":[null]}]}`))
	if err != nil || len(ds) != 3 {
		t.Fatalf("%v %+v", err, ds)
	}
	if len(ds[0].Holders) != 1 || ds[0].Holders[0] != "vg-data (lvm, mounted at /data)" || ds[0].PTType != "gpt" {
		t.Errorf("sdm = %+v", ds[0])
	}
	if len(ds[1].Holders) != 1 || ds[1].Holders[0] != "media (crypt, mounted at /home/media)" {
		t.Errorf("sdn = %+v", ds[1])
	}
	if ds[2].PTType != "dos" || len(ds[2].Holders) != 0 || len(ds[2].Partitions) != 0 {
		t.Errorf("sdo = %+v", ds[2])
	}
}
