package config

import "testing"

func TestSpindown(t *testing.T) {
	s := &Store{Dir: t.TempDir()}
	id := "/dev/disk/by-id/ata-EXAMPLE_1"
	if err := s.SavePool(ManagedPool{ID: "zfs-vault", Engine: "zfs"}); err != nil {
		t.Fatal(err)
	}
	for _, err := range []error{s.SetSpindownPool("zfs-vault", 30), s.SetSpindownPool("zfs-vault", 60), s.SetSpindownDisk(id, 10)} {
		if err != nil {
			t.Fatal(err)
		}
	}
	f, err := s.Spindown()
	if err != nil || f.Pool("zfs-vault") != 60 || len(f.Pools) != 1 || f.Disk(id) != 10 || f.Disk("other") != 0 {
		t.Errorf("%+v %v", f, err)
	}
	if s.SetSpindownDisk("/dev/sda", 10) == nil || s.SetSpindownPool("zfs-vault", 5) == nil {
		t.Error("a bad disk or time was saved")
	}
	if err := s.RemovePool("zfs-vault"); err != nil {
		t.Fatal(err)
	}
	if f, _ := s.Spindown(); f.Pool("zfs-vault") != 0 || f.Disk(id) != 10 {
		t.Errorf("after letting the pool go: %+v", f)
	}
}
