package provider

// Best-effort log tails of failed service tasks, appended to converge errors.

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/moby/moby/api/pkg/stdcopy"
	"github.com/moby/moby/client"
)

const (
	svcLogTailLines   = 20
	svcLogMaxTasks    = 3
	svcLogMaxLineLen  = 300
	svcLogMaxBytes    = 256 << 10
	svcLogReadTimeout = 10 * time.Second
)

// svcConvergeErrorLogs is svcConvergeError plus the last svcLogTailLines log
// lines of the first svcLogMaxTasks failed tasks. Reading logs never replaces
// the original error: a failure adds a "(logs unavailable: ...)" note.
func svcConvergeErrorLogs(ctx context.Context, c *client.Client, base error, st svcConvergeState) error {
	err := svcConvergeError(base, st)
	if c == nil || len(st.FailedTaskIDs) == 0 {
		return err
	}
	// The converge deadline may be spent already; keep values, drop cancel.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), svcLogReadTimeout)
	defer cancel()
	var b strings.Builder
	for i, id := range st.FailedTaskIDs {
		if i >= svcLogMaxTasks {
			fmt.Fprintf(&b, "\n(logs of %d more failed task(s) omitted)", len(st.FailedTaskIDs)-svcLogMaxTasks)
			break
		}
		lines, lerr := svcTaskLogTail(ctx, c, id)
		switch {
		case lerr != nil:
			fmt.Fprintf(&b, "\nlogs of task %s (logs unavailable: %v)", svcShortID(id), lerr)
		case len(lines) == 0:
			fmt.Fprintf(&b, "\nlogs of task %s: (no output)", svcShortID(id))
		default:
			fmt.Fprintf(&b, "\nlogs of task %s (last %d lines):\n  %s", svcShortID(id), len(lines), strings.Join(lines, "\n  "))
		}
	}
	return fmt.Errorf("%w%s", err, b.String())
}

// svcTaskLogTail returns the last svcLogTailLines lines of a task's logs,
// each cut to svcLogMaxLineLen.
func svcTaskLogTail(ctx context.Context, c *client.Client, taskID string) ([]string, error) {
	rc, err := c.TaskLogs(ctx, taskID, client.TaskLogsOptions{ShowStdout: true, ShowStderr: true, Tail: fmt.Sprint(svcLogTailLines)})
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	raw, err := io.ReadAll(io.LimitReader(rc, svcLogMaxBytes))
	if err != nil && len(raw) == 0 {
		return nil, err
	}
	return svcLogLines(raw), nil
}

// svcLogLines demultiplexes a log stream (8-byte frame headers unless the
// task has a TTY) and returns its last lines, truncated.
func svcLogLines(raw []byte) []string {
	data := raw
	if len(raw) >= 8 && raw[0] <= 2 && raw[1] == 0 && raw[2] == 0 && raw[3] == 0 {
		var out bytes.Buffer
		// A truncated stream still yields what was decoded before the error.
		_, _ = stdcopy.StdCopy(&out, &out, bytes.NewReader(raw))
		data = out.Bytes()
	}
	text := strings.TrimRight(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
	if text == "" {
		return nil
	}
	lines := strings.Split(text, "\n")
	if len(lines) > svcLogTailLines {
		lines = lines[len(lines)-svcLogTailLines:]
	}
	for i, l := range lines {
		if r := []rune(l); len(r) > svcLogMaxLineLen {
			lines[i] = string(r[:svcLogMaxLineLen]) + "..."
		}
	}
	return lines
}
