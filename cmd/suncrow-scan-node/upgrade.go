package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/LCUstiEcho/suncrow/scan"
)

var containerIDPattern = regexp.MustCompile(`^[0-9a-f]{12,64}$`)
var commandDigestPattern = regexp.MustCompile(`^sha256:[a-f0-9]{64}$`)

// Docker bind-mounts every container's state files from
// <data-root>/containers/<id>/{hostname,hosts,resolv.conf}. The mount source
// names the real container id even when the container hostname was overridden
// (custom --hostname/network_mode: host, compose hostname:, ...).
var containerMountIDPattern = regexp.MustCompile(`/containers/([0-9a-f]{64})/(?:hostname|hosts|resolv\.conf)`)

// cgroup v1 and systemd cgroup drivers keep the container id in the unit or
// hierarchy path; cgroup v2 inside the container usually shows "0::/".
var containerCgroupIDPattern = regexp.MustCompile(`(?m)(?:^|/)docker[-/]([0-9a-f]{64})(?:\.scope)?(?:/|$)`)

var (
	upgradeHelperReadinessTimeout = 90 * time.Second
	upgradeHelperPollInterval     = 500 * time.Millisecond
	upgradeFailureWatchTimeout    = 6 * time.Minute
)

const (
	upgradeResultFile    = "upgrade-result.json"
	nodeReadyStateFile   = ".suncrow-node-ready"
	maxUpgradeErrorBytes = 800
)

type upgradeResult struct {
	CommandID  int64     `json:"command_id"`
	Status     string    `json:"status"`
	Error      string    `json:"error,omitempty"`
	Container  string    `json:"container,omitempty"`
	Target     string    `json:"target,omitempty"`
	FinishedAt time.Time `json:"finished_at"`
}

type nodeReadyState struct {
	InstanceID  string    `json:"instance_id"`
	Version     string    `json:"version"`
	ImageDigest string    `json:"image_digest,omitempty"`
	WrittenAt   time.Time `json:"written_at"`
}

// handleNodeCommand executes an upgrade command once. The node process stays
// alive until the helper stops its container; that ordering keeps the restart
// policy from bringing the old image back.
func (c *nodeClient) handleNodeCommand(ctx context.Context, command scan.NodeCommand) {
	if command.Kind != scan.NodeCommandUpgrade {
		return
	}
	if !c.upgrading.CompareAndSwap(false, true) {
		return
	}
	if err := c.startUpgrade(ctx, command); err != nil {
		c.upgrading.Store(false)
		log.Printf("[scan-node] upgrade %d failed: %v", command.ID, err)
		c.reportNodeCommand(ctx, command.ID, scan.NodeCommandFailed, err.Error())
		return
	}
	log.Printf("[scan-node] upgrade %d handed to self-upgrade helper", command.ID)
	go c.watchUpgradeFailure(ctx, command.ID)
}

// watchUpgradeFailure notices helper failures that happen before the old
// container is stopped. A successful upgrade stops this process, so the new
// process consumes the failure file instead (see consumeUpgradeFailure).
func (c *nodeClient) watchUpgradeFailure(ctx context.Context, commandID int64) {
	deadline := time.Now().Add(upgradeFailureWatchTimeout)
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		if c.consumeUpgradeFailure(ctx, commandID) {
			return
		}
		if time.Now().After(deadline) {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// consumeUpgradeFailure reports an asynchronous helper failure and clears the
// marker. expectedCommandID 0 consumes any failure marker left by a rollback.
func (c *nodeClient) consumeUpgradeFailure(ctx context.Context, expectedCommandID int64) bool {
	result, err := readUpgradeResult(c.cfg.stateDir)
	if err != nil {
		log.Printf("[scan-node] read upgrade result: %v", err)
		return false
	}
	if result == nil {
		return false
	}
	if expectedCommandID > 0 && result.CommandID != expectedCommandID {
		return false
	}
	if result.Status != scan.NodeCommandFailed {
		clearUpgradeResult(c.cfg.stateDir)
		return false
	}
	if result.CommandID > 0 {
		c.reportNodeCommand(ctx, result.CommandID, scan.NodeCommandFailed, result.Error)
	}
	clearUpgradeResult(c.cfg.stateDir)
	c.upgrading.Store(false)
	return true
}

func upgradeResultPath(dir string) string {
	return filepath.Join(dir, upgradeResultFile)
}

func writeUpgradeResult(dir string, result upgradeResult) error {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return nil
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	raw, err := json.Marshal(result)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".upgrade-result-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(raw); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(name, upgradeResultPath(dir))
}

func readUpgradeResult(dir string) (*upgradeResult, error) {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return nil, nil
	}
	raw, err := os.ReadFile(upgradeResultPath(dir))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var result upgradeResult
	if err := json.Unmarshal(raw, &result); err != nil {
		return nil, err
	}
	return &result, nil
}

func clearUpgradeResult(dir string) {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return
	}
	_ = os.Remove(upgradeResultPath(dir))
}

func truncateUpgradeError(message string) string {
	message = strings.TrimSpace(message)
	if len(message) <= maxUpgradeErrorBytes {
		return message
	}
	return message[:maxUpgradeErrorBytes]
}

func nodeReadyStatePath(dir string) string {
	return filepath.Join(dir, nodeReadyStateFile)
}

func writeNodeReadyState(dir, instanceID, version, imageDigest string) error {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return nil
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	raw, err := json.Marshal(nodeReadyState{
		InstanceID: strings.TrimSpace(instanceID), Version: strings.TrimSpace(version),
		ImageDigest: strings.TrimSpace(imageDigest), WrittenAt: time.Now().UTC(),
	})
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".node-ready-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(raw); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(name, nodeReadyStatePath(dir))
}

func readNodeReadyState(dir string) (*nodeReadyState, error) {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return nil, nil
	}
	raw, err := os.ReadFile(nodeReadyStatePath(dir))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var state nodeReadyState
	if err := json.Unmarshal(raw, &state); err != nil {
		return nil, err
	}
	return &state, nil
}

func (c *nodeClient) reportNodeCommand(ctx context.Context, id int64, status, message string) {
	reportCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	code, body, err := c.postJSON(reportCtx, fmt.Sprintf("/commands/%d/result", id), map[string]string{
		"status": status,
		"error":  message,
	}, true)
	if err != nil {
		log.Printf("[scan-node] report command %d: %v", id, err)
		return
	}
	if code != http.StatusOK {
		log.Printf("[scan-node] report command %d: status %d: %s", id, code, strings.TrimSpace(string(body)))
	}
}

func (c *nodeClient) startUpgrade(ctx context.Context, command scan.NodeCommand) error {
	image := strings.TrimSpace(command.Image)
	digest := strings.TrimSpace(command.ImageDigest)
	if image == "" || !commandDigestPattern.MatchString(digest) || strings.Contains(image, "@") {
		return errors.New("upgrade command does not contain a pinned image@sha256 digest")
	}
	target := image + "@" + digest
	containerID, err := selfContainerID()
	if err != nil {
		return err
	}
	socket := envOr("SUNCROW_SCAN_DOCKER_SOCKET", "/var/run/docker.sock")
	info, err := os.Stat(socket)
	if err != nil {
		return fmt.Errorf("docker socket: %w", err)
	}
	gid := socketGID(info)
	docker := c.cfg.docker
	if docker == "" {
		docker = "docker"
	}
	pullCtx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	if out, err := exec.CommandContext(pullCtx, docker, "pull", target).CombinedOutput(); err != nil {
		return fmt.Errorf("pull %s: %w: %s", target, err, tail(string(out), 400))
	}
	stateDir := strings.TrimSpace(c.cfg.stateDir)
	clearUpgradeResult(stateDir)
	name := fmt.Sprintf("suncrow-scan-upgrade-%d-%d", command.ID, time.Now().Unix())
	args := []string{
		"run", "-d", "--rm", "--name", name,
		"--read-only", "--cap-drop=ALL", "--security-opt=no-new-privileges",
		"--network", "none",
		"--label", fmt.Sprintf("suncrow.upgrade.command=%d", command.ID),
		"--label", fmt.Sprintf("suncrow.upgrade.container=%s", containerID),
	}
	if gid != "" {
		args = append(args, "--group-add", gid)
	}
	args = append(args, "-v", socket+":"+socket)
	if stateDir != "" {
		args = append(args, "-v", stateDir+":"+stateDir)
	}
	args = append(args,
		"--entrypoint", "/usr/local/bin/suncrow-scan-node",
		target,
		"upgrade-helper",
		"--container", containerID,
		"--target", target,
		"--target-version", strings.TrimSpace(command.TargetVersion),
		"--socket", socket,
		"--command-id", strconv.FormatInt(command.ID, 10),
	)
	if stateDir != "" {
		args = append(args, "--state-dir", stateDir)
	}
	out, err := exec.CommandContext(ctx, docker, args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("start upgrade helper: %w: %s", err, tail(string(out), 400))
	}
	return nil
}

func selfContainerID() (string, error) {
	if containerID := strings.TrimSpace(envOr("SUNCROW_SCAN_CONTAINER_ID", "")); containerID != "" {
		if !containerIDPattern.MatchString(containerID) {
			return "", fmt.Errorf("cannot prove this process is a Docker container (id %q); set SUNCROW_SCAN_CONTAINER_ID", containerID)
		}
		return containerID, nil
	}
	hostname, err := os.Hostname()
	if err != nil {
		return "", fmt.Errorf("resolve container id: %w", err)
	}
	hostname = strings.TrimSpace(hostname)
	// Docker's default hostname is the container's short id. A custom
	// --hostname (or host networking, where the hostname is the host's name)
	// breaks that assumption, so fall back to the container id Docker exposes
	// in /proc for every container it runs.
	if containerIDPattern.MatchString(hostname) {
		return hostname, nil
	}
	if containerID := containerIDFromProcMounts("/proc/self/mountinfo"); containerID != "" {
		return containerID, nil
	}
	if containerID := containerIDFromProcCgroup("/proc/self/cgroup"); containerID != "" {
		return containerID, nil
	}
	return "", fmt.Errorf("cannot prove this process is a Docker container (id %q); set SUNCROW_SCAN_CONTAINER_ID", hostname)
}

func containerIDFromProcMounts(path string) string {
	raw, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	if match := containerMountIDPattern.FindSubmatch(raw); match != nil {
		return string(match[1])
	}
	return ""
}

func containerIDFromProcCgroup(path string) string {
	raw, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	if match := containerCgroupIDPattern.FindSubmatch(raw); match != nil {
		return string(match[1])
	}
	return ""
}

// detectSelfImageDigest reports the pinned reference this container was
// created with. The control plane uses it to confirm that a same-version
// upgrade actually replaced the image instead of merely restarting the old one.
func detectSelfImageDigest() string {
	containerID, err := selfContainerID()
	if err != nil {
		return ""
	}
	socket := envOr("SUNCROW_SCAN_DOCKER_SOCKET", "/var/run/docker.sock")
	if _, err := os.Stat(socket); err != nil {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	d := &dockerAPI{client: unixHTTPClient(socket)}
	info, err := d.inspect(ctx, containerID)
	if err != nil {
		return ""
	}
	return imageDigestFromReference(info.Config.Image)
}

func imageDigestFromReference(ref string) string {
	ref = strings.TrimSpace(ref)
	at := strings.LastIndex(ref, "@")
	if at < 0 || at == len(ref)-1 {
		return ""
	}
	digest := strings.ToLower(strings.TrimSpace(ref[at+1:]))
	if !commandDigestPattern.MatchString(digest) {
		return ""
	}
	return digest
}

func tail(s string, limit int) string {
	s = strings.TrimSpace(s)
	if len(s) <= limit {
		return s
	}
	return s[len(s)-limit:]
}

// runUpgradeHelper replaces one container with the same runtime configuration
// but a new pinned image. It runs in a separate container so stopping the old
// node does not interrupt the operation.
func runUpgradeHelper(args []string) error {
	fs := flag.NewFlagSet("upgrade-helper", flag.ContinueOnError)
	containerID := fs.String("container", "", "container id to replace")
	target := fs.String("target", "", "pinned image reference (repo@sha256:...)")
	targetVersion := fs.String("target-version", "", "expected node version after replacement")
	socket := fs.String("socket", "/var/run/docker.sock", "docker socket path")
	commandID := fs.Int64("command-id", 0, "upgrade command id for failure reporting")
	stateDir := fs.String("state-dir", "", "persistent node state directory")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if strings.TrimSpace(*containerID) == "" || !strings.Contains(*target, "@sha256:") {
		return errors.New("upgrade-helper requires --container and a pinned --target image")
	}
	expectedDigest := imageDigestFromReference(*target)
	if expectedDigest == "" {
		return errors.New("upgrade-helper requires a valid sha256 target digest")
	}
	writeFailure := func(err error) error {
		if err == nil {
			return nil
		}
		message := truncateUpgradeError(err.Error())
		if writeErr := writeUpgradeResult(*stateDir, upgradeResult{
			CommandID: *commandID, Status: scan.NodeCommandFailed, Error: message,
			Container: strings.TrimSpace(*containerID), Target: strings.TrimSpace(*target),
			FinishedAt: time.Now().UTC(),
		}); writeErr != nil {
			log.Printf("[upgrade-helper] write failure result: %v", writeErr)
		}
		return err
	}
	d := &dockerAPI{client: unixHTTPClient(*socket)}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	old, err := d.inspect(ctx, *containerID)
	if err != nil {
		return writeFailure(fmt.Errorf("inspect old container: %w", err))
	}
	originalName := strings.TrimPrefix(old.Name, "/")
	if originalName == "" {
		return writeFailure(errors.New("container has no name"))
	}
	backupName := fmt.Sprintf("%s-pre-upgrade-%d", originalName, time.Now().UnixNano())
	if err := d.rename(ctx, *containerID, backupName); err != nil {
		return writeFailure(fmt.Errorf("rename old container: %w", err))
	}
	rollback := func() error {
		if err := d.rename(context.Background(), *containerID, originalName); err != nil {
			return err
		}
		return d.start(context.Background(), *containerID)
	}
	newID, err := d.create(ctx, originalName, *target, old)
	if err != nil {
		_ = rollback()
		return writeFailure(fmt.Errorf("create replacement: %w", err))
	}
	// Stop the old process before starting the replacement. Running both at
	// once would make the control plane see two live instances with the same
	// node token, flapping the node back to the old build while the upgrade is
	// still being verified.
	if err := d.stop(ctx, *containerID); err != nil {
		_ = d.remove(context.Background(), newID)
		rbErr := rollback()
		if rbErr != nil {
			return writeFailure(fmt.Errorf("stop old container: %w (rollback: %v)", err, rbErr))
		}
		return writeFailure(fmt.Errorf("stop old container: %w", err))
	}
	if strings.TrimSpace(*stateDir) != "" {
		_ = os.Remove(nodeReadyStatePath(*stateDir))
	}
	if err := d.start(ctx, newID); err != nil {
		_ = d.remove(context.Background(), newID)
		rbErr := rollback()
		if rbErr != nil {
			return writeFailure(fmt.Errorf("start replacement: %w (rollback: %v)", err, rbErr))
		}
		return writeFailure(fmt.Errorf("start replacement: %w", err))
	}
	ready, readyErr := waitForReplacement(ctx, d, newID, *stateDir, *targetVersion, expectedDigest)
	if !ready {
		_ = d.remove(context.Background(), newID)
		rbErr := rollback()
		message := "replacement did not become ready"
		if readyErr != nil {
			message += ": " + readyErr.Error()
		}
		if rbErr != nil {
			message += "; rollback failed: " + rbErr.Error()
		}
		return writeFailure(errors.New(message))
	}
	if err := d.remove(context.Background(), *containerID); err != nil {
		log.Printf("[upgrade-helper] remove old container: %v", err)
	}
	log.Printf("[upgrade-helper] replaced %s with %s", originalName, *target)
	return nil
}

func waitForReplacement(ctx context.Context, d *dockerAPI, newID, stateDir, targetVersion, expectedDigest string) (bool, error) {
	if strings.TrimSpace(stateDir) == "" {
		stability := time.Now().Add(3 * time.Second)
		for time.Now().Before(stability) {
			info, err := d.inspect(ctx, newID)
			if err != nil {
				return false, err
			}
			if !containerRunning(info) {
				return false, errors.New("replacement container exited")
			}
			time.Sleep(upgradeHelperPollInterval)
		}
		return true, nil
	}
	deadline := time.Now().Add(upgradeHelperReadinessTimeout)
	for time.Now().Before(deadline) {
		info, err := d.inspect(ctx, newID)
		if err != nil {
			return false, err
		}
		if !containerRunning(info) {
			return false, fmt.Errorf("replacement container is not running (exit code %d: %s)",
				info.State.ExitCode, strings.TrimSpace(info.State.Error))
		}
		ready, err := readNodeReadyState(stateDir)
		if err != nil {
			return false, fmt.Errorf("read readiness state: %w", err)
		}
		if ready != nil {
			if targetVersion != "" &&
				scan.NormalizeNodeVersion(ready.Version) != scan.NormalizeNodeVersion(targetVersion) {
				return false, fmt.Errorf("replacement reported version %q, expected %q", ready.Version, targetVersion)
			}
			if !strings.EqualFold(strings.TrimSpace(ready.ImageDigest), expectedDigest) {
				return false, fmt.Errorf("replacement reported image digest %q, expected %q", ready.ImageDigest, expectedDigest)
			}
			return true, nil
		}
		select {
		case <-ctx.Done():
			return false, ctx.Err()
		case <-time.After(upgradeHelperPollInterval):
		}
	}
	return false, fmt.Errorf("timed out after %s waiting for the replacement heartbeat", upgradeHelperReadinessTimeout)
}

func containerRunning(info *dockerContainer) bool {
	if info == nil {
		return false
	}
	return info.State.Running && !info.State.Restarting && info.RestartCount == 0
}

type dockerAPI struct {
	client *http.Client
}

type dockerContainer struct {
	ID     string `json:"Id"`
	Name   string `json:"Name"`
	Config struct {
		Hostname   string            `json:"Hostname"`
		Domainname string            `json:"Domainname"`
		Image      string            `json:"Image"`
		Env        []string          `json:"Env"`
		Cmd        []string          `json:"Cmd"`
		Entrypoint []string          `json:"Entrypoint"`
		WorkingDir string            `json:"WorkingDir"`
		User       string            `json:"User"`
		Labels     map[string]string `json:"Labels"`
	} `json:"Config"`
	State struct {
		Running    bool   `json:"Running"`
		Restarting bool   `json:"Restarting"`
		OOMKilled  bool   `json:"OOMKilled"`
		ExitCode   int    `json:"ExitCode"`
		Error      string `json:"Error"`
	} `json:"State"`
	RestartCount int             `json:"RestartCount"`
	HostConfig   json.RawMessage `json:"HostConfig"`
}

func unixHTTPClient(socket string) *http.Client {
	return &http.Client{
		Timeout: 2 * time.Minute,
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, "unix", socket)
			},
		},
	}
}

func (d *dockerAPI) do(ctx context.Context, method, path string, body any, out any) error {
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://docker"+path, reader)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := d.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("docker %s %s: %s: %s", method, path, resp.Status, strings.TrimSpace(string(raw)))
	}
	if out != nil && len(raw) > 0 {
		if err := json.Unmarshal(raw, out); err != nil {
			return err
		}
	}
	return nil
}

func (d *dockerAPI) inspect(ctx context.Context, id string) (*dockerContainer, error) {
	var out dockerContainer
	if err := d.do(ctx, http.MethodGet, "/containers/"+url.PathEscape(id)+"/json", nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (d *dockerAPI) rename(ctx context.Context, id, name string) error {
	return d.do(ctx, http.MethodPost, "/containers/"+url.PathEscape(id)+"/rename?name="+url.QueryEscape(name), nil, nil)
}

func (d *dockerAPI) create(ctx context.Context, name, image string, old *dockerContainer) (string, error) {
	body := map[string]any{
		"Image":      image,
		"Env":        sanitizedUpgradeEnv(old.Config.Env),
		"Cmd":        old.Config.Cmd,
		"Entrypoint": old.Config.Entrypoint,
		"WorkingDir": old.Config.WorkingDir,
		"User":       old.Config.User,
		"Labels":     old.Config.Labels,
		"HostConfig": old.HostConfig,
	}
	if hostname := strings.TrimSpace(old.Config.Hostname); carryHostnameOver(hostname, old.ID, old.HostConfig) {
		body["Hostname"] = hostname
		if domainname := strings.TrimSpace(old.Config.Domainname); domainname != "" {
			body["Domainname"] = domainname
		}
	}
	var out struct {
		ID string `json:"Id"`
	}
	if err := d.do(ctx, http.MethodPost, "/containers/create?name="+url.QueryEscape(name), body, &out); err != nil {
		return "", err
	}
	if out.ID == "" {
		return "", errors.New("docker create returned no container id")
	}
	return out.ID, nil
}

// carryHostnameOver reports whether the replacement container should keep the
// old container's hostname. Docker's default hostname is the container's own
// (short) id: carrying that over would make the new process identify the
// deleted old container, so only operator-chosen hostnames are kept. Host and
// container network modes inherit the UTS hostname and reject an explicit
// Hostname in the create request.
func carryHostnameOver(hostname, oldID string, hostConfig json.RawMessage) bool {
	hostname = strings.TrimSpace(hostname)
	if hostname == "" {
		return false
	}
	id := strings.ToLower(strings.TrimSpace(oldID))
	if id != "" && strings.HasPrefix(id, strings.ToLower(hostname)) {
		return false
	}
	var hc struct {
		NetworkMode string `json:"NetworkMode"`
	}
	if err := json.Unmarshal(hostConfig, &hc); err == nil {
		mode := strings.ToLower(strings.TrimSpace(hc.NetworkMode))
		if mode == "host" || strings.HasPrefix(mode, "container:") || strings.HasPrefix(mode, "service:") {
			return false
		}
	}
	return true
}

func sanitizedUpgradeEnv(env []string) []string {
	out := make([]string, 0, len(env))
	for _, entry := range env {
		key := entry
		if i := strings.IndexByte(entry, '='); i >= 0 {
			key = entry[:i]
		}
		switch key {
		case "SUNCROW_SCAN_CONTAINER_ID", "SUNCROW_SCAN_REGISTRATION_TOKEN":
			continue
		}
		out = append(out, entry)
	}
	return out
}

func (d *dockerAPI) start(ctx context.Context, id string) error {
	err := d.do(ctx, http.MethodPost, "/containers/"+url.PathEscape(id)+"/start", nil, nil)
	if err != nil && strings.Contains(err.Error(), "304") {
		return nil
	}
	return err
}

func (d *dockerAPI) stop(ctx context.Context, id string) error {
	err := d.do(ctx, http.MethodPost, "/containers/"+url.PathEscape(id)+"/stop?t=10", nil, nil)
	if err != nil && strings.Contains(err.Error(), "304") {
		return nil
	}
	return err
}

func (d *dockerAPI) remove(ctx context.Context, id string) error {
	err := d.do(ctx, http.MethodDelete, "/containers/"+url.PathEscape(id)+"?force=1", nil, nil)
	if err != nil && strings.Contains(err.Error(), "404") {
		return nil
	}
	return err
}
