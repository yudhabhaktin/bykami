package booths

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

type ObjectStore interface {
	PutURL(key, mime string, size, expires int64) (string, int64)
	Head(context.Context, string) (int64, error)
	Open(context.Context, string) (io.ReadCloser, error)
}

type r2 struct {
	endpoint, bucket, access, secret, region string
	client                                   *http.Client
}

func R2FromEnv() ObjectStore {
	r := &r2{strings.TrimRight(os.Getenv("R2_ENDPOINT"), "/"), os.Getenv("R2_BUCKET"), os.Getenv("R2_ACCESS_KEY_ID"), os.Getenv("R2_SECRET_ACCESS_KEY"), os.Getenv("R2_REGION"), &http.Client{Timeout: 45 * time.Second, CheckRedirect: noRedirect}}
	u, err := url.Parse(r.endpoint)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" || r.bucket == "" || r.access == "" || r.secret == "" {
		return nil
	}
	if r.region == "" {
		r.region = "auto"
	}
	return r
}
func noRedirect(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

// Path-style S3. Bucket and object key segments use URI-unreserved characters.
func (r *r2) sign(now time.Time, method, key, mime string, size, ttl int64) string {
	stamp := now.UTC().Format("20060102T150405Z")
	date := stamp[:8]
	scope := date + "/" + r.region + "/s3/aws4_request"
	u, _ := url.Parse(r.endpoint)
	u.Path = "/" + r.bucket + "/" + key
	names, headers := "host", "host:"+u.Host+"\n"
	if method == "PUT" {
		names = "content-length;content-type;host"
		headers = fmt.Sprintf("content-length:%d\ncontent-type:%s\n", size, mime) + headers
	}
	const algorithm = "AWS4-HMAC-SHA256"
	q := url.Values{"X-Amz-Algorithm": {algorithm}, "X-Amz-Credential": {r.access + "/" + scope}, "X-Amz-Date": {stamp}, "X-Amz-Expires": {strconv.FormatInt(ttl, 10)}, "X-Amz-SignedHeaders": {names}}
	canonical := strings.Join([]string{method, u.EscapedPath(), q.Encode(), headers, names, "UNSIGNED-PAYLOAD"}, "\n")
	input := fmt.Sprintf("%s\n%s\n%s\n%x", algorithm, stamp, scope, sha256.Sum256([]byte(canonical)))
	mac := []byte("AWS4" + r.secret)
	for _, part := range []string{date, r.region, "s3", "aws4_request", input} {
		h := hmac.New(sha256.New, mac)
		h.Write([]byte(part))
		mac = h.Sum(nil)
	}
	q.Set("X-Amz-Signature", fmt.Sprintf("%x", mac))
	u.RawQuery = q.Encode()
	return u.String()
}
func (r *r2) PutURL(key, mime string, size, expires int64) (string, int64) {
	now := time.Now()
	ttl := min(int64(300), expires-now.Unix())
	return r.sign(now, "PUT", key, mime, size, ttl), ttl
}
func (r *r2) read(ctx context.Context, method, key string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, r.sign(time.Now(), method, key, "", 0, 60), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept-Encoding", "identity")
	resp, err := r.client.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != 200 {
		resp.Body.Close()
		return nil, fmt.Errorf("storage status %d", resp.StatusCode)
	}
	return resp, nil
}
func (r *r2) Head(ctx context.Context, key string) (int64, error) {
	resp, err := r.read(ctx, "HEAD", key)
	if err != nil {
		return 0, err
	}
	resp.Body.Close()
	return resp.ContentLength, nil
}
func (r *r2) Open(ctx context.Context, key string) (io.ReadCloser, error) {
	resp, err := r.read(ctx, "GET", key)
	if err != nil {
		return nil, err
	}
	return resp.Body, nil
}
