package server

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/LCUstiEcho/suncrow/agent"
	"github.com/LCUstiEcho/suncrow/db"
	"github.com/LCUstiEcho/suncrow/sandbox"
	"github.com/LCUstiEcho/suncrow/scan"
	"github.com/LCUstiEcho/suncrow/vision"
)

const scanArtifactEvidenceDir = "evidence"

// stageIntentScanArtifacts copies the scan screenshots referenced by an
// intent's artifact_ids into the worker run directory so inspect_image can
// read them. Failures are per-artifact and never block the run: each failed
// entry carries its reason into the intent context.
func (s *Server) stageIntentScanArtifacts(ctx context.Context, taskID int64, intent *db.Node) []agent.StagedIntentArtifact {
	if intent == nil {
		return nil
	}
	ids := agent.IntentArtifactIDs(intent.Payload)
	if len(ids) == 0 {
		return nil
	}
	out := make([]agent.StagedIntentArtifact, 0, len(ids))
	fail := func(id int64, reason string) {
		out = append(out, agent.StagedIntentArtifact{SourceArtifactID: id, Error: reason})
	}
	store := s.scanStore()
	if store == nil {
		for _, id := range ids {
			fail(id, "scan store unavailable")
		}
		return out
	}
	rows, err := store.ScanArtifactsForTaskIntentCtx(ctx, taskID, ids)
	if err != nil {
		log.Printf("[scan] stage intent screenshots task %d intent %d: %v", taskID, intent.ID, err)
		for _, id := range ids {
			fail(id, "scan artifact lookup failed")
		}
		return out
	}
	for i, id := range ids {
		if i >= agent.MaxIntentArtifacts {
			fail(id, fmt.Sprintf("at most %d screenshots can be staged per intent", agent.MaxIntentArtifacts))
			continue
		}
		a, ok := rows[id]
		if !ok {
			fail(id, "artifact is not part of a scan job of this task")
			continue
		}
		staged, reason := s.stageScanScreenshot(ctx, taskID, intent.ID, a)
		if reason != "" {
			log.Printf("[scan] stage screenshot artifact %d for task %d intent %d: %s", id, taskID, intent.ID, reason)
			fail(id, reason)
			continue
		}
		out = append(out, staged)
	}
	return out
}

func (s *Server) stageScanScreenshot(ctx context.Context, taskID, intentID int64, a scan.Artifact) (agent.StagedIntentArtifact, string) {
	if a.Kind != "screenshot" {
		return agent.StagedIntentArtifact{}, fmt.Sprintf("artifact %d is kind %q, not screenshot", a.ID, a.Kind)
	}
	ext, ok := agent.ScanArtifactImageExt(a.ContentType)
	if !ok {
		return agent.StagedIntentArtifact{}, fmt.Sprintf("artifact %d has unsupported screenshot content type %q", a.ID, a.ContentType)
	}
	if a.SizeBytes > vision.MaxInputBytes {
		return agent.StagedIntentArtifact{}, fmt.Sprintf("artifact %d is %d bytes, max %d", a.ID, a.SizeBytes, vision.MaxInputBytes)
	}
	data, err := s.readScanArtifactBytes(a)
	if err != nil {
		return agent.StagedIntentArtifact{}, err.Error()
	}
	if len(data) == 0 {
		return agent.StagedIntentArtifact{}, fmt.Sprintf("artifact %d file is empty", a.ID)
	}
	if len(data) > vision.MaxInputBytes {
		return agent.StagedIntentArtifact{}, fmt.Sprintf("artifact %d file exceeds %d bytes", a.ID, vision.MaxInputBytes)
	}
	rel := path.Join(scanArtifactEvidenceDir, fmt.Sprintf("artifact-%d%s", a.ID, ext))
	info, hasInfo := agent.SandboxRunInfoFromContext(ctx)
	if hasInfo && info.Remote {
		if info.Files == nil {
			return agent.StagedIntentArtifact{}, "remote worker workspace is unavailable"
		}
		if err := writeRemoteStageFile(ctx, info.Files, intentID, rel, data); err != nil {
			return agent.StagedIntentArtifact{}, fmt.Sprintf("write remote worker run directory: %v", err)
		}
	} else {
		runHost := s.scanArtifactRunHost(taskID, intentID)
		if err := writeLocalStageFile(runHost, rel, data); err != nil {
			return agent.StagedIntentArtifact{}, fmt.Sprintf("write run directory: %v", err)
		}
	}
	return agent.StagedIntentArtifact{
		SourceArtifactID: a.ID,
		Path:             rel,
		Kind:             a.Kind,
		ContentType:      a.ContentType,
	}, ""
}

// readScanArtifactBytes reads one stored artifact through a scan-dir os.Root:
// the lexically confined path is re-checked component by component so an
// in-root symlink cannot redirect the read.
func (s *Server) readScanArtifactBytes(a scan.Artifact) ([]byte, error) {
	abs, err := s.confineScanArtifactPath(a.StoragePath)
	if err != nil {
		return nil, errors.New("artifact path is outside the scan data directory")
	}
	scanRootDir, err := filepath.Abs(filepath.Join(s.dataDir, "scan"))
	if err != nil {
		return nil, errors.New("scan data directory is unavailable")
	}
	rel, err := filepath.Rel(scanRootDir, abs)
	if err != nil || rel == "." || !filepath.IsLocal(rel) {
		return nil, errors.New("artifact path is outside the scan data directory")
	}
	root, err := os.OpenRoot(scanRootDir)
	if err != nil {
		return nil, errors.New("scan data directory is unavailable")
	}
	defer root.Close()
	if err := rejectStageSymlinks(root, rel); err != nil {
		return nil, err
	}
	lst, err := root.Lstat(rel)
	if err != nil || !lst.Mode().IsRegular() {
		return nil, errors.New("artifact file not found")
	}
	if lst.Size() > vision.MaxInputBytes {
		return nil, fmt.Errorf("artifact file is %d bytes, max %d", lst.Size(), vision.MaxInputBytes)
	}
	f, err := root.Open(rel)
	if err != nil {
		return nil, errors.New("artifact file not found")
	}
	defer f.Close()
	if st, err := f.Stat(); err != nil || !os.SameFile(lst, st) {
		return nil, errors.New("artifact file changed while it was read")
	}
	data, err := io.ReadAll(io.LimitReader(f, vision.MaxInputBytes+1))
	if err != nil {
		return nil, errors.New("artifact file not readable")
	}
	if len(data) > vision.MaxInputBytes {
		return nil, fmt.Errorf("artifact file exceeds %d bytes", vision.MaxInputBytes)
	}
	return data, nil
}

// rejectStageSymlinks refuses a symlink in any component of rel below root.
// os.Root keeps paths inside root but still follows an in-root symlink.
func rejectStageSymlinks(root *os.Root, rel string) error {
	parts := strings.Split(rel, string(filepath.Separator))
	prefix := ""
	for i, part := range parts {
		if i == 0 {
			prefix = part
		} else {
			prefix = filepath.Join(prefix, part)
		}
		info, err := root.Lstat(prefix)
		if err != nil {
			return errors.New("artifact file not found")
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return errors.New("artifact path contains a symlink")
		}
		if i < len(parts)-1 && !info.IsDir() {
			return errors.New("artifact path is not readable")
		}
	}
	return nil
}

// scanArtifactRunHost mirrors agent.ensureRunDir for panel-local runs so the
// staged file lands in the same directory the worker tools and inspect_image
// resolve against.
func (s *Server) scanArtifactRunHost(taskID, intentID int64) string {
	leaf := scanArtifactRunLeaf(intentID)
	if leaf == "" {
		leaf = "main"
	}
	base := strings.TrimSpace(s.m.dir)
	if base == "" {
		base = s.dataDir
	}
	return filepath.Join(base, "tasks", strconv.FormatInt(taskID, 10), leaf)
}

func scanArtifactRunLeaf(intentID int64) string {
	if intentID > 0 {
		return "i" + strconv.FormatInt(intentID, 10)
	}
	return ""
}

func writeLocalStageFile(runHost, rel string, data []byte) error {
	if err := requireRealDir(runHost); err != nil {
		return err
	}
	root, err := os.OpenRoot(runHost)
	if err != nil {
		return err
	}
	defer root.Close()
	dir := path.Dir(rel)
	name := path.Base(rel)
	if info, err := root.Lstat(dir); err == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return fmt.Errorf("%s is not a real directory", dir)
		}
	} else if errors.Is(err, fs.ErrNotExist) {
		if err := root.Mkdir(dir, 0o755); err != nil && !errors.Is(err, fs.ErrExist) {
			return err
		}
	} else {
		return err
	}
	dest := path.Join(dir, name)
	if info, err := root.Lstat(dest); err == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return fmt.Errorf("%s is not a regular file", dest)
		}
		if existing, rerr := root.ReadFile(dest); rerr == nil && bytes.Equal(existing, data) {
			return nil
		}
		if err := root.Remove(dest); err != nil {
			return err
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	f, err := root.OpenFile(dest, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o444)
	if err != nil {
		return err
	}
	_, werr := f.Write(data)
	cerr := f.Close()
	if werr != nil {
		_ = root.Remove(dest)
		return werr
	}
	if cerr != nil {
		_ = root.Remove(dest)
		return cerr
	}
	return nil
}

func writeRemoteStageFile(ctx context.Context, files sandbox.TaskFS, intentID int64, rel string, data []byte) error {
	dest := rel
	if leaf := scanArtifactRunLeaf(intentID); leaf != "" {
		dest = path.Join(leaf, rel)
	}
	if err := files.MkdirAll(ctx, path.Dir(dest), 0o755); err != nil {
		return err
	}
	if existing, err := files.ReadFile(ctx, dest); err == nil && bytes.Equal(existing, data) {
		return nil
	}
	return files.WriteFile(ctx, dest, data, 0o444)
}
