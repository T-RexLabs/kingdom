package state

import (
	"context"
	"testing"

	"kingdom/internal/testutil/testdb"
)

func TestAllowedHostsAddListRemove(t *testing.T) {
	ctx := context.Background()
	db := testdb.Open(t)
	if hosts, err := ListAllowedHosts(ctx, db); err != nil || len(hosts) != 0 {
		t.Fatalf("a new project allows no hosts: %v %v", hosts, err)
	}
	for _, host := range []string{"wiki.internal", "localhost:3000"} {
		if _, added, err := AddAllowedHost(ctx, db, host, "2027-01-02T10:00:00Z"); err != nil || !added {
			t.Fatalf("AddAllowedHost(%s) added=%v err=%v", host, added, err)
		}
	}
	again, added, err := AddAllowedHost(ctx, db, "wiki.internal", "2027-01-02T11:00:00Z")
	if err != nil || added || again.CreatedAt != "2027-01-02T10:00:00Z" {
		t.Fatalf("adding an allowed host again keeps the entry: %+v added=%v err=%v", again, added, err)
	}
	hosts, err := ListAllowedHosts(ctx, db)
	if err != nil || len(hosts) != 2 || hosts[0].Host != "localhost:3000" || hosts[1].Host != "wiki.internal" {
		t.Fatalf("hosts are listed alphabetically: %+v %v", hosts, err)
	}
	if removed, err := RemoveAllowedHost(ctx, db, "wiki.internal"); err != nil || !removed {
		t.Fatalf("RemoveAllowedHost removed=%v err=%v", removed, err)
	}
	if removed, err := RemoveAllowedHost(ctx, db, "wiki.internal"); err != nil || removed {
		t.Fatalf("removing a host that isn't there reports it: removed=%v err=%v", removed, err)
	}
}

func TestAllowedHostsStoreOnlyCanonicalEntries(t *testing.T) {
	db := testdb.Open(t)
	for _, host := range []string{"", " wiki", "Wiki.internal"} {
		if _, _, err := AddAllowedHost(context.Background(), db, host, "2027-01-02T10:00:00Z"); err == nil {
			t.Errorf("AddAllowedHost(%q) stored a non-canonical entry", host)
		}
	}
}
