package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"packrat/internal/disks"
	"packrat/internal/inventory"
	"packrat/internal/netstat"
	"packrat/internal/status"
)

func testServer() *Server {
	inv := &inventory.Inventory{
		Disks: []disks.Disk{{Name: "sda", Path: "/dev/sda", ByID: "/dev/disk/by-id/wwn-0x1", Serial: "S1"}},
		Pools: []inventory.Pool{{ID: "zfs-tank", Name: "tank", Engine: "zfs"}},
	}
	return &Server{
		Status:    func() status.Status { return status.Status{Hostname: "vault-dev", Version: "1.2.3"} },
		Inventory: func(context.Context) (*inventory.Inventory, error) { return inv, nil },
		Network:   func() netstat.Throughput { return netstat.Throughput{Interface: "bond0", IntervalSeconds: 10} },
	}
}

func get(t *testing.T, s *Server, path string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
	return rec
}

func TestGetStatus(t *testing.T) {
	rec := get(t, testServer(), "/api/v1/status")
	var got status.Status
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &got) != nil || got.Hostname != "vault-dev" {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
}

func TestDisksAndPools(t *testing.T) {
	s := testServer()
	var dl DiskList
	if rec := get(t, s, "/api/v1/disks"); rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &dl) != nil || len(dl.Disks) != 1 {
		t.Fatalf("disks: %d %s", rec.Code, rec.Body)
	}
	for _, key := range []string{"sda", "wwn-0x1", "S1"} {
		if rec := get(t, s, "/api/v1/disks/"+key); rec.Code != 200 {
			t.Errorf("disk %s: %d", key, rec.Code)
		}
	}
	if rec := get(t, s, "/api/v1/disks/nope"); rec.Code != 404 {
		t.Errorf("unknown disk: %d", rec.Code)
	}
	var pl PoolList
	if rec := get(t, s, "/api/v1/pools"); rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &pl) != nil || len(pl.Pools) != 1 {
		t.Fatalf("pools: %d %s", rec.Code, rec.Body)
	}
	for _, key := range []string{"tank", "zfs-tank"} {
		if rec := get(t, s, "/api/v1/pools/"+key); rec.Code != 200 {
			t.Errorf("pool %s: %d", key, rec.Code)
		}
	}
}

func TestThroughput(t *testing.T) {
	var got netstat.Throughput
	rec := get(t, testServer(), "/api/v1/network/throughput")
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &got) != nil || got.Interface != "bond0" || got.Samples == nil {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
}

func TestInventoryError(t *testing.T) {
	s := testServer()
	s.Inventory = func(context.Context) (*inventory.Inventory, error) { return nil, errors.New("boom") }
	if rec := get(t, s, "/api/v1/pools"); rec.Code != 500 {
		t.Errorf("code %d", rec.Code)
	}
}

func TestUnknownRouteAndMethod(t *testing.T) {
	s := testServer()
	if rec := get(t, s, "/api/v1/nope"); rec.Code != 404 {
		t.Errorf("unknown route: %d", rec.Code)
	}
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, httptest.NewRequest("POST", "/api/v1/status", nil))
	if rec.Code == 200 {
		t.Error("POST should not succeed")
	}
}
