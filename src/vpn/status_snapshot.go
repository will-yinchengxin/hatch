package vpn

import (
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
	"sync"
	"time"
)

const statusSnapshotTTL = 500 * time.Millisecond

type connectionTotals struct {
	count            int
	upload, download int64
}

func decodeConnectionTotals(data []byte) connectionTotals {
	// An empty struct counts each row without retaining fields or allocating
	// individual entries. The response body is released after this decode.
	var result struct {
		UploadTotal   int64      `json:"uploadTotal"`
		DownloadTotal int64      `json:"downloadTotal"`
		Connections   []struct{} `json:"connections"`
	}
	if json.Unmarshal(data, &result) != nil {
		return connectionTotals{}
	}
	return connectionTotals{len(result.Connections), result.UploadTotal, result.DownloadTotal}
}

type liveStatusResponses struct {
	proxies, configs, version          []byte
	connections                        connectionTotals
	versionErr, configsErr, proxiesErr error
}

type statusSnapshotKey struct {
	dir, appDir, backupDir string
	endpoint               *coreEndpoint
}

type statusSnapshot struct {
	done      chan struct{}
	expiresAt time.Time
	live      liveStatusResponses
}

var statusSnapshots = struct {
	sync.Mutex
	entries map[statusSnapshotKey]*statusSnapshot
}{entries: make(map[statusSnapshotKey]*statusSnapshot)}

func invalidateStatusSnapshots(dir, socket string) {
	statusSnapshots.Lock()
	defer statusSnapshots.Unlock()
	for key := range statusSnapshots.entries {
		if dir != "" && key.dir == dir || socket != "" && key.endpoint.key.socket == socket {
			delete(statusSnapshots.entries, key)
		}
	}
}

func statusDirectory(m Manager) string {
	if dir, _ := m.DataDir(); dir != "" {
		if abs, err := filepath.Abs(dir); err == nil {
			return abs
		}
		return dir
	}
	return ""
}

// Remove the published snapshot and detach any flight across the mutation.
// A reader already awaiting a detached flight may finish, but its response
// cannot be reused by any later reader.
func (m Manager) beginStatusChange() func() {
	invalidate := func() {
		invalidateStatusSnapshots(statusDirectory(m), "")
		for _, socket := range m.sockets {
			invalidateStatusSnapshots("", socket)
		}
	}
	invalidate()
	return invalidate
}

func (m Manager) collectLiveStatus(force bool) liveStatusResponses {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	dir := statusDirectory(m)
	if force {
		invalidateStatusSnapshots(dir, "")
	}
	ep, err := m.coreEndpoint(ctx, nil)
	if err != nil {
		return liveStatusResponses{versionErr: err, configsErr: err, proxiesErr: err}
	}
	key := statusSnapshotKey{dir, m.AppDir, m.BackupDir, ep}
	statusSnapshots.Lock()
	if force {
		delete(statusSnapshots.entries, key)
	}
	now := time.Now()
	for k, snapshot := range statusSnapshots.entries {
		if !snapshot.expiresAt.IsZero() && !now.Before(snapshot.expiresAt) {
			delete(statusSnapshots.entries, k)
		}
	}
	if snapshot := statusSnapshots.entries[key]; snapshot != nil {
		statusSnapshots.Unlock()
		<-snapshot.done
		return snapshot.live
	}
	snapshot := &statusSnapshot{done: make(chan struct{})}
	statusSnapshots.entries[key] = snapshot
	statusSnapshots.Unlock()

	snapshot.live = probeLiveStatus(ctx, ep)
	statusSnapshots.Lock()
	snapshot.expiresAt = time.Now().Add(statusSnapshotTTL)
	close(snapshot.done)
	statusSnapshots.Unlock()
	return snapshot.live
}

func probeLiveStatus(ctx context.Context, ep *coreEndpoint) liveStatusResponses {
	var live liveStatusResponses
	requests := map[string]func([]byte, error){
		"/proxies": func(data []byte, err error) { live.proxies, live.proxiesErr = data, err },
		"/configs": func(data []byte, err error) { live.configs, live.configsErr = data, err },
		"/version": func(data []byte, err error) { live.version, live.versionErr = data, err },
		"/connections": func(data []byte, _ error) {
			live.connections = decodeConnectionTotals(data)
		},
	}
	var wg sync.WaitGroup
	for path, apply := range requests {
		wg.Add(1)
		go func() {
			defer wg.Done()
			resp, err := ep.doRequest(ctx, http.MethodGet, path, nil)
			if err != nil {
				ep.invalidate()
				apply(nil, err)
				return
			}
			data, err := ep.readResponse(resp)
			apply(data, err)
		}()
	}
	wg.Wait()
	return live
}
