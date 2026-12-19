package booking

import "testing"

func TestResourceOutlets(t *testing.T) {
	d, db := newDesk(t)
	ctx := t.Context()
	if _, err := db.Exec("INSERT INTO outlets(id,code,name,latitude,longitude) VALUES('a','AA','A',0,0),('b','BB','B',0,0); UPDATE booking_resources SET active=0 WHERE id='photographer'"); err != nil {
		t.Fatal(err)
	}
	set := func(id string, want bool, rooms ...string) {
		t.Helper()
		if err := d.SetResourceOutlets(ctx, id, rooms); (err == nil) != want {
			t.Fatal(id, rooms, err)
		}
	}
	set("a", true, "photobox", "self-photo")
	set("b", true, "photobox")
	set("a", false, "photobox", "photographer")
	set("missing", false)
	check := func(want string) {
		t.Helper()
		rooms, err := d.CalendarResources(ctx)
		if err != nil || len(rooms) != 2 || rooms[0].OutletID != "b" || rooms[1].OutletID != want {
			t.Fatal(rooms, err)
		}
	}
	check("a")
	set("a", true)
	check("")
	rooms, err := d.Resources(ctx)
	if err != nil || len(rooms) != 2 || rooms[0].ID != "photobox" || rooms[0].OutletID != "b" || rooms[1].ID != "self-photo" || rooms[1].OutletID != "" {
		t.Fatal("Resources", rooms, err)
	}
	room, err := d.Resource(ctx, "photobox")
	if err != nil || room.OutletID != "b" {
		t.Fatal("Resource", room, err)
	}
	set("missing", false, "photobox")
	check("")
}
