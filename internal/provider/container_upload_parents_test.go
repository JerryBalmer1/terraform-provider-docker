package provider

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/moby/moby/api/types/container"
)

// ctrParentsEngine is a fake Engine archive API over a directory set: PUT answers 404 when its destination is not a
// directory, HEAD stats a path, and an extracted tar adds its directory entries.
type ctrParentsEngine struct {
	mu      sync.Mutex
	dirs    map[string]bool
	files   map[string]bool
	calls   []string
	entries []string // "<dest>|<name>|<typeflag>|<mode octal>|<uid>"
}

func (f *ctrParentsEngine) handler(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !strings.HasSuffix(r.URL.Path, "/archive") {
		w.WriteHeader(http.StatusNotImplemented)
		return
	}
	p := path.Clean(r.URL.Query().Get("path"))
	switch r.Method {
	case http.MethodHead:
		f.calls = append(f.calls, "head:"+p)
		if !f.dirs[p] && !f.files[p] {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		mode := os.FileMode(0o644)
		if f.dirs[p] {
			mode = os.ModeDir | 0o755
		}
		b, _ := json.Marshal(container.PathStat{Name: path.Base(p), Mode: mode, Mtime: time.Unix(1700000000, 0)})
		w.Header().Set("X-Docker-Container-Path-Stat", base64.StdEncoding.EncodeToString(b))
		w.WriteHeader(http.StatusOK)
	case http.MethodPut:
		f.calls = append(f.calls, "put:"+p)
		if !f.dirs[p] {
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprintf(w, `{"message":"Could not find the file %s in container c0ffee"}`, p)
			return
		}
		b, _ := io.ReadAll(r.Body)
		tr := tar.NewReader(bytes.NewReader(b))
		for {
			h, err := tr.Next()
			if err != nil {
				break
			}
			f.entries = append(f.entries, fmt.Sprintf("%s|%s|%c|%o|%d", p, h.Name, h.Typeflag, h.Mode, h.Uid))
			full := path.Join(p, h.Name)
			if h.Typeflag == tar.TypeDir {
				f.dirs[full] = true
			} else {
				f.files[full] = true
			}
		}
		w.WriteHeader(http.StatusOK)
	}
}

func ctrParentsFake(t *testing.T, dirs ...string) (*ctrParentsEngine, *providerData) {
	t.Helper()
	f := &ctrParentsEngine{dirs: map[string]bool{"/": true}, files: map[string]bool{}}
	for _, d := range dirs {
		f.dirs[d] = true
	}
	srv := httptest.NewServer(http.HandlerFunc(f.handler))
	t.Cleanup(srv.Close)
	c, err := newDockerClient(endpointConfig{Host: "tcp://" + srv.Listener.Addr().String(), APIVersion: "1.47"})
	if err != nil {
		t.Fatal(err)
	}
	return f, &providerData{Client: c}
}

func ctrParentsUpload(t *testing.T, file string) []containerUploadItem {
	t.Helper()
	u := ctrUpload(file)
	u.Content = types.StringValue("hello")
	u.Mode = types.StringValue("0600")
	u.UID = types.Int64Value(1000)
	u.GID = types.Int64Value(1000)
	items, err := containerPrepareUploads([]containerUploadModel{u})
	if err != nil {
		t.Fatal(err)
	}
	return items
}

func TestContainerUploadCreatesMissingParents(t *testing.T) {
	f, pd := ctrParentsFake(t)
	if err := containerApplyUploads(context.Background(), pd, "c0ffee", ctrParentsUpload(t, "/opt/app/x")); err != nil {
		t.Fatal(err)
	}
	want := []string{"/|opt/|5|755|0", "/|opt/app/|5|755|0", "/|opt/app/x|0|600|1000"}
	if got := strings.Join(f.entries, ","); got != strings.Join(want, ",") {
		t.Errorf("entries\n got %s\nwant %s", got, strings.Join(want, ","))
	}
	if !f.files["/opt/app/x"] || !f.dirs["/opt/app"] {
		t.Errorf("dirs %v files %v", f.dirs, f.files)
	}
}

func TestContainerUploadCreatesOnlyTheMissingParents(t *testing.T) {
	f, pd := ctrParentsFake(t, "/etc")
	if err := containerApplyUploads(context.Background(), pd, "c0ffee", ctrParentsUpload(t, "/etc/a/b/x")); err != nil {
		t.Fatal(err)
	}
	// /etc exists, so it is the extraction directory and not an entry: its owner and mode stay as the image has them.
	want := []string{"/etc|a/|5|755|0", "/etc|a/b/|5|755|0", "/etc|a/b/x|0|600|1000"}
	if got := strings.Join(f.entries, ","); got != strings.Join(want, ",") {
		t.Errorf("entries\n got %s\nwant %s", got, strings.Join(want, ","))
	}
}

func TestContainerUploadExistingParentIsOneRequest(t *testing.T) {
	f, pd := ctrParentsFake(t, "/etc")
	if err := containerApplyUploads(context.Background(), pd, "c0ffee", ctrParentsUpload(t, "/etc/app.conf")); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(f.calls, ","); got != "put:/etc" {
		t.Errorf("calls %s", got)
	}
	if got := strings.Join(f.entries, ","); got != "/etc|app.conf|0|600|1000" {
		t.Errorf("entries %s", got)
	}
}

func TestContainerUploadParentIsAFile(t *testing.T) {
	f, pd := ctrParentsFake(t)
	f.files["/opt"] = true
	err := containerApplyUploads(context.Background(), pd, "c0ffee", ctrParentsUpload(t, "/opt/app/x"))
	if err == nil || !strings.Contains(err.Error(), "/opt exists in the container and is not a directory") {
		t.Fatalf("err = %v", err)
	}
	if len(f.entries) != 0 {
		t.Errorf("uploaded anyway: %v", f.entries)
	}
}
