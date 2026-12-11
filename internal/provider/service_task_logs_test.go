package provider

import (
	"context"
	"encoding/binary"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/moby/moby/api/types/swarm"
	"github.com/moby/moby/client"
)

func svcLogFrame(stream byte, s string) []byte {
	h := make([]byte, 8)
	h[0] = stream
	binary.BigEndian.PutUint32(h[4:], uint32(len(s)))
	return append(h, s...)
}

func svcLogsClient(t *testing.T, h http.HandlerFunc) *client.Client {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	c, err := client.New(client.WithHost("tcp://"+strings.TrimPrefix(srv.URL, "http://")), client.WithAPIVersion("1.47"))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func svcFailedState(ids ...string) svcConvergeState {
	var tasks []swarm.Task
	for _, id := range ids {
		tasks = append(tasks, svcTask(id, swarm.TaskStateShutdown, swarm.TaskStateFailed, "task: non-zero exit (1)"))
	}
	return svcConvergeCheck(tasks, 1, nil, time.Time{})
}

func TestServiceConvergeErrorLogsTail(t *testing.T) {
	var asked []string
	c := svcLogsClient(t, func(w http.ResponseWriter, r *http.Request) {
		asked = append(asked, r.URL.Path+"?tail="+r.URL.Query().Get("tail"))
		var body []byte
		for i := 1; i <= 30; i++ {
			body = append(body, svcLogFrame(1, fmt.Sprintf("line %d\n", i))...)
		}
		body = append(body, svcLogFrame(2, strings.Repeat("x", 1000)+"\n")...)
		_, _ = w.Write(body)
	})
	st := svcFailedState("aaaaaaaaaaaa0001", "bbbbbbbbbbbb0002", "cccccccccccc0003", "dddddddddddd0004", "eeeeeeeeeeee0005")
	err := svcConvergeErrorLogs(context.Background(), c, errTest("did not converge"), st)
	s := err.Error()
	if !strings.Contains(s, "task errors:") || !strings.Contains(s, "did not converge") {
		t.Errorf("original error lost: %v", s)
	}
	if len(asked) != 3 || !strings.Contains(asked[0], "tail=20") {
		t.Errorf("requests = %v", asked)
	}
	if n := strings.Count(s, "logs of task "); n != 3 {
		t.Errorf("%d log sections, want 3: %s", n, s)
	}
	if !strings.Contains(s, "logs of 2 more failed task(s) omitted") {
		t.Errorf("no omitted note: %s", s)
	}
	if strings.Contains(s, "line 10\n") || !strings.Contains(s, "line 30\n") || strings.Contains(s, strings.Repeat("x", 400)) {
		t.Errorf("tail not bounded: %s", s)
	}
	// 19 stdout lines (12..30) + 1 stderr line = 20 lines per task.
	if strings.Contains(s, "line 11\n") || !strings.Contains(s, "line 12\n") {
		t.Errorf("not capped at 20 lines: %s", s)
	}
}

func TestServiceConvergeErrorLogsUnavailable(t *testing.T) {
	c := svcLogsClient(t, func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	})
	err := svcConvergeErrorLogs(context.Background(), c, errTest("did not converge"), svcFailedState("0123456789abcdef"))
	s := err.Error()
	if !strings.Contains(s, "did not converge") || !strings.Contains(s, "0123456789ab (failed)") || !strings.Contains(s, "(logs unavailable:") {
		t.Errorf("error = %v", s)
	}
}

func TestServiceLogLinesTTY(t *testing.T) {
	got := svcLogLines([]byte("hello\r\nworld\r\n"))
	if len(got) != 2 || got[0] != "hello" || got[1] != "world" {
		t.Errorf("got %q", got)
	}
}
