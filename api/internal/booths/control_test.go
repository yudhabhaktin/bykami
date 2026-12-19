package booths

import (
	"database/sql"
	"encoding/json"
	"errors"
	"sync"
	"testing"

	"github.com/bhaktiyudha/bykami/api/internal/store"
)

func TestConcurrentEnrollmentAndPilotObservation(t *testing.T) {
	db, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	_, err = db.Exec(`INSERT INTO outlets(id,name,code,latitude,longitude) VALUES('o','Test','TT',0,0);
 INSERT INTO booths(id,name,outlet_id,channel) VALUES('b','Test','o','pilot');
 INSERT INTO booth_releases(version,tag,manifest,signature,min_secure_version,url)
 VALUES('1.2.0','booth-v1.2.0',x'7b7d',zeroblob(64),'1.1.0','https://example.invalid/pkg.zip');
 INSERT INTO booth_release_channels(channel,version,assigned_by) VALUES('pilot','1.2.0','op')`)
	if err != nil {
		t.Fatal(err)
	}
	f := Fleet{DB: db}
	ctx := t.Context()
	code, err := f.Code(ctx, "b", "op")
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	tokens := make(chan string, 2)
	for range 2 {
		wg.Go(func() {
			_, token, err := f.Enroll(ctx, code, json.RawMessage(`{}`))
			if err == nil {
				tokens <- token
			} else if !errors.Is(err, sql.ErrNoRows) {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	close(tokens)
	if len(tokens) != 1 {
		t.Fatal("expected one successful exchange")
	}
	if _, err = f.Authenticate(ctx, <-tokens, "app"); err != nil {
		t.Fatal(err)
	}
	beat := func(raw string, running bool) {
		t.Helper()
		if _, err := f.Heartbeat(ctx, "b", json.RawMessage(raw)); err != nil {
			t.Fatal(err)
		}
		var active bool
		if err := db.QueryRow("SELECT pilot_since IS NOT NULL FROM booth_status WHERE last_seen_app IS NOT NULL").Scan(&active); err != nil || active != running {
			t.Fatal("pilot observation", active, err)
		}
	}
	beat(`{"app":{"state":"idle"},"versions":{"app":"1.1.0"}}`, false)
	beat(`{"app":{"state":"idle"},"versions":{"app":"1.2.0"}}`, true)
	beat(`{"app":{"state":"idle"},"versions":{"app":"1.2.0"},"update":{"error":"rollback"}}`, false)
}
