package admin

import (
	"net/url"
	"testing"
)

func TestMapsCoordinates(t *testing.T) {
	for _, tc := range []struct{ raw, x, y string }{
		{"https://www.google.com/maps/@-8.21,114.37,17z", "-8.21", "114.37"},
		{"https://maps.google.com/?q=1%2C%20-2", "1", "-2"},
		{"https://google.co.id/maps/@1,2,4z/data=!3d-3.4!4d5.6!2m1", "-3.4", "5.6"},
		{"https://maps.app.goo.gl/abc?q=1,2", "", ""},
		{"https://google.com.example.org/maps/@1,2", "", ""},
		{"https://google.com/maps?q=1,broken", "", ""},
		{"bad", "", ""},
	} {
		x, y, ok := mapsCoordinates(tc.raw)
		if x != tc.x || y != tc.y || ok != (tc.x != "") {
			t.Errorf("%s => %s %s %t", tc.raw, x, y, ok)
		}
	}
}

func TestMapsOverride(t *testing.T) {
	v := url.Values{"latitude": {"1"}, "longitude": {"2"}, "maps_url": {"https://google.com/maps?q=3,4"}, "radius_meters": {"75"}, "max_accuracy_meters": {"100"}, "checkin_open_before_minutes": {"60"}, "timezone": {"Asia/Jakarta"}}
	v.Set("use_maps", "1")
	in, err := outletInput(v)
	if err != nil || *in.Latitude != 3 || *in.Longitude != 4 {
		t.Fatal("override")
	}
	v.Del("use_maps")
	v.Del("longitude")
	if _, err := outletInput(v); err == nil {
		t.Fatal("partial pair")
	}
}
