package sysmac

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

type FileChange struct {
	RelativePath string `json:"relativePath"`
	BeforeHash   string `json:"beforeHash"`
	AfterHash    string `json:"afterHash"`
}

type ProjectTransaction struct {
	SourceRoot string
	StageRoot  string
	tempParent string
	original   map[string]string
	closed     bool
}

type fileSnapshot struct {
	exists bool
	mode   os.FileMode
	data   []byte
}

func StartProjectTransaction(sourceRoot string) (*ProjectTransaction, error) {
	absolute, err := filepath.Abs(sourceRoot)
	if err != nil {
		return nil, err
	}
	if _, err := Detect(absolute); err != nil {
		return nil, fmt.Errorf("validate transaction source: %w", err)
	}
	parent, err := os.MkdirTemp("", "sysmac-transaction-")
	if err != nil {
		return nil, err
	}
	stage := filepath.Join(parent, "stage")
	if err := CopySolutionDirectory(absolute, stage); err != nil {
		os.RemoveAll(parent)
		return nil, err
	}
	hashes, err := hashProjectFiles(absolute)
	if err != nil {
		os.RemoveAll(parent)
		return nil, err
	}
	return &ProjectTransaction{SourceRoot: absolute, StageRoot: stage, tempParent: parent, original: hashes}, nil
}

func (tx *ProjectTransaction) StageFile(relativePath string, data []byte) error {
	if err := tx.ensureOpen(); err != nil {
		return err
	}
	path, err := tx.safeStagePath(relativePath)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	return os.WriteFile(path, data, 0600)
}

func (tx *ProjectTransaction) DeleteFile(relativePath string) error {
	if err := tx.ensureOpen(); err != nil {
		return err
	}
	path, err := tx.safeStagePath(relativePath)
	if err != nil {
		return err
	}
	if _, err := os.Stat(path); err != nil {
		return fmt.Errorf("staged file %q does not exist: %w", relativePath, err)
	}
	return os.Remove(path)
}

func (tx *ProjectTransaction) Preview() ([]FileChange, error) {
	if err := tx.ensureOpen(); err != nil {
		return nil, err
	}
	current, err := hashProjectFiles(tx.StageRoot)
	if err != nil {
		return nil, err
	}
	paths := map[string]bool{}
	for path := range tx.original {
		paths[path] = true
	}
	for path := range current {
		paths[path] = true
	}
	ordered := make([]string, 0, len(paths))
	for path := range paths {
		ordered = append(ordered, path)
	}
	sort.Strings(ordered)
	var result []FileChange
	for _, path := range ordered {
		before, beforeOK := tx.original[path]
		after, afterOK := current[path]
		if beforeOK && afterOK && before == after {
			continue
		}
		result = append(result, FileChange{RelativePath: path, BeforeHash: before, AfterHash: after})
	}
	return result, nil
}

func (tx *ProjectTransaction) Commit() error {
	if err := tx.ensureOpen(); err != nil {
		return err
	}
	currentSource, err := hashProjectFiles(tx.SourceRoot)
	if err != nil {
		return err
	}
	allPaths := map[string]bool{}
	for path := range tx.original {
		allPaths[path] = true
	}
	for path := range currentSource {
		allPaths[path] = true
	}
	for path := range allPaths {
		expected, expectedOK := tx.original[path]
		actual, actualOK := currentSource[path]
		if expectedOK != actualOK || (expectedOK && expected != actual) {
			return fmt.Errorf("transaction hash conflict for %q", path)
		}
	}
	changes, err := tx.Preview()
	if err != nil {
		return err
	}
	snapshots := make(map[string]fileSnapshot, len(changes)*2)
	for _, change := range changes {
		stagePath := filepath.Join(tx.StageRoot, filepath.FromSlash(change.RelativePath))
		targetPath := filepath.Join(tx.SourceRoot, filepath.FromSlash(change.RelativePath))
		if _, err := os.Stat(stagePath); err != nil && !os.IsNotExist(err) {
			return err
		}
		snapshot, err := snapshotFile(targetPath)
		if err != nil {
			return err
		}
		snapshots[targetPath] = snapshot
		backupSnapshot, err := snapshotFile(targetPath + ".backup")
		if err != nil {
			return err
		}
		snapshots[targetPath+".backup"] = backupSnapshot
	}
	for _, change := range changes {
		stagePath := filepath.Join(tx.StageRoot, filepath.FromSlash(change.RelativePath))
		targetPath := filepath.Join(tx.SourceRoot, filepath.FromSlash(change.RelativePath))
		data, err := os.ReadFile(stagePath)
		if os.IsNotExist(err) {
			if err := os.Remove(targetPath); err != nil && !os.IsNotExist(err) {
				restoreErr := restoreSnapshots(snapshots)
				if restoreErr != nil {
					return fmt.Errorf("remove %q: %w; rollback failed: %v", change.RelativePath, err, restoreErr)
				}
				return err
			}
			if original, ok := snapshots[targetPath]; ok && original.exists {
				if err := rotateBackup(targetPath); err != nil {
					restoreErr := restoreSnapshots(snapshots)
					if restoreErr != nil {
						return fmt.Errorf("rotate backup for %q: %w; rollback failed: %v", change.RelativePath, err, restoreErr)
					}
					return err
				}
				if err := os.WriteFile(targetPath+".backup", original.data, 0600); err != nil {
					restoreErr := restoreSnapshots(snapshots)
					if restoreErr != nil {
						return fmt.Errorf("write backup for %q: %w; rollback failed: %v", change.RelativePath, err, restoreErr)
					}
					return err
				}
			}
			continue
		}
		if err != nil {
			restoreSnapshots(snapshots)
			return err
		}
		if original, ok := snapshots[targetPath]; ok && original.exists {
			if err := rotateBackup(targetPath); err != nil {
				restoreErr := restoreSnapshots(snapshots)
				if restoreErr != nil {
					return fmt.Errorf("rotate backup for %q: %w; rollback failed: %v", change.RelativePath, err, restoreErr)
				}
				return err
			}
			if err := os.WriteFile(targetPath+".backup", original.data, 0600); err != nil {
				restoreErr := restoreSnapshots(snapshots)
				if restoreErr != nil {
					return fmt.Errorf("write backup for %q: %w; rollback failed: %v", change.RelativePath, err, restoreErr)
				}
				return err
			}
		}
		if err := os.MkdirAll(filepath.Dir(targetPath), 0755); err != nil {
			restoreErr := restoreSnapshots(snapshots)
			if restoreErr != nil {
				return fmt.Errorf("create directory for %q: %w; rollback failed: %v", change.RelativePath, err, restoreErr)
			}
			return err
		}
		tmp, err := os.CreateTemp(filepath.Dir(targetPath), ".sysmac-transaction-*.tmp")
		if err != nil {
			restoreSnapshots(snapshots)
			return err
		}
		tmpPath := tmp.Name()
		if _, err := tmp.Write(data); err != nil {
			tmp.Close()
			os.Remove(tmpPath)
			restoreSnapshots(snapshots)
			return err
		}
		if err := tmp.Sync(); err != nil {
			tmp.Close()
			os.Remove(tmpPath)
			restoreSnapshots(snapshots)
			return err
		}
		if err := tmp.Close(); err != nil {
			os.Remove(tmpPath)
			restoreSnapshots(snapshots)
			return err
		}
		if err := os.Rename(tmpPath, targetPath); err != nil {
			os.Remove(tmpPath)
			restoreErr := restoreSnapshots(snapshots)
			if restoreErr != nil {
				return fmt.Errorf("replace %q: %w; rollback failed: %v", change.RelativePath, err, restoreErr)
			}
			return err
		}
	}
	tx.closed = true
	return os.RemoveAll(tx.tempParent)
}

func snapshotFile(path string) (fileSnapshot, error) {
	info, err := os.Stat(path)
	if os.IsNotExist(err) {
		return fileSnapshot{}, nil
	}
	if err != nil {
		return fileSnapshot{}, err
	}
	if info.IsDir() {
		return fileSnapshot{}, fmt.Errorf("transaction target %q is a directory", path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return fileSnapshot{}, err
	}
	return fileSnapshot{exists: true, mode: info.Mode(), data: data}, nil
}

func restoreSnapshots(snapshots map[string]fileSnapshot) error {
	var firstErr error
	for path, snapshot := range snapshots {
		if !snapshot.exists {
			if err := os.Remove(path); err != nil && !os.IsNotExist(err) && firstErr == nil {
				firstErr = err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		if err := os.WriteFile(path, snapshot.data, snapshot.mode.Perm()); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func (tx *ProjectTransaction) Rollback() error {
	if tx == nil || tx.closed {
		return nil
	}
	tx.closed = true
	return os.RemoveAll(tx.tempParent)
}

func (tx *ProjectTransaction) ensureOpen() error {
	if tx == nil || tx.closed {
		return fmt.Errorf("transaction is closed")
	}
	return nil
}

func (tx *ProjectTransaction) safeStagePath(relativePath string) (string, error) {
	clean := filepath.Clean(relativePath)
	if clean == "." || filepath.IsAbs(clean) || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("invalid transaction relative path %q", relativePath)
	}
	return filepath.Join(tx.StageRoot, clean), nil
}

func hashProjectFiles(root string) (map[string]string, error) {
	result := map[string]string{}
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			return nil
		}
		if strings.HasSuffix(strings.ToLower(entry.Name()), ".backup") {
			return nil
		}
		relative, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		hash, err := SHA256File(path)
		if err != nil {
			return err
		}
		result[filepath.ToSlash(relative)] = hash
		return nil
	})
	return result, err
}

