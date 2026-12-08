package vfs

import (
	"bytes"
	"io/fs"
	"path"
	"strings"
	"time"

	"github.com/danmestas/fslite/engine"
	"github.com/danmestas/fslite/internal/fastproj"
)

// isFastDir reports whether n at dirPath represents a FAST file directory
// (a non-root directory holding a `fast-meta-v1` `_meta` manifest).
func (v *VFS) isFastDir(dirPath string, n *node) bool {
	if !v.fast || dirPath == "." || n == nil || !n.isDir {
		return false
	}
	metaNode, ok := n.children[fastproj.MetaFile]
	if !ok || metaNode.isDir {
		return false
	}
	metaBytes, err := v.readRawNode(path.Join(dirPath, fastproj.MetaFile), metaNode)
	if err != nil {
		return false
	}
	return fastproj.HasMetaHeader(metaBytes)
}

// hasFastAncestor reports whether any strict ancestor of filePath is a FAST
// file directory (whose internal `_meta` and leaves are hidden in flat mode).
func (v *VFS) hasFastAncestor(filePath string) bool {
	if !v.fast || filePath == "." {
		return false
	}
	parts := strings.Split(filePath, "/")
	if len(parts) <= 1 {
		return false
	}
	v.viewMu.RLock()
	cur := v.view
	v.viewMu.RUnlock()

	var prefix string
	for i := 0; i < len(parts)-1; i++ {
		if cur == nil || !cur.isDir {
			return false
		}
		next, ok := cur.children[parts[i]]
		if !ok {
			return false
		}
		if prefix == "" {
			prefix = parts[i]
		} else {
			prefix += "/" + parts[i]
		}
		if v.isFastDir(prefix, next) {
			return true
		}
		cur = next
	}
	return false
}

// readRawNode reads the raw bytes of a concrete file node (overlay first,
// then committed blob), bypassing FAST projection.
func (v *VFS) readRawNode(filePath string, n *node) ([]byte, error) {
	if e, ok := v.overlayLookup(filePath); ok {
		if e.deleted {
			return nil, fs.ErrNotExist
		}
		return e.content, nil
	}
	if n == nil || n.isDir {
		return nil, fs.ErrNotExist
	}
	return v.readBlob(filePath, n)
}

// readRawFile reads raw bytes + perm for a concrete file path (overlay first,
// then committed manifest).
func (v *VFS) readRawFile(filePath string) ([]byte, string, bool) {
	if e, ok := v.overlayLookup(filePath); ok {
		if e.deleted {
			return nil, "", false
		}
		return e.content, e.perm, true
	}
	n := v.lookup(filePath)
	if n == nil || n.isDir {
		return nil, "", false
	}
	data, err := v.readBlob(filePath, n)
	if err != nil {
		return nil, "", false
	}
	return data, n.perm, true
}

// rawMatches reports whether filePath currently resolves to exact content and
// perm in the effective raw tree (overlay + manifest).
func (v *VFS) rawMatches(filePath string, content []byte, perm string) bool {
	cur, curPerm, ok := v.readRawFile(filePath)
	return ok && curPerm == perm && bytes.Equal(cur, content)
}

// manifestMatches reports whether the committed manifest at v.rid already
// holds filePath with exact content and perm.
func (v *VFS) manifestMatches(filePath string, content []byte, perm string) bool {
	v.viewMu.RLock()
	var entry *engine.FileEntry
	for i := range v.manifestFiles {
		if v.manifestFiles[i].Name == filePath {
			e := v.manifestFiles[i]
			entry = &e
			break
		}
	}
	v.viewMu.RUnlock()
	if entry == nil || entry.Perm != perm {
		return false
	}
	data, err := v.readBlob(filePath, &node{uuid: entry.UUID, perm: entry.Perm})
	if err != nil {
		return false
	}
	return bytes.Equal(data, content)
}

func (v *VFS) rememberRemovedFastMeta(dirPath string, metaBytes []byte) {
	if len(metaBytes) == 0 {
		return
	}
	cp := append([]byte(nil), metaBytes...)
	v.fastMetaMu.Lock()
	if v.removedFastMeta == nil {
		v.removedFastMeta = map[string][]byte{}
	}
	v.removedFastMeta[dirPath] = cp
	v.fastMetaMu.Unlock()
}

func (v *VFS) takeRemovedFastMeta(dirPath string) []byte {
	v.fastMetaMu.Lock()
	defer v.fastMetaMu.Unlock()
	if v.removedFastMeta == nil {
		return nil
	}
	b := v.removedFastMeta[dirPath]
	delete(v.removedFastMeta, dirPath)
	return b
}

func (v *VFS) clearRemovedFastMeta() {
	v.fastMetaMu.Lock()
	v.removedFastMeta = nil
	v.fastMetaMu.Unlock()
}

// fastDirModTime returns the latest overlay mtime under dirPath/, or v.modTime
// when no entries under dirPath/ are in the overlay.
func (v *VFS) fastDirModTime(dirPath string) time.Time {
	prefix := dirPath + "/"
	var latest int64
	v.overlayMu.RLock()
	for p, e := range v.overlay {
		if strings.HasPrefix(p, prefix) && e.mtime > latest {
			latest = e.mtime
		}
	}
	v.overlayMu.RUnlock()
	if latest > 0 {
		return time.Unix(latest, 0)
	}
	v.viewMu.RLock()
	mt := v.modTime
	v.viewMu.RUnlock()
	return mt
}

// fastFileInfo builds projected FileInfo for a FAST file directory using `_meta`.
func (v *VFS) fastFileInfo(dirPath string, n *node) (fs.FileInfo, error) {
	metaPath := path.Join(dirPath, fastproj.MetaFile)
	metaBytes, err := v.readRawNode(metaPath, n.children[fastproj.MetaFile])
	if err != nil {
		return nil, err
	}
	m, err := fastproj.ParseMeta(metaBytes)
	if err != nil {
		return nil, err
	}
	mode := fs.FileMode(m.Mode & 0o777)
	if mode == 0 {
		mode = 0o644
	}
	return &fileInfo{
		name:    path.Base(dirPath),
		size:    int64(m.OrigLen),
		mode:    mode,
		modTime: v.fastDirModTime(dirPath),
		isDir:   false,
	}, nil
}

// readFastFile joins a FAST file directory into its flat file bytes and
// verifies every leaf's and the reconstructed file's SHA3-256 digest.
func (v *VFS) readFastFile(dirPath string, n *node) ([]byte, *fastproj.Meta, time.Time, error) {
	metaPath := path.Join(dirPath, fastproj.MetaFile)
	metaBytes, err := v.readRawNode(metaPath, n.children[fastproj.MetaFile])
	if err != nil {
		return nil, nil, time.Time{}, err
	}
	parsed, err := fastproj.ParseMeta(metaBytes)
	if err != nil {
		return nil, nil, time.Time{}, err
	}

	leaves := make(map[string][]byte, len(parsed.Segs))
	for _, seg := range parsed.Segs {
		if seg.Kind != fastproj.SegLeaf {
			continue
		}
		if _, loaded := leaves[seg.LeafName]; loaded {
			continue
		}
		child, ok := n.children[seg.LeafName]
		if !ok || child.isDir {
			continue
		}
		leafData, err := v.readRawNode(path.Join(dirPath, seg.LeafName), child)
		if err != nil {
			continue
		}
		leaves[seg.LeafName] = leafData
	}

	joined, meta, err := fastproj.Join(metaBytes, leaves, true)
	if err != nil {
		return nil, nil, time.Time{}, err
	}
	return joined, meta, v.fastDirModTime(dirPath), nil
}

func (v *VFS) openFastFile(dirPath string, n *node) (fs.File, error) {
	data, meta, mtime, err := v.readFastFile(dirPath, n)
	if err != nil {
		return nil, &fs.PathError{Op: "open", Path: dirPath, Err: err}
	}
	mode := fs.FileMode(meta.Mode & 0o777)
	if mode == 0 {
		mode = 0o644
	}
	return &vfsFile{
		info: &fileInfo{
			name:    path.Base(dirPath),
			size:    int64(len(data)),
			mode:    mode,
			modTime: mtime,
		},
		content: data,
	}, nil
}

// shouldSplitNewFile reports whether a newly created file at filePath should be
// stored as a FAST leaf directory under `--fast`. Recognized source code files
// are split; non-code files, dotfiles (editor temp files), and ignored sidecars
// remain ordinary flat files.
func (v *VFS) shouldSplitNewFile(filePath string) bool {
	if !v.fast {
		return false
	}
	base := path.Base(filePath)
	if strings.HasPrefix(base, ".") || fastproj.IsHeaderRO(base) {
		return false
	}
	if v.ignore.match(filePath) {
		return false
	}
	return fastproj.DetectLang(filePath) != fastproj.LangRaw
}

// writeFastFile resplits content into FAST leaves + `_meta` under filePath/
// using LCS-aligned fractional keys. Untouched sibling leaves whose bytes are
// unchanged are not rewritten to the overlay, preserving their Fossil hashes.
func (v *VFS) writeFastFile(filePath string, content []byte, perm string, prevMetaOverride []byte) error {
	prevMeta := prevMetaOverride
	if len(prevMeta) == 0 {
		if pm, _, ok := v.readRawFile(path.Join(filePath, fastproj.MetaFile)); ok {
			prevMeta = pm
		} else if pm := v.takeRemovedFastMeta(filePath); len(pm) > 0 {
			prevMeta = pm
		}
	} else {
		_ = v.takeRemovedFastMeta(filePath)
	}

	var mode uint32
	if perm == "x" {
		mode = 0o755
	} else if len(prevMeta) > 0 {
		if pm, err := fastproj.ParseMeta(prevMeta); err == nil && pm.Mode != 0 {
			mode = pm.Mode
		}
	}
	if mode == 0 {
		mode = 0o644
	}

	res, err := fastproj.Resplit(filePath, content, mode, prevMeta)
	if err != nil {
		return err
	}

	var existingChildren []string
	if oldNode := v.lookup(filePath); oldNode != nil && oldNode.isDir {
		for name, ch := range oldNode.children {
			if !ch.isDir {
				existingChildren = append(existingChildren, name)
			}
		}
	}

	newLeafSet := make(map[string]bool, len(res.Leaves))
	now := time.Now().Unix()
	changed := false

	syncFile := func(p string, data []byte) error {
		if v.manifestMatches(p, data, "") {
			if _, inOverlay := v.overlayLookup(p); inOverlay {
				if err := v.overlayDropRow(p); err != nil {
					return err
				}
				changed = true
			}
			return nil
		}
		if v.rawMatches(p, data, "") {
			return nil
		}
		if err := v.overlayPutContent(p, data, "", now); err != nil {
			return err
		}
		changed = true
		return nil
	}

	for _, lf := range res.Leaves {
		newLeafSet[lf.Name] = true
		if err := syncFile(path.Join(filePath, lf.Name), lf.Data); err != nil {
			return err
		}
	}

	if err := syncFile(path.Join(filePath, fastproj.MetaFile), res.MetaData); err != nil {
		return err
	}

	for _, oldName := range existingChildren {
		if oldName == fastproj.MetaFile || newLeafSet[oldName] || fastproj.IsHeaderRO(oldName) {
			continue
		}
		if err := v.overlayMarkDeleted(path.Join(filePath, oldName), now); err != nil {
			return err
		}
		changed = true
	}

	if changed {
		v.rebuildView()
	}
	return nil
}

// removeFastDir tombstones `_meta` and every leaf under a FAST file directory.
func (v *VFS) removeFastDir(dirPath string, n *node) error {
	if metaBytes, err := v.readRawNode(path.Join(dirPath, fastproj.MetaFile), n.children[fastproj.MetaFile]); err == nil {
		v.rememberRemovedFastMeta(dirPath, metaBytes)
	}
	now := time.Now().Unix()
	var walk func(prefix string, cur *node) error
	walk = func(prefix string, cur *node) error {
		for name, ch := range cur.children {
			p := path.Join(prefix, name)
			if ch.isDir {
				if err := walk(p, ch); err != nil {
					return err
				}
				continue
			}
			if err := v.overlayMarkDeleted(p, now); err != nil {
				return err
			}
		}
		return nil
	}
	if err := walk(dirPath, n); err != nil {
		return err
	}
	v.rebuildView()
	return nil
}

// renameFast handles Rename when FAST projection is enabled, including atomic
// editor saves (write temp file -> rename over a projected FAST file) and
// renames between FAST files.
func (v *VFS) renameFast(oldPath, newPath string) error {
	if v.hasFastAncestor(oldPath) || v.hasFastAncestor(newPath) {
		return &fs.PathError{Op: "rename", Path: oldPath, Err: fs.ErrNotExist}
	}
	if fastproj.IsHeaderRO(oldPath) || fastproj.IsHeaderRO(newPath) {
		return &fs.PathError{Op: "rename", Path: oldPath, Err: fs.ErrPermission}
	}

	oldNode := v.lookup(oldPath)
	oldIsFast := v.isFastDir(oldPath, oldNode)

	var content []byte
	var perm string
	var oldMeta []byte
	if oldIsFast {
		data, meta, _, err := v.readFastFile(oldPath, oldNode)
		if err != nil {
			return &fs.PathError{Op: "rename", Path: oldPath, Err: err}
		}
		content = data
		if meta.Mode&0o111 != 0 {
			perm = "x"
		}
		if pm, _, ok := v.readRawFile(path.Join(oldPath, fastproj.MetaFile)); ok {
			oldMeta = pm
		}
	} else {
		var err error
		content, perm, err = v.readWithPerm(oldPath)
		if err != nil {
			return &fs.PathError{Op: "rename", Path: oldPath, Err: err}
		}
	}

	if oldPath == newPath {
		return nil
	}

	dstNode := v.lookup(newPath)
	dstIsFast := v.isFastDir(newPath, dstNode)
	if dstNode != nil && dstNode.isDir && !dstIsFast {
		return &fs.PathError{Op: "rename", Path: newPath, Err: errIsDir}
	}
	dstIsFlat := dstNode != nil && !dstNode.isDir

	now := time.Now().Unix()

	// Write destination first.
	switch {
	case dstIsFast:
		// Resplit against destination's existing _meta to preserve LCS keys
		// across atomic temp-file-then-rename saves.
		if err := v.writeFastFile(newPath, content, perm, nil); err != nil {
			return &fs.PathError{Op: "rename", Path: newPath, Err: err}
		}
	case dstIsFlat:
		if oldIsFast && v.shouldSplitNewFile(newPath) {
			if err := v.overlayMarkDeleted(newPath, now); err != nil {
				return &fs.PathError{Op: "rename", Path: newPath, Err: err}
			}
			var prevMeta []byte
			if fastproj.DetectLang(oldPath) == fastproj.DetectLang(newPath) {
				prevMeta = oldMeta
			}
			if err := v.writeFastFile(newPath, content, perm, prevMeta); err != nil {
				return &fs.PathError{Op: "rename", Path: newPath, Err: err}
			}
		} else {
			if err := v.overlayPutContent(newPath, content, perm, now); err != nil {
				return &fs.PathError{Op: "rename", Path: newPath, Err: err}
			}
		}
	default:
		if v.shouldSplitNewFile(newPath) {
			var prevMeta []byte
			if oldIsFast && fastproj.DetectLang(oldPath) == fastproj.DetectLang(newPath) {
				prevMeta = oldMeta
			}
			if err := v.writeFastFile(newPath, content, perm, prevMeta); err != nil {
				return &fs.PathError{Op: "rename", Path: newPath, Err: err}
			}
		} else {
			if err := v.overlayPutContent(newPath, content, perm, now); err != nil {
				return &fs.PathError{Op: "rename", Path: newPath, Err: err}
			}
		}
	}

	// Remove source.
	if oldIsFast {
		if err := v.removeFastDir(oldPath, oldNode); err != nil {
			return &fs.PathError{Op: "rename", Path: oldPath, Err: err}
		}
	} else {
		if err := v.overlayMarkDeleted(oldPath, now); err != nil {
			return &fs.PathError{Op: "rename", Path: oldPath, Err: err}
		}
		v.rebuildView()
	}
	return nil
}
