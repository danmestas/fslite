package vfs_test

import (
	"bytes"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"path"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/danmestas/go-libfossil"

	"github.com/danmestas/fslite/engine"
	"github.com/danmestas/fslite/internal/fastproj"
	"github.com/danmestas/fslite/vfs"
)

func seedFastFiles(t *testing.T, relPath string, src []byte, extra ...libfossil.FileToCommit) []libfossil.FileToCommit {
	t.Helper()
	res, err := fastproj.Split(relPath, src, 0o644, nil)
	if err != nil {
		t.Fatalf("fastproj.Split(%s): %v", relPath, err)
	}
	files := make([]libfossil.FileToCommit, 0, len(res.Leaves)+1+len(extra))
	files = append(files, libfossil.FileToCommit{
		Name:    path.Join(relPath, fastproj.MetaFile),
		Content: res.MetaData,
	})
	for _, lf := range res.Leaves {
		files = append(files, libfossil.FileToCommit{
			Name:    path.Join(relPath, lf.Name),
			Content: lf.Data,
		})
	}
	files = append(files, extra...)
	return files
}

func newFastWebDAVServer(t *testing.T, fast bool, files []libfossil.FileToCommit) (*vfs.VFS, string, string) {
	t.Helper()
	repoPath := t.TempDir() + "/fast.fossil"
	r, err := libfossil.Create(repoPath, libfossil.CreateOpts{User: "test"})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if _, _, err := r.Commit(libfossil.CommitOpts{
		Files:   files,
		Comment: "seed fast repo",
		User:    "test",
		Time:    time.Now().UTC(),
	}); err != nil {
		r.Close()
		t.Fatalf("Commit: %v", err)
	}
	r.Close()

	v, err := vfs.New(vfs.Config{
		RepoPath:     repoPath,
		Version:      "tip",
		EnableWrites: true,
		User:         "test",
		Fast:         fast,
	})
	if err != nil {
		t.Fatalf("vfs.New: %v", err)
	}
	srv := httptest.NewServer(v.WebDAVHandler())
	t.Cleanup(func() {
		srv.Close()
		v.Close()
	})
	return v, srv.URL, repoPath
}

func repoFilesMap(t *testing.T, repoPath string) map[string]engine.FileEntry {
	t.Helper()
	eng, err := engine.Open(repoPath)
	if err != nil {
		t.Fatalf("engine.Open: %v", err)
	}
	defer eng.Close()
	entries, err := eng.ListFiles("tip")
	if err != nil {
		t.Fatalf("ListFiles: %v", err)
	}
	out := make(map[string]engine.FileEntry, len(entries))
	for _, e := range entries {
		out[e.Name] = e
	}
	return out
}

func TestFastDisabledPreservesRawTree(t *testing.T) {
	zigSrc := []byte("const std = @import(\"std\");\npub fn main() void {}\n")
	files := seedFastFiles(t, "src/net.zig", zigSrc)
	v, base, _ := newFastWebDAVServer(t, false, files)

	fi, err := v.Stat("src/net.zig")
	if err != nil {
		t.Fatalf("Stat: %v", err)
	}
	if !fi.IsDir() {
		t.Fatalf("Fast=false: expected src/net.zig to be a directory")
	}

	resp := httpDo(t, http.MethodGet, base+"/src/net.zig/_meta", nil, nil)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("Fast=false GET _meta: got %d, want 200", resp.StatusCode)
	}
}

func TestFastWebDAVReadProjectionAndPassthrough(t *testing.T) {
	zigSrc := []byte("const std = @import(\"std\");\npub const LIMIT: usize = 32;\npub fn connect() u32 {\n  return 1;\n}\n")
	files := seedFastFiles(t, "src/net.zig", zigSrc,
		// Extra .ro file inside the FAST dir must be ignored on join.
		libfossil.FileToCommit{Name: "src/net.zig/.__header__.ro", Content: []byte("// header closure\n")},
		// Ordinary non-FAST file passes through unchanged.
		libfossil.FileToCommit{Name: "README.md", Content: []byte("plain readme\n")},
	)
	v, base, _ := newFastWebDAVServer(t, true, files)

	// Stat sees src/net.zig as a regular file with exact joined byte size.
	fi, err := v.Stat("src/net.zig")
	if err != nil {
		t.Fatalf("Stat src/net.zig: %v", err)
	}
	if fi.IsDir() {
		t.Fatalf("expected src/net.zig to project as a regular file")
	}
	if fi.Size() != int64(len(zigSrc)) {
		t.Fatalf("Stat size = %d, want %d", fi.Size(), len(zigSrc))
	}

	// GET /src/net.zig returns exact joined bytes.
	resp := httpDo(t, http.MethodGet, base+"/src/net.zig", nil, nil)
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /src/net.zig: status %d", resp.StatusCode)
	}
	if !bytes.Equal(body, zigSrc) {
		t.Fatalf("GET /src/net.zig mismatch:\ngot:  %q\nwant: %q", body, zigSrc)
	}

	// Ordinary non-FAST file passes through unchanged.
	resp = httpDo(t, http.MethodGet, base+"/README.md", nil, nil)
	body, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || string(body) != "plain readme\n" {
		t.Fatalf("GET /README.md: status=%d body=%q", resp.StatusCode, body)
	}

	// Internal FAST paths (_meta, leaves) are hidden under --fast.
	resp = httpDo(t, http.MethodGet, base+"/src/net.zig/_meta", nil, nil)
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("GET /src/net.zig/_meta: got %d, want 404", resp.StatusCode)
	}

	// PROPFIND /src lists net.zig as a file (not a collection) without _meta.
	pf := httpDo(t, "PROPFIND", base+"/src", nil, map[string]string{"Depth": "1"})
	pfBody, _ := io.ReadAll(pf.Body)
	pf.Body.Close()
	if pf.StatusCode != http.StatusMultiStatus {
		t.Fatalf("PROPFIND /src: status %d", pf.StatusCode)
	}
	if !strings.Contains(string(pfBody), "net.zig") {
		t.Fatalf("PROPFIND /src missing net.zig: %s", pfBody)
	}
	if strings.Contains(string(pfBody), "_meta") {
		t.Fatalf("PROPFIND /src leaked _meta: %s", pfBody)
	}
}

func TestFastWebDAVDetectsCorruptedLeafSHA3(t *testing.T) {
	cSrc := []byte("int alpha(void) { return 1; }\n")
	files := seedFastFiles(t, "src/bad.c", cSrc)
	// Corrupt the leaf content while keeping original _meta digest.
	for i := range files {
		if strings.HasSuffix(files[i].Name, "00010_fn_alpha") {
			files[i].Content = []byte("int alpha(void) { return 999; }\n")
		}
	}
	v, base, _ := newFastWebDAVServer(t, true, files)

	if _, err := v.Open("src/bad.c"); !errors.Is(err, fastproj.ErrHashMismatch) {
		t.Fatalf("Open corrupted FAST file: got err=%v, want ErrHashMismatch", err)
	}
	resp := httpDo(t, http.MethodGet, base+"/src/bad.c", nil, nil)
	resp.Body.Close()
	if resp.StatusCode == http.StatusOK {
		t.Fatalf("GET corrupted FAST file unexpectedly succeeded with 200")
	}
}

func TestFastWebDAVWriteResplitPreservesSiblingHashesAndAtomicSave(t *testing.T) {
	cV1 := []byte("int alpha(void) { return 1; }\nint gamma(void) { return 3; }\n")
	files := seedFastFiles(t, "src/math.c", cV1)
	v, base, repoPath := newFastWebDAVServer(t, true, files)

	before := repoFilesMap(t, repoPath)
	alphaUUID := before["src/math.c/00010_fn_alpha"].UUID
	gammaUUID := before["src/math.c/00020_fn_gamma"].UUID
	if alphaUUID == "" || gammaUUID == "" {
		t.Fatalf("missing initial leaf UUIDs: %+v", before)
	}

	// 1. Direct WebDAV PUT inserting beta() between alpha() and gamma().
	cV2 := []byte("int alpha(void) { return 1; }\nint beta(void) { return 2; }\nint gamma(void) { return 3; }\n")
	put := httpDo(t, http.MethodPut, base+"/src/math.c", cV2, nil)
	put.Body.Close()
	if put.StatusCode >= 300 {
		t.Fatalf("PUT /src/math.c: status %d", put.StatusCode)
	}

	// Immediate readback over WebDAV returns exact v2 bytes.
	get := httpDo(t, http.MethodGet, base+"/src/math.c", nil, nil)
	got, _ := io.ReadAll(get.Body)
	get.Body.Close()
	if !bytes.Equal(got, cV2) {
		t.Fatalf("GET after PUT mismatch: got %q", got)
	}

	if _, err := v.Commit("insert beta"); err != nil {
		t.Fatalf("Commit v2: %v", err)
	}

	afterV2 := repoFilesMap(t, repoPath)
	if afterV2["src/math.c/00010_fn_alpha"].UUID != alphaUUID {
		t.Fatalf("alpha leaf hash churned: got %s want %s", afterV2["src/math.c/00010_fn_alpha"].UUID, alphaUUID)
	}
	if afterV2["src/math.c/00020_fn_gamma"].UUID != gammaUUID {
		t.Fatalf("gamma leaf hash churned: got %s want %s", afterV2["src/math.c/00020_fn_gamma"].UUID, gammaUUID)
	}
	if _, ok := afterV2["src/math.c/00015_fn_beta"]; !ok {
		t.Fatalf("expected fractional leaf 00015_fn_beta, got %+v", afterV2)
	}
	betaUUID := afterV2["src/math.c/00015_fn_beta"].UUID

	// 2. Atomic editor save: PUT temp file then MOVE over src/math.c (no Overwrite header).
	cV3 := []byte("int alpha(void) { return 1; }\nint beta(void) { return 2; }\nint delta(void) { return 4; }\nint gamma(void) { return 3; }\n")
	tmpPut := httpDo(t, http.MethodPut, base+"/src/.math.c.tmp", cV3, nil)
	tmpPut.Body.Close()
	if tmpPut.StatusCode >= 300 {
		t.Fatalf("PUT temp file: status %d", tmpPut.StatusCode)
	}
	mv := httpDo(t, "MOVE", base+"/src/.math.c.tmp", nil, map[string]string{
		"Destination": base + "/src/math.c",
	})
	mv.Body.Close()
	if mv.StatusCode >= 300 {
		t.Fatalf("MOVE temp->math.c: status %d", mv.StatusCode)
	}

	if _, err := v.Commit("atomic save delta"); err != nil {
		t.Fatalf("Commit v3: %v", err)
	}

	afterV3 := repoFilesMap(t, repoPath)
	if _, leaked := afterV3["src/.math.c.tmp"]; leaked {
		t.Fatalf("temp file leaked into committed manifest")
	}
	if afterV3["src/math.c/00010_fn_alpha"].UUID != alphaUUID {
		t.Fatalf("alpha hash changed on atomic save")
	}
	if afterV3["src/math.c/00015_fn_beta"].UUID != betaUUID {
		t.Fatalf("beta hash changed on atomic save")
	}
	if afterV3["src/math.c/00020_fn_gamma"].UUID != gammaUUID {
		t.Fatalf("gamma hash changed on atomic save")
	}
	if _, ok := afterV3["src/math.c/00017_fn_delta"]; !ok {
		t.Fatalf("expected fractional leaf 00017_fn_delta, got %+v", afterV3)
	}

	// Readback matches v3 byte-for-byte.
	get3 := httpDo(t, http.MethodGet, base+"/src/math.c", nil, nil)
	got3, _ := io.ReadAll(get3.Body)
	get3.Body.Close()
	if !bytes.Equal(got3, cV3) {
		t.Fatalf("GET after atomic save mismatch: got %q", got3)
	}
}

func TestFastWebDAVCreateAndDeletePaths(t *testing.T) {
	zigSrc := []byte("const std = @import(\"std\");\npub fn main() void {}\n")
	files := seedFastFiles(t, "src/net.zig", zigSrc)
	v, base, repoPath := newFastWebDAVServer(t, true, files)

	// Create a new Go code file -> split into FAST leaves + _meta.
	goSrc := []byte("package app\n\nfunc Hello() string {\n\treturn \"hi\"\n}\n")
	putGo := httpDo(t, http.MethodPut, base+"/src/app.go", goSrc, nil)
	putGo.Body.Close()
	if putGo.StatusCode >= 300 {
		t.Fatalf("PUT /src/app.go: status %d", putGo.StatusCode)
	}

	// Create a new non-code file -> remains ordinary flat file.
	putTxt := httpDo(t, http.MethodPut, base+"/notes/todo.txt", []byte("buy milk\n"), nil)
	putTxt.Body.Close()
	if putTxt.StatusCode >= 300 {
		t.Fatalf("PUT /notes/todo.txt: status %d", putTxt.StatusCode)
	}

	// Delete existing FAST file src/net.zig -> removes _meta and all leaves.
	del := httpDo(t, http.MethodDelete, base+"/src/net.zig", nil, nil)
	del.Body.Close()
	if del.StatusCode >= 300 {
		t.Fatalf("DELETE /src/net.zig: status %d", del.StatusCode)
	}

	if _, err := v.Stat("src/net.zig"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("Stat deleted FAST file: got %v, want ErrNotExist", err)
	}

	if _, err := v.Commit("create app.go, todo.txt; delete net.zig"); err != nil {
		t.Fatalf("Commit: %v", err)
	}

	committed := repoFilesMap(t, repoPath)
	if _, ok := committed["src/app.go/_meta"]; !ok {
		t.Fatalf("expected new Go file to be stored as FAST dir, got %+v", committed)
	}
	if _, ok := committed["src/app.go/00020_fn_Hello"]; !ok {
		t.Fatalf("expected src/app.go/00020_fn_Hello leaf, got %+v", committed)
	}
	if _, ok := committed["notes/todo.txt"]; !ok {
		t.Fatalf("expected notes/todo.txt as flat file, got %+v", committed)
	}
	for name := range committed {
		if strings.HasPrefix(name, "src/net.zig/") || name == "src/net.zig" {
			t.Fatalf("deleted FAST leaf still in manifest: %s", name)
		}
	}

	// Readback of newly created Go file through WebDAV matches byte-for-byte.
	getGo := httpDo(t, http.MethodGet, base+"/src/app.go", nil, nil)
	gotGo, _ := io.ReadAll(getGo.Body)
	getGo.Body.Close()
	if !bytes.Equal(gotGo, goSrc) {
		t.Fatalf("GET /src/app.go mismatch: got %q", gotGo)
	}
}

func TestFastReadOnlyHeaderClosureEnforced(t *testing.T) {
	files := []libfossil.FileToCommit{
		{Name: "src/calc.c.__header__.ro", Content: []byte("// READ-ONLY closure\n#define X 1\n")},
	}
	v, base, _ := newFastWebDAVServer(t, true, files)

	fi, err := v.Stat("src/calc.c.__header__.ro")
	if err != nil {
		t.Fatalf("Stat .ro: %v", err)
	}
	if fi.Mode().Perm() != 0o444 {
		t.Fatalf(".ro mode = %04o, want 0444", fi.Mode().Perm())
	}

	put := httpDo(t, http.MethodPut, base+"/src/calc.c.__header__.ro", []byte("tampered\n"), nil)
	put.Body.Close()
	if put.StatusCode < 400 {
		t.Fatalf("PUT to .ro file unexpectedly succeeded: %d", put.StatusCode)
	}

	del := httpDo(t, http.MethodDelete, base+"/src/calc.c.__header__.ro", nil, nil)
	del.Body.Close()
	if del.StatusCode < 400 {
		t.Fatalf("DELETE of .ro file unexpectedly succeeded: %d", del.StatusCode)
	}
}

func TestFastWebDAVConcurrentAccess(t *testing.T) {
	cSrc := []byte("int f(void) { return 1; }\nint g(void) { return 2; }\n")
	files := seedFastFiles(t, "src/conc.c", cSrc)
	_, base, _ := newFastWebDAVServer(t, true, files)

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for j := 0; j < 5; j++ {
				if id%2 == 0 {
					r := httpDo(t, http.MethodGet, base+"/src/conc.c", nil, nil)
					_, _ = io.ReadAll(r.Body)
					r.Body.Close()
				} else {
					body := []byte("int f(void) { return 1; }\nint g(void) { return 3; }\n")
					r := httpDo(t, http.MethodPut, base+"/src/conc.c", body, nil)
					r.Body.Close()
				}
			}
		}(i)
	}
	wg.Wait()
}
