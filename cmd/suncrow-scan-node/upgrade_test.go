package main

import (
	"encoding/json"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeDockerContainer struct {
	id           string
	name         string
	image        string
	env          []string
	running      bool
	restartCount int
	removed      bool
}

type fakeDockerDaemon struct {
	mu            sync.Mutex
	containers    map[string]*fakeDockerContainer
	oldID         string
	newID         string
	targetVersion string
	targetDigest  string
	stateDir      string
	failStart     bool
}

func (f *fakeDockerDaemon) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		path := strings.TrimPrefix(r.URL.Path, "/containers/")
		switch {
		case r.Method == http.MethodPost && path == "create":
			var body struct {
				Image string   `json:"Image"`
				Env   []string `json:"Env"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			f.containers[f.newID] = &fakeDockerContainer{
				id: f.newID, name: r.URL.Query().Get("name"), image: body.Image, env: body.Env,
			}
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"Id":"` + f.newID + `"}`))
		case r.Method == http.MethodGet && strings.HasSuffix(path, "/json"):
			id := strings.TrimSuffix(path, "/json")
			container, ok := f.containers[id]
			if !ok || container.removed {
				http.Error(w, "not found", http.StatusNotFound)
				return
			}
			var info dockerContainer
			info.ID = container.id
			info.Name = "/" + container.name
			info.Config.Image = container.image
			info.Config.Env = container.env
			info.State.Running = container.running
			info.RestartCount = container.restartCount
			info.HostConfig = json.RawMessage(`{}`)
			_ = json.NewEncoder(w).Encode(info)
		case r.Method == http.MethodPost && strings.HasSuffix(path, "/rename"):
			id := strings.TrimSuffix(path, "/rename")
			container, ok := f.containers[id]
			if !ok {
				http.Error(w, "not found", http.StatusNotFound)
				return
			}
			container.name = r.URL.Query().Get("name")
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPost && strings.HasSuffix(path, "/start"):
			id := strings.TrimSuffix(path, "/start")
			container, ok := f.containers[id]
			if !ok {
				http.Error(w, "not found", http.StatusNotFound)
				return
			}
			if id == f.newID {
				if f.failStart {
					container.running = false
					container.restartCount = 1
				} else {
					container.running = true
					_ = writeNodeReadyState(f.stateDir, "new-instance", f.targetVersion, f.targetDigest)
				}
			} else {
				container.running = true
			}
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPost && strings.HasSuffix(path, "/stop"):
			id := strings.TrimSuffix(path, "/stop")
			if container, ok := f.containers[id]; ok {
				container.running = false
			}
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodDelete:
			id := strings.SplitN(path, "?", 2)[0]
			if container, ok := f.containers[id]; ok {
				container.running = false
				container.removed = true
			}
			w.WriteHeader(http.StatusNoContent)
		default:
			http.Error(w, "unsupported: "+r.Method+" "+r.URL.Path, http.StatusNotFound)
		}
	})
}

func startFakeDocker(t *testing.T, daemon *fakeDockerDaemon) string {
	t.Helper()
	socket := filepath.Join(t.TempDir(), "docker.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: daemon.handler()}
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() {
		_ = server.Close()
		_ = listener.Close()
	})
	return socket
}

func TestRunUpgradeHelperReplacesContainerAfterReady(t *testing.T) {
	stateDir := t.TempDir()
	digest := "sha256:" + strings.Repeat("a", 64)
	daemon := &fakeDockerDaemon{
		containers: map[string]*fakeDockerContainer{
			"aaaaaaaaaaaa": {
				id: "aaaaaaaaaaaa", name: "suncrow-scan-node", image: "registry.example/scan:old",
				env: []string{
					"SUNCROW_SCAN_CONTAINER_ID=aaaaaaaaaaaa",
					"SUNCROW_SCAN_REGISTRATION_TOKEN=one-time",
					"SUNCROW_SCAN_STATE_DIR=" + stateDir,
					"KEEP_ME=1",
				},
				running: true,
			},
		},
		oldID: "aaaaaaaaaaaa", newID: "bbbbbbbbbbbb",
		targetVersion: "v1.1.0", targetDigest: digest, stateDir: stateDir,
	}
	socket := startFakeDocker(t, daemon)
	err := runUpgradeHelper([]string{
		"--container", "aaaaaaaaaaaa",
		"--target", "registry.example/scan@" + digest,
		"--target-version", "v1.1.0",
		"--socket", socket,
		"--command-id", "7",
		"--state-dir", stateDir,
	})
	if err != nil {
		t.Fatalf("runUpgradeHelper: %v", err)
	}
	old := daemon.containers["aaaaaaaaaaaa"]
	if old.name == "suncrow-scan-node" || old.running {
		t.Fatalf("old container was not retired: %+v", old)
	}
	next := daemon.containers["bbbbbbbbbbbb"]
	if next == nil || next.name != "suncrow-scan-node" || !next.running {
		t.Fatalf("replacement container = %+v", next)
	}
	if next.image != "registry.example/scan@"+digest {
		t.Fatalf("replacement image = %q", next.image)
	}
	for _, entry := range next.env {
		if strings.HasPrefix(entry, "SUNCROW_SCAN_CONTAINER_ID=") ||
			strings.HasPrefix(entry, "SUNCROW_SCAN_REGISTRATION_TOKEN=") {
			t.Fatalf("unsafe env leaked into replacement: %q", entry)
		}
	}
	if result, _ := readUpgradeResult(stateDir); result != nil {
		t.Fatalf("unexpected failure result: %+v", result)
	}
}

func TestRunUpgradeHelperRollsBackUnreadyReplacement(t *testing.T) {
	originalTimeout, originalPoll := upgradeHelperReadinessTimeout, upgradeHelperPollInterval
	upgradeHelperReadinessTimeout = 500 * time.Millisecond
	upgradeHelperPollInterval = 25 * time.Millisecond
	t.Cleanup(func() {
		upgradeHelperReadinessTimeout = originalTimeout
		upgradeHelperPollInterval = originalPoll
	})
	stateDir := t.TempDir()
	digest := "sha256:" + strings.Repeat("b", 64)
	daemon := &fakeDockerDaemon{
		containers: map[string]*fakeDockerContainer{
			"aaaaaaaaaaaa": {
				id: "aaaaaaaaaaaa", name: "suncrow-scan-node", image: "registry.example/scan:old",
				env: []string{"KEEP_ME=1"}, running: true,
			},
		},
		oldID: "aaaaaaaaaaaa", newID: "bbbbbbbbbbbb",
		targetVersion: "v1.1.0", targetDigest: digest, stateDir: stateDir, failStart: true,
	}
	socket := startFakeDocker(t, daemon)
	err := runUpgradeHelper([]string{
		"--container", "aaaaaaaaaaaa",
		"--target", "registry.example/scan@" + digest,
		"--target-version", "v1.1.0",
		"--socket", socket,
		"--command-id", "9",
		"--state-dir", stateDir,
	})
	if err == nil {
		t.Fatal("runUpgradeHelper succeeded with an unready replacement")
	}
	if !daemon.containers["bbbbbbbbbbbb"].removed {
		t.Fatal("unhealthy replacement was not removed")
	}
	old := daemon.containers["aaaaaaaaaaaa"]
	if old.name != "suncrow-scan-node" || !old.running || old.removed {
		t.Fatalf("old container was not rolled back: %+v", old)
	}
	result, readErr := readUpgradeResult(stateDir)
	if readErr != nil || result == nil {
		t.Fatalf("failure result missing: %+v err=%v", result, readErr)
	}
	if result.CommandID != 9 || result.Status != "failed" || !strings.Contains(result.Error, "not running") {
		t.Fatalf("failure result = %+v", result)
	}
}

func TestImageDigestFromReference(t *testing.T) {
	digest := "sha256:" + strings.Repeat("c", 64)
	if got := imageDigestFromReference("registry.example/scan@" + digest); got != digest {
		t.Fatalf("digest = %q", got)
	}
	for _, ref := range []string{"", "registry.example/scan:latest", "scan@md5:abc", "scan@sha256:short"} {
		if got := imageDigestFromReference(ref); got != "" {
			t.Fatalf("imageDigestFromReference(%q) = %q", ref, got)
		}
	}
}

func TestUpgradeResultFileRoundTrip(t *testing.T) {
	dir := t.TempDir()
	want := upgradeResult{
		CommandID: 12, Status: "failed", Error: "boom", Container: "aaaaaaaaaaaa",
		Target: "scan@" + strings.Repeat("d", 64), FinishedAt: time.Now().UTC(),
	}
	if err := writeUpgradeResult(dir, want); err != nil {
		t.Fatal(err)
	}
	got, err := readUpgradeResult(dir)
	if err != nil || got == nil || got.CommandID != want.CommandID || got.Error != want.Error {
		t.Fatalf("readUpgradeResult = %+v err=%v", got, err)
	}
	clearUpgradeResult(dir)
	if _, err := os.Stat(upgradeResultPath(dir)); !os.IsNotExist(err) {
		t.Fatalf("result file was not removed: %v", err)
	}
}
