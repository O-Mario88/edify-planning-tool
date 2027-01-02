//go:build integration

package integration

import (
	"bytes"
	"compress/gzip"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"

	"google.golang.org/protobuf/proto"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
)

// With EDIFY_TEST_EXERCISED naming a file, every page and drawer the tests ask
// for is written there, one line a call: procedure, path, form, answered,
// saved. platform/tools/audit/suite_paths.py reads it for the feature matrix.
func init() {
	name := os.Getenv("EDIFY_TEST_EXERCISED")
	if name == "" {
		return
	}
	out, err := os.OpenFile(name, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		panic(err)
	}
	http.DefaultClient.Transport = &exercised{next: http.DefaultTransport, out: out}
}

type exercised struct {
	next http.RoundTripper
	mu   sync.Mutex
	out  io.Writer
}

func (e *exercised) RoundTrip(q *http.Request) (*http.Response, error) {
	if !strings.Contains(q.URL.Path, "/edify.screens.v1.Page") || q.Body == nil {
		return e.next.RoundTrip(q)
	}
	asked, err := io.ReadAll(q.Body)
	if err != nil {
		return nil, err
	}
	q.Body = io.NopCloser(bytes.NewReader(asked))
	a, err := e.next.RoundTrip(q)
	if err != nil {
		return nil, err
	}
	answer, err := io.ReadAll(a.Body)
	if err != nil {
		return nil, err
	}
	_ = a.Body.Close()
	a.Body = io.NopCloser(bytes.NewReader(answer))
	in := &screensv1.SaveDrawerRequest{} // path is field 1 of all three
	_ = proto.Unmarshal(plain(asked, q.Header), in)
	saved := false
	if strings.HasSuffix(q.URL.Path, "SaveDrawer") {
		said := &screensv1.SaveDrawerResponse{}
		saved = proto.Unmarshal(plain(answer, a.Header), said) == nil && said.GetSaved()
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	_, _ = fmt.Fprintf(e.out, "%s\t%s\t%s\t%v\t%v\n", q.URL.Path, in.GetPath(), in.GetForm(), a.StatusCode == http.StatusOK, saved)
	return a, nil
}

func plain(body []byte, h http.Header) []byte {
	if h.Get("Content-Encoding") != "gzip" {
		return body
	}
	r, err := gzip.NewReader(bytes.NewReader(body))
	if err != nil {
		return nil
	}
	out, _ := io.ReadAll(r)
	return out
}
