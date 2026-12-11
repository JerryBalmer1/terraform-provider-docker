package provider

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/moby/moby/client"
)

// The classic build sends a gzip-compressed context, like the docker CLI.
func TestImageClassicBuildSendsGzipContext(t *testing.T) {
	dir := t.TempDir()
	imgTestWrite(t, dir, map[string]string{"Dockerfile": "FROM scratch\nCOPY a.txt /\n", "a.txt": "hello"})
	bc, err := imgCollectContext(dir, "")
	if err != nil {
		t.Fatal(err)
	}

	var got []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && len(r.URL.Path) >= 6 && r.URL.Path[len(r.URL.Path)-6:] == "/build" {
			got, _ = io.ReadAll(r.Body)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"aux":{"ID":"sha256:abc"}}` + "\n"))
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)
	c, err := newDockerClient(endpointConfig{Host: "tcp://" + srv.Listener.Addr().String(), APIVersion: "1.47"})
	if err != nil {
		t.Fatal(err)
	}

	body := imgGzipTarReader(bc)
	defer body.Close()
	id, diags := imgRunClassicBuild(context.Background(), c, "app:gz", body, client.ImageBuildOptions{Dockerfile: bc.Dockerfile})
	if diags.HasError() {
		t.Fatal(diags)
	}
	if id != "sha256:abc" {
		t.Errorf("image id %q", id)
	}
	if len(got) < 2 || got[0] != 0x1f || got[1] != 0x8b {
		t.Fatalf("body does not start with the gzip magic: % x", got[:min(len(got), 4)])
	}
	zr, err := gzip.NewReader(bytes.NewReader(got))
	if err != nil {
		t.Fatal(err)
	}
	tr := tar.NewReader(zr)
	files := map[string]string{}
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(tr)
		files[h.Name] = string(b)
	}
	if files["a.txt"] != "hello" || files["Dockerfile"] == "" {
		t.Errorf("tar contents: %v", files)
	}
}
