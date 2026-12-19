package booths

import (
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestPresign(t *testing.T) {
	r := r2{endpoint: "https://account.r2.cloudflarestorage.com", bucket: "media", region: "auto", access: "example", secret: "fixture"}
	now := time.Date(2026, 12, 19, 1, 2, 3, 0, time.UTC)
	for _, method := range []string{"PUT", "GET", "HEAD"} {
		raw := r.sign(now, method, "booth/b/s/a.jpg", "image/jpeg", 42, 90)
		u, err := url.Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		q := u.Query()
		if u.Host != "account.r2.cloudflarestorage.com" || u.Path != "/media/booth/b/s/a.jpg" || q.Get("X-Amz-Date") != "20261219T010203Z" || q.Get("X-Amz-Credential") != "example/20261219/auto/s3/aws4_request" || q.Get("X-Amz-Expires") != "90" || len(q.Get("X-Amz-Signature")) != 64 || strings.Contains(raw, "fixture") || strings.Contains(q.Get("X-Amz-SignedHeaders"), "content-type") != (method == "PUT") {
			t.Fatal(raw)
		}
	}
}
